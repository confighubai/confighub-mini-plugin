package journal

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// A Command is a shell command an agent ran against something that runs
// configuration: a cluster, a GitOps tool, infrastructure, a hub. Only what
// explains a change is kept: the command, where it went, and whether it read or
// changed something. Its output is never kept; it can hold credentials.
type Command struct {
	Tool    string `json:"tool"`
	Command string `json:"command"`
	Target  string `json:"target,omitempty"`
	Changes bool   `json:"changes,omitempty"`
	Failed  bool   `json:"failed,omitempty"`
	// LineFailed: the shell line it was one of several commands in failed,
	// and which of them failed is not known.
	LineFailed bool    `json:"lineFailed,omitempty"`
	Via        string  `json:"via,omitempty"`    // the script it is in, when the agent ran a script
	Values     []Value `json:"values,omitempty"` // the values it sets, read from its arguments
	// Proposal: a change order the command made, asking for a change to reach
	// a copy that runs.
	Proposal *Proposal `json:"proposal,omitempty"`
	// Same: for an MCP call, identifies what it does, to tell when it is made again.
	Same string `json:"same,omitempty"`
}

// The verbs that change what runs, for each tool; every other verb reads.
var writes = map[string][]string{
	"kubectl":   {"apply", "create", "delete", "patch", "replace", "scale", "set", "edit", "label", "annotate", "rollout restart", "rollout undo", "autoscale", "expose", "cordon", "drain", "taint"},
	"helm":      {"install", "upgrade", "uninstall", "rollback", "delete"},
	"argocd":    {"app sync", "app set", "app create", "app delete", "app rollback", "app patch"},
	"flux":      {"reconcile", "suspend", "resume", "create", "delete", "bootstrap"},
	"terraform": {"apply", "destroy", "import"},
	"tofu":      {"apply", "destroy", "import"},
	"cub":       {"unit create", "unit update", "unit delete", "unit apply", "unit destroy", "function set", "function do", "variant create", "variant promote", "variant upload", "variant approve", "changeorder create", "changeorder delete", "mini set", "mini upload", "mini promote", "mini copy"},
	"nvkectl":   {"create", "patch", "delete", "bootstrap"},
	"docker":    {"run", "push", "rm", "rmi", "stop", "kill", "compose up", "compose down", "stack deploy", "service create", "service update", "service rm"},
	"gh":        {"pr merge", "secret set", "secret delete", "variable set", "variable delete", "release create", "release delete", "repo delete", "repo edit", "workflow run"},
	"vercel":    {"deploy", "rm", "remove", "env add", "env rm", "alias set"},
	"supabase":  {"secrets set", "secrets unset", "db push", "functions deploy"},
	"fly":       {"secrets set", "secrets unset", "secrets import", "deploy", "scale"},
	"flyctl":    {"secrets set", "secrets unset", "secrets import", "deploy", "scale"},
	"railway":   {"variables set", "variables delete", "variable set", "variable delete", "up", "redeploy"},
	"heroku":    {"config:set", "config:unset", "config:remove"},
	"kraft": {"cloud deploy", "cloud instance create", "cloud instance start", "cloud instance stop", "cloud instance remove",
		"cloud service create", "cloud service remove", "cloud scale add", "cloud scale init", "cloud scale remove", "cloud scale reset",
		"cloud compose create", "cloud compose up", "cloud compose down", "cloud compose start", "cloud compose stop"},
	// The reference names the command group instances and its examples
	// instance, so both are listed.
	"unikraft": {"run", "instances create", "instances run", "instances edit", "instances delete", "instances start", "instances stop",
		"instances suspend", "instances restart", "instance create", "instance run", "instance edit", "instance delete", "instance start",
		"instance stop", "instance suspend", "instance restart"},
	"daytona": {"create", "start", "stop", "delete", "pause", "archive"},
	"aws":     nil,
	"gcloud":  nil,
	"az":      nil,
}

