package promote

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// The starter pattern: what every small web service starts from, and the rules
// every team starts with. It is made in a hub the first time an app is adopted
// there, and is the team's to change from then on.
const (
	patternSpace = "pattern-web"
	patternUnit  = "web-service"
	starterEnv   = "PORT=8080\nLOG_LEVEL=info\nREPLICAS=2\nRELEASE=none\nPUBLIC=false\nconfigHub.configName=app\n"
)

var starterRules = []struct{ name, expr string }{
	{"replicas-limit", `int(string(r.REPLICAS)) <= 3`},
	{"not-public", `string(r.PUBLIC) == "false"`},
	{"log-level", `string(r.LOG_LEVEL) in ["debug", "info", "warn", "error"]`},
	// A secret's value never goes into settings, only where to read it, such as DATABASE_PASSWORD_FILE.
	{"no-secret-values", `r.all(k, string(r[k]).matches("^secret://[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+$") || !(k.endsWith("PASSWORD") || k.endsWith("SECRET") || k.endsWith("TOKEN")))`},
}

var appName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}$`)

// Adopt is "cub mini adopt DIR": a folder with a settings file becomes an app
// on the team's pattern, with a staging copy that has its values now, and a
// live copy that takes them only once the person approves. The app is a
// variant of the pattern: it keeps its own values as its own, and follows the
// pattern's next version for the rest. A file the person already keeps for
// an environment, .env.staging or staging.tfvars, is that copy's own values
// from the start. Every step is an ordinary cub command.
func Adopt(cub string, args []string) error {
	return AdoptWithAgent(cub, args, false, "", nil, nil)
}

// AdoptWithAgent lets the package prepare the scoped key and profiles after
// Kustomize adopt has installed the approval gate. session is the agent's
// session adopt runs in, as the package tells it, or "" for a person: only a
// person is asked for production's first approval.
func AdoptWithAgent(cub string, args []string, cold bool, session string, prepareAgent func(app, agent, dir string, beforeSignIn func() error) error, preparePreview func(app, dir string) error) error {
	return adoptWithAgent(cub, args, cold, session, prepareAgent, preparePreview, nil)
}

type keptPreview struct {
	settings []string
	reason   string
	newHub   bool
}

// AdoptForPreview composes adoption and the isolated variant while the owner
// is setting up a new folder. Only this baseline path knows the new copies.
func AdoptForPreview(cub, project, app string, settings []string, reason string, newHub bool) error {
	return adoptWithAgent(cub, []string{project, "--name", app, "--existing-baseline", "--own-values", "--note-outside"}, false, "", nil, nil, &keptPreview{settings: settings, reason: reason, newHub: newHub})
}

func adoptWithAgent(cub string, args []string, cold bool, session string, prepareAgent func(app, agent, dir string, beforeSignIn func() error) error, preparePreview func(app, dir string) error, preview *keptPreview) (err error) {
	// What the first approval ends with, given after everything else adopt
	// does, a starter's wiring included, has run.
	var afterAll error
	defer func() {
		if err == nil {
			err = afterAll
		}
	}()
	flags := words.NewFlags("adopt")
	// Arrival's two modes, which it passes itself. They are out of the help,
	// which has no description for them: agents making a new app read
	// --new-app's as theirs, and left production's file for a proposal
	// nobody made. --existing-baseline starts live with nothing waiting;
	// --new-app does the same, and leaves a production file an agent wrote
	// in that turn to be proposed.
	existingBaseline := flags.Bool("existing-baseline", false, "")
	newApp := flags.Bool("new-app", false, "")
	noteOutside := flags.Bool("note-outside", false, "keep the note of what the files match with the hub's data, and put no file in the folder (experiment)")
	noteDir := flags.String("note-dir", "", "keep a Kustomize tracking note in an existing private directory outside the checkout")
	ownValues := flags.Bool("own-values", false, "start the app from its own settings alone, with nothing from the starter service, checked by the no-secret-values rule (experiment)")
	name := flags.String("name", "", "what the team calls the app; the folder's name by default")
	dry := flags.Bool("dry-run", false, "say what it would do, and do nothing")
	reason := flags.String("change-desc", "", "why the app is adopted, recorded with each change")
	reasonAlias := flags.String("reason", "", "")
	from := flags.String("pattern", "", "an app already here to make this one from: it keeps its own values, and takes what that app changes next, by cub mini upgrade APP-base/app")
	starterIn := starterFlags(flags)
	agent := flags.String("agent", "", "for a GitOps starter, prepare a scoped agent key and profile for this app")
	attach := flags.String("attach", "", "for a GitOps starter with --agent, attach this cluster to the hub under NAME")
	approveFirst := flags.Bool("approve", false, "approve production's first settings at the end without being asked, as cub mini approve --yes does: for a script, where there is no terminal to ask you in")
	var pos []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		pos, rest = append(pos, rest[0]), rest[1:]
	}
	if err := applyReasonAlias(reason, reasonAlias, "--change-desc", "--reason"); err != nil {
		return err
	}
	if *existingBaseline && *newApp {
		return fmt.Errorf("choose existing-baseline or new-app, not both")
	}
	if len(pos) != 1 {
		return fmt.Errorf("say which folder: cub mini adopt DIR [--name NAME] [--pattern APP]")
	}
	dir := pos[0]
	if *name == "" {
		abs, _ := filepath.Abs(dir)
		*name = strings.ToLower(strings.ReplaceAll(filepath.Base(abs), "_", "-"))
	}
	if !appName.MatchString(*name) {
		return fmt.Errorf("%q cannot name an app: use lowercase letters, digits and dashes, starting with a letter; say one with --name", *name)
	}
	// The folder is kept for delivery, so that cub mini deliver and approve
	// need no flag to find it. --live, given by a person, is their yes to
	// delivering to the Vercel project the folder is linked to; in an
	// agent's session it is not.
	defer func() {
		if err == nil && !*dry {
			rememberAdopted(cub, *name, dir, *starterIn.live && session == "")
		}
	}()
	files := readAppFiles(dir)
	if preview != nil && (files.format != "env") {
		return fmt.Errorf("a kept preview needs an app with env settings")
	}
	fromHost := hostStart != nil
	if fromHost {
		// An app already on Vercel or Fly keeps production's settings there,
		// not in a file: they were read from the host, and no file is written.
		files = hostStart.files()
	}
	// A host that shows none of production's settings still connects the
	// app: production starts empty, and each setting is set through
	// ConfigHub, behind an approval.
	hasSettings := len(files.base) > 0 || len(files.own) > 0 || fromHost
	// With starters on, the starter that fits the app is found and its plan
	// said before anything is written, and what it wires is connected last.
	use, err := findStarter(cub, dir, *name, starterIn, files, *from, *ownValues || *newApp, *dry)
	if err != nil {
		return err
	}
	if use != nil && use.done {
		return nil
	}
	if *attach != "" && (*agent == "" || *starterIn.kube == "" || !appName.MatchString(*attach)) {
		return fmt.Errorf("--attach needs a valid cluster name, --agent and --kube-context")
	}
	if *agent != "" {
		if use == nil || use.plan.Starter.Wires.Delivery.Controller == "" || !appName.MatchString(*agent) {
			return fmt.Errorf("--agent needs a GitOps starter and a valid agent name")
		}
		if *noteDir != "" {
			return fmt.Errorf("--agent keeps the app's note in the owner configuration; omit --note-dir")
		}
		*noteOutside = true
		if *dry {
			if *attach != "" {
				fmt.Printf("Would attach %s as %s without installing another controller.\n", *starterIn.kube, *attach)
			}
			fmt.Printf("Would prepare the scoped agent %s for %s.\n", *agent, *name)
		}
	}
	gateReady := false
	if use != nil {
		if use.provider() {
			*existingBaseline, *ownValues = true, true
		}
		defer func() {
			if err == nil && !*dry {
				if gateReady {
					c, e := hubClient(cub)
					if e != nil {
						err = e
						return
					}
					defer noteSeen(c, *name, nil)
					err = use.completeGitOps(c, *name, *agent, dir, *attach, *starterIn.kube, cold, prepareAgent)
					if err == nil {
						fmt.Printf("For the full setup report: cub mini receipts %s --setup\n", *name)
						printCutover(*name, dir, *starterIn.kube)
					}
					return
				}
				if *agent != "" {
					var c cubclient.Client
					c, err = hubClient(cub)
					if err == nil && *attach != "" {
						err = use.attachCluster(c, *name, *attach, *starterIn.kube)
						if err != nil {
							return
						}
					}
					if err == nil {
						var out []byte
						out, err = c.Run("mini", "require-approval", *name, "--variant", "live", "--agent", *agent, "--dir", dir)
						fmt.Print(string(out))
					}
					if err != nil {
						err = fmt.Errorf("%s was adopted but its agent was not prepared: %w", *name, hubError(err))
						return
					}
				}
				err = use.wire(cub, *name)
				// The connect order alone leaves the controller deploying
				// from Git, so whoever runs adopt, with or without an agent's
				// key, gets the line that approves it and moves delivery.
				if err == nil && use.plan.Starter.Wires.Delivery.Controller != "" && *starterIn.kube != "" {
					printCutover(*name, dir, *starterIn.kube)
				}
			}
		}()
	}
	// The copies start from what the folder held when the hub came to hold
	// it. A production file an agent wrote in the turn that brought the hub
	// is the one exception: it is an agent's change to production, so it is
	// left for the edit's own proposal, which waits for the person.
	baseline := *existingBaseline || *newApp
	if *newApp {
		delete(files.own, "live")
	}
	kz, kzErr := readKustomize(dir, hasSettings)
	if *ownValues && !baseline && *from == "" && kz != nil {
		// Agents added it to keep the app's own values; a Kustomize app has
		// nothing else, so it is no reason to stop the starter's one line.
		fmt.Printf("--own-values changes nothing for %s: a Kustomize repository is adopted from what it renders, which holds only its own values, so adopt goes on without it.\n", *name)
		*ownValues = false
	}
	if *ownValues && (!baseline || *from != "") {
		return fmt.Errorf("nothing was changed, because --own-values does not apply to this app. To adopt it, run the same line without --own-values:\n  %s", adoptLineWithout(args, "--own-values"))
	}
	if (*existingBaseline || *newApp) && files.format != "env" {
		return fmt.Errorf("arrival baseline modes currently take env settings only")
	}
	// A Kustomize repository is adopted from what it renders: the base, and
	// each overlay's differences as that copy's own.
	if k, err := kz, kzErr; err != nil {
		return err
	} else if k != nil {
		if *existingBaseline || *newApp {
			return fmt.Errorf("arrival baseline modes currently take env settings, not Kustomize")
		}
		if *from != "" {
			return fmt.Errorf("--pattern is for an app with a settings file; %s is a Kustomize repository, adopted from its own base, %s", dir, k.base)
		}
		notePath := ""
		if *noteDir != "" {
			if *noteOutside {
				return fmt.Errorf("choose --note-dir or --note-outside, not both")
			}
			notePath, err = kustomizeNotePath(dir, *noteDir)
			if err != nil {
				return err
			}
			if _, err := os.Lstat(notePath); !os.IsNotExist(err) {
				return fmt.Errorf("%s already exists or cannot be checked; choose a new note directory", notePath)
			}
		}
		finishWithAgent := *agent != "" && prepareAgent != nil
		err = adoptKustomize(cub, *name, dir, k, *dry, *reason, notePath, *noteOutside, finishWithAgent, cold && finishWithAgent)
		if err == nil && notePath != "" && !*dry {
			err = journal.RememberPrivateNote(dir, notePath)
		}
		gateReady = err == nil && finishWithAgent
		return err
	}
	if *noteDir != "" {
		return fmt.Errorf("--note-dir is for a Kustomize checkout")
	}
	if !hasSettings {
		return noSettings(dir)
	}
	kept, unset := map[string]string{}, []string{}
	secret := map[string]bool{}
	sources := map[string]bool{}
	for _, f := range files.base {
		sources[f.From] = true
		switch {
		case secretSetting(f.Key, f.Value):
			secret[f.Key] = true
		case f.NoValue:
			unset = append(unset, f.Key)
		default:
			kept[f.Key] = f.Value
		}
	}
	var read []string
	for f := range sources {
		read = append(read, f)
	}
	sort.Strings(read)
	// The person's own file for an environment is that copy's: "staging.tfvars
	// for staging", read after the shared files.
	for _, copy := range []string{"staging", "live"} {
		if f, ok := files.own[copy]; ok {
			read = append(read, f.File+" for "+copy)
		}
	}
	readFrom := readFromWords(read[:len(sources)], files.own)
	given := *reason != ""
	if !given {
		*reason = fmt.Sprintf("%s's settings, %s", *name, readFrom)
	}
	c, err := adoptClient(cub, *name)
	if err != nil {
		return err
	}
	// The app is made from the team's pattern, or, with --pattern, from an app
	// already here, which supplies both the settings and validation rules.
	upstream := patternSpace + "/" + patternUnit
	var pattern map[string]string
	madePattern := false
	initialPreview := preview != nil && preview.newHub && files.format == "env"
	if *from != "" {
		if *from == *name {
			return fmt.Errorf("%s cannot be made from itself: say another app with --pattern", *name)
		}
		if !appName.MatchString(*from) {
			return fmt.Errorf("%q cannot name an app: use lowercase letters, digits and dashes, starting with a letter", *from)
		}
		out, err := c.Run("unit", "data", "--space", *from+"-base", "app")
		if err != nil {
			return fmt.Errorf("%s is not an app here: there is no %s-base/app to make %s from; adopt it first, or name another", *from, *from, *name)
		}
		if !strings.Contains(string(out), "configHub.configName=") {
			// Without the line that names the resource, the hub finds no path
			// to set in an app made from it (HTTP 400, paths not found) after
			// the app is half made, and a retry then refuses.
			return fmt.Errorf("%s-base/app has no configHub.configName=app line, which names the resource an app made from it sets its values in. Nothing was changed. Add the line to it first: cub unit data --space %s-base app > app.env; echo configHub.configName=app >> app.env; cub unit update --space %s-base app app.env --change-desc \"Name the resource\"", *from, *from, *from)
		}
		pattern, upstream = envValues(string(out)), *from+"-base/app"
	} else if preview != nil {
		steps := []func() error{
			func() error { _, _, err := starterPattern(c, false); return err },
			func() error { var err error; pattern, err = ownPattern(c, false); return err },
		}
		if initialPreview {
			steps = append(steps, func() error { return createPreviewPolicies(c, *name, use.rules(*ownValues)) })
		}
		if err := parallelSetup(steps...); err != nil {
			return err
		}
		upstream = ownSpace + "/" + ownUnit
	} else {
		var err error
		if pattern, madePattern, err = starterPattern(c, *dry); err != nil {
			return err
		}
		if *ownValues && use == nil {
			// The person's files are all the app holds: a hub that came
			// without being asked for adds no setting of its own.
			if pattern, err = ownPattern(c, *dry); err != nil {
				return err
			}
			upstream = ownSpace + "/" + ownUnit
		}
		if use != nil {
			if pattern, upstream, err = use.defaults(c, *dry, pattern, upstream); err != nil {
				return err
			}
		}
	}
	own := map[string]string{}
	for k, v := range kept {
		if pattern[k] != v {
			own[k] = v
		}
	}
	var follows []string
	for k, v := range pattern {
		if _, ok := kept[k]; !ok {
			follows = append(follows, k+"="+v)
		}
	}
	sort.Strings(follows)
	baseAll := map[string]string{}
	for k, v := range pattern {
		baseAll[k] = v
	}
	for k, v := range kept {
		baseAll[k] = v
	}
	copyOwn, leftOut := copiesOwn(baseAll, files.own)
	unset = noValueAnywhere(unset, pattern, files.own)
	for _, k := range leftOut {
		secret[k] = true
	}
	var secrets []string
	for k := range secret {
		secrets = append(secrets, k)
	}
	sort.Strings(secrets)
	// ownLine says what a copy has as its own, from the person's file.
	ownLine := func(copy string) string {
		f, ok := files.own[copy]
		if !ok {
			return ""
		}
		return fmt.Sprintf(", with its own settings from %s: %s", f.File, pairs(copyOwn[copy]))
	}
	if *dry {
		fmt.Printf("Nothing was changed. Without --dry-run, ConfigHub would keep %s's settings, %s:\n", *name, readFrom)
		fmt.Printf("  %s\n", copiesLine(*name, "would keep"))
		if madePattern {
			fmt.Printf("  First it would %s\n", patternMadeSaid(use, upstream, true))
		}
		fmt.Printf("  %s\n", sharedLine(own, upstream, "would be"))
		fmt.Printf("  Staging would have the shared settings at once%s.\n", ownLine("staging"))
		if f, ok := files.own["live"]; ok {
			fmt.Printf("  Production would have its own settings from %s at once: %s. It would take the shared settings only after you approve them.\n", f.File, pairs(copyOwn["live"]))
		} else {
			fmt.Printf("  Production would take the shared settings only after you approve them.\n")
		}
		if len(files.others) > 0 {
			fmt.Printf("  It would not read %s: adopt makes a staging and a production copy only.\n", strings.Join(files.others, ", "))
		}
		if len(secrets) > 0 {
			fmt.Printf("  It would leave out %s: a value that looks like a password or a token is not kept.\n", strings.Join(secrets, ", "))
		}
		if len(unset) > 0 {
			fmt.Printf("  and names %s, which the code reads with no value given anywhere\n", strings.Join(unset, ", "))
		}
		return nil
	}
	ruleArgs := []string{"--where-trigger", use.rules(*ownValues)}
	if *from != "" {
		baseRules, err := c.Object("Space", "space", "get", *from+"-base")
		if err != nil {
			return fmt.Errorf("could not read %s's validation rules: %w", *from, hubError(err))
		}
		ruleArgs = []string{"--where-trigger", ruleSelector(baseRules, "WhereTrigger")}
		if filter := str(baseRules, "TriggerFilterID"); filter != "" {
			ruleArgs = append(ruleArgs, "--trigger-filter", filter)
		}
	}
	component := []string{"component", "create", *name}
	if initialPreview {
		component = append(component, "--require-change-workflow")
		for _, wf := range []string{*name + "-live-approval", *name + "-staging", *name + "-try-preview", *name + "-file-review"} {
			component = append(component, "--allowed-change-workflow", "workflows/"+wf)
		}
	}
	if files.format != "env" {
		// How the person writes settings, so that cub mini copies writes and
		// takes each copy in that form.
		component = append(component, "--annotation", formatAnnotation+"="+files.format)
	}
	steps := [][]string{
		component,
		append([]string{"space", "create", *name + "-base", "--component", *name, "--variant", "base"}, ruleArgs...),
		{"unit", "create", "--space", *name + "-base", "app", "--upstream-unit", upstream, "--toolchain", "AppConfig/Env", "--change-desc", "A place for " + *name + ", from " + upstream + ", with nothing released"},
	}
	// Live is made from the pattern alone and behind an approval first, so that
	// the app's own values reach it only by a change order the person approves.
	// A baseline is the other way about: live starts as a copy of the base
	// once the base holds what the folder held, so it is behind nothing and
	// nothing waits.
	cloneLate := baseline && *from == ""
	if !cloneLate {
		steps = append(steps, []string{"variant", "create", "live", *name + "-base"})
	}
	for _, s := range steps {
		if _, err := c.Run(s...); err != nil {
			return fmt.Errorf("could not adopt %s: %s: %v", *name, strings.Join(s[:2], " "), hubError(err))
		}
	}
	if *from != "" {
		// Made from another app, live would start with that app's own values, such
		// as its release. Where this app has its own, live starts from what the
		// team's pattern gives instead, so that it runs nothing of the other app's
		// that nobody approved for this one.
		team := map[string]string{}
		if out, err := c.Run("unit", "data", "--space", patternSpace, patternUnit); err == nil {
			team = envValues(string(out))
		}
		for _, k := range sortedKeys(own) {
			v, ok := team[k]
			if !ok || pattern[k] == v {
				continue
			}
			if _, err := c.Run("function", "set", "--space", *name+"-live", "--toolchain", "AppConfig/Env", "--unit", "app",
				"--change-desc", "Live starts from the team's pattern for what "+*name+" sets itself", "--", "set-string-path", "*", k, v); err != nil {
				return fmt.Errorf("could not start %s-live from the team's pattern for %s: %v", *name, k, hubError(err))
			}
		}
	}
	// keep sets values in a Space as its own, so that a later version of what
	// it is made from does not replace them.
	keep := func(space string, values map[string]string, why string) error {
		if preview != nil {
			return keepPreviewValues(c, space, values, why)
		}
		return keepOwn(c, space, values, why)
	}
	// A copy's own values are what the person's file for that environment
	// says now, so they are its own from the start: for live, before the
	// approval is put in front of it, since they are what live runs today.
	ownReason := func(copy string) string {
		if _, ok := files.own[copy]; !ok {
			return *reason
		}
		if given {
			return *reason
		}
		return fmt.Sprintf("%s's %s, from %s", *name, copy, files.own[copy].File)
	}
	liveOwn := copyOwn["live"]
	if baseline {
		// Common settings are the observed starting point, but still follow
		// later approved base changes. Only explicit production values are own.
		if cloneLate {
			if err := keep(*name+"-base", own, *reason); err != nil {
				return err
			}
			liveCmd := []string{"variant", "create", "live", *name + "-base"}
			if initialPreview {
				liveCmd = append(liveCmd, "--stage", "live")
			}
			if _, err := c.Run(liveCmd...); err != nil {
				return fmt.Errorf("could not make live for %s: %v", *name, hubError(err))
			}
		}
		for _, key := range sortedKeys(baseAll) {
			if cloneLate || secretSetting(key, baseAll[key]) {
				continue
			}
			if _, err := c.Run("function", "set", "--space", *name+"-live", "--toolchain", "AppConfig/Env", "--unit", "app",
				"--change-desc", *reason, "--", "set-string-path", "*", key, baseAll[key]); err != nil {
				return fmt.Errorf("could not retain %s's observed baseline: %v", key, hubError(err))
			}
		}
		liveOwn = map[string]string{}
		if f, ok := files.own["live"]; ok {
			for key, value := range f.Values {
				if !secretSetting(key, value) {
					liveOwn[key] = value
				}
			}
		}
	}
	if err := keep(*name+"-live", liveOwn, ownReason("live")); err != nil {
		return err
	}
	stage := func() error {
		stageCmd := []string{"variant", "create", "staging", *name + "-base"}
		if initialPreview {
			stageCmd = append(stageCmd, "--stage", "staging")
		}
		if _, err := c.Run(stageCmd...); err != nil {
			return fmt.Errorf("could not make staging for %s: %v", *name, hubError(err))
		}
		return keep(*name+"-staging", copyOwn["staging"], ownReason("staging"))
	}
	if initialPreview {
		if err := parallelSetup(func() error {
			if err := stage(); err != nil {
				return err
			}
			return createKeptTry(c, *name, preview, true)
		}, func() error {
			_, err := AgentsProposeOnly(c, *name, *name+"-live")
			keepLinksFromUpdating(c, *name+"-live")
			return err
		}, func() error {
			draft, _, _ := fileNames(*name)
			_, err := c.Run("unit", "create", "app", "--space", draft, "--upstream-unit", *name+"-live/app", "--toolchain", "AppConfig/Env")
			return err
		}); err != nil {
			return err
		}
	} else if preview != nil {
		// The new base already holds the complete baseline. Cloning staging
		// writes a separate Space while the owner closes production. No agent
		// exists for this app yet. Finish both before preparing any access.
		staging := make(chan error, 1)
		go func() { staging <- stage() }()
		gateErr := requireApproval(cub, []string{*name, "--variant", "live"}, approvalSetup{agentNamed: true, deferCopyWorkflows: true})
		if err := errors.Join(gateErr, <-staging); err != nil {
			return err
		}
	} else {
		if _, err := c.Run("mini", "require-approval", *name, "--variant", "live"); err != nil {
			return fmt.Errorf("could not adopt %s: mini require-approval: %v", *name, hubError(err))
		}
		if !cloneLate {
			if err := keep(*name+"-base", own, *reason); err != nil {
				return err
			}
		}
		if err := stage(); err != nil {
			return err
		}
	}

	if files.format == "env" && !initialPreview {
		if err := PrepareFileProposals(c, *name); err != nil {
			if preview != nil {
				return err
			}
			fmt.Printf("ConfigHub: app settings were adopted; automatic file proposals need owner setup: %v\n", err)
		}
	}
	if madePattern {
		fmt.Println(patternMadeSaid(use, upstream, false))
	}
	// A note in the folder that the hub holds it now, so the plugin offers adopt
	// for it no more, with what its files match in the hub, so that an upload
	// from any clone of it proposes only what that clone changed.
	last := map[string]map[string]string{"base": kept}
	if fromHost {
		// The folder's files hold none of it, so an upload of a file written
		// later is compared with what the hub holds.
		last = nil
	}
	for copy, f := range files.own {
		if fromHost {
			break
		}
		// A secret's value stays out of the note too: it is committed.
		values := map[string]string{}
		for k, v := range f.Values {
			if !secretSetting(k, v) {
				values[k] = v
			}
		}
		last[copy] = values
	}
	if *noteOutside {
		if err := journal.WriteAdoptedNoteOutside(dir, journal.AdoptedNote{Name: *name, Last: last}); err != nil {
			return fmt.Errorf("the note of what the files match could not be kept: %w", err)
		}
	} else {
		_ = journal.WriteAdoptedNote(dir, journal.AdoptedNote{Name: *name, Last: last})
	}
	fmt.Printf("ConfigHub now keeps %s's settings, %s. Your files are unchanged.\n", *name, readFrom)
	fmt.Printf("  %s\n", copiesLine(*name, "keeps"))
	fmt.Printf("  %s\n", sharedLine(own, upstream, "are"))
	if len(follows) > 0 {
		fmt.Printf("  Defaults from %s, for settings %s does not set: %s.\n", upstream, dir, strings.Join(follows, ", "))
	}
	if *from != "" {
		fmt.Printf("  When %s's settings change, %s can take the change and keep its own values: cub mini upgrade %s --change-desc WHY\n", *from, *name, upstream)
	}
	if len(unset) > 0 {
		fmt.Printf("  Read by the code with no value given anywhere: %s. Give each one with cub mini set %s KEY=VALUE --variant base --change-desc WHY.\n", strings.Join(unset, ", "), *name)
	}
	if len(secrets) > 0 {
		fmt.Printf("  ConfigHub did not keep %s: %s like a password or a token. Have the app read it from a file, and name the file in a setting such as %s_FILE.\n", strings.Join(secrets, ", "), words.Agree(len(secrets), "its value looks", "their values look"), secrets[0])
	}
	if len(files.others) > 0 {
		fmt.Printf("  ConfigHub did not read %s: adopt makes a staging and a production copy only. To make another copy: cub variant create NAME %s-base\n", strings.Join(files.others, ", "), *name)
	}
	// The note to commit closes what adopt says, whichever way it ends.
	closing := func() {
		if *noteOutside {
			fmt.Printf("  What your files matched in ConfigHub is recorded in %s, outside the folder.\n", journal.OutsideNote(dir))
		} else {
			fmt.Printf("  Commit %s with the app. It records what your files matched in ConfigHub, so that cub mini upload from any clone proposes only that clone's changes.\n", filepath.Join(dir, journal.AdoptedFile))
		}
	}
	if _, broken := waitForRules(c, *name+"-base", len(ruleArgs) == 2 && ruleArgs[1] == rulesFor(true)); len(broken) > 0 {
		fmt.Printf("  These settings break the rules each change must pass: %s. Staging and production release nothing until the settings are changed to fit.\n", strings.Join(broken, ", "))
		if preview != nil {
			return fmt.Errorf("the preview settings break the app rules: %s", strings.Join(broken, ", "))
		}
		if starting, err := markAdopted(c, dir, *name, "", *newApp); err != nil {
			return err
		} else if starting {
			fmt.Printf("  %s\n", StartingSaid)
		}
		closing()
		noteSeen(c, *name, nil)
		reportSetupAfterAction(os.Stdout, c, *name)
		return nil
	}
	fmt.Printf("  Staging has the shared settings now%s.\n", ownLine("staging"))
	if baseline {
		// Live holds what the folder held, so there is nothing to ask for:
		// no order waits until someone changes a production value. What an
		// agent wrote is starting values all the same; arrival, which runs
		// these modes, marks by the same rule again.
		starting, err := markAdopted(c, dir, *name, "", *newApp)
		if err != nil {
			return err
		}
		if use != nil && use.plan.Starter.Wires.Delivery.Addon != "" {
			// The starter opens an order of its own for what delivers production.
			fmt.Printf("  Production has what the folder held. It is not delivered until you approve the order %[1]s-live/connect: "+personCub()+" mini approve %[1]s-live/connect\n", *name)
		} else {
			fmt.Printf("  Production has what the folder held, so nothing waits for your approval now. A later change to production will.\n")
		}
		if starting {
			fmt.Printf("  %s\n", StartingSaid)
		}
		closing()
		if preview != nil {
			if !initialPreview {
				return createKeptTry(c, *name, preview, false)
			}
			return nil
		}
		reportSetupAfterAction(os.Stdout, c, *name)
		return nil
	}
	order := "adopt"
	if _, err := c.Run("changeorder", "create", "--space", *name+"-base", order, "--in-scope-space", *name+"-live",
		"--change-workflow", "workflows/"+*name+"-live-approval", "--description", *reason); err != nil {
		return fmt.Errorf("could not ask for live's approval: %v", hubError(err))
	}
	approvalOrder := *name + "-base/" + order
	starting, err := markAdopted(c, dir, *name, approvalOrder, false)
	if err != nil {
		return err
	}
	if preparePreview != nil && files.format == "env" && !fromHost && use == nil && !*noteOutside && !*approveFirst {
		if !starting {
			// An agent on the local owner context adopted this app. Even
			// when a file edit was not recorded, its first delivery needs a
			// review. An inherited revision can leave no merge to approve.
			if _, err := markStarting(c, *name, "live", "app", "an agent ("+session+")", approvalOrder); err != nil {
				return fmt.Errorf("%s was adopted, but first delivery could not be gated: %w", *name, err)
			}
			starting = true
		}
		if err := preparePreview(*name, dir); err != nil {
			return fmt.Errorf("%s was adopted, but its preview was not prepared: %w", *name, err)
		}
	}
	// The live copy names the one order waiting for it, unless it holds
	// starting values: approve then takes the copy to mean those alone and
	// leaves the order waiting, while approving the order covers both.
	approve := *name + "-live"
	if starting {
		// A child that inherits everything may have nothing to merge. The
		// hub finishes its order immediately, but the live copy still needs
		// a separate first-delivery approval for the settings it already has.
		co, err := c.Object("ChangeOrder", "changeorder", "get", order, "--space", *name+"-base")
		if err == nil && cubclient.String(co, "State") == "Released" {
			approvalOrder = approve
		}
		approve = approvalOrder
	}
	later := fmt.Sprintf("To see them and approve them, in a terminal of your own: %s mini approve %s", personCub(), approve)
	first := firstApproval(*approveFirst, session)
	// Where adopt goes on to ask, the command for later is said only if
	// the order is still waiting after it.
	then := " " + later
	if first == "ask" || first == "yes" {
		then = ""
	}
	if f, ok := files.own["live"]; ok {
		fmt.Printf("  Production has its own settings from %s: %s. The shared settings reach production only after you approve them.%s\n", f.File, pairs(copyOwn["live"]), then)
	} else {
		fmt.Printf("  Production takes the shared settings only after you approve them.%s\n", then)
	}
	if starting {
		fmt.Printf("  %s\n", StartingSaid)
	}
	closing()
	noteSeen(c, *name, nil)
	reportSetupAfterAction(os.Stdout, c, *name)
	switch first {
	case "refused":
		afterAll = fmt.Errorf("the owner approves production's first settings in their own terminal; this runs in %s, so nothing was approved, and %s waits", session, approvalOrder)
	case "ask", "yes":
		fmt.Println()
		note := "Read and approved with cub mini adopt"
		if first == "yes" {
			note = "Approved with cub mini adopt --approve"
		}
		approved, err := approveAdopted(cub, approvalOrder, first == "yes", note)
		if !approved {
			fmt.Printf("  %s\n", later)
		}
		var none noAnswer
		if err != nil && !errors.As(err, &none) {
			afterAll = err
		}
	}
	return nil
}

// firstApproval is how adopt ends once it has left production's first
// change order: "ask" a person at a terminal, as cub mini approve does;
// "yes" for --approve, from a script; "refused" for --approve in an agent's
// session, since an agent never approves; "" to leave the order waiting, as
// with no terminal and no --approve, or in an agent's session.
func firstApproval(approveFlag bool, session string) string {
	switch {
	case approveFlag && session != "":
		return "refused"
	case approveFlag:
		return "yes"
	case session == "" && aTerminal():
		return "ask"
	}
	return ""
}

// approveAdopted approves the order adopt left by cub mini approve's own
// path: shown, asked unless yes, and recorded by the hub's change workflow as
// whoever cub is signed in as, so that someone the workflow does not name is
// refused.
var approveAdopted = func(cub, order string, yes bool, note string) (bool, error) {
	args := []string{order, "--note", note}
	if yes {
		args = append(args, "--yes")
	}
	return approveOrder(cub, args, nil, "")
}

// markAdopted marks production's copy, which holds its own values now, as
// starting values, not approved, where an agent wrote a file they are made
// from: the rule arrival uses, whoever runs adopt. order is the change order
// adopt left for production, whose approval shows them and so approves them
// too; "" where the team's rules stopped adopt before it made one, or in
// arrival's modes, which make none. newApp is --new-app: files an agent wrote
// in this turn, so production's own file is left to its proposal.
func markAdopted(c cubclient.Client, dir, name, order string, newApp bool) (bool, error) {
	resolved, records := recordFolders(dir)
	who, wrote := agentWroteStartIn(records, resolved, recordConfigs(os.Getenv("CUB_CONFIG")), newApp)
	if !wrote {
		return false, nil
	}
	if _, err := markStarting(c, name, "live", "app", who, order); err != nil {
		return false, fmt.Errorf("%s was adopted, but its production copy could not be marked as starting values an agent wrote: %w", name, err)
	}
	return true, nil
}

// adoptClient is the hub cub is signed in to, refusing a name that is an app
// there already.
func adoptClient(cub, name string) (cubclient.Client, error) {
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return cubclient.Client{}, fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	if _, err := c.Run("space", "get", name+"-base"); err == nil {
		return c, fmt.Errorf("%s is already an app here (%s-base); a change to it goes through its copies, not adopt", name, name)
	}
	return c, nil
}

// copiesOwn is what each copy has as its own: all that the file for that
// environment sets, whatever it equals, since a value written for production
// is production's, and is not to change when the base does. A secret's value
// stays out of a copy too, and is named.
func copiesOwn(base map[string]string, own map[string]ownFile) (map[string]map[string]string, []string) {
	out := map[string]map[string]string{}
	secret := map[string]bool{}
	for copy, f := range own {
		values := map[string]string{}
		for k, v := range f.Values {
			switch {
			case secretSetting(k, v):
				secret[k] = true
			default:
				values[k] = v
			}
		}
		out[copy] = values
	}
	var secrets []string
	for k := range secret {
		secrets = append(secrets, k)
	}
	sort.Strings(secrets)
	return out, secrets
}

// noValueAnywhere is the keys the code reads that neither the pattern the app
// is made from, which a starter fills, nor any of the app's own files gives a
// value: only those are said to have no value given anywhere.
func noValueAnywhere(unset []string, pattern map[string]string, own map[string]ownFile) []string {
	var none []string
	for _, k := range unset {
		given := pattern[k] != ""
		for _, f := range own {
			given = given || f.Values[k] != ""
		}
		if !given {
			none = append(none, k)
		}
	}
	return none
}

// starterPattern is what the pattern says every small web service starts from,
// making the starter pattern first where the hub has none.
func starterPattern(c cubclient.Client, dry bool) (map[string]string, bool, error) {
	if out, err := c.Run("unit", "data", "--space", patternSpace, patternUnit); err == nil {
		return envValues(string(out)), false, nil
	}
	if dry {
		return envValues(starterEnv), true, nil
	}
	tmp, err := os.CreateTemp("", "web-service-*.env")
	if err != nil {
		return nil, false, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(starterEnv); err != nil {
		return nil, false, err
	}
	tmp.Close()
	if _, err := c.Run("space", "get", patternSpace); err != nil {
		if _, err := c.Run("space", "create", patternSpace); err != nil {
			return nil, false, fmt.Errorf("could not make the starter pattern: %v", hubError(err))
		}
		for _, r := range starterRules {
			if _, err := c.Run("trigger", "create", "--space", patternSpace, r.name, "Mutation", "AppConfig/Env", "vet-cel", r.expr); err != nil {
				return nil, false, fmt.Errorf("could not make the rule %s: %v", r.name, hubError(err))
			}
		}
	}
	if _, err := c.Run("unit", "create", "--space", patternSpace, patternUnit, tmp.Name(), "--toolchain", "AppConfig/Env",
		"--change-desc", webPatternChange); err != nil {
		return nil, false, fmt.Errorf("could not make the starter pattern's service: %v", hubError(err))
	}
	return envValues(starterEnv), true, nil
}

// patternMadeSaid says what adopt made (or, in a dry run, would make) of the web
// pattern. For an app made from another starter that builds on the web one, the
// web pattern is made as the starter underneath, and the app follows the
// starter's own pattern: saying only that a web pattern was made reads as the
// wrong starter having been chosen.
func patternMadeSaid(use *starterUse, upstream string, dry bool) string {
	verb := "Made"
	if dry {
		verb = "make"
	}
	if use != nil && upstream != patternSpace+"/"+patternUnit {
		return fmt.Sprintf("%s the web starter's pattern, %s (default settings for a small web service, and the rules each change must pass: %s), which the %s starter builds on. The app follows the %s starter's own pattern, %s, not this one.", verb, patternSpace, ruleNames(), use.plan.Starter.Starter, use.plan.Starter.Starter, upstream)
	}
	if dry {
		return fmt.Sprintf("%s a starter pattern, %s: default settings for a small web service, and rules that each change must pass (%s).", verb, patternSpace, ruleNames())
	}
	return fmt.Sprintf("%s a starter pattern, %s: default settings for a small web service (%s/%s), and rules that each change must pass (%s). You can change it or ignore it.", verb, patternSpace, patternSpace, patternUnit, ruleNames())
}

// ownSpace and ownUnit are what an app with only its own settings is made
// from: a service that sets nothing, in a Space of its own that reads no
// rule, since the starter's rules are about settings it does not have.
const (
	ownSpace = "pattern-own"
	ownUnit  = "own-settings"
)

// ownRule is the one starter rule that holds for any settings: the others
// are about settings the starter service has and such an app may not.
const ownRule = "no-secret-values"

// rulesFor is the rules an app's Spaces read: every rule of the team's
// pattern, or, for an app that starts from its own settings alone, the one
// rule that needs none of the starter's settings.
func rulesFor(ownValues bool) string {
	if ownValues {
		return "Space.Slug = '" + patternSpace + "' AND Slug = '" + ownRule + "'"
	}
	return "Space.Slug = '" + patternSpace + "'"
}

// ownPattern is the service that sets nothing, made the first time it is
// needed.
func ownPattern(c cubclient.Client, dry bool) (map[string]string, error) {
	if _, err := c.Run("unit", "data", "--space", ownSpace, ownUnit); err == nil || dry {
		return map[string]string{}, nil
	}
	tmp, err := os.CreateTemp("", "own-settings-*.env")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString("configHub.configName=app\n"); err != nil {
		return nil, err
	}
	tmp.Close()
	if _, err := c.Run("space", "get", ownSpace); err != nil {
		if _, err := c.Run("space", "create", ownSpace); err != nil {
			return nil, fmt.Errorf("could not make the Space for the service that sets nothing: %v", hubError(err))
		}
	}
	if _, err := c.Run("unit", "create", "--space", ownSpace, ownUnit, tmp.Name(), "--toolchain", "AppConfig/Env",
		"--change-desc", "What an app with only its own settings starts from: nothing"); err != nil {
		return nil, fmt.Errorf("could not make the service that sets nothing: %v", hubError(err))
	}
	return map[string]string{}, nil
}

// envValues reads KEY=VALUE lines, leaving out comments and the hub's own line.
func envValues(text string) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "export "))
		k, v, ok := strings.Cut(l, "=")
		if !ok || k == "" || strings.HasPrefix(k, "#") || strings.HasPrefix(k, "configHub.") {
			continue
		}
		out[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return out
}

// rulesBroken are the rules the app's Units break. The hub runs them just after
// a write, so a few tries are given, as reportBrokenRules does.
func rulesBroken(c cubclient.Client, space string) []string {
	_, broken := waitForRules(c, space, false)
	return broken
}

// The server clears passed verdicts and sets awaiting/triggers when new data
// needs validation. For the own-settings selector, a positive verdict for its
// one rule on every current head lets us finish before the polling deadline.
func waitForRules(c cubclient.Client, space string, onlyOwnRule bool) (string, []string) {
	for try := 0; try < 5; try++ {
		units, err := rows(c, "unit", "list", "--space", space)
		if err != nil {
			return "", nil
		}
		allPassed := onlyOwnRule && len(units) > 0
		for _, r := range units {
			u := unwrapped(r, "Unit")
			slug := str(u, "Slug")
			if broken := brokenRules(u); len(broken) > 0 {
				return slug, broken
			}
			passed, _ := u["ValidationPassed"].(map[string]any)
			if passed[patternSpace+"/"+ownRule+"/vet-cel"] != true || cubclient.Number(u, "HeadRevisionNum") <= 0 {
				allPassed = false
			}
		}
		if allPassed {
			return "", nil
		}
		if try < 4 {
			time.Sleep(300 * time.Millisecond)
		}
	}
	return "", nil
}

func ruleNames() string {
	var n []string
	for _, r := range starterRules {
		n = append(n, r.name)
	}
	return strings.Join(n, ", ")
}

func sortedKeys(m map[string]string) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

func pairs(m map[string]string) string {
	if len(m) == 0 {
		return "(none: it is the pattern as it is)"
	}
	var p []string
	for _, k := range sortedKeys(m) {
		p = append(p, k+"="+m[k])
	}
	return strings.Join(p, ", ")
}

// readFromWords says where adopt read an app's settings: the files every
// copy shares, then the file each environment keeps for itself.
func readFromWords(shared []string, own map[string]ownFile) string {
	var envs []string
	if f, ok := own["staging"]; ok {
		envs = append(envs, f.File+" for staging")
	}
	if f, ok := own["live"]; ok {
		envs = append(envs, f.File+" for production")
	}
	switch {
	case len(shared) == 0:
		return "from " + listWords(envs)
	case len(envs) == 0:
		return "from " + listWords(shared)
	}
	return "from " + listWords(shared) + ", with " + listWords(envs)
}

// copiesLine names the three copies adopt makes, once, saying what each is.
func copiesLine(name, verb string) string {
	return fmt.Sprintf("It %s three copies of them: %s-base, the shared settings that staging and production start from; %s-staging; and %s-live, for production.", verb, name, name, name)
}

// listWords joins items as a sentence does: "a", "a and b", "a, b and c".
func listWords(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// sharedLine says what the app's files set differently from what it is made
// from: the base keeps them as its own, so a new version of that does not
// overwrite them. verb is "are", or
// "would be" in a dry run.
func sharedLine(own map[string]string, upstream, verb string) string {
	if len(own) == 0 {
		return fmt.Sprintf("Your files set nothing that differs from the defaults in %s, so the shared settings %s those defaults.", upstream, verb)
	}
	return fmt.Sprintf("Your settings that differ from the defaults in %s: %s. A new version of those defaults will not overwrite them.", upstream, pairs(own))
}

// noSettings says that adopt found nothing in a folder to make an app from.
// A file there that looks like settings and that adopt does not read, such as
// api.env, is named, with the two ways on. Adopt does not read it itself: two
// such files, or one named for an environment, leave no right answer to which
// one every copy starts from.
func noSettings(dir string) error {
	unread := unreadEnvFiles(dir)
	if len(unread) == 0 {
		return fmt.Errorf("%s reads no settings adopt can find: none in app.env, .env, a compose file, .env.example or a .tfvars file, no kustomization, and none read in its code with process.env, os.environ, os.getenv or os.Getenv", dir)
	}
	named := unread
	if len(named) > 5 {
		named = append(append([]string{}, unread[:5]...), fmt.Sprintf("%d more", len(unread)-5))
	}
	which, them := "it", "it"
	if len(unread) > 1 {
		which, them = "the one the app reads", "them"
	}
	return fmt.Errorf("%s reads no settings adopt can find, and it does not read %s. Rename %s to .env and adopt again, or keep %s as %s with: cub mini upload %s --variant live --target none",
		dir, joinAnd(named), which, them, words.Agree(len(unread), "it is", "they are"), dir)
}

// plainName is a file name that can be written as it is.
var plainName = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]*$`)

