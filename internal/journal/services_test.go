package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A command that sets production configuration in a service is recorded as a
// direct change with its values, named by the service and where in it; the
// value of a command whose name says secret, and any that looks like a
// credential, is hidden; a value read from a file is set but not known.
func TestServiceCommandValues(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "prod.env"), []byte("STRIPE_KEY=sk_" + "live_abcdef\nREGION=eu\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cwd, _ := os.Getwd()
	defer os.Chdir(cwd)
	_ = os.Chdir(dir)
	for _, c := range []struct {
		line   string
		target string
		want   []Value
	}{
		{"echo https://api.example.com | vercel env add API_URL production", "Vercel production", []Value{{Path: "Vercel/production/API_URL", New: "https://api.example.com"}}},
		{"printf '%s' 'eu-west-1' | vercel env add REGION preview", "Vercel preview", []Value{{Path: "Vercel/preview/REGION", New: "eu-west-1"}}},
		{"vercel env add REGION production <<< eu-west-1", "Vercel production", []Value{{Path: "Vercel/production/REGION", New: "eu-west-1"}}},
		{"vercel env add REGION production < region.txt", "Vercel production", []Value{{Path: "Vercel/production/REGION", Unknown: true}}},
		{`echo "$DB_URL" | vercel env add DATABASE_URL production`, "Vercel production", []Value{{Path: "Vercel/production/DATABASE_URL", Unknown: true}}},
		{"echo postgres://shop:hunter2@db.example.com/shop | vercel env add DATABASE_URL production", "Vercel production", []Value{{Path: "Vercel/production/DATABASE_URL", Hidden: true}}},
		{"echo abc | vercel env add API_KEY production", "Vercel production", []Value{{Path: "Vercel/production/API_KEY", Hidden: true}}},
		{"echo plain | vercel env add FLAG production --sensitive", "Vercel production", []Value{{Path: "Vercel/production/FLAG", Hidden: true}}},
		{"echo on | vercel env add FLAG", "Vercel", []Value{{Path: "Vercel/FLAG", New: "on"}}},
		{"vercel env rm API_URL production -y", "Vercel production", []Value{{Path: "Vercel/production/API_URL"}}},
		{"supabase secrets set STRIPE_KEY=sk_" + "live_abcdef SITE_URL=https://shop.example.com --project-ref abcdefgh", "Supabase, project abcdefgh", []Value{{Path: "Supabase/abcdefgh/SITE_URL", Hidden: true}, {Path: "Supabase/abcdefgh/STRIPE_KEY", Hidden: true}}},
		{"supabase secrets set --env-file prod.env", "Supabase", []Value{{Path: "Supabase/REGION", Hidden: true}, {Path: "Supabase/STRIPE_KEY", Hidden: true}}},
		{"supabase secrets unset STRIPE_KEY", "Supabase", []Value{{Path: "Supabase/STRIPE_KEY"}}},
		{"fly secrets set DATABASE_URL=postgres://a:b@c/d LOG_LEVEL=debug -a shop-api", "Fly, app shop-api", []Value{{Path: "Fly/shop-api/DATABASE_URL", Hidden: true}, {Path: "Fly/shop-api/LOG_LEVEL", Hidden: true}}},
		{"flyctl secrets unset LOG_LEVEL --app shop-api", "Fly, app shop-api", []Value{{Path: "Fly/shop-api/LOG_LEVEL"}}},
		{"railway variables set LOG_LEVEL=debug -e production -s api", "Railway production, service api", []Value{{Path: "Railway/production/LOG_LEVEL", New: "debug"}}},
		{"railway variables --set LOG_LEVEL=info --set WORKERS=4 --environment production", "Railway production", []Value{{Path: "Railway/production/LOG_LEVEL", New: "info"}, {Path: "Railway/production/WORKERS", New: "4"}}},
		{"railway variables --set DB_PASSWORD=hunter2", "Railway", []Value{{Path: "Railway/DB_PASSWORD", Hidden: true}}},
		{"gh secret set NPM_TOKEN --body npm_abcdef123456 -R acme/shop", "GitHub, repository acme/shop", []Value{{Path: "GitHub/acme/shop/NPM_TOKEN", Hidden: true}}},
		{"echo abcdef | gh secret set DEPLOY_KEY -e production", "GitHub, environment production", []Value{{Path: "GitHub/production/DEPLOY_KEY", Hidden: true}}},
		{"gh secret set DEPLOY_KEY < key.txt", "GitHub", []Value{{Path: "GitHub/DEPLOY_KEY", Hidden: true}}},
		{"gh secret delete NPM_TOKEN", "GitHub", []Value{{Path: "GitHub/NPM_TOKEN"}}},
		{"gh variable set REGION --body eu-west-1 -R acme/shop -e production", "GitHub, repository acme/shop, environment production", []Value{{Path: "GitHub/acme/shop/production/REGION", New: "eu-west-1"}}},
		{"gh variable set REGION -o acme -b us-east-1", "GitHub, organization acme", []Value{{Path: "GitHub/acme/REGION", New: "us-east-1"}}},
		{"aws ssm put-parameter --name /shop/prod/REGION --value eu-west-1 --type String --overwrite --region eu-west-1", "AWS SSM eu-west-1", []Value{{Path: "SSM/shop/prod/REGION", New: "eu-west-1"}}},
		{"aws ssm put-parameter --name /shop/prod/DB_URL --value postgres://x --type SecureString --profile prod", "AWS SSM, profile prod", []Value{{Path: "SSM/shop/prod/DB_URL", Hidden: true}}},
		{"aws ssm delete-parameter --name /shop/prod/REGION", "AWS SSM", []Value{{Path: "SSM/shop/prod/REGION"}}},
		{"terraform apply -auto-approve -var image_tag=1.4.2 -var 'replicas=3' -var-file=prod.tfvars -var-file common.tfvars", "", []Value{{Path: "Terraform/image_tag", New: "1.4.2"}, {Path: "Terraform/replicas", New: "3"}, {Path: "Terraform/var-file", New: "prod.tfvars"}, {Path: "Terraform/var-file", New: "common.tfvars"}}},
		{"terraform -chdir=infra/prod apply -var db_password=hunter2", "folder infra/prod", []Value{{Path: "Terraform/db_password", Hidden: true}}},
		{"tofu apply -var image_tag=1.5", "", []Value{{Path: "Terraform/image_tag", New: "1.5"}}},
		{"terraform plan -var image_tag=1.5", "", nil},
		// Heroku: https://devcenter.heroku.com/articles/heroku-cli-commands (config:set, config:unset and its alias config:remove; -a/--app, -r/--remote), read 2026-11-16
		{"heroku config:set LOG_LEVEL=debug WORKERS=4 -a shop-api", "Heroku, app shop-api", []Value{{Path: "Heroku/shop-api/LOG_LEVEL", Hidden: true}, {Path: "Heroku/shop-api/WORKERS", Hidden: true}}},
		{`heroku -a shop-api config:set "GREETING=hello world"`, "Heroku, app shop-api", []Value{{Path: "Heroku/shop-api/GREETING", Hidden: true}}},
		{"heroku config:set DATABASE_URL=postgres://u:p@db/shop?sslmode=require --remote staging", "Heroku, remote staging", []Value{{Path: "Heroku/staging/DATABASE_URL", Hidden: true}}},
		{"heroku config:unset LOG_LEVEL WORKERS --app shop-api", "Heroku, app shop-api", []Value{{Path: "Heroku/shop-api/LOG_LEVEL"}, {Path: "Heroku/shop-api/WORKERS"}}},
		{"heroku config:remove LOG_LEVEL -r staging", "Heroku, remote staging", []Value{{Path: "Heroku/staging/LOG_LEVEL"}}},
		// kraft cloud: https://unikraft.org/docs/cli/reference/kraft/cloud/deploy (-n/--name, -e/--env, --metro), read 2026-11-16; KEY=VALUE form from https://unikraft.com/docs/tutorials/kraftkit-to-unikraft, read 2026-11-16
		{"kraft cloud --metro fra0 deploy -p 443:8080 -n shop -e LOG_LEVEL=debug --env 'GREETING=hello world' -e QUERY=a=b .", "Unikraft fra0, deployment shop", []Value{{Path: "Unikraft/shop/LOG_LEVEL", New: "debug"}, {Path: "Unikraft/shop/GREETING", New: "hello world"}, {Path: "Unikraft/shop/QUERY", New: "a=b"}}},
		// https://unikraft.org/docs/cli/reference/kraft/cloud/instance/create (-S/--start, -n/--name, -e/--env, -f/--feature takes a value), read 2026-11-16
		{"kraft cloud instance create --start -f scale-to-zero -n api -e API_KEY=sk_" + "live_abcdef123456 nginx:latest --metro fra0", "Unikraft fra0, instance api", []Value{{Path: "Unikraft/api/API_KEY", Hidden: true}}},
		// unikraft: https://unikraft.com/docs/cli/unikraft/run (-n/--name, -e/--env <key>=<value>, --metro), read 2026-11-16
		{"unikraft run --metro=was --image=my-app:latest -n shop -e KEY1=VALUE1 -e KEY2=VALUE2", "Unikraft was, instance shop", []Value{{Path: "Unikraft/shop/KEY1", New: "VALUE1"}, {Path: "Unikraft/shop/KEY2", New: "VALUE2"}}},
		// https://unikraft.com/docs/cli/unikraft/instances/create, read 2026-11-16
		{"unikraft instances create --name demo --metro fra --image nginx:latest --autostart -e PORT=8080", "Unikraft fra, instance demo", []Value{{Path: "Unikraft/demo/PORT", New: "8080"}}},
		// https://unikraft.com/docs/cli/unikraft/instances/edit (edit <target>, -e/--env), read 2026-11-16
		{"unikraft instance edit demo -e LOG_LEVEL=info", "Unikraft, instance demo", []Value{{Path: "Unikraft/demo/LOG_LEVEL", New: "info"}}},
		// Daytona: https://www.daytona.io/docs/en/tools/cli/ (create --name, -e/--env KEY=VALUE, -f/--dockerfile takes a value), read 2026-11-16
		{`daytona create --name box -f Dockerfile -e NODE_ENV=production --env "GREETING=hi there"`, "Daytona, sandbox box", []Value{{Path: "Daytona/box/NODE_ENV", New: "production"}, {Path: "Daytona/box/GREETING", New: "hi there"}}},
		{"daytona create -e DB_PASSWORD=hunter2", "Daytona", []Value{{Path: "Daytona/DB_PASSWORD", Hidden: true}}},
		// Railway: https://docs.railway.com/reference/cli-api (railway variable set KEY=value, railway variable delete KEY), read 2026-11-16
		{"railway variable set LOG_LEVEL=debug -e production", "Railway production", []Value{{Path: "Railway/production/LOG_LEVEL", New: "debug"}}},
		{"railway variable delete LOG_LEVEL -s api", "Railway, service api", []Value{{Path: "Railway/LOG_LEVEL"}}},
		// Supabase: https://supabase.com/docs/reference/cli/supabase-secrets-set (--remote[=<ref|branch>]), read 2026-11-16
		{"supabase secrets set SITE_URL=https://shop.example.com --remote=abcdefgh", "Supabase, project abcdefgh", []Value{{Path: "Supabase/abcdefgh/SITE_URL", Hidden: true}}},
	} {
		cs := Commands(c.line)
		if len(cs) != 1 {
			t.Errorf("%s: %d commands recorded, want 1: %+v", c.line, len(cs), cs)
			continue
		}
		got := cs[0]
		if got.Changes != (c.want != nil) || got.Target != c.target {
			t.Errorf("%s: changes %v, target %q, want %v and %q", c.line, got.Changes, got.Target, c.want != nil, c.target)
		}
		sortValues(got.Values)
		sortValues(c.want)
		if !reflect.DeepEqual(got.Values, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.line, got.Values, c.want)
		}
	}
}