// everydayTool marks the tools where only a change is worth recording: their
// reads are too many, and say little about what an agent was looking at.
var everydayTool = map[string]bool{"docker": true, "gh": true, "vercel": true, "supabase": true, "fly": true, "flyctl": true, "railway": true,
	"heroku": true, "kraft": true, "unikraft": true, "daytona": true, "aws": true, "gcloud": true, "az": true}

var (
	awsWrite   = regexp.MustCompile(`^(create|delete|update|put|modify|attach|detach|terminate|run|start|stop|set|authorize|revoke|deploy|tag|untag|register|deregister|associate|disassociate|add|remove|enable|disable)(-|$)`)
	cloudWrite = map[string]bool{"create": true, "delete": true, "update": true, "deploy": true, "set": true, "patch": true, "add-iam-policy-binding": true, "remove-iam-policy-binding": true, "set-iam-policy": true, "assign": true, "start": true, "stop": true, "resize": true}
)

// cloudChanges says whether an aws, gcloud or az line changes something. Their
// commands are too many to list, and their verbs follow a pattern.
func cloudChanges(tool string, plain []string) bool {
	switch tool {
	case "aws":
		if len(plain) >= 2 && plain[0] == "s3" {
			return plain[1] == "cp" || plain[1] == "mv" || plain[1] == "rm" || plain[1] == "sync" || plain[1] == "rb" || plain[1] == "mb"
		}
		return len(plain) >= 2 && awsWrite.MatchString(plain[1])
	case "gcloud", "az":
		for _, w := range plain {
			if cloudWrite[w] {
				return true
			}
		}
	}
	return false
}

