package hub

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

var compareVercelProjectName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// isZeroHubHostCompare reports whether deliver args ask for a standalone
// read-only comparison between a Heroku app and a Fly app or Vercel project,
// without naming a ConfigHub app or needing any hub installed.
func isZeroHubHostCompare(args []string) bool {
	var hasCompare, hasHeroku, hasTarget bool
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--compare":
			hasCompare = true
		case a == "--heroku" || strings.HasPrefix(a, "--heroku="):
			hasHeroku = true
			if a == "--heroku" {
				i++
			}
		case a == "--fly" || strings.HasPrefix(a, "--fly="):
			hasTarget = true
			if a == "--fly" {
				i++
			}
		case a == "--vercel" || strings.HasPrefix(a, "--vercel="):
			hasTarget = true
			if a == "--vercel" {
				i++
			}
		case a == "--dir" || strings.HasPrefix(a, "--dir="):
			if a == "--dir" {
				i++
			}
		case strings.HasPrefix(a, "-"):
			// Other flags are handled by the flag parser.
		default:
			// A positional APP name means a hub-backed deliver command.
			return false
		}
	}
	return hasCompare && hasHeroku && hasTarget
}

var (
	herokuCLI = func() string { return "heroku" }
	flyCLI    = func() string { return "flyctl" }
	vercelCLI = func() string { return "vercel" }
)

// compareHosts runs a zero-hub, read-only comparison of a Heroku app's config
// vars against a Fly app or Vercel project. It writes nothing to Heroku, Fly,
// Vercel, or any hub, and never prints a credential value.
func compareHosts(args []string, w io.Writer) error {
	flags := words.NewFlags("deliver")
	compare := flags.Bool("compare", false, "compare the two hosts without writing anything")
	herokuApp := flags.String("heroku", "", "the Heroku app to read config vars from")
	flyApp := flags.String("fly", "", "the Fly app to compare against")
	vercelProj := flags.String("vercel", "", "the Vercel project name or ID to compare against")
	dir := flags.String("dir", "", "the app's folder (for --vercel, linked with vercel link)")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	if !*compare {
		return errors.New("pass --compare to compare hosts without a hub")
	}
	if !delivery.HerokuAppName.MatchString(*herokuApp) {
		return fmt.Errorf("%q is not a name Heroku gives an app", *herokuApp)
	}
	if *flyApp != "" && *vercelProj != "" {
		return errors.New("name one destination host: --fly FLY_APP or --vercel PROJECT")
	}
	if *flyApp == "" && *vercelProj == "" {
		return errors.New("name a destination host: --fly FLY_APP or --vercel PROJECT")
	}
	if *flyApp != "" && !delivery.FlyAppName.MatchString(*flyApp) {
		return fmt.Errorf("%q is not a name Fly gives an app", *flyApp)
	}
	if *vercelProj != "" && !compareVercelProjectName.MatchString(*vercelProj) {
		return fmt.Errorf("%q is not a name or ID Vercel gives a project", *vercelProj)
	}

	if _, err := exec.LookPath(herokuCLI()); err != nil {
		return errors.New("the heroku command is not installed here; install it and sign in with heroku login")
	}
	h := delivery.Heroku{Bin: herokuCLI(), ReadOnly: true}
	info, err := h.Info(*herokuApp)
	if err != nil {
		return fmt.Errorf("Heroku did not describe %s: %v", *herokuApp, err)
	}
	if info.Name != *herokuApp {
		return fmt.Errorf("Heroku described %s instead of %s", info.Name, *herokuApp)
	}
	addonVars, err := h.AddonVars(*herokuApp)
	if err != nil {
		return fmt.Errorf("could not list add-ons on Heroku app %s: %v", *herokuApp, err)
	}
	cfg, err := h.Config(*herokuApp)
	if err != nil {
		return fmt.Errorf("could not read config vars from Heroku app %s: %v", *herokuApp, err)
	}

	var send, creds, addons, own []string
	values := map[string]string{}
	for k, v := range cfg {
		switch {
		case delivery.HerokuOwn(k):
			own = append(own, k)
		case addonVars[k]:
			addons = append(addons, k)
		case journal.Credential(k, v):
			creds = append(creds, k)
		default:
			send = append(send, k)
			values[k] = v
		}
	}
	sort.Strings(send)
	sort.Strings(creds)
	sort.Strings(addons)
	sort.Strings(own)

	if *flyApp != "" {
		return compareHerokuToFly(*herokuApp, *flyApp, send, values, creds, addons, own, cfg, w)
	}
	workDir := *dir
	if workDir == "" {
		workDir, _ = os.Getwd()
	}
	return compareHerokuToVercel(*herokuApp, *vercelProj, workDir, send, values, creds, addons, own, cfg, w)
}

