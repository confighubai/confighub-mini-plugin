package journal

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Production configuration kept in a service rather than a file: Vercel's
// environment variables, Supabase's, Fly's and GitHub's secrets, Railway's
// variables, Heroku's config vars, the environment variables an instance on
// Unikraft or a sandbox on Daytona is given, AWS SSM's parameters, and the
// variables given to terraform apply.
// The command that sets one is recorded as a direct change, as kubectl scale
// is, and the value is named by the service, where in it, and its name:
// Vercel/production/DATABASE_URL, Fly/shop-api/DATABASE_URL,
// GitHub/acme/shop/NPM_TOKEN. The middle part is left out when the command
// named no environment, app, project or repository.

// serviceKinds are the first parts of such a value's name, each with how the
// history says where the value was set.
var serviceKinds = map[string]string{
	"Vercel": "in Vercel", "Supabase": "in Supabase", "Fly": "in Fly", "Railway": "in Railway",
	"GitHub": "in GitHub", "SSM": "in AWS SSM", "Terraform": "with terraform apply",
	"Heroku": "in Heroku", "Unikraft": "in Unikraft", "Daytona": "in Daytona",
}

// servicePlace says where a service value lives, in the person's words: "in
// Vercel production" for Vercel/production/API_URL, "in Fly" for Fly/PORT,
// and "" for a value that is not a service's.
func servicePlace(path string) string {
	parts := strings.SplitN(path, "/", 3)
	kind := serviceKinds[parts[0]]
	if kind == "" {
		return ""
	}
	if len(parts) == 3 {
		return kind + " " + parts[1]
	}
	return kind
}

// serviceTakes are the flags of each tool that take a value when it is not
// joined to them by "=".
var serviceTakes = map[string]map[string]bool{
	"vercel":    {"scope": true, "S": true, "token": true, "t": true, "cwd": true, "local-config": true, "A": true, "global-config": true, "Q": true, "environment": true, "git-branch": true, "e": true, "env": true, "b": true, "build-env": true, "target": true},
	"supabase":  {"project-ref": true, "env-file": true, "workdir": true},
	"fly":       {"a": true, "app": true, "c": true, "config": true, "t": true, "access-token": true, "e": true, "env": true},
	"railway":   {"s": true, "service": true, "e": true, "environment": true, "set": true},
	"gh":        {"b": true, "body": true, "e": true, "env": true, "o": true, "org": true, "R": true, "repo": true, "a": true, "app": true, "f": true, "env-file": true, "v": true, "visibility": true, "r": true, "repos": true},
	"aws":       {"name": true, "names": true, "value": true, "type": true, "region": true, "profile": true, "output": true, "description": true, "key-id": true, "path": true, "query": true, "tier": true, "data-type": true, "policies": true, "endpoint-url": true},
	"terraform": {"var": true, "var-file": true, "target": true, "replace": true, "parallelism": true, "backup": true, "state": true, "state-out": true, "lock-timeout": true},
	"heroku":    {"a": true, "app": true, "r": true, "remote": true},
	"unikraft": {"annotation": true, "args": true, "autokill": true, "branch": true, "checkpoint": true, "cmd": true, "domain": true, "e": true, "env": true,
		"feature": true, "f": true, "field": true, "gpus": true, "image": true, "load": true, "m": true, "memory": true, "metro": true, "n": true, "name": true,
		"network": true, "node": true, "o": true, "output": true, "plugin": true, "p": true, "publish": true, "pull-policy": true, "replicas": true,
		"restart": true, "rom": true, "save": true, "scale-to-zero": true, "sched-priority": true, "service": true, "set": true, "set-file": true,
		"tag": true, "template": true, "type": true, "vcpus": true, "v": true, "volume": true, "config": true, "log-level": true, "log-type": true,
		"profile": true, "timeout": true, "add": true, "add-file": true, "del": true, "del-file": true, "drain-timeout": true, "filter": true},
	// kraft and daytona give one letter different meanings in different
	// commands, -f a value in one and a switch in the next, so these are only
	// the flags every command shares; verbTakes adds each command's own.
	"kraft":   {"metro": true, "token": true},
	"daytona": {},
}

