#!/usr/bin/env python3
"""WP5 sketch: Parameter Store CLI/API stand-in only, without an AWS account."""
import json
import os
from pathlib import Path
import re
import subprocess
import delivery


class SSMSketch:
    name = 'aws-ssm-stand-in'

    def __init__(self, root, prefix='/api', role=None):
        self.root = Path(root)
        if not (self.root / '.ssm-contract-stand-in').is_file():
            raise ValueError('This sketch requires the marked API stand-in; real accounts are excluded')
        if not re.fullmatch(r'/[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)*', prefix):
            raise ValueError('Invalid app path prefix')
        self.prefix, self.role = prefix, role
        self.types = {}

    def call(self, *args):
        env = dict(os.environ)
        if self.role: env['AWS_STANDIN_ROLE'] = self.role
        p = subprocess.run([str(self.root / 'bin/aws'), 'ssm', *args], env=env,
                           text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=60)
        if p.returncode:
            raise RuntimeError('SSM stand-in operation refused or failed; provider output withheld')
        return json.loads(p.stdout) if p.stdout.strip() else {}

    def path(self, target):
        if not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_-]*', target): raise ValueError('Invalid environment')
        return self.prefix + '/' + target + '/'

    def read(self, target):
        prefix = self.path(target)
        doc = self.call('get-parameters-by-path', '--path', prefix, '--recursive', '--no-with-decryption', '--output', 'json')
        if not isinstance(doc.get('Parameters'), list) or doc.get('NextToken'):
            raise ValueError('Incomplete SSM read; no current value inferred')
        values, types = {}, {}
        for row in doc['Parameters']:
            name, typ = row.get('Name'), row.get('Type')
            if not isinstance(name,str) or not name.startswith(prefix): raise ValueError('SSM returned an outside-prefix parameter')
            key = name[len(prefix):]
            if not delivery.NAME.fullmatch(key) or key in values: raise ValueError('Nested or duplicate parameter name is outside this sketch')
            types[key] = typ
            if typ == 'SecureString':
                values[key] = {'secret_ref': 'secret://ssm' + name}
            elif typ in ('String', 'StringList') and isinstance(row.get('Value'), str):
                if delivery.SECRET.search(key) or delivery.CREDENTIAL.search(row['Value']):
                    raise ValueError('Sensitive literal returned as a non-secret parameter')
                values[key] = row['Value']
            else:
                raise ValueError('Unsupported SSM parameter')
        self.types[target] = types
        return values

    def write(self, target, desired):
        current = self.read(target)
        prefix = self.path(target)
        for key, value in {**current, **desired}.items():
            if isinstance(value, dict) and desired.get(key) != current.get(key):
                raise ValueError('SecureString creation, replacement or removal requires the provider owner; existing references can be preserved')
        for key in sorted(set(current) - set(desired)):
            self.call('delete-parameter', '--name', prefix + key)
        for key, value in sorted(desired.items()):
            if value != current.get(key):
                self.call('put-parameter', '--name', prefix + key, '--type', self.types[target].get(key, 'String'), '--value', value, '--overwrite')


def configure(parser):
    parser.add_argument('--prefix', default='/api')


if __name__ == '__main__':
    raise SystemExit(delivery.main(lambda a: SSMSketch(a.provider_root, a.prefix), configure))