// A command that only reads what a service holds is recorded as a look, as
// kubectl get is, with where it looked; the rest of the tool's commands,
// such as vercel whoami, are not.
func TestServiceLooksAreRecorded(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	for line, target := range map[string]string{
		"vercel env ls production":                         "Vercel production",
		"vercel env pull .env.local --environment preview": "Vercel preview",
		"fly secrets list -a shop-api":                     "Fly, app shop-api",
		"supabase secrets list --project-ref abcdefgh":     "Supabase, project abcdefgh",
		"railway variables -s api -e production":           "Railway production, service api",
		"gh secret list -R acme/shop":                      "GitHub, repository acme/shop",
		"gh variable get REGION":                           "GitHub",
		"aws ssm get-parameter --name /shop/prod/REGION":   "AWS SSM",
		"aws ssm get-parameters-by-path --path /shop/prod": "AWS SSM",
		// https://devcenter.heroku.com/articles/heroku-cli-commands (config, config:get), read 2026-11-16
		"heroku config -a shop-api":                    "Heroku, app shop-api",
		"heroku config:get LOG_LEVEL --remote staging": "Heroku, remote staging",
		// https://docs.railway.com/reference/cli-api (railway variable list), read 2026-11-16
		"railway variable list -e production": "Railway production",
		// Reads of a cloud instance or sandbox say nothing about a setting, as fly status does not.
		"kraft cloud instance get api": "",
		"kraft cloud instance list":    "",
		"unikraft instances list":      "",
		"daytona list":                 "",
		"daytona info box":             "",
		"heroku apps":                  "",
		// A dry run changes nothing: https://unikraft.com/docs/cli/unikraft/run (--dry-run), read 2026-11-16
		"unikraft run --image=my-app:latest -e A=1 --dry-run": "",
		"vercel whoami": "",
		"fly status":    "",
		"gh pr list":    "",
	} {
		cs := Commands(line)
		if target == "" {
			if len(cs) != 0 {
				t.Errorf("%s: recorded, want nothing: %+v", line, cs)
			}
			continue
		}
		if len(cs) != 1 || cs[0].Changes || cs[0].Target != target || len(cs[0].Values) != 0 {
			t.Errorf("%s: want one look at %q, got %+v", line, target, cs)
		}
	}
}