// verbTakes are, for the tools whose commands disagree on a flag, the flags
// that take a value in each command.
var verbTakes = map[string]map[string]map[string]bool{
	"kraft": {
		"cloud deploy": {"D": true, "as": true, "build-log": true, "C": true, "certificate": true, "c": true, "config": true, "d": true, "domain": true,
			"entrypoint": true, "e": true, "env": true, "feature": true, "i": true, "image": true, "j": true, "jobs": true, "K": true, "kraftfile": true,
			"M": true, "memory": true, "n": true, "name": true, "o": true, "output": true, "p": true, "port": true, "R": true, "replicas": true,
			"restart": true, "rollout": true, "rollout-qualifier": true, "rollout-wait": true, "rootfs": true, "runtime": true, "scale-to-zero": true,
			"scale-to-zero-cooldown": true, "g": true, "service": true, "strategy": true, "s": true, "subdomain": true, "timeout": true,
			"V": true, "vcpus": true, "v": true, "volume": true, "w": true, "workdir": true},
		"cloud instance create": {"c": true, "certificate": true, "d": true, "domain": true, "entrypoint": true, "e": true, "env": true, "f": true,
			"feature": true, "M": true, "memory": true, "n": true, "name": true, "o": true, "output": true, "p": true, "port": true, "R": true,
			"replicas": true, "restart": true, "rollout": true, "rollout-qualifier": true, "rollout-wait": true, "scale-to-zero": true,
			"scale-to-zero-cooldown": true, "g": true, "service": true, "s": true, "subdomain": true, "V": true, "vcpus": true, "v": true,
			"volume": true, "wait-for-image-timeout": true},
		"cloud instance start": {"w": true, "wait": true},
		"cloud instance stop":  {"d": true, "drain-timeout": true, "w": true, "wait": true},
		"cloud service create": {"c": true, "certificate": true, "d": true, "domain": true, "L": true, "hard-limit": true, "n": true, "name": true, "o": true, "output": true, "l": true, "soft-limit": true, "s": true, "subdomain": true},
		"cloud compose":        {"env-file": true, "file": true},
	},
	"daytona": {
		"create": {"e": true, "env": true, "auto-stop": true, "auto-pause": true, "auto-archive": true, "auto-delete": true, "ttl": true, "name": true,
			"snapshot": true, "target": true, "user": true, "cpu": true, "memory": true, "disk": true, "gpu": true, "l": true, "label": true,
			"v": true, "volume": true, "c": true, "context": true, "f": true, "dockerfile": true, "network-allow-list": true, "queue-timeout": true},
	},
}

// ownFlags are the tools whose words are sorted with their own flags rather
// than the shared list, since a flag the shared list does not know, such as
// kraft cloud --metro fra0 deploy, would hide the verb.
var ownFlags = map[string]bool{"heroku": true, "kraft": true, "unikraft": true, "daytona": true}

// takesFor is which flags take a value in this command of the tool: the
// tool's own, with those of the command the words name, the longest that
// matches.
func takesFor(tool string, args []string) map[string]bool {
	base := serviceTakes[tool]
	verbs := verbTakes[tool]
	if verbs == nil {
		return base
	}
	plain := parseArgs(args, base).plain
	for n := min(3, len(plain)); n > 0; n-- {
		if extra, ok := verbs[strings.Join(plain[:n], " ")]; ok {
			out := map[string]bool{}
			for k := range base {
				out[k] = true
			}
			for k := range extra {
				out[k] = true
			}
			return out
		}
	}
	return base
}

// serviceTool is the tool a command's word stands for: flyctl is fly, and
// tofu takes terraform's arguments.
func serviceTool(tool string) string {
	switch tool {
	case "flyctl":
		return "fly"
	case "tofu":
		return "terraform"
	}
	return tool
}

// servicePath names a value a service holds.
func servicePath(kind, scope, name string) string {
	if scope == "" {
		return kind + "/" + name
	}
	return kind + "/" + scope + "/" + name
}

// serviceValueName is the name of a value a service holds, DATABASE_URL in
// Vercel/production/DATABASE_URL, and whether the path names one.
func serviceValueName(path string) (string, bool) {
	first, _, _ := strings.Cut(path, "/")
	if serviceKinds[first] == "" {
		return path, false
	}
	return path[strings.LastIndex(path, "/")+1:], true
}