// unreadEnvFiles are the files at the top of a folder named like settings,
// NAME.env or .env.NAME, that adopt does not read, each written so that no
// name can break the line: one with any other character is quoted.
func unreadEnvFiles(dir string) []string {
	read := map[string]bool{}
	for _, f := range settingFiles {
		read[f] = true
	}
	for _, f := range copyEnvFiles {
		read[f] = true
	}
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		name, lower := e.Name(), strings.ToLower(e.Name())
		if e.IsDir() || read[name] || !(strings.HasSuffix(lower, ".env") || strings.HasPrefix(lower, ".env.")) {
			continue
		}
		if !plainName.MatchString(name) {
			name = strconv.Quote(name)
		}
		out = append(out, name)
	}
	return out
}

// joinAnd writes a list as a sentence does: a, b and c.
func joinAnd(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// keepOwn sets values in a Space as its own, so that a later version of what
// it is made from does not replace them. A value the Space holds already, such
// as the pattern's default, is a change of nothing, which protects nothing:
// each is protected by name too, which changes no value, as a starter keeps a
// person's value equal to its default.
func keepOwn(c cubclient.Client, space string, values map[string]string, why string) error {
	for _, k := range sortedKeys(values) {
		if _, err := c.Run("function", "set", "--space", space, "--toolchain", "AppConfig/Env", "--protect", "--unit", "app",
			"--change-desc", why, "--", "set-string-path", "*", k, values[k]); err != nil {
			return fmt.Errorf("could not keep %s as %s's own: %v", k, space, hubError(err))
		}
		if _, err := c.Run("unit", "set-protection", "app", "--space", space, "--protect", "NoSchema:app:"+k); err != nil {
			return fmt.Errorf("could not keep %s as %s's own: %v", k, space, hubError(err))
		}
	}
	return nil
}

// adoptLineWithout is the adopt line as it was given, without one flag.
func adoptLineWithout(args []string, flag string) string {
	line := []string{"cub", "mini", "adopt"}
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			continue
		}
		line = append(line, shellWord(a))
	}
	return strings.Join(line, " ")
}

// shellWord is a word as a shell takes it: as it is when it is plain, and in
// single quotes otherwise.
func shellWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:=@,+%~") == "" {
		return s
	}
	return shellQuote(s)
}
