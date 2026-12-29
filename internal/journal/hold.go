package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

// An agent that holds the person's own sign-in to a host can change
// production with it: fly secrets set, heroku config:set, vercel env add ...
// production, unikraft instances run -e. Nobody approves that, and the next
// session does not know why it changed. The plugin sees the command before it
// runs, and holds it back once, saying what it would change on production.
//
// Where the folder's app is kept in a hub, production's copy there waits for
// the person's yes, so the agent is told to propose the change to it instead;
// approving puts it live on the host. Where it is not, the person is told
// that a hub would make production wait for their yes, at the moment they see
// why they would want that. Either way the same command run again goes
// ahead: the plugin never takes the decision from the person, and it cannot
// stop a change made another way, such as through a script or another tool.

// HoldProductionEnv controls the direct-production hold:
//   - "0" / "false" / "no" / "off": hold disabled.
//   - "strict" / "always": refuse direct production commands on every attempt.
//   - "once" / "1" (default outside Team Mode): hold once per session.
const HoldProductionEnv = "CUB_MINI_HOLD_PRODUCTION"

func holdingProduction() bool { return !switchedOff(HoldProductionEnv) }

func holdingProductionStrict() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(HoldProductionEnv)))
	switch v {
	case "strict", "always":
		return true
	case "once", "1", "0", "false", "no", "off":
		return false
	}
	return TeamMode()
}

// notProduction is a host app or instance whose name says it is not
// production: shop-staging, shop-dev, api-preview, pr-42.
var notProduction = regexp.MustCompile(`(?i)(^|[-_.])(staging|stage|stg|dev|develop|development|preview|test|testing|qa|sandbox|review|demo|pr-?\d+)($|[-_.])`)

// productionChange is what one command would change on production.
type productionChange struct {
	host, target, where string   // "Fly", "shop", "the Fly app shop"
	keys                []string // the settings it sets
	credentials         []string // those of them that are credentials
}

// productionChanges are the changes a shell line would make on production
// directly, on a host whose production settings the hub can keep.
// dir is the folder the command runs in, whose fly.toml names the Fly app a
// command that names none changes.
func productionChanges(line, dir string) []productionChange {
	var out []productionChange
	for _, c := range Commands(line) {
		if !c.Changes || len(c.Values) == 0 {
			continue
		}
		parts := strings.Split(c.Values[0].Path, "/")
		host, target := parts[0], ""
		if len(parts) > 2 && !plantedIs("hold-app-from-path") {
			target = parts[1]
		}
		if target == "" && host == "Fly" {
			target = flyTomlApp(dir)
		}
		var where string
		switch host {
		case "Vercel":
			if target != "production" && !plantedIs("hold-any-vercel-environment") {
				continue
			}
			where = "Vercel's " + target + " environment"
		case "Fly", "Heroku":
			if notProduction.MatchString(target) && !plantedIs("hold-staging-apps") {
				continue
			}
			where = "the " + host + " app " + target
			if target == "" {
				where = "the " + host + " app this folder deploys to"
			}
		case "Unikraft":
			if notProduction.MatchString(target) && !plantedIs("hold-staging-apps") {
				continue
			}
			where = "the Unikraft instance " + target
		default:
			continue
		}
		pc := productionChange{host: host, target: target, where: where}
		for _, v := range c.Values {
			key := v.Path[strings.LastIndex(v.Path, "/")+1:]
			pc.keys = appendNew(pc.keys, key)
			if Credential(key, v.New) {
				pc.credentials = appendNew(pc.credentials, key)
			}
		}
		out = append(out, pc)
	}
	out = append(out, productionDeployChanges(line, dir)...)
	return out
}

// productionDeployChanges catches direct production deploy commands
// (`vercel --prod`, `vercel deploy --prod`, `pnpm vercel --prod`, `yarn vercel --prod`,
// `fly deploy`, `fly -a shop deploy`, `fly deploy --local-only`, and `bash -c "..."`)
// that mutate live production without going through an approval gate.
func productionDeployChanges(line, dir string) []productionChange {
	return productionDeployChangesDepth(line, dir, 0)
}