// vercelProdEnvFlags says whether a vercel deploy command targets production
// and passes runtime or build environment variables (-e/--env/-b/--build-env),
// with or without the explicit "deploy" subcommand. Plain "vercel --prod"
// (code-only deploy with no env flags) returns false.
func vercelProdEnvFlags(p parsed) bool {
	if len(p.plain) > 0 && p.plain[0] == "env" {
		return false
	}
	if p.flags["prod"] == nil && p.flag("target") != "production" {
		return false
	}
	return len(p.flags["e"]) > 0 || len(p.flags["env"]) > 0 || len(p.flags["b"]) > 0 || len(p.flags["build-env"]) > 0
}

// serviceChange says whether a command changes what a service holds in a form
// the verbs do not list: railway variables --set NAME=VALUE, or vercel --prod
// with -e/--env/-b/--build-env (without the word "deploy").
func serviceChange(tool string, plain, args []string) bool {
	switch tool {
	case "railway":
		return len(plain) > 0 && plain[0] == "variables" && parseArgs(args, serviceTakes["railway"]).flags["set"] != nil
	case "vercel":
		return vercelProdEnvFlags(parseArgs(args, serviceTakes["vercel"]))
	}
	return false
}

// serviceLook says whether a command only reads what a service holds: vercel
// env ls, fly secrets list, gh variable get, heroku config, aws ssm
// get-parameter.
func serviceLook(tool string, plain []string) bool {
	if len(plain) == 0 {
		return false
	}
	second := ""
	if len(plain) > 1 {
		second = plain[1]
	}
	switch serviceTool(tool) {
	case "vercel":
		return plain[0] == "env" && (second == "ls" || second == "list" || second == "pull")
	case "fly", "supabase":
		return plain[0] == "secrets" && second == "list"
	case "railway":
		return plain[0] == "variables" && (second == "" || second == "get" || second == "list") || plain[0] == "variable" && second == "list"
	case "heroku":
		return plain[0] == "config" && second == "" || plain[0] == "config:get"
	case "gh":
		return (plain[0] == "secret" || plain[0] == "variable") && (second == "list" || second == "get")
	case "aws":
		return plain[0] == "ssm" && (second == "get-parameter" || second == "get-parameters" || second == "get-parameters-by-path" || second == "describe-parameters" || second == "get-parameter-history")
	}
	return false
}

