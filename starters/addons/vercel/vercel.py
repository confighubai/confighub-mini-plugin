#!/usr/bin/env python3
"""WP4 sketch: Vercel CLI contract stand-in only. No real account is used."""
import ast
import json
import os
from pathlib import Path
import re
import subprocess
import delivery

# The lines `cub mini changes --why Vercel/ENV --vercel ENV` prints for each
# setting it read back. Any other line there stops the comparison.
READ_BACK_LINE = re.compile(r'^  ([A-Za-z_][A-Za-z0-9_]*)(?: = (".*")|: (not shown|value unavailable)[;,] .*)$')


class VercelSketch:
    name = 'vercel-cli-stand-in'

    def __init__(self, root, project, scope, deployment, linked=None, read_back_command=('cub', 'mini', 'changes')):
        self.root = Path(root)
        if not (self.root / '.vercel-contract-stand-in').is_file():
            raise ValueError('This sketch requires the marked CLI stand-in; real accounts are excluded')
        self.project, self.scope, self.deployment = project, scope, deployment
        self.linked, self.read_back_command = linked, list(read_back_command)

    def read_back(self, target):
        """What compare reads: the project's settings as the plugin's own Vercel
        read-back shows them. The add-on does not read `vercel env ls` itself
        here; it runs the command a person runs and reads the lines it prints.
        A setting Vercel will not show is present, with no value to compare."""
        if target not in ('preview', 'production', 'development'):
            raise ValueError('Unsupported Vercel environment')
        if self.linked is None:
            raise ValueError('compare needs --dir, the app folder that vercel link has linked')
        try:
            link = json.loads((Path(self.linked) / '.vercel/project.json').read_text())
        except (OSError, ValueError):
            raise ValueError('The folder is not linked to a Vercel project')
        if link.get('projectId') != self.project or link.get('orgId') != self.scope:
            raise ValueError('The folder is linked to another Vercel project')
        # Only the marked stand-in may answer as vercel.
        env = dict(os.environ, PATH=str(self.root / 'bin') + os.pathsep + os.environ.get('PATH', ''))
        p = subprocess.run([*self.read_back_command, '--dir', str(self.linked), '--why', 'Vercel/' + target, '--vercel', target],
                           env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=60)
        if p.returncode:
            raise RuntimeError('Vercel read-back failed; output withheld')
        lines = p.stdout.splitlines()
        heading = 'Vercel ' + target + ', project ' + self.project + ' (read back now):'
        if lines.count(heading) != 1:
            raise ValueError('Unexpected Vercel read-back')
        values = {}
        for line in lines[lines.index(heading) + 1:]:
            if line.startswith('Project environment settings, not a running deployment.'):
                return values
            if line == '  No matching variable returned; no value inferred.':
                continue
            match = READ_BACK_LINE.fullmatch(line)
            if not match or match.group(1) in values:
                raise ValueError('Unexpected Vercel read-back')
            # The value is printed as a Go quoted string, which Python reads as its own.
            values[match.group(1)] = ast.literal_eval(match.group(2)) if match.group(2) else {'unreadable': match.group(3)}
        raise ValueError('Incomplete Vercel read-back')

    def call(self, *args, value=None):
        p = subprocess.run([str(self.root / 'bin/vercel'), *args], input=value, text=True,
                           stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=60)
        if p.returncode:
            raise RuntimeError('Vercel stand-in operation failed; output withheld')
        return json.loads(p.stdout) if p.stdout.strip() else {}

    def read(self, target):
        rows = self.call('env', 'ls', '--environment', target, '--json', '--project', self.project, '--scope', self.scope).get('envs')
        if not isinstance(rows, list):
            raise ValueError('Incomplete Vercel response')
        selected = []
        for row in rows:
            targets = row.get('target')
            if isinstance(targets, str): targets = [targets]
            if not isinstance(targets, list): raise ValueError('Missing environment')
            if target in targets and not row.get('gitBranch'): selected.append(row)
        # Match the shipped read-back's exclusions, including a secret value
        # returned under an innocently named alias. Neither is carried.
        hidden = {r.get('value') for r in selected if isinstance(r.get('value'), str) and
                  (r.get('type') in ('sensitive', 'secret') or r.get('visibility') == 'secret' or delivery.SECRET.search(r.get('key', '')) or delivery.CREDENTIAL.search(r['value']))}
        values = {}
        for row in selected:
            key, value = row.get('key'), row.get('value')
            if not isinstance(key, str) or not delivery.NAME.fullmatch(key) or key in values:
                raise ValueError('Invalid or duplicate Vercel setting')
            sensitive = row.get('type') in ('sensitive', 'secret') or row.get('visibility') == 'secret' or delivery.SECRET.search(key) or value in hidden
            if sensitive:
                identifier = row.get('id')
                if not isinstance(identifier, str) or not identifier:
                    raise ValueError('Sensitive setting has no reference identifier')
                reference = 'secret://vercel/' + self.project + '/' + identifier
                if not delivery.REFERENCE.fullmatch(reference): raise ValueError('Invalid secret reference')
                values[key] = {'secret_ref': reference}
            elif row.get('type') not in ('plain', 'encrypted', 'system') or row.get('visibility') not in (None, '', 'config') or not isinstance(value, str):
                raise ValueError('Unsupported Vercel setting; no current value inferred')
            else:
                values[key] = value
        return values

    def pending(self, target):
        if target not in ('preview', 'production', 'development'): raise ValueError('Unsupported Vercel environment')
        return self.root / ('pending-' + target + '.json')

    def needs_retry(self, target):
        return self.pending(target).exists()

    def write(self, target, values):
        current = self.read(target)
        pending = self.pending(target)
        if pending.exists() and json.loads(pending.read_text()).get('phase') == 'redeploy':
            raise RuntimeError('Redeploy outcome is uncertain; owner inspection is required before another redeploy')
        for key, value in {**current, **values}.items():
            if isinstance(value, dict) and values.get(key) != current.get(key):
                raise ValueError('Secret creation, replacement or removal requires the provider owner; existing references can be preserved')
        delivery.private_write(pending, b'{"phase":"settings"}\n', replace=True)
        for key in sorted(set(current) - set(values)):
            self.call('env', 'rm', key, '--environment', target, '--project', self.project, '--scope', self.scope, '--yes')
        for key, value in sorted(values.items()):
            if value != current.get(key):
                self.call('env', 'add', key, '--environment', target, '--project', self.project, '--scope', self.scope, '--type', 'config', '--force', '--yes', value=value)
        delivery.private_write(pending, b'{"phase":"redeploy"}\n', replace=True)
        self.call('redeploy', self.deployment, '--environment', target, '--json')
        pending.unlink()


def configure(parser):
    parser.set_defaults(staging='preview')
    parser.add_argument('--project', required=True)
    parser.add_argument('--scope', required=True)
    parser.add_argument('--deployment', required=True)


if __name__ == '__main__':
    raise SystemExit(delivery.main(lambda a: VercelSketch(a.provider_root, a.project, a.scope, a.deployment, linked=a.dir), configure))