func productionDeployChangesDepth(line, dir string, depth int) []productionChange {
	if depth > maxShellDepth {
		return nil
	}
	var out []productionChange
	curDir := dir
	for _, sc := range scanShell(line) {
		var words []string
		for _, w := range sc.words {
			var sb strings.Builder
			for _, p := range w {
				sb.WriteString(p.text)
			}
			words = append(words, sb.String())
		}
		// Track `cd` across chained commands.
		if len(words) >= 2 && filepath.Base(words[0]) == "cd" && !strings.HasPrefix(words[1], "-") {
			next := words[1]
			if !filepath.IsAbs(next) && curDir != "" {
				next = filepath.Join(curDir, next)
			}
			curDir = filepath.Clean(next)
			continue
		}
		// Strip leading keywords/env assignments/time/sudo/npx/pnpm/yarn/bunx/npm exec wrappers.
		i := 0
		for i < len(words) {
			w := words[i]
			if shellKeywords[w] || w == "command" || w == "env" || w == "time" || w == "nice" || w == "sudo" || w == "npx" || w == "bunx" || w == "--" {
				i++
				continue
			}
			if w == "timeout" && i+1 < len(words) {
				i += 2
				continue
			}
			if eq := strings.IndexByte(w, '='); eq > 0 && !strings.HasPrefix(w, "-") && !strings.Contains(w[:eq], "/") {
				i++
				continue
			}
			if (w == "npm" || w == "pnpm" || w == "yarn") && i+1 < len(words) && (words[i+1] == "exec" || words[i+1] == "dlx") {
				i += 2
				continue
			}
			if (w == "pnpm" || w == "yarn") && i+1 < len(words) {
				next := filepath.Base(words[i+1])
				if at := strings.IndexByte(next, '@'); at > 0 {
					next = next[:at]
				}
				if next == "vercel" || next == "vc" || next == "fly" || next == "flyctl" {
					i++
					continue
				}
			}
			if strings.HasPrefix(w, "-") && i > 0 {
				if (w == "--package" || w == "-p") && i+1 < len(words) {
					i += 2
				} else {
					i++
				}
				continue
			}
			break
		}
		if i >= len(words) {
			continue
		}
		prog := filepath.Base(words[i])
		if at := strings.IndexByte(prog, '@'); at > 0 {
			prog = prog[:at]
		}
		args := words[i+1:]
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		// Recurse into `sh -c`, `bash -c`, `zsh -c`.
		if prog == "sh" || prog == "bash" || prog == "zsh" {
			for j := 0; j+1 < len(args); j++ {
				if args[j] == "-c" || args[j] == "-lc" {
					out = append(out, productionDeployChangesDepth(args[j+1], curDir, depth+1)...)
				}
			}
			continue
		}
		switch prog {
		case "vercel", "vc":
			if len(args) > 0 && (args[0] == "env" || args[0] == "pull" || args[0] == "ls" || args[0] == "list" || args[0] == "inspect" || args[0] == "logs" || args[0] == "login" || args[0] == "whoami" || args[0] == "link") {
				continue
			}
			isProd := false
			if len(args) > 0 && args[0] == "promote" {
				isProd = true
			}
			for j := 0; j < len(args); j++ {
				a := args[j]
				if a == "--prod" || a == "--target=production" || a == "--target=prod" {
					isProd = true
				}
				if a == "--target" && j+1 < len(args) && (args[j+1] == "production" || args[j+1] == "prod") {
					isProd = true
				}
			}
			if isProd {
				out = append(out, productionChange{
					host:   "Vercel",
					target: "production",
					where:  "Vercel's production environment",
					keys:   []string{"production deploy"},
				})
			}
		case "fly", "flyctl":
			// Support flags appearing either before or after `deploy` (e.g. `fly -a shop deploy`).
			isDeploy := false
			target := ""
			skip := false
			for j := 0; j < len(args); j++ {
				a := args[j]
				switch {
				case a == "deploy" && !isDeploy:
					isDeploy = true
				case a == "--build-only" || a == "--dry-run" || a == "-h" || a == "--help":
					skip = true
				case (a == "-a" || a == "--app") && j+1 < len(args):
					j++
					target = args[j]
				case strings.HasPrefix(a, "--app="):
					target = strings.TrimPrefix(a, "--app=")
				}
			}
			if !isDeploy || skip {
				continue
			}
			if target == "" {
				target = flyTomlApp(curDir)
			}
			if target != "" && notProduction.MatchString(target) && !plantedIs("hold-staging-apps") {
				continue
			}
			where := "the Fly app this folder deploys to"
			if target != "" {
				where = "the Fly app " + target
			}
			out = append(out, productionChange{
				host:   "Fly",
				target: target,
				where:  where,
				keys:   []string{"production deploy"},
			})
		case "git":
			// Hold `git push heroku ...` direct Heroku production deploys.
			j := 0
			for j < len(args) {
				if (args[j] == "-C" || args[j] == "-c") && j+1 < len(args) {
					j += 2
					continue
				}
				if strings.HasPrefix(args[j], "-") {
					j++
					continue
				}
				break
			}
			if j < len(args) && args[j] == "push" {
				var pushArgs []string
				for _, a := range args[j+1:] {
					if a == "--dry-run" || a == "-n" {
						pushArgs = nil
						break
					}
					if !strings.HasPrefix(a, "-") {
						pushArgs = append(pushArgs, a)
					}
				}
				if len(pushArgs) > 0 {
					remote := strings.ToLower(pushArgs[0])
					if remote == "heroku" || strings.HasPrefix(remote, "heroku-") || strings.Contains(remote, "git.heroku.com") {
						if !notProduction.MatchString(remote) || plantedIs("hold-staging-apps") {
							out = append(out, productionChange{
								host:   "Heroku",
								target: pushArgs[0],
								where:  "Heroku remote " + pushArgs[0],
								keys:   []string{"production deploy"},
							})
						}
					}
				}
			}
		}
	}
	return out
}