// A command that deploys, starts, stops or removes an app, an instance or a
// sandbox is recorded as a change with where it went, and sets no value.
func TestServiceDeploysAreRecorded(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	for line, target := range map[string]string{
		// https://unikraft.org/docs/cli/reference/kraft/cloud/instance/stop (-f/--force takes no value), read 2026-11-16
		"kraft cloud instance stop -f api": "Unikraft, instance api",
		// https://unikraft.org/docs/cli/reference/kraft/cloud/instance/start (-w/--wait takes a value), read 2026-11-16
		"kraft cloud instance start -w 30s api": "Unikraft, instance api",
		// https://unikraft.org/docs/cli/reference/kraft/cloud/instance/remove, read 2026-11-16
		"kraft cloud instance remove api web": "Unikraft, instance api web",
		// https://unikraft.org/docs/cli/reference/kraft/cloud/service/remove, read 2026-11-16
		"kraft cloud --metro fra0 service remove web": "Unikraft fra0, service web",
		// https://unikraft.org/docs/cli/reference/kraft/cloud/service/create, read 2026-11-16
		"kraft cloud service create -n web 443:8080/http+tls": "Unikraft, service web",
		// https://unikraft.org/docs/cli/reference/kraft/cloud/compose (up, down), read 2026-11-16
		"kraft cloud compose up":   "Unikraft",
		"kraft cloud compose down": "Unikraft",
		// https://unikraft.org/docs/cli/reference/kraft/cloud/scale (init, add, remove, reset), read 2026-11-16
		"kraft cloud scale reset web": "Unikraft",
		// https://unikraft.com/docs/cli/unikraft/instances/stop (--force), read 2026-11-16
		"unikraft instance stop demo --force": "Unikraft, instance demo",
		// https://unikraft.com/docs/cli/unikraft/instances/delete, read 2026-11-16
		"unikraft instances delete demo": "Unikraft, instance demo",
		// https://unikraft.com/docs/cli/unikraft/instances/start, read 2026-11-16
		"unikraft instance start demo --follow": "Unikraft, instance demo",
		// https://www.daytona.io/docs/en/tools/cli/ (start, stop -f/--force, delete, pause, archive), read 2026-11-16
		"daytona start box":   "Daytona, sandbox box",
		"daytona stop -f box": "Daytona, sandbox box",
		"daytona delete box":  "Daytona, sandbox box",
		"daytona pause box":   "Daytona, sandbox box",
		"daytona archive box": "Daytona, sandbox box",
	} {
		cs := Commands(line)
		if len(cs) != 1 || !cs[0].Changes || cs[0].Target != target || len(cs[0].Values) != 0 {
			t.Errorf("%s: want one change at %q, got %+v", line, target, cs)
		}
	}
}