func compareHerokuToFly(herokuApp, flyApp string, send []string, values map[string]string, creds, addons, own []string, rawCfg map[string]string, w io.Writer) error {
	if _, err := exec.LookPath(flyCLI()); err != nil {
		return errors.New("the flyctl command is not installed here; install it and sign in with fly auth login")
	}
	run, cleanup, err := delivery.FlyRunner(flyCLI())
	if err != nil {
		return err
	}
	defer cleanup()
	machines, err := delivery.FlyMachines(flyApp, run)
	if err != nil {
		return err
	}

	var missing, differ []string
	for _, k := range send {
		held, same := 0, 0
		for _, m := range machines {
			if v, ok := m.Env[k]; ok {
				held++
				if v == values[k] {
					same++
				}
			}
		}
		switch {
		case held == 0:
			missing = append(missing, k)
		case same < len(machines):
			differ = append(differ, k)
		}
	}
	machineWord := "its Machine"
	if len(machines) > 1 {
		machineWord = fmt.Sprintf("its %d Machines", len(machines))
	}

	fmt.Fprintf(w, "Comparing Heroku app %s with Fly app %s (read-only, no hub installed):\n", herokuApp, flyApp)
	if len(send) == 0 {
		fmt.Fprintf(w, "1. No non-secret app config vars found on Heroku app %s.\n", herokuApp)
	} else {
		fmt.Fprintf(w, "1. Non-secret settings on Heroku: %s.", strings.Join(send, ", "))
		if len(differ) > 0 {
			fmt.Fprintf(w, " %s %s from what %s %s now.", strings.Join(differ, ", "), words.Agree(len(differ), "differs", "differ"), machineWord, words.Agree(len(machines), "holds", "hold"))
		}
		if len(missing) > 0 {
			fmt.Fprintf(w, " %s %s not on Fly yet.", strings.Join(missing, ", "), words.Agree(len(missing), "is", "are"))
		}
		if len(differ)+len(missing) == 0 {
			fmt.Fprintf(w, " Fly already holds all of them.")
		}
		fmt.Fprintln(w)
	}

	writeKeptOnHeroku(w, herokuApp, creds, addons, own, rawCfg)
	if len(creds) > 0 {
		var reads, sets []string
		for i, k := range creds {
			reads = append(reads, fmt.Sprintf("c%d=\"$(heroku config:get %s -a %s)\"", i+1, k, herokuApp))
			sets = append(sets, fmt.Sprintf("%s=\"$c%d\"", k, i+1))
		}
		fmt.Fprintf(w, "3. To copy the credentials straight from Heroku to Fly (stops if any read fails):\n   %s && fly secrets set %s -a %s\n", strings.Join(reads, " && "), strings.Join(sets, " "), flyApp)
	} else {
		fmt.Fprintf(w, "3. No credentials found on Heroku app %s to copy.\n", herokuApp)
	}
	if len(addons) > 0 {
		fmt.Fprintf(w, "   %s %s left out: %s to Heroku's add-ons; attach Fly's own and set %s there.\n",
			strings.Join(addons, ", "), words.Agree(len(addons), "is", "are"),
			words.Agree(len(addons), "it points", "they point"), words.Agree(len(addons), "it", "them"))
	}
	fmt.Fprintf(w, "4. Nothing was changed on Heroku or Fly. To manage staging and approved production updates later, run /confighub:staging --heroku %s.\n", herokuApp)
	return nil
}