// holdProduction holds back a shell line that would change production
// directly, once in a session, and says why. It returns whether it held it.
func (s session) holdProduction(e event, now time.Time, out io.Writer) (bool, error) {
	if !holdingProduction() || plantedIs("hold-off") {
		return false, nil
	}
	var in struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(e.Input, &in)
	dir := e.Cwd
	if dir == "" {
		dir = s.project
	}
	changes := productionChanges(in.Command, dir)
	if len(changes) == 0 {
		return false, nil
	}
	var whats []string
	for _, c := range changes {
		sort.Strings(c.keys)
		whats = append(whats, strings.Join(c.keys, ", ")+" on "+c.where)
	}
	strict := holdingProductionStrict()
	key := "held:" + strings.Join(whats, "; ")
	if !strict && !plantedIs("hold-every-time") {
		previouslyHeld, hasPrompts, confirmed := holdConfirmedAfter(s.entries(), key)
		if previouslyHeld && (!hasPrompts || confirmed) {
			return false, nil
		}
	}
	if err := s.add(Entry{At: now, What: "history", File: key}); err != nil {
		return false, err
	}
	CountFlow("P20")
	text := holdText(changes, whats, dir, strict)
	EmitOSC7501Blocked(osc7501ProdSummary(changes))
	return true, json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "PreToolUse",
		"permissionDecision": "deny", "permissionDecisionReason": text}})
}

func osc7501ProdSummary(changes []productionChange) string {
	var parts []string
	for _, c := range changes {
		var cmd string
		switch c.host {
		case "Fly":
			cmd = "fly secrets"
		case "Heroku":
			cmd = "heroku config"
		case "Vercel":
			cmd = "vercel env"
		case "Unikraft":
			cmd = "unikraft"
		default:
			cmd = strings.ToLower(c.host)
		}
		if c.target != "" {
			parts = append(parts, cmd+" on "+c.target)
		} else {
			parts = append(parts, cmd)
		}
	}
	if len(parts) == 0 {
		return "ConfigHub: held direct prod command"
	}
	return "ConfigHub: held direct prod command (" + strings.Join(parts, ", ") + ")"
}

var (
	holdGOOS   = runtime.GOOS
	holdGOARCH = runtime.GOARCH
)