// serviceTarget names where a service command went: the service, and the
// environment, app, project or repository its flags name.
func serviceTarget(tool string, args []string) string {
	tool = serviceTool(tool)
	p := parseArgs(args, takesFor(tool, args))
	var parts []string
	add := func(what, v string) {
		if v != "" {
			parts = append(parts, what+" "+v)
		}
	}
	switch tool {
	case "vercel":
		if len(p.plain) < 2 || p.plain[0] != "env" {
			return ""
		}
		env := p.flag("environment")
		switch p.plain[1] {
		case "add", "rm", "remove":
			if len(p.plain) > 3 {
				env = p.plain[3]
			}
		case "ls", "list":
			if len(p.plain) > 2 {
				env = p.plain[2]
			}
		}
		if env != "" {
			return "Vercel " + env
		}
		return "Vercel"
	case "supabase":
		if len(p.plain) < 1 || p.plain[0] != "secrets" {
			return ""
		}
		add("project", supabaseProject(p))
		return strings.Join(append([]string{"Supabase"}, parts...), ", ")
	case "fly":
		if len(p.plain) < 1 || p.plain[0] != "secrets" {
			return ""
		}
		add("app", p.flag("a", "app"))
		return strings.Join(append([]string{"Fly"}, parts...), ", ")
	case "railway":
		if len(p.plain) < 1 || p.plain[0] != "variables" && p.plain[0] != "variable" {
			return ""
		}
		head := "Railway"
		if env := p.flag("e", "environment"); env != "" {
			head += " " + env
		}
		add("service", p.flag("s", "service"))
		return strings.Join(append([]string{head}, parts...), ", ")
	case "gh":
		if len(p.plain) < 1 || (p.plain[0] != "secret" && p.plain[0] != "variable") {
			return ""
		}
		add("repository", p.flag("R", "repo"))
		add("environment", p.flag("e", "env"))
		add("organization", p.flag("o", "org"))
		return strings.Join(append([]string{"GitHub"}, parts...), ", ")
	case "aws":
		if len(p.plain) < 1 || p.plain[0] != "ssm" {
			return ""
		}
		head := "AWS SSM"
		if region := p.flag("region"); region != "" {
			head += " " + region
		}
		add("profile", p.flag("profile"))
		return strings.Join(append([]string{head}, parts...), ", ")
	case "terraform":
		if dir := p.flag("chdir"); dir != "" {
			return "folder " + dir
		}
	case "heroku":
		if len(p.plain) < 1 || !strings.HasPrefix(p.plain[0], "config") {
			return ""
		}
		if app := p.flag("a", "app"); app != "" {
			add("app", app)
		} else {
			add("remote", p.flag("r", "remote"))
		}
		return strings.Join(append([]string{"Heroku"}, parts...), ", ")
	case "kraft":
		if len(p.plain) < 2 || p.plain[0] != "cloud" {
			return ""
		}
		head := "Unikraft"
		if metro := p.flag("metro"); metro != "" {
			head += " " + metro
		}
		what, name := "", p.flag("n", "name")
		switch p.plain[1] {
		case "deploy":
			what = "deployment"
		case "instance", "service":
			what = p.plain[1]
			if name == "" && len(p.plain) > 3 {
				name = strings.Join(p.plain[3:], " ")
			}
		}
		if what != "" {
			add(what, name)
		}
		return strings.Join(append([]string{head}, parts...), ", ")
	case "unikraft":
		if len(p.plain) < 1 {
			return ""
		}
		head := "Unikraft"
		if metro := p.flag("metro"); metro != "" {
			head += " " + metro
		}
		name := p.flag("n", "name")
		if name == "" && (p.plain[0] == "instance" || p.plain[0] == "instances") && len(p.plain) > 2 {
			name = strings.Join(p.plain[2:], " ")
		}
		add("instance", name)
		add("profile", p.flag("profile"))
		return strings.Join(append([]string{head}, parts...), ", ")
	case "daytona":
		if len(p.plain) < 1 {
			return ""
		}
		name := p.flag("name")
		if name == "" && p.plain[0] != "create" && len(p.plain) > 1 {
			name = strings.Join(p.plain[1:], " ")
		}
		add("sandbox", name)
		return strings.Join(append([]string{"Daytona"}, parts...), ", ")
	}
	return ""
}

// supabaseProject is the project a supabase command names: --project-ref, or
// --remote=REF, which takes its value only when joined to it.
func supabaseProject(p parsed) string {
	if ref := p.flag("project-ref"); ref != "" {
		return ref
	}
	return p.flag("remote")
}

// herokuApp is the app a heroku command names, or the Git remote that stands
// for it.
func herokuApp(p parsed) string {
	if app := p.flag("a", "app"); app != "" {
		return app
	}
	return p.flag("r", "remote")
}

// envFlags are the KEY=VALUE words given with -e or --env.
func envFlags(p parsed) []string {
	return append(append([]string{}, p.flags["e"]...), p.flags["env"]...)
}