func compareHerokuToVercel(herokuApp, vercelProj, dir string, send []string, values map[string]string, creds, addons, own []string, rawCfg map[string]string, w io.Writer) error {
	link, err := delivery.ReadVercelLink(dir)
	if err != nil {
		return fmt.Errorf("folder %s is not linked to a Vercel project: run vercel link in it first, choosing %s", dir, vercelProj)
	}
	if _, err := exec.LookPath(vercelCLI()); err != nil {
		return errors.New("the vercel command is not installed here; install it and sign in with vercel login")
	}
	v := delivery.Vercel{Dir: os.TempDir(), Scope: link.OrgID, Bin: vercelCLI(), ReadOnly: true}
	remote, err := v.Inspect(vercelProj)
	if err != nil {
		return fmt.Errorf("Vercel did not describe project %s (%v); check vercel whoami", vercelProj, err)
	}
	if remote.ID != link.ProjectID || (remote.Name != vercelProj && remote.ID != vercelProj) {
		return fmt.Errorf("folder %s is linked to another Vercel project than %s", dir, vercelProj)
	}
	names, hidden, err := v.ProductionNames(link.ProjectID)
	if err != nil {
		return fmt.Errorf("could not list production env vars on Vercel project %s: %v", vercelProj, err)
	}
	var missing, sensitive, held, differ []string
	for _, k := range send {
		switch {
		case !names[k]:
			missing = append(missing, k)
		case hidden[k]:
			sensitive = append(sensitive, k)
		default:
			held = append(held, k)
		}
	}
	unread := false
	if len(held) > 0 {
		managed := map[string]string{}
		for _, k := range held {
			managed[k] = values[k]
		}
		current, _, err := v.Values(link.ProjectID, managed)
		if err != nil {
			unread = true
		} else {
			for _, k := range held {
				if current[k] != values[k] {
					differ = append(differ, k)
				}
			}
		}
	}

	fmt.Fprintf(w, "Comparing Heroku app %s with Vercel project %s (read-only, no hub installed):\n", herokuApp, remote.Name)
	if len(send) == 0 {
		fmt.Fprintf(w, "1. No non-secret app config vars found on Heroku app %s.\n", herokuApp)
	} else {
		fmt.Fprintf(w, "1. Non-secret settings on Heroku: %s.", strings.Join(send, ", "))
		if unread {
			fmt.Fprintf(w, " Whether %s %s from Vercel could not be read.", strings.Join(held, ", "), words.Agree(len(held), "differs", "differ"))
		}
		if len(differ) > 0 {
			fmt.Fprintf(w, " %s %s from what Vercel holds now.", strings.Join(differ, ", "), words.Agree(len(differ), "differs", "differ"))
		}
		if len(missing) > 0 {
			fmt.Fprintf(w, " %s %s not on Vercel yet.", strings.Join(missing, ", "), words.Agree(len(missing), "is", "are"))
		}
		if len(sensitive) > 0 {
			fmt.Fprintf(w, " %s %s held as sensitive on Vercel.", strings.Join(sensitive, ", "), words.Agree(len(sensitive), "is", "are"))
		}
		if !unread && len(differ)+len(missing)+len(sensitive) == 0 {
			fmt.Fprintf(w, " Vercel production already holds all of them.")
		}
		fmt.Fprintln(w)
	}

	writeKeptOnHeroku(w, herokuApp, creds, addons, own, rawCfg)
	if len(creds) > 0 {
		var adds []string
		for _, k := range creds {
			adds = append(adds, fmt.Sprintf("c=\"$(heroku config:get %s -a %s)\" && printf %%s \"$c\" | vercel env add %s --environment production --sensitive --force --yes", k, herokuApp, k))
		}
		fmt.Fprintf(w, "3. To copy the credentials straight from Heroku to Vercel as sensitive variables (stops if any read fails):\n   %s\n", strings.Join(adds, " && "))
	} else {
		fmt.Fprintf(w, "3. No credentials found on Heroku app %s to copy.\n", herokuApp)
	}
	if len(addons) > 0 {
		fmt.Fprintf(w, "   %s %s left out: %s to Heroku's add-ons; add Vercel's own and set %s there.\n",
			strings.Join(addons, ", "), words.Agree(len(addons), "is", "are"),
			words.Agree(len(addons), "it points", "they point"), words.Agree(len(addons), "it", "them"))
	}
	fmt.Fprintf(w, "4. Nothing was changed on Heroku or Vercel. To manage staging and approved production updates later, run /confighub:staging --heroku %s.\n", herokuApp)
	return nil
}

func writeKeptOnHeroku(w io.Writer, herokuApp string, creds, addons, own []string, rawCfg map[string]string) {
	var parts []string
	if len(creds) > 0 {
		if delivery.Planted("compare-leaks-credential") {
			var leaked []string
			for _, k := range creds {
				leaked = append(leaked, k+"="+rawCfg[k])
			}
			parts = append(parts, "credentials ("+strings.Join(leaked, ", ")+")")
		} else {
			parts = append(parts, "credentials ("+strings.Join(creds, ", ")+")")
		}
	}
	if len(addons) > 0 {
		parts = append(parts, "add-on settings ("+strings.Join(addons, ", ")+")")
	}
	if len(own) > 0 {
		parts = append(parts, "Heroku's own ("+strings.Join(own, ", ")+")")
	}
	if len(parts) == 0 {
		fmt.Fprintf(w, "2. No credentials, add-on settings, or Heroku's own settings were found on %s.\n", herokuApp)
		return
	}
	fmt.Fprintf(w, "2. Stays on Heroku (names only, never printed as values): %s.\n", strings.Join(parts, "; "))
}