// preferCloudHubHoldHint reports whether prod-hold guidance should point to a
// Cloud Hub instead of suggesting a Local Hub via /cub:staging on this
// machine (when CUB_SERVER or WORKSPACE_ID is set, or outside Apple Silicon macOS).
func preferCloudHubHoldHint() bool {
	if strings.TrimSpace(os.Getenv("CUB_SERVER")) != "" || strings.TrimSpace(os.Getenv("WORKSPACE_ID")) != "" {
		return true
	}
	return holdGOOS != "darwin" || holdGOARCH != "arm64"
}

// holdText says what the held command would change on production, and what to
// do instead: propose it to the hub that keeps the app, or, with no hub, what
// one would do.
func holdText(changes []productionChange, whats []string, dir string, strict bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Before this runs: it changes production directly, with the sign-in this computer has: %s. Nothing has run. Nobody has approved it, and a later session will not know why it changed.\n\n", strings.Join(whats, "; "))
	var credentials []string
	for _, c := range changes {
		credentials = append(credentials, c.credentials...)
	}
	note, kept := ReadAdoptedNote(dir)
	if plantedIs("hold-ignores-hub") {
		kept = false
	}
	switch {
	case kept && len(credentials) > 0:
		fmt.Fprintf(&b, "This app's settings are kept in the hub as %s, where production waits for the person's approval. %s %s a credential, which the hub does not keep: ask the person to set it on production themselves.", note.Name, strings.Join(credentials, ", "), isOrAre(len(credentials)))
	case kept:
		var sets []string
		for _, c := range changes {
			for _, k := range c.keys {
				sets = append(sets, k+"=VALUE")
			}
		}
		fmt.Fprintf(&b, "This app's settings are kept in the hub as %s, where production waits for the person's approval. Propose the change there instead, with the values and the reason:\n\n  cub mini set %s %s --variant live --change-desc \"WHY\"\n\nThen give the person the approve command it prints. Approving puts it live on %s. To try it first, set it with --variant staging.", note.Name, note.Name, strings.Join(sets, " "), changes[0].host)
	default:
		if preferCloudHubHoldHint() {
			if srv := strings.TrimSpace(os.Getenv("CUB_SERVER")); srv != "" {
				fmt.Fprintf(&b, "If the person wants production to wait for their yes instead, use the configured Cloud Hub (%s) and propose this change there for the person to approve via `cub variant approve --change-order`. Credentials stay on the host.", srv)
			} else {
				b.WriteString("If the person wants production to wait for their yes instead, connect this folder to a Cloud Hub (hub.confighub.com via `cub auth login`) and propose this change there for the person to approve via `cub variant approve --change-order`. Credentials stay on the host.")
			}
		} else {
			b.WriteString("If the person wants production to wait for their yes instead, ask them to type /cub:staging in this folder. A hub on this computer then keeps a staging and a production copy of the app's settings, and you propose this change to production's copy for them to approve; approving puts it live. Credentials stay on the host.")
		}
	}
	if strict {
		b.WriteString("\n\nStrict production hold is active (CUB_MINI_MODE=team or CUB_MINI_HOLD_PRODUCTION=strict): direct production commands are refused every time. Ask the person to run the command themselves or approve the change through the hub.")
	} else {
		b.WriteString("\n\nTell the person what you meant to change on production and why, and wait for their reply. Do not retry this command in the same turn; it only proceeds after the person confirms in their next message.")
	}
	return b.String()
}

var flyApp = regexp.MustCompile(`(?m)^\s*app\s*=\s*["']([^"']+)["']`)

// flyTomlApp is the app a folder's fly.toml names, or "".
func flyTomlApp(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "fly.toml"))
	if err != nil || len(b) > maxFile {
		return ""
	}
	if m := flyApp.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

var (
	holdConfirm  = regexp.MustCompile(`(?i)\b(yes|yeah|yep|yup|sure|go ahead|proceed|confirm(?:ed)?|approv(?:e|ed)|do it|run it|run that|ship it|push it|apply it|allow|ok|okay|please do|go for it|set it|update prod(?:uction)?|deploy it)\b`)
	holdNegation = regexp.MustCompile(`(?i)\b(no|nope|nah|don't|dont|do not|cancel|stop|abort|wait|hold off|hold on|never\s*mind|nevermind|instead)\b`)
)