// serviceValues reads the values a service command sets from its arguments,
// and from the command piped into it when it reads the value from stdin. A
// command whose name says secret has its values hidden, whatever they are.
func serviceValues(tool string, args []string, stdin string) []Value {
	tool = serviceTool(tool)
	takes := takesFor(tool, args)
	if takes == nil {
		return nil
	}
	p := parseArgs(args, takes)
	var out []Value
	// pairs records NAME=VALUE words as values of a scope.
	pairs := func(kind, scope string, words []string, hidden bool) {
		for _, w := range words {
			if k, v, ok := strings.Cut(w, "="); ok && k != "" {
				out = append(out, Value{Path: servicePath(kind, scope, k), New: v, Hidden: hidden})
			}
		}
	}
	// removed records names as taken out of a scope.
	removed := func(kind, scope string, names []string) {
		for _, n := range names {
			if !strings.Contains(n, "=") {
				out = append(out, Value{Path: servicePath(kind, scope, n)})
			}
		}
	}
	// fromFile records the names a NAME=VALUE file sets.
	fromFile := func(kind, scope, file string, hidden bool) {
		if file == "" {
			return
		}
		data, err := os.ReadFile(file)
		if err != nil || len(data) > maxFile {
			return
		}
		values, ok := flatLines(data)
		if !ok {
			return
		}
		names := make([]string, 0, len(values))
		for k := range values {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			out = append(out, Value{Path: servicePath(kind, scope, k), New: values[k], Hidden: hidden})
		}
	}
	switch tool {
	case "vercel":
		if len(p.plain) >= 3 && p.plain[0] == "env" {
			name, scope := p.plain[2], ""
			if len(p.plain) > 3 {
				scope = p.plain[3]
			}
			switch p.plain[1] {
			case "add":
				v, known := stdinValue(stdin, args)
				out = append(out, Value{Path: servicePath("Vercel", scope, name), New: v, Unknown: !known, Hidden: p.flags["sensitive"] != nil})
			case "rm", "remove":
				removed("Vercel", scope, []string{name})
			}
			break
		}
		// vercel deploy --prod -e KEY=VALUE (or vercel --prod -e/--env/-b/--build-env KEY=VALUE)
		if vercelProdEnvFlags(p) {
			pairs("Vercel", "production", p.flags["e"], false)
			pairs("Vercel", "production", p.flags["env"], false)
			pairs("Vercel", "production", p.flags["b"], false)
			pairs("Vercel", "production", p.flags["build-env"], false)
		}
	case "supabase":
		if len(p.plain) < 2 || p.plain[0] != "secrets" {
			return nil
		}
		scope := supabaseProject(p)
		switch p.plain[1] {
		case "set":
			pairs("Supabase", scope, p.plain[2:], true)
			fromFile("Supabase", scope, p.flag("env-file"), true)
		case "unset":
			removed("Supabase", scope, p.plain[2:])
		}
	case "fly":
		if len(p.plain) == 0 {
			return nil
		}
		scope := p.flag("a", "app")
		if p.plain[0] == "secrets" && len(p.plain) >= 2 {
			switch p.plain[1] {
			case "set":
				pairs("Fly", scope, p.plain[2:], true)
			case "unset":
				removed("Fly", scope, p.plain[2:])
			case "import":
				out = append(out, Value{Path: servicePath("Fly", scope, "imported-secrets"), Unknown: true, Hidden: true})
			}
			break
		}
		if p.plain[0] == "deploy" && (len(p.flags["e"]) > 0 || len(p.flags["env"]) > 0) {
			pairs("Fly", scope, p.flags["e"], false)
			pairs("Fly", scope, p.flags["env"], false)
		}
	case "railway":
		if len(p.plain) < 1 || p.plain[0] != "variables" && p.plain[0] != "variable" {
			return nil
		}
		scope := p.flag("e", "environment")
		pairs("Railway", scope, p.flags["set"], false)
		if len(p.plain) > 2 {
			switch p.plain[1] {
			case "set":
				pairs("Railway", scope, p.plain[2:], false)
			case "delete", "unset":
				removed("Railway", scope, p.plain[2:])
			}
		}
	case "gh":
		if len(p.plain) < 2 || (p.plain[0] != "secret" && p.plain[0] != "variable") {
			return nil
		}
		secret := p.plain[0] == "secret"
		scope := strings.Trim(p.flag("R", "repo")+"/"+p.flag("e", "env"), "/")
		if scope == "" {
			scope = p.flag("o", "org")
		}
		switch p.plain[1] {
		case "set":
			if len(p.plain) > 2 {
				v, known := p.flag("b", "body"), true
				if v == "" {
					v, known = stdinValue(stdin, args)
				}
				out = append(out, Value{Path: servicePath("GitHub", scope, p.plain[2]), New: v, Unknown: !known, Hidden: secret})
			}
			fromFile("GitHub", scope, p.flag("f", "env-file"), secret)
		case "delete", "remove":
			removed("GitHub", scope, p.plain[2:])
		}
	case "aws":
		if len(p.plain) < 2 || p.plain[0] != "ssm" || p.flag("name") == "" {
			return nil
		}
		path := ssmPath(p.flag("name"))
		switch p.plain[1] {
		case "put-parameter":
			v := p.flag("value")
			out = append(out, Value{Path: path, New: v, Unknown: v == "", Hidden: strings.EqualFold(p.flag("type"), "SecureString")})
		case "delete-parameter":
			out = append(out, Value{Path: path})
		}
	case "terraform":
		if len(p.plain) < 1 || p.plain[0] != "apply" {
			return nil
		}
		pairs("Terraform", "", p.flags["var"], false)
		for _, f := range p.flags["var-file"] {
			out = append(out, Value{Path: "Terraform/var-file", New: f})
		}
	case "heroku":
		// A config var is held as a secret is: Heroku keeps no other kind,
		// and apps keep their credentials there.
		if len(p.plain) < 1 {
			return nil
		}
		switch p.plain[0] {
		case "config:set":
			pairs("Heroku", herokuApp(p), p.plain[1:], true)
		case "config:unset", "config:remove":
			removed("Heroku", herokuApp(p), p.plain[1:])
		}
	case "kraft":
		if len(p.plain) < 2 || p.plain[0] != "cloud" {
			return nil
		}
		if p.plain[1] == "deploy" || len(p.plain) > 2 && p.plain[1] == "instance" && p.plain[2] == "create" {
			pairs("Unikraft", p.flag("n", "name"), envFlags(p), false)
		}
	case "unikraft":
		if len(p.plain) < 1 {
			return nil
		}
		name := p.flag("n", "name")
		switch {
		case p.plain[0] == "run":
		case (p.plain[0] == "instance" || p.plain[0] == "instances") && len(p.plain) > 1:
			switch p.plain[1] {
			case "create", "run":
			case "edit":
				if name == "" && len(p.plain) > 2 {
					name = p.plain[2]
				}
			default:
				return nil
			}
		default:
			return nil
		}
		pairs("Unikraft", name, envFlags(p), false)
	case "daytona":
		if len(p.plain) < 1 || p.plain[0] != "create" {
			return nil
		}
		pairs("Daytona", p.flag("name"), envFlags(p), false)
	}
	return out
}