var (
	shellC     = regexp.MustCompile(`(?:^|[;&|(\s])(?:ba|z)?sh\s+-c\s+(?:"([^"]*)"|'([^']*)')`)
	assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=\S*$`)
)

// Commands picks out the commands in a shell line that go to something that
// runs configuration, such as "kubectl scale" inside "cd x && kubectl ...".
func Commands(line string) []Command {
	var out []Command
	line = withoutHeredocs(line)
	// A command given to a shell to run, as in bash -c "kubectl ...", is read
	// as well as the line around it.
	for _, m := range shellC.FindAllStringSubmatch(line, -1) {
		inner := m[1]
		if inner == "" {
			inner = m[2]
		}
		out = append(out, Commands(inner)...)
	}
	parts, piped := splitCommands(line)
	for i, part := range parts {
		words := unwrap(strings.Fields(strings.TrimSpace(part)))
		if len(words) == 0 {
			continue
		}
		tool := filepath.Base(words[0])
		if tool == "curl" {
			if c, ok := curlCommand(unwrap(shellWords(strings.TrimSpace(part)))); ok {
				out = append(out, c)
			}
			continue
		}
		verbs, known := writes[tool]
		if !known {
			continue
		}
		args := words[1:]
		c := Command{Tool: tool, Command: scrub(strings.Join(shown(words), " "), nil)}
		plain := positional(args)
		if ownFlags[tool] {
			plain = parseArgs(args, takesFor(tool, args)).plain
		}
		for _, v := range verbs {
			vw := strings.Fields(v)
			if len(plain) >= len(vw) && strings.Join(plain[:len(vw)], " ") == v {
				c.Changes = true
			}
		}
		if cloudChanges(tool, plain) || serviceChange(tool, plain, args) {
			c.Changes = true
		}
		if tool == "gh" && len(plain) >= 1 && plain[0] == "api" && !c.Changes {
			for i, w := range args {
				if (w == "-X" || w == "--method") && i+1 < len(args) && !strings.EqualFold(args[i+1], "GET") {
					c.Changes = true
				}
			}
		}
		// A dry run changes nothing, whatever its verb.
		if c.Changes && dryRun(args) {
			c.Changes = false
		}
		// A look at what a service holds, vercel env ls or fly secrets list,
		// is kept as kubectl get is: it says what the agent looked at.
		if everydayTool[tool] && !c.Changes && !serviceLook(tool, plain) {
			continue
		}
		// "kubectl get" and the like are the reads that matter: what the agent
		// looked at before changing something. "--help" and versions are not.
		if contains(args, "--help") || contains(args, "-h") {
			continue
		}
		if len(plain) == 0 {
			if !c.Changes {
				continue
			}
		} else if plain[0] == "version" || plain[0] == "help" || plain[0] == "completion" {
			continue
		}
		if !(tool == "helm" && len(plain) > 0 && localHelm[plain[0]]) {
			c.Target = target(tool, args)
		}
		if c.Changes {
			if quoted := withoutRedirects(unwrap(shellWords(strings.TrimSpace(part)))); len(quoted) > 0 {
				var secrets []string
				// What the command before a pipe writes is the value a
				// service command reads from stdin.
				stdin := ""
				if piped[i] {
					stdin = parts[i-1]
				}
				c.Values, secrets = commandValues(tool, quoted[1:], stdin)
				if tool == "cub" && len(plain) >= 3 && plain[0] == "changeorder" && plain[1] == "create" {
					p := parseArgs(quoted[1:], cubTakes)
					scope, _, _ := strings.Cut(p.flag("in-scope-space"), ",")
					c.Proposal = &Proposal{Base: p.flag("space"), Name: p.plain[2], Space: scope, Description: scrub(p.flag("description"), nil)}
				}
				// A value hidden as a credential is not left in the
				// command's own text either.
				for _, s := range secrets {
					if len(s) >= 4 {
						c.Command = strings.ReplaceAll(c.Command, s, credential)
					}
				}
			}
		}
		out = append(out, c)
	}
	return out
}

// shown leaves out redirections, which say nothing about where a command went.
func shown(words []string) []string {
	var out []string
	for _, w := range words {
		if redirect.MatchString(w) {
			continue
		}
		out = append(out, w)
	}
	return out
}

var redirect = regexp.MustCompile(`^\d?[<>]&?\d*$|^\d?>>?/dev/null$|^&>`)

// redirectTo is a redirection whose file is the next word, as in > out.txt.
var redirectTo = regexp.MustCompile(`^(\d|&)?(>>?|<)$`)

// redirectFile is a redirection joined to its file, as in 2>/tmp/err.
var redirectFile = regexp.MustCompile(`^(\d|&)?(>>?|<)&?\S+$`)

// withoutRedirects leaves out a command's redirections and the files they
// name, which are not its arguments: agents end nearly every command with
// 2>&1, and a value read past it would be read as one word too many.
func withoutRedirects(words []string) []string {
	var out []string
	for i := 0; i < len(words); i++ {
		switch w := words[i]; {
		case redirectTo.MatchString(w):
			i++
		case strings.HasPrefix(w, "<<"):
			// A here-string or heredoc is the command's input, kept as it is.
			out = append(out, w)
		case redirect.MatchString(w) || redirectFile.MatchString(w) && !strings.HasSuffix(w, ">"):
		default:
			out = append(out, w)
		}
	}
	return out
}

// positional drops flags and their values, so "kubectl -n shop scale" reads as "scale".
func positional(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			if !strings.Contains(a, "=") && i+1 < len(args) && takesValue[strings.TrimLeft(a, "-")] {
				i++
			}
			continue
		}
		out = append(out, a)
	}
	return out
}

// Helm verbs that work on charts on this machine and go to no cluster.
var localHelm = map[string]bool{"template": true, "lint": true, "package": true, "pull": true, "show": true, "dependency": true, "repo": true, "search": true, "create": true, "plugin": true, "env": true}

var takesValue = map[string]bool{"n": true, "namespace": true, "context": true, "kube-context": true, "kubeconfig": true,
	"f": true, "filename": true, "o": true, "output": true, "l": true, "selector": true, "space": true, "context-name": true,
	// The flags that name where a service command goes, so that vercel --scope
	// team env add reads as env add.
	"scope": true, "token": true, "app": true, "a": true, "env": true, "e": true, "build-env": true, "target": true, "service": true, "s": true, "environment": true,
	"project-ref": true, "repo": true, "R": true, "org": true, "body": true, "b": true, "region": true, "profile": true}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func flagValue(args []string, names ...string) string {
	for i, a := range args {
		for _, n := range names {
			if a == n && i+1 < len(args) {
				return args[i+1]
			}
			if strings.HasPrefix(a, n+"=") {
				return strings.TrimPrefix(a, n+"=")
			}
		}
	}
	return ""
}

// target names where a command went, in the terms of its tool: a Kubernetes
// context and namespace, or a cub context and Space.
func target(tool string, args []string) string {
	switch tool {
	case "nvkectl":
		return nvkectlSite(flagValue(args, "--site"))
	case "kubectl", "helm", "flux":
		ctx := flagValue(args, "--context", "--kube-context")
		if ctx == "" {
			ctx = currentKubeContext()
		}
		ns := flagValue(args, "-n", "--namespace")
		switch {
		case ctx != "" && ns != "":
			return ctx + ", namespace " + ns
		case ns != "":
			return "namespace " + ns
		}
		return ctx
	case "vercel", "supabase", "fly", "flyctl", "railway", "gh", "aws", "terraform", "tofu", "heroku", "kraft", "unikraft", "daytona":
		return serviceTarget(tool, args)
	case "cub":
		ctx := flagValue(args, "--context")
		if ctx == "" {
			ctx = os.Getenv("CUB_CONTEXT")
		}
		sp := flagValue(args, "--space")
		// cub mini set COMPONENT ... --variant V writes the Space COMPONENT-V;
		// with no variant, the Component's copy that runs.
		if plain := positional(args); sp == "" && len(plain) >= 3 && plain[0] == "mini" && plain[1] == "set" {
			if v := flagValue(args, "--variant"); v != "" {
				sp = plain[2] + "-" + v
			} else {
				sp = ""
				if ctx != "" {
					return ctx + ", Component " + plain[2]
				}
				return "Component " + plain[2]
			}
		}
		if sp != "" {
			if ctx != "" {
				return ctx + ", Space " + sp
			}
			return "Space " + sp
		}
		return ctx
	}
	return ""
}

// currentKubeContext reads the current-context line of the kubeconfig, which is
// all that is needed, without loading the file or calling kubectl.
func currentKubeContext() string {
	path := os.Getenv("KUBECONFIG")
	if i := strings.IndexByte(path, os.PathListSeparator); i >= 0 {
		path = path[:i]
	}
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		path = filepath.Join(home, ".kube", "config")
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "current-context:"); ok {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

// scriptRun says which file a command runs as a script, if it runs one:
// ./x.sh, scripts/x.sh, or sh, bash or zsh with a file. A file only named, as
// in cat ./x.sh or echo "run ./x.sh", is not run.
func scriptRun(words []string) string {
	if len(words) == 0 {
		return ""
	}
	switch filepath.Base(words[0]) {
	case "sh", "bash", "zsh":
		for _, w := range words[1:] {
			if w == "-c" {
				return ""
			}
			if !strings.HasPrefix(w, "-") {
				return w
			}
		}
		return ""
	}
	if strings.Contains(words[0], "/") {
		return words[0]
	}
	return ""
}

// ScriptCommands reads the scripts in the repository that a shell line runs,
// and picks out the commands in them that go to something that runs
// configuration, each marked as run by way of its script. Which of them ran,
// the hook cannot know: the script is read, not followed.
func ScriptCommands(line, cwd, root string) []Command {
	var out []Command
	seen := map[string]bool{}
	for _, part := range commandsOf(withoutHeredocs(line)) {
		name := scriptRun(unwrap(shellWords(strings.TrimSpace(part))))
		if name == "" {
			continue
		}
		path := name
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		path = canonicalPath(path)
		canonRoot := canonicalPath(root)
		if seen[path] || canonRoot == "" || !strings.HasPrefix(path, canonRoot+string(filepath.Separator)) {
			continue
		}
		seen[path] = true
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || info.Size() > 256<<10 {
			continue
		}
		// A script, not a file a command was given to read or change.
		if info.Mode()&0o111 == 0 && !strings.HasSuffix(name, ".sh") && !strings.HasSuffix(name, ".bash") {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, l := range strings.Split(withoutHeredocs(string(data)), "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "#") {
				continue
			}
			for _, c := range Commands(l) {
				c.Via = name
				out = append(out, c)
			}
		}
	}
	return out
}

// unwrap takes off what runs a command rather than being it: variable
// settings, and env, sudo, time, exec, command, nohup, nice, timeout and
// xargs with their options, so that env KUBECONFIG=x kubectl scale ... and
// xargs -n1 kubectl delete ... read as the kubectl they run.
func unwrap(words []string) []string {
	for len(words) > 0 {
		w := filepath.Base(words[0])
		switch {
		case assignment.MatchString(words[0]):
			words = words[1:]
		case w == "sudo" || w == "time" || w == "exec" || w == "command" || w == "nohup":
			words = words[1:]
		case w == "npx" || w == "bunx":
			words = words[1:]
			for len(words) > 0 && strings.HasPrefix(words[0], "-") {
				if words[0] == "--" {
					words = words[1:]
					break
				}
				if (words[0] == "-p" || words[0] == "--package" || words[0] == "-c" || words[0] == "--call") && len(words) > 1 {
					words = words[1:]
				}
				words = words[1:]
			}
			if len(words) > 0 {
				if pkg, _, ok := strings.Cut(words[0], "@"); ok && pkg != "" {
					words[0] = pkg
				}
				if len(words) > 1 && words[1] == "--" {
					words = append([]string{words[0]}, words[2:]...)
				}
			}
		case w == "npm" && len(words) > 1 && words[1] == "exec":
			words = words[2:]
			for len(words) > 0 && strings.HasPrefix(words[0], "-") {
				if words[0] == "--" {
					words = words[1:]
					break
				}
				if (words[0] == "-p" || words[0] == "--package" || words[0] == "-c" || words[0] == "--call" || words[0] == "-w" || words[0] == "--workspace" || words[0] == "--prefix") && len(words) > 1 {
					words = words[1:]
				}
				words = words[1:]
			}
			if len(words) > 0 {
				if pkg, _, ok := strings.Cut(words[0], "@"); ok && pkg != "" {
					words[0] = pkg
				}
				if len(words) > 1 && words[1] == "--" {
					words = append([]string{words[0]}, words[2:]...)
				}
			}
		case (w == "pnpm" || w == "yarn") && len(words) > 1 && words[1] == "dlx":
			words = words[2:]
			for len(words) > 0 && strings.HasPrefix(words[0], "-") {
				if words[0] == "--" {
					words = words[1:]
					break
				}
				if (words[0] == "-p" || words[0] == "--package") && len(words) > 1 {
					words = words[1:]
				}
				words = words[1:]
			}
			if len(words) > 0 {
				if pkg, _, ok := strings.Cut(words[0], "@"); ok && pkg != "" {
					words[0] = pkg
				}
				if len(words) > 1 && words[1] == "--" {
					words = append([]string{words[0]}, words[2:]...)
				}
			}
		case w == "env" || w == "nice" || w == "xargs":
			words = words[1:]
			for len(words) > 0 && (strings.HasPrefix(words[0], "-") || assignment.MatchString(words[0])) {
				// An option that takes a value, such as env -u NAME or xargs -n 1.
				if len(words[0]) == 2 && strings.ContainsAny(words[0][1:], "unIPLsd") && len(words) > 1 {
					words = words[1:]
				}
				words = words[1:]
			}
		case w == "timeout":
			words = words[1:]
			for len(words) > 0 && strings.HasPrefix(words[0], "-") {
				words = words[1:]
			}
			if len(words) > 0 {
				words = words[1:] // the duration
			}
		default:
			return words
		}
	}
	return words
}

// MakeCommands reads the recipes of the make targets a shell line runs, from
// the Makefile in the folder it runs in, and picks out the commands in them
// that go to something that runs configuration. Only a command that is make
// counts: make named in a message or a file's text runs nothing.
func MakeCommands(line, cwd, root string) []Command {
	var out []Command
	for _, part := range commandsOf(withoutHeredocs(line)) {
		words := unwrap(shellWords(strings.TrimSpace(part)))
		if len(words) < 2 || filepath.Base(words[0]) != "make" {
			continue
		}
		dir, target := cwd, ""
		for i := 1; i < len(words); i++ {
			switch w := words[i]; {
			case w == "-C" && i+1 < len(words):
				dir = filepath.Join(cwd, words[i+1])
				i++
			case strings.HasPrefix(w, "-") || strings.Contains(w, "="):
			default:
				if target == "" {
					target = w
				}
			}
		}
		if target == "" || root == "" || !strings.HasPrefix(dir+string(filepath.Separator), root+string(filepath.Separator)) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, "Makefile"))
		if err != nil || len(data) > 256<<10 {
			continue
		}
		in := false
		for _, l := range strings.Split(string(data), "\n") {
			switch {
			case strings.HasPrefix(l, "\t") && in:
				for _, c := range Commands(strings.TrimLeft(strings.TrimSpace(l), "@-")) {
					c.Via = "make " + target
					out = append(out, c)
				}
			case strings.HasPrefix(l, target+":"):
				in = true
			case !strings.HasPrefix(l, "\t"):
				in = false
			}
		}
	}
	return out
}

// commandsOf splits a shell line into its commands at ;, &&, ||, | and new
// lines, but not inside quotes, so that kubectl annotate ... "a; b" stays one
// command.
func commandsOf(line string) []string {
	parts, _ := splitCommands(line)
	return parts
}

// splitCommands is commandsOf with, for each command, whether it reads what
// the command before it writes, as the second of echo x | vercel env add does.
func splitCommands(line string) (parts []string, piped []bool) {
	var quote byte
	start := 0
	pipe := false
	cut := func(end int, next bool) {
		parts, piped = append(parts, line[start:end]), append(piped, pipe)
		pipe = next
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '\\':
			i++
		case c == '\'' || c == '"':
			quote = c
		case c == ';' || c == '\n' || c == '|' || (c == '&' && i+1 < len(line) && line[i+1] == '&'):
			double := i+1 < len(line) && (line[i+1] == '|' || line[i+1] == '&')
			cut(i, c == '|' && !double)
			if double {
				i++
			}
			start = i + 1
		}
	}
	cut(len(line), false)
	return parts, piped
}

// dryRun says whether a command's flags ask for a dry run: --dry-run, or
// --dry-run=client or server, but not --dry-run=none or false.
func dryRun(args []string) bool {
	for _, a := range args {
		if a == "--dry-run" {
			return true
		}
		if v, ok := strings.CutPrefix(a, "--dry-run="); ok && v != "none" && v != "false" {
			return true
		}
	}
	return false
}

// heredocStart finds where a heredoc begins, <<EOF, <<-'EOF' or << "EOF", but
// not a here-string, <<<.
var heredocStart = regexp.MustCompile(`(?:^|[^<])<<(-?)\s*(['"]?)([A-Za-z_][A-Za-z0-9_]*)['"]?`)

// withoutHeredocs is a shell line without the text of its heredocs: what a
// command is given to read or write, as cat > README.md <<EOF ... EOF, runs
// nothing, whatever commands it mentions.
func withoutHeredocs(line string) string {
	lines := strings.Split(line, "\n")
	var out []string
	var pending []struct {
		word string
		tabs bool
	}
	for _, l := range lines {
		if len(pending) > 0 {
			end := l
			if pending[0].tabs {
				end = strings.TrimLeft(end, "\t")
			}
			if end == pending[0].word {
				pending = pending[1:]
			}
			continue
		}
		out = append(out, l)
		for _, m := range heredocStart.FindAllStringSubmatch(l, -1) {
			pending = append(pending, struct {
				word string
				tabs bool
			}{m[3], m[1] == "-"})
		}
	}
	return strings.Join(out, "\n")
}