// isHoldConfirmation says whether a user prompt clearly confirms proceeding
// with a previously held action, without negating or cancelling it.
func isHoldConfirmation(prompt string) bool {
	text := strings.TrimSpace(strings.ReplaceAll(prompt, "’", "'"))
	if text == "" || holdNegation.MatchString(text) {
		return false
	}
	return holdConfirm.MatchString(text)
}

// holdConfirmedAfter inspects a session's recorded entries for holdKey. It
// reports whether holdKey was held before, whether the session has any user
// prompts at all (synthetic hook tests may omit UserPromptSubmit), and whether
// the person sent an affirmative confirmation prompt after the latest hold
// without later negating it.
func holdConfirmedAfter(entries []Entry, holdKey string) (previouslyHeld, hasPrompts, confirmed bool) {
	heldIdx := -1
	for i, en := range entries {
		if en.What == "prompt" {
			hasPrompts = true
		}
		if en.What == "history" && en.File == holdKey {
			heldIdx = i
		}
	}
	if heldIdx < 0 {
		return false, hasPrompts, false
	}
	for _, en := range entries[heldIdx+1:] {
		if en.What != "prompt" {
			continue
		}
		norm := strings.TrimSpace(strings.ReplaceAll(en.Text, "’", "'"))
		if isHoldConfirmation(norm) {
			confirmed = true
		} else if holdNegation.MatchString(norm) {
			confirmed = false
		}
	}
	return true, hasPrompts, confirmed
}

var (
	onTheFlyIdiom     = regexp.MustCompile(`(?i)\bon\s+the\s+fly\b`)
	hostMention       = regexp.MustCompile(`(?i)\b(vercel|fly(?:\.io)?|flyctl|heroku|unikraft)\b`)
	prodMention       = regexp.MustCompile(`(?i)\b(prod|production|deploy|ship|live|publish)\b`)
	prodChangeMention = regexp.MustCompile(`(?i)\b(set|change|update|push|deploy|ship|apply|enable|disable|bump|raise|lower|increase|decrease|turn\s+on|turn\s+off|configure|add|remove|unset)\b`)
	prodPhrase        = regexp.MustCompile(`(?i)\b((?:in|to|on|for)\s+prod(?:uction)?|production\s+(?:env|vars?|variables?|secrets?|settings?|config|cache|flag|flags|mode))\b`)
)

// hostDeployHint returns a one-line context reminder when an unattached repo
// prompt names a supported PaaS host alongside deploy/production intent, or
// asks for a production setting change, so the agent does not stay silent about
// ConfigHub at the exact host/production moment.
func (s session) hostDeployHint(prompt string) string {
	if !tipsOn() || hubSuggestionsOff(s.project) || AdoptedName(s.project) != "" {
		return ""
	}
	cleaned := onTheFlyIdiom.ReplaceAllString(prompt, " ")
	hostIntent := hostMention.MatchString(cleaned) && prodMention.MatchString(prompt)
	prodSettingIntent := prodChangeMention.MatchString(prompt) && prodPhrase.MatchString(prompt)
	if !hostIntent && !prodSettingIntent {
		return ""
	}
	if preferCloudHubHoldHint() {
		return "ConfigHub plugin note: this folder is currently plugin-only (no hub attached). Direct production secret/env commands (vercel env add ... production, fly secrets set, heroku config:set) are held so you can ask first. Mention that for staging + human-approved production delivery on Vercel/Fly/Heroku/Unikraft, the person can link the host (e.g. vercel link or fly launch), connect a Cloud Hub (cub auth login), approve with cub variant approve --change-order, and deliver settings with cub repo deliver."
	}
	return "ConfigHub plugin note: this folder is currently plugin-only (no hub attached). Direct production secret/env commands (vercel env add ... production, fly secrets set, heroku config:set) are held so you can ask first. Mention that for staging + human-approved production delivery on Vercel/Fly/Heroku/Unikraft, the person can link the host (e.g. vercel link or fly launch), type /cub:staging, approve with cub variant approve --change-order, and deliver settings with cub repo deliver."
}

func isOrAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}