// ssmPath names an SSM parameter, which is itself a path: /shop/prod/DB_URL is
// SSM/shop/prod/DB_URL.
func ssmPath(name string) string {
	return "SSM/" + strings.TrimPrefix(name, "/")
}

// stdinValue is the value a command reads from stdin, when it is written in
// the line: a here-string, or echo or printf piped into it. A value from a
// file or a variable is not known.
func stdinValue(before string, args []string) (string, bool) {
	for i, a := range args {
		if a == "<<<" && i+1 < len(args) {
			return literal(args[i+1])
		}
		if v, ok := strings.CutPrefix(a, "<<<"); ok && v != "" {
			return literal(v)
		}
	}
	words := unwrap(shellWords(before))
	if len(words) == 0 {
		return "", false
	}
	rest := words[1:]
	for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
		rest = rest[1:]
	}
	switch filepath.Base(words[0]) {
	case "echo":
		return literal(strings.Join(rest, " "))
	case "printf":
		if len(rest) > 1 && strings.Contains(rest[0], "%") {
			rest = rest[1:]
		}
		if len(rest) > 0 {
			return literal(strings.TrimSuffix(rest[0], `\n`))
		}
	}
	return "", false
}

// literal is a value as written, or not known when the shell would have
// expanded it.
func literal(v string) (string, bool) {
	if v == "" || strings.ContainsAny(v, "$`") {
		return "", false
	}
	return v, true
}