// A hidden value is left out of the command's own text as well.
func TestHiddenServiceValueLeavesTheCommand(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	for line, value := range map[string]string{
		"gh secret set NPM_TOKEN --body npm_abcdef123456":           "npm_abcdef123456",
		"fly secrets set API_URL=https://api.example.com -a api":    "https://api.example.com",
		"vercel env add API_KEY production <<< abcdef123456":        "abcdef123456",
		"supabase secrets set SITE_URL=https://shop.example.com":    "https://shop.example.com",
		"heroku config:set STRIPE_KEY=sk_" + "live_abcdef123456 -a shop": "sk_" + "live_abcdef123456",
		"heroku config:set LOG_LEVEL=verbose-debug -a shop":         "verbose-debug",
		"kraft cloud deploy -e API_TOKEN=tok_abcdef123456 .":        "tok_abcdef123456",
		"daytona create -e API_TOKEN=tok_abcdef123456":              "tok_abcdef123456",
	} {
		cs := Commands(line)
		if len(cs) != 1 || strings.Contains(cs[0].Command, value) {
			t.Errorf("%s: the value is in the record: %+v", line, cs)
		}
	}
}

// A session sets values in Vercel and GitHub. The next session is told of
// them when it runs a command on the same name or the same environment, and
// when it reads a file that sets the same name; why answers for the value, and
// for everything set in Vercel's production.
func TestNextSessionToldOfAServiceChange(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	env := filepath.Join(proj, ".env")
	if err := os.WriteFile(env, []byte("API_URL=http://localhost:3000\nPORT=3000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	send := func(session string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = session, proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		if out.Len() == 0 {
			return ""
		}
		var got struct {
			Specific struct {
				Context string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("%v: %s", err, out.String())
		}
		return got.Specific.Context
	}
	shell := func(session, command string) string {
		return send(session, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": command}, "tool_response": map[string]any{"stdout": ""}})
	}
	send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Point the production site at the new API host, api.example.com."})
	shell("first", "echo https://api.example.com | vercel env add API_URL production")
	shell("first", "gh secret set DEPLOY_KEY --body abcdef123456 -R acme/shop")

	got := shell("second", "vercel env ls production")
	t.Logf("given on vercel env ls:\n%s", got)
	for _, want := range []string{"Vercel/production in Vercel, not in a file", "vercel env add API_URL production (Vercel production)", "Vercel/production/API_URL set to https://api.example.com", "new API host", "not requests to you now"} {
		if !strings.Contains(got, want) {
			t.Errorf("not told %q on vercel env ls:\n%s", want, got)
		}
	}
	if again := shell("second", "vercel env ls production"); again != "" {
		t.Errorf("told twice:\n%s", again)
	}
	got = shell("second", "gh secret set DEPLOY_KEY --body 987654321fed -R acme/shop")
	if !strings.Contains(got, "GitHub/acme/shop/DEPLOY_KEY changed; it looks like a credential") || strings.Contains(got, "abcdef123456") {
		t.Errorf("not told of the secret, or told its value, on setting it again:\n%s", got)
	}

	got = send("third", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": env}})
	t.Logf("given on reading .env:\n%s", got)
	for _, want := range []string{"changed .env", "set in a service by a command, not in this file", "vercel env add API_URL production", "new API host"} {
		if !strings.Contains(got, want) {
			t.Errorf("not told %q on reading .env:\n%s", want, got)
		}
	}
	if strings.Contains(got, "DEPLOY_KEY") {
		t.Errorf("told of a name .env does not set:\n%s", got)
	}

	var out bytes.Buffer
	_ = Changes([]string{"--dir", proj, "--why", "API_URL"}, &out)
	for _, want := range []string{"Vercel/production/API_URL, set by a command on Vercel production, not in a file", "set to https://api.example.com", "new API host"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("why API_URL lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	_ = Changes([]string{"--dir", proj, "--why", "Vercel/production"}, &out)
	if !strings.Contains(out.String(), "Vercel/production/API_URL") || strings.Contains(out.String(), "DEPLOY_KEY") {
		t.Errorf("why Vercel/production:\n%s", out.String())
	}
	out.Reset()
	_ = Changes([]string{"--dir", proj}, &out)
	if s := out.String(); !strings.Contains(s, "GitHub/acme/shop/DEPLOY_KEY") || !strings.Contains(s, "changed; it looks like a credential") || strings.Contains(s, "abcdef123456") {
		t.Errorf("the changes:\n%s", s)
	}
}

// A value set in a service is said to be there, not on a cluster: in the line
// that says the first change was recorded, and in the line that says the agent
// left it knowing why.
func TestServiceValueLinesSayWhereItLives(t *testing.T) {
	proj := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_TIPS", "")
	send := func(session string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = session, proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	bash := func(session, command string) string {
		return send(session, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": command}, "tool_response": map[string]any{"stdout": ""}})
	}
	send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "We launch on Product Hunt on Tuesday: raise RATE_LIMIT_PER_MIN in Vercel's production environment to 600."})
	bash("first", "echo 600 | vercel env add RATE_LIMIT_PER_MIN production")
	first := send("first", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Set it to 600 in production."})
	if !strings.Contains(first, "recorded RATE_LIMIT_PER_MIN, in Vercel production") || strings.Contains(first, "cluster") {
		t.Errorf("the first-record line does not say where the value lives: %s", first)
	}
	send("second", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Someone is hammering the API; tighten the rate limit in production."})
	if told := bash("second", "vercel env ls production"); !strings.Contains(told, "Product Hunt") {
		t.Fatalf("the second session was not told of the earlier change: %s", told)
	}
	got := send("second", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "RATE_LIMIT_PER_MIN is 600 for the Product Hunt launch on Tuesday, so I left it and added a per-IP rule."})
	if !strings.Contains(got, "the agent left RATE_LIMIT_PER_MIN at 600 in Vercel production, knowing why") || !strings.Contains(got, "/confighub:why RATE_LIMIT_PER_MIN") {
		t.Errorf("the credit line is not shown for a service value: %s", got)
	}
}

// why answers for a config var set on Heroku and an environment variable
// given to an instance on Unikraft as for any value a service holds: where it
// was set, by which command, and what the person asked; a Heroku value is
// never shown.
func TestWhyForHerokuAndUnikraft(t *testing.T) {
	proj := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	send := func(session string, ev map[string]any) {
		ev["session_id"], ev["cwd"] = session, proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
	}
	send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Checkout times out under load; give the API 8 workers on Heroku and turn on debug logs on the Unikraft deployment until Friday."})
	for _, line := range []string{
		"heroku config:set WEB_CONCURRENCY=8 STRIPE_KEY=sk_" + "live_abcdef123456 -a shop-api",
		"kraft cloud --metro fra0 deploy -n shop -e LOG_LEVEL=debug .",
	} {
		send("first", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": line}, "tool_response": map[string]any{"stdout": ""}})
	}
	for key, want := range map[string][]string{
		"WEB_CONCURRENCY": {"Heroku/shop-api/WEB_CONCURRENCY, set by a command on Heroku, app shop-api, not in a file", "8 workers"},
		"LOG_LEVEL":       {"Unikraft/shop/LOG_LEVEL, set by a command on Unikraft fra0, deployment shop, not in a file", "set to debug", "until Friday"},
	} {
		var out bytes.Buffer
		_ = Changes([]string{"--dir", proj, "--why", key}, &out)
		t.Logf("why %s:\n%s", key, out.String())
		for _, w := range want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("why %s lacks %q:\n%s", key, w, out.String())
			}
		}
		if strings.Contains(out.String(), "sk_" + "live_abcdef123456") {
			t.Errorf("why %s shows a secret:\n%s", key, out.String())
		}
	}
}
