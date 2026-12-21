# What the Claude plugin records

The Claude plugin records each setting an agent changes, and why, so that the next agent is told before it undoes one. This page lists exactly what it records: the files it reads as settings, and the commands it reads as changes. `go test ./internal/journal` fails when the recorder covers a tool or a verb this page does not name.

## Commands

A command is recorded when an agent runs it in the shell, also through `env`, `bash -c`, `xargs`, `make` or a script in the repository. For each, the record keeps the command line, where it went, and whether it changed something. A command run with `--dry-run` changes nothing and is recorded as a read.

A value is the name and the new value of one setting, such as `LOG_LEVEL` set to `debug`. None of these commands says what the old value was, so the record has only the new one. A value that looks like a credential is never kept: its name is recorded as changed, and the value is taken out of the command line too.

| Tool | Recorded as a change | Values kept | Reads recorded |
|---|---|---|---|
| `kubectl` | `apply`, `create`, `delete`, `patch`, `replace`, `scale`, `set`, `edit`, `label`, `annotate`, `rollout restart`, `rollout undo`, `autoscale`, `expose`, `cordon`, `drain`, `taint` | the values set on the command line, such as replicas, an image or an environment variable; with the context and namespace | every other verb, such as `get` |
| `helm` | `install`, `upgrade`, `uninstall`, `rollback`, `delete` | each `--set` value | every other verb |
| `argocd` | `app sync`, `app set`, `app create`, `app delete`, `app rollback`, `app patch` | none; the command only | every other verb |
| `flux` | `reconcile`, `suspend`, `resume`, `create`, `delete`, `bootstrap` | none; the command only | every other verb |
| `terraform`, `tofu` | `apply`, `destroy`, `import` | each `-var` and each `-var-file` named, with the folder | every other verb |
| `cub` | `unit create`, `unit update`, `unit delete`, `unit apply`, `unit destroy`, `function set`, `function do`, `variant create`, `variant promote`, `variant upload`, `variant approve`, `changeorder create`, `changeorder delete`, `mini set`, `mini upload`, `mini promote`, `mini copy` | the values set, with the context and Space | every other verb |
| `nvkectl` | `create`, `patch`, `delete`, `bootstrap` | the values set, with the site | every other verb |
| `docker` | `run`, `push`, `rm`, `rmi`, `stop`, `kill`, `compose up`, `compose down`, `stack deploy`, `service create`, `service update`, `service rm` | none; the command only | none |
| `gh` | `pr merge`, `secret set`, `secret delete`, `variable set`, `variable delete`, `release create`, `release delete`, `repo delete`, `repo edit`, `workflow run`, and `api` with a method other than GET | a variable's value; a secret's name only | `secret list`, `secret get`, `variable list`, `variable get` |
| `vercel` | `deploy`, `rm`, `remove`, `env add`, `env rm`, `alias set` | an environment variable's value, with the environment; the name only when added with `--sensitive` | `env ls`, `env list`, `env pull` |
| `supabase` | `secrets set`, `secrets unset`, `db push`, `functions deploy` | a secret's name only, with the project | `secrets list` |
| `fly`, `flyctl` | `secrets set`, `secrets unset`, `secrets import`, `deploy`, `scale` | a secret's name only, with the app | `secrets list` |
| `railway` | `variables set`, `variables delete`, `variables --set`, `variable set`, `variable delete`, `up`, `redeploy` | a variable's value, with the environment and service | `variables`, `variables get`, `variables list`, `variable list` |
| `heroku` | `config:set`, `config:unset`, `config:remove` | a config var's name only, with the app or Git remote | `config`, `config:get` |
| `kraft` (Unikraft) | `cloud deploy`, `cloud instance create`, `cloud instance start`, `cloud instance stop`, `cloud instance remove`, `cloud service create`, `cloud service remove`, `cloud scale add`, `cloud scale init`, `cloud scale remove`, `cloud scale reset`, `cloud compose create`, `cloud compose up`, `cloud compose down`, `cloud compose start`, `cloud compose stop` | each `-e` environment variable's value, with the metro and the name | none |
| `unikraft` | `run`, and `create`, `run`, `edit`, `delete`, `start`, `stop`, `suspend`, `restart` after `instance` or `instances` | each `-e` environment variable's value, with the metro and the instance | none |
| `daytona` | `create`, `start`, `stop`, `delete`, `pause`, `archive` | each `-e` environment variable's value given to `create`, with the sandbox | none |
| `aws` | any command whose verb begins `create`, `delete`, `update`, `put`, `modify`, `attach`, `detach`, `terminate`, `run`, `start`, `stop`, `set`, `authorize`, `revoke`, `deploy`, `tag`, `untag`, `register`, `deregister`, `associate`, `disassociate`, `add`, `remove`, `enable` or `disable`; `s3 cp`, `s3 mv`, `s3 rm`, `s3 sync`, `s3 mb`, `s3 rb` | an SSM parameter's value, with the region and profile; the name only for a SecureString | `ssm get-parameter`, `get-parameters`, `get-parameters-by-path`, `describe-parameters`, `get-parameter-history` |
| `gcloud`, `az` | any command with the word `create`, `delete`, `update`, `deploy`, `set`, `patch`, `assign`, `start`, `stop`, `resize`, `add-iam-policy-binding`, `remove-iam-policy-binding` or `set-iam-policy` | none; the command only | none |
| `curl` | a write to NVKE's API | the values its request sets, by cluster and node pool | none |

An MCP tool call is recorded too: the server, the tool and its arguments.

## Files

A file the agent changes is read as settings, value by value, when it is one of these kinds:

| Kind | Which files |
|---|---|
| Agent configuration | `CLAUDE.md`, `AGENTS.md`, `.mcp.json`, `.claude/agents/`, `.claude/settings*.json` |
| Settings file | `.env`, `.env.*`, `*.env`, `*.toml`, `*.ini`, `*.properties`, `*.conf`, `*.cfg` |
| Helm chart, Helm values | `Chart.yaml`; `values*.yaml` |
| Kustomize | `kustomization.yaml` |
| Compose | `docker-compose*`, `compose.*` |
| GitHub Actions workflow | YAML under `.github/workflows/` |
| NVKE request | a YAML or JSON file with an NVKE cluster or node pool request |
| Kubernetes | a YAML file with `apiVersion:` and `kind:` |
| YAML, JSON | any other `.yaml`, `.yml` or `.json` file |
| Terraform, Terraform variables | `*.tf`; `*.tfvars` |
| Dockerfile | `Dockerfile`, `Dockerfile.*`, `*.dockerfile` |

Lock files and backup copies are not read.

## What is never kept

- a command's output;
- a copy of a file;
- a value that looks like a credential, including a password inside an address or a connection string;
- the value of a secret: a Heroku config var, a Fly, Supabase or GitHub secret, a Vercel variable added with `--sensitive`, or an AWS SecureString. Its name is recorded as changed.