// serviceRefs are the values a service command names: those it sets, or, for
// a look, everything under the environment, app, project or repository it
// lists, as Vercel/production.
func serviceRefs(c Command) []string {
	tool := serviceTool(c.Tool)
	if serviceTakes[tool] == nil {
		return nil
	}
	if c.Changes {
		var out []string
		for _, v := range c.Values {
			out = append(out, v.Path)
		}
		return out
	}
	words := unwrap(shellWords(c.Command))
	if len(words) == 0 {
		return nil
	}
	p := parseArgs(words[1:], takesFor(tool, words[1:]))
	if !serviceLook(tool, p.plain) || len(p.plain) < 2 && tool != "heroku" {
		return nil
	}
	switch tool {
	case "vercel":
		env := p.flag("environment")
		if p.plain[1] != "pull" && len(p.plain) > 2 {
			env = p.plain[2]
		}
		return []string{strings.TrimSuffix(servicePath("Vercel", env, ""), "/")}
	case "supabase":
		return []string{strings.TrimSuffix(servicePath("Supabase", supabaseProject(p), ""), "/")}
	case "fly":
		return []string{strings.TrimSuffix(servicePath("Fly", p.flag("a", "app"), ""), "/")}
	case "railway":
		name := ""
		if p.plain[1] == "get" && len(p.plain) > 2 {
			name = p.plain[2]
		}
		return []string{strings.TrimSuffix(servicePath("Railway", p.flag("e", "environment"), name), "/")}
	case "heroku":
		name := ""
		if p.plain[0] == "config:get" && len(p.plain) > 1 {
			name = p.plain[1]
		}
		return []string{strings.TrimSuffix(servicePath("Heroku", herokuApp(p), name), "/")}
	case "gh":
		scope := strings.Trim(p.flag("R", "repo")+"/"+p.flag("e", "env"), "/")
		if scope == "" {
			scope = p.flag("o", "org")
		}
		name := ""
		if p.plain[1] == "get" && len(p.plain) > 2 {
			name = p.plain[2]
		}
		return []string{strings.TrimSuffix(servicePath("GitHub", scope, name), "/")}
	case "aws":
		switch p.plain[1] {
		case "get-parameter", "get-parameter-history":
			if n := p.flag("name"); n != "" {
				return []string{ssmPath(n)}
			}
		case "get-parameters-by-path":
			return []string{strings.TrimSuffix(ssmPath(p.flag("path")), "/")}
		}
		return []string{"SSM"}
	}
	return nil
}

// serviceChanges lists the commands that set what a service holds: every
// value under a scope, as Vercel/production/x, one value by its path, or, by a
// name alone, DATABASE_URL, a value of that name in any service.
func serviceChanges(want string, ids []string, sets [][]Entry) []directChange {
	under, any := strings.CutSuffix(want, "/x")
	fits := func(path string) bool {
		if !strings.Contains(want, "/") {
			name, ok := serviceValueName(path)
			return ok && name == want
		}
		return path == under || any && strings.HasPrefix(path, under+"/")
	}
	var out []directChange
	for i, es := range sets {
		asked := ""
		for _, e := range es {
			if e.What == "prompt" {
				asked = e.Text
			}
			if e.What != "command" || e.Command == nil || !e.Command.Changes || e.Command.Failed {
				continue
			}
			for _, v := range e.Command.Values {
				if fits(v.Path) {
					out = append(out, directChange{e.At, *e.Command, short(ids[i]), asked})
					break
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}

// composeEnv is an environment variable a Compose file gives a service.
var composeEnv = regexp.MustCompile(`\.environment\.([A-Za-z_][A-Za-z0-9_]*)$`)

// serviceNamesIn are the names a file sets that a service could hold too: the
// keys of a settings file or a tfvars file, and the environment variables a
// manifest or a Compose file gives a container.
func serviceNamesIn(values map[string]string) []string {
	seen := map[string]bool{}
	var out []string
	for path := range values {
		name := ""
		if m := envValue.FindStringSubmatch(path); m != nil {
			name = m[1]
		} else if m := composeEnv.FindStringSubmatch(path); m != nil {
			name = m[1]
		} else if !strings.ContainsAny(path, "/.[") {
			name = path
		}
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// serviceChangesNamed lists, oldest first and each command once, the commands
// that set a value of one of these names in a service.
func serviceChangesNamed(names []string, ids []string, sets [][]Entry) []directChange {
	seen := map[string]bool{}
	var out []directChange
	for _, n := range names {
		for _, d := range serviceChanges(n, ids, sets) {
			k := d.at.Format(time.RFC3339Nano) + "\x00" + d.session + "\x00" + d.command.Command
			if !seen[k] {
				seen[k] = true
				out = append(out, d)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}

// setsServiceNames says whether a file sets names a service could hold too:
// a settings file, a tfvars file, or a manifest that gives a container
// environment variables.
func setsServiceNames(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil || len(data) > maxFile {
		return false
	}
	values, ok := Flat(path, data)
	return ok && len(serviceNamesIn(values)) > 0
}
