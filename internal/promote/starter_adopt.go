package promote

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// startersSetting names a folder of starter manifests, or says "on". Unset
// or empty, and with no Space starters in the hub, adopt finds no starter
// and does what it did before starters existed.
const startersSetting = "CUB_MINI_STARTERS"

// startersOnValue is the setting's value that brings the package's own starters
// into the hub, and uses the hub's, with no folder.
const startersOnValue = "on"

// packageStarters is where the package's own starters and add-ons are, as
// a variable so that a test can name another.
var packageStarters = func() string {
	exe, err := os.Executable()
	if err == nil {
		// The program is reached through the plugin's link to the package.
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(filepath.Dir(exe)), "starters")
}

// starterInputs are adopt's flags for what a starter may look for besides
// the folder: a cluster's Git source, or a provider's marked stand-in.
type starterInputs struct {
	kube, source, provider, plan, cluster *string
	live                                  *bool
}

func starterFlags(flags *flag.FlagSet) starterInputs {
	return starterInputs{
		kube:     flags.String("kube-context", "", "with "+startersSetting+": the cluster where a starter looks for the app's Git source (experiment)"),
		source:   flags.String("source", "", "with "+startersSetting+": the Argo CD Application or Flux Kustomization that deploys the app (experiment)"),
		provider: flags.String("provider-root", "", "with "+startersSetting+": the marked provider stand-in a starter looks for (experiment)"),
		live:     flags.Bool("live", false, "select live delivery for a linked provider"),
		plan:     flags.String("gitops-plan", "", "preview one target from cub argo plan or cub flux plan JSON"),
		cluster:  flags.String("plan-cluster", "", "select the cluster name as written in --gitops-plan"),
	}
}

// starterUse is the starter adopt uses for one app. done is set when the
// app was connected with a starter already: adopt then has nothing more
// to do.
type starterUse struct {
	plan *starter.Plan
	done bool
}

// findStarter runs each starter's presence tests and plans, before adopt
// writes anything. With starters off it does nothing at all.
func findStarter(cub, dir, name string, in starterInputs, files appFiles, pattern string, ownOnly, dry bool) (*starterUse, error) {
	setting := os.Getenv(startersSetting)
	c, hubErr := hubClient(cub)
	// Starters are off unless a person turned them on: by naming a folder
	// or "on", or by having the hub keep them, which is the Space starters.
	off := setting == "" && (hubErr != nil || !starter.KeepsStarters(c))
	if *in.live {
		if off {
			return nil, fmt.Errorf("--live needs starters enabled")
		}
		for _, option := range []struct{ flag, value string }{
			{"--provider-root", *in.provider}, {"--kube-context", *in.kube},
			{"--gitops-plan", *in.plan}, {"--source", *in.source},
		} {
			if option.value != "" {
				return nil, fmt.Errorf("--live cannot be used with %s", option.flag)
			}
		}
	}
	if *in.cluster != "" && *in.plan == "" {
		return nil, fmt.Errorf("--plan-cluster needs --gitops-plan")
	}
	if *in.plan != "" && (!dry || off) {
		return nil, fmt.Errorf("--gitops-plan needs --dry-run and %s", startersSetting)
	}
	if off {
		if *in.kube != "" || *in.source != "" || *in.provider != "" {
			return nil, fmt.Errorf("--kube-context, --source and --provider-root are for starters, which are off: set %s to %q to bring the package's starters into your hub, or to a folder of starter manifests", startersSetting, startersOnValue)
		}
		return nil, nil
	}
	var planned plannedSource
	if *in.plan != "" {
		var err error
		planned, err = readGitOpsPlan(*in.plan, *in.source, *in.cluster, os.Stdout)
		if err != nil {
			return nil, err
		}
		if *in.kube == "" {
			fmt.Println("Set --kube-context to check this source on a cluster.")
			return &starterUse{done: true}, nil
		}
		*in.source = planned.source
	}
	// A folder is an import path: its starters are used where the hub
	// holds none. "on" and an empty setting read the hub; the package's own
	// starters stand in for a name the hub holds no version of, until the
	// owner approves the ones brought in.
	folder, fromPackage := setting, false
	if setting == "" || setting == startersOnValue {
		folder, fromPackage = packageStarters(), true
	}
	var manifests []*starter.Manifest
	if setting != "" || folder != "" {
		var err error
		if manifests, err = starter.LoadDir(folder); err != nil && setting != "" {
			return nil, err
		}
	}
	if hubErr == nil && setting == startersOnValue && !dry {
		seeded, err := starter.SeedHub(c, manifests)
		if err != nil {
			return nil, err
		}
		if seeded != nil {
			fmt.Printf("Starter: your hub keeps no starters, so the package's %d (%s) are now in it, as version 1, waiting for your approval: the Component %s, whose approved Variant is the Space %s. Until you approve them, adopt uses the package's files. Read them with cub unit list --space %s, and approve them, which is for the person to do, not an agent, with:\n  %s\n", len(seeded.Names), strings.Join(seeded.Names, ", "), starter.StarterComponent, starter.ApprovedSpace, starter.ApprovedSpace, seeded.Approve)
		}
	}
	// The hub's starters come first: a version kept there, approved by
	// the person its rule names, is the starter, and a file of the same
	// name is used only where the hub holds none.
	if hubErr == nil {
		var err error
		manifests, err = startersFromHub(c, manifests, fromPackage, !dry)
		if err != nil {
			return nil, err
		}
		// A starter kept in the hub names its add-ons, which are here.
		if err := starter.ResolveAddons(manifests, folder); err != nil {
			return nil, err
		}
	}
	inputs := starter.Inputs{
		Dir: dir, KubeContext: *in.kube, Source: *in.source, ProviderRoot: *in.provider,
		GitOpsController: planned.controller, GitOpsPath: planned.path,
		Live: *in.live,
	}
	if hubErr == nil {
		inputs.Where = whereOnHub(c)
	}
	if dry {
		printFacts(manifests, dir)
	}
	matches := starter.Detect(manifests, inputs)
	if dry && hubErr == nil && usesWhere(manifests) {
		fmt.Printf("Asking the hub made one temporary Unit in %s and deleted it. Nothing of the app was written.\n", factsSpace)
	}

	already, err := starter.AnnotationsIn(dir)
	if err != nil {
		return nil, err
	}
	for _, f := range files.base {
		if !f.NoValue {
			already.Add(f.Key, starter.Left{Value: f.Value, By: "you, in " + f.From})
		}
	}
	for _, copy := range []string{"staging", "live"} {
		if f, ok := files.own[copy]; ok {
			for k, v := range f.Values {
				already.Add(k, starter.Left{Value: v, By: "you, in " + f.File, Copy: copy})
			}
		}
	}
	if c, err := hubClient(cub); err == nil {
		for _, m := range matches {
			if m.Matched {
				if hub, ok := starter.HubDefaults(c, m.Starter); ok {
					changed := starter.HubChanged(m.Starter, hub)
					if m.Starter.Hub != nil {
						// A value the hub's Unit holds from the starter's
						// earlier version is the starter's own, which the
						// accepted version replaces once; only what someone
						// else set there is left alone.
						t, err := starter.CatchUp(c, m.Starter, starter.Upstream(m.Starter), true)
						if err != nil {
							return nil, err
						}
						changed = starter.Already{}
						for _, l := range t.Left {
							changed.Add(l.Key, l)
						}
					}
					for k, ls := range changed {
						for _, l := range ls {
							already.Add(k, l)
						}
					}
				}
			}
		}
	}
	plan, err := starter.Make(matches, already)
	if dry {
		// Before anything is written: every starter considered, and why.
		var chosen *starter.Manifest
		if plan != nil {
			chosen = plan.Starter
		}
		starter.WriteConsidered(os.Stdout, starter.Consider(matches, chosen))
	}
	if err != nil {
		return nil, err
	}
	if *in.live && (plan == nil || plan.Starter.ProviderAddon() == nil) {
		starter.NoMatch(matches, os.Stdout)
		return nil, fmt.Errorf("no live provider starter matched the linked app")
	}
	if plan == nil {
		starter.NoMatch(matches, os.Stdout)
		if planned.controller != "" {
			return nil, fmt.Errorf("no %s starter matched the selected GitOps source on %s", planned.controller, *in.kube)
		}
		return nil, nil
	}
	if planned.controller != "" && plan.Starter.LooksFor.GitOps != planned.controller {
		return nil, fmt.Errorf("no %s starter matched the selected GitOps source on %s", planned.controller, *in.kube)
	}
	filesOnly := plan.Starter.LooksFor.Provider == "" && plan.Starter.LooksFor.GitOps == ""
	if filesOnly && (pattern != "" || ownOnly) {
		// The person named what the app starts from, so the starter that
		// found only its files is not used.
		fmt.Printf("Starter: %s fits, but is not used: %s starts from what you named instead.\n", plan.Starter.Starter, name)
		return nil, nil
	}
	if pattern != "" {
		return nil, fmt.Errorf("the starter %s is what %s is made from: leave out --pattern", plan.Starter.Starter, name)
	}
	if c, err := hubClient(cub); err == nil {
		if named, version, ok := starter.Connected(c, name); ok {
			return connectAgain(c, plan, name, named, version, dry, false)
		}
	}
	plan.Report(name, os.Stdout)
	if dry {
		starter.WriteReference(os.Stdout, plan.Starter.Starter, plan.Starter.Owns, plan.Starter.Reference())
	}
	return &starterUse{plan: plan}, nil
}

// connectAgain is adopt on an app a starter connected already. With the
// same version it writes nothing. With a newer one it adds only what the
// hub does not hold: a default the starter's Unit lacks, or an annotation
// no resource carries. It changes no value anyone set, the starter's own
// earlier values included, so nothing is rendered again. carrying is set
// when the command that called it takes the version on to the apps itself,
// so the commands that would do that are not handed to the person.
func connectAgain(c cubclient.Client, plan *starter.Plan, app, named string, version int, dry, carrying bool) (*starterUse, error) {
	m := plan.Starter
	done := &starterUse{plan: plan, done: true}
	switch {
	case named != m.Starter:
		return nil, fmt.Errorf("%s was connected with the starter %s, and %s fits it now; one app takes one starter, so nothing was written", app, named, m.Starter)
	case plan.Under != nil:
		if err := connectAgainUnder(c, plan, app, dry, carrying); err != nil {
			return nil, err
		}
		if m.Version <= version {
			return done, nil
		}
	case m.Version <= version:
		fmt.Printf("Starter: %s was connected with %s, version %d, already; connecting it again writes nothing.\n", app, named, version)
		return done, nil
	}
	if m.Hub != nil {
		fmt.Printf("Starter: %s, version %d, is newer than version %d, which %s was connected with. It writes once, in %s, what version %d changes where the Unit still holds the starter's earlier value, and changes no value anyone else set.\n", m.Starter, m.Version, version, app, starter.Upstream(m), m.Version)
	} else {
		fmt.Printf("Starter: %s, version %d, is newer than version %d, which %s was connected with. It adds only what the hub does not hold, and changes no value anyone set, its own earlier ones included.\n", m.Starter, m.Version, version, app)
	}
	if m.Hub != nil {
		for _, e := range m.Hub.Earlier {
			if e.Version == version && e.Wires != m.Wires {
				// A change to the plan is never applied by itself: the
				// approval gate, keys and delivery stay as they are until
				// the owner changes them.
				fmt.Printf("  Version %d changes the delivery plan, from %s to %s. It is not applied: what the hub enforces for %s stays as it is, and cub mini receipts %s --setup shows each part that now differs.\n", m.Version, wiresText(e.Wires), wiresText(m.Wires), app, app)
			}
		}
	}
	if dry {
		fmt.Printf("  With --dry-run nothing was written.\n")
		return done, nil
	}
	if plan.Annotations {
		set, left, err := starter.SetAnnotations(c, plan, app)
		if err != nil {
			return nil, err
		}
		for _, d := range set {
			fmt.Printf("  Starter set %s=%s on %s-base and %s-staging; live takes it when you approve.\n", d.Key, d.Value, app, app)
		}
		for _, l := range left {
			fmt.Printf("  Starter left %s alone: %s already has it as %s.\n", l.Key, strings.TrimPrefix(l.By, "a resource in "), l.Value)
		}
	} else {
		if err := catchUp(c, m, dry); err != nil {
			return nil, err
		}
		before, _ := starter.HubDefaults(c, m)
		after, err := starter.EnsureDefaults(c, m)
		if err != nil {
			return nil, err
		}
		added := 0
		for _, d := range m.Defaults {
			if _, had := before[d.Key]; !had && after[d.Key] == d.Value {
				fmt.Printf("  Starter added %s=%s to %s: %s\n", d.Key, d.Value, starter.Upstream(m), d.Reason)
				added++
			}
		}
		if carrying {
			fmt.Printf("  %s now holds version %d.\n", starter.Upstream(m), m.Version)
		} else if m.Hub != nil {
			fmt.Printf("  %s now holds version %d. %s takes it by cub mini upgrade %s --change-desc WHY, which keeps every value set by a person; staging then by cub mini promote %s-staging, and live by a change order you approve.\n", starter.Upstream(m), m.Version, app, starter.Upstream(m), app)
		} else if added == 0 {
			fmt.Printf("  %s holds every default of version %d already; nothing was added.\n", starter.Upstream(m), m.Version)
		} else {
			fmt.Printf("  %s takes them by cub mini upgrade %s --change-desc WHY, which keeps every value set by a person.\n", app, starter.Upstream(m))
		}
	}
	record := append([]string{"component", "update", "--patch", app, "--annotation", fmt.Sprintf("%s=%s@%d", starter.StarterAnnotation, m.Starter, m.Version)}, starter.SourceArgs(m)...)
	if o := plan.OrderText(); o != "" && !starter.Planted("order-not-recorded") {
		// The order names the top starter's version too, which is this one.
		record = append(record, "--annotation", starter.OrderAnnotation+"="+o)
	}
	if _, err := c.Run(record...); err != nil {
		return nil, fmt.Errorf("could not record version %d of the starter on %s: %w", m.Version, app, err)
	}
	return done, nil
}

// rules is what the app's Spaces read. The web pattern's rules are about
// the web starter's settings, so they hold for an app made from the web
// starter's Unit, by itself or beneath another starter. An app another
// starter made does not have those settings: it would break the rules, and
// adopt would open no order for production, so the person's own values
// would never reach it. It reads the one rule that holds for any settings.
func (u *starterUse) rules(ownValues bool) string {
	if u == nil || ownValues || starter.Planted("web-rules-everywhere") {
		return rulesFor(ownValues)
	}
	for p := u.plan; p != nil; p = p.Under {
		if starter.Upstream(p.Starter) == patternSpace+"/"+patternUnit {
			return rulesFor(false)
		}
	}
	return rulesFor(true)
}

// provider says whether the app's settings were read from a running
// provider: live starts from what that provider holds now.
func (u *starterUse) provider() bool { return u.plan.Starter.LooksFor.Provider != "" }

// defaults is what a settings app is made from: the starter's Unit of
// defaults, made or completed in the hub first, without --dry-run. The web
// starter's Unit is adopt's own pattern, which adopt has just read or made.
func (u *starterUse) defaults(c cubclient.Client, dry bool, pattern map[string]string, upstream string) (map[string]string, string, error) {
	m := u.plan.Starter
	if starter.Upstream(m) == upstream {
		if dry {
			return pattern, upstream, nil
		}
		if m.Hub == nil {
			// adopt's own pattern holds version 1's defaults; a newer file
			// adds what the pattern lacks, and changes nothing it holds.
			for _, d := range m.Defaults {
				if _, held := pattern[d.Key]; !held {
					values, err := starter.EnsureDefaults(c, m)
					return values, upstream, err
				}
			}
			return pattern, upstream, nil
		}
		if err := catchUp(c, m, dry); err != nil {
			return nil, "", err
		}
		hub, _ := starter.HubDefaults(c, m)
		return hub, upstream, nil
	}
	if m.Hub != nil && !dry {
		if _, ok := starter.HubDefaults(c, m); ok {
			if err := catchUp(c, m, dry); err != nil {
				return nil, "", err
			}
		}
	}
	under := ""
	if u.plan.Under != nil {
		// The starter this one is after: its Unit first, which this one's
		// follows. The web starter's is adopt's own pattern, made already.
		b := u.plan.Under.Starter
		under = starter.Upstream(b)
		if !dry && under != upstream {
			if _, err := starter.EnsureDefaults(c, b); err != nil {
				return nil, "", err
			}
		}
		if !dry && b.Hub != nil {
			if err := catchUp(c, b, dry); err != nil {
				return nil, "", err
			}
		}
	}
	if dry {
		if hub, ok := starter.HubDefaults(c, m); ok {
			return hub, starter.Upstream(m), nil
		}
		values := map[string]string{}
		if u.plan.Under != nil {
			if under == upstream {
				for k, v := range pattern {
					values[k] = v
				}
			}
			for _, d := range u.plan.Under.Starter.Defaults {
				if _, ok := values[d.Key]; !ok {
					values[d.Key] = d.Value
				}
			}
		}
		for _, d := range m.Defaults {
			values[d.Key] = d.Value
		}
		return values, starter.Upstream(m), nil
	}
	values, err := starter.EnsureDefaultsOn(c, m, under)
	return values, starter.Upstream(m), err
}

// keepPersons keeps, as the copy's own, each of the starter's keys the
// person set in the app's files. Adopt keeps a value that differs from
// the starter's already; one set equal to the starter's default writes no
// change, so the hub would credit it to the starter and a later version
// could change it. A person's value, however equal, is the person's: it
// is protected, which changes no value.
func (u *starterUse) keepPersons(c cubclient.Client, app string) error {
	// The starter beneath, in an order, backed off from the person's
	// values too; its keys are the app's as much as the top one's.
	defaults := map[string]string{}
	left := u.plan.LeftAlone
	for p := u.plan; p != nil; p = p.Under {
		for _, d := range p.Starter.Defaults {
			defaults[d.Key] = d.Value
		}
		if p != u.plan && !starter.Planted("beneath-not-kept") {
			left = append(append([]starter.Left{}, left...), p.LeftAlone...)
		}
	}
	for _, l := range left {
		file, mine := strings.CutPrefix(l.By, "you, in ")
		// A value that differs from the default adopt has kept already.
		if !mine || defaults[l.Key] != l.Value || secretSetting(l.Key, l.Value) || starter.Planted("equal-follows") {
			continue
		}
		copy := firstOf(l.Copy, "base")
		if _, err := c.Run("unit", "set-protection", "app", "--space", app+"-"+copy, "--protect", "NoSchema:app:"+l.Key); err != nil {
			return fmt.Errorf("could not keep %s as %s-%s's own: %v", l.Key, app, copy, hubError(err))
		}
		fmt.Printf("  Starter kept %s=%s as yours in %s-%s: you set it in %s, equal to its default, and a value a person set stays theirs.\n", l.Key, l.Value, app, copy, file)
	}
	return nil
}

// wire sets a manifest app's annotations and connects what the starter
// wires, once adopt has made the app.
func (u *starterUse) wire(cub, name string) error {
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	left, err := u.applyDefaults(c, name)
	if err != nil {
		return err
	}
	return u.openOrder(c, name, left)
}

func (u *starterUse) applyDefaults(c cubclient.Client, name string) ([]starter.Left, error) {
	// What the starter beneath left alone is kept with the app too, so
	// that the setup report credits each value it backed off from to
	// whoever set it.
	left := append([]starter.Left{}, u.plan.LeftAlone...)
	if u.plan.Under != nil && !starter.Planted("beneath-left-unkept") {
		left = append(left, u.plan.Under.LeftAlone...)
	}
	if u.plan.Annotations {
		set, inHub, err := starter.SetAnnotations(c, u.plan, name)
		if err != nil {
			return nil, err
		}
		for _, d := range set {
			fmt.Printf("  Starter set %s=%s on %s-base and %s-staging; live takes it when you approve.\n", d.Key, d.Value, name, name)
		}
		for _, l := range inHub {
			fmt.Printf("  Starter left %s alone: %s already has it as %s.\n", l.Key, strings.TrimPrefix(l.By, "a resource in "), l.Value)
		}
		left = append(left, inHub...)
	} else if err := u.keepPersons(c, name); err != nil {
		return nil, err
	}
	return left, nil
}

func (u *starterUse) openOrder(c cubclient.Client, name string, left []starter.Left) error {
	done, err := starter.Wire(c, u.plan, name, starter.ConnectNote, left)
	for _, d := range done {
		fmt.Printf("  Starter wired %s.\n", d)
	}
	return err
}

func (u *starterUse) attachCluster(c cubclient.Client, name, attach, kube string) error {
	err := attachWithoutPassword(c, kubeIn(kube), attach, u.plan.Starter.Wires.Delivery.Controller, os.Stdout)
	if err != nil {
		return fmt.Errorf("%s was adopted but %s could not be attached: %w", name, kube, hubError(err))
	}
	return nil
}

// completeGitOps follows a successful read-back of the copies and a native
// production gate. A newly signed-in owner can use the same current token for
// independent hub operations. Join those before writing local cub contexts
// or opening the order that can move delivery.
func (u *starterUse) completeGitOps(c cubclient.Client, name, agent, dir, attach, kube string, cold bool, prepareAgent func(string, string, string, func() error) error) error {
	finishAgent := func(beforeSignIn func() error) error {
		if _, err := wayFor(c, name+"-staging"); err != nil {
			return err
		}
		if err := prepareAgent(name, agent, dir, beforeSignIn); err != nil {
			return fmt.Errorf("%s was adopted but its agent was not prepared: %w", name, hubError(err))
		}
		return nil
	}
	// The native attachment names its account argo-NAME. Keep the original
	// ordering for names that may refer to the same account or requests Space.
	if !cold || attach == RequestsSpace(name) || agent == "argo-"+attach {
		if attach != "" {
			if err := u.attachCluster(c, name, attach, kube); err != nil {
				return err
			}
		}
		if err := finishAgent(nil); err != nil {
			return err
		}
		left, err := u.applyDefaults(c, name)
		if err != nil {
			return err
		}
		return u.openOrder(c, name, left)
	}
	attached := make(chan error, 1)
	go func() {
		if attach == "" {
			attached <- nil
			return
		}
		attached <- u.attachCluster(c, name, attach, kube)
	}()
	type defaults struct {
		left []starter.Left
		err  error
	}
	applied := make(chan defaults, 1)
	go func() {
		left, err := u.applyDefaults(c, name)
		applied <- defaults{left, err}
	}()
	join := sync.OnceValues(func() ([]starter.Left, error) {
		d := <-applied
		return d.left, errors.Join(d.err, <-attached)
	})
	agentErr := finishAgent(func() error {
		_, err := join()
		return err
	})
	left, err := join()
	if err != nil {
		return err
	}
	if agentErr != nil {
		return agentErr
	}
	return u.openOrder(c, name, left)
}

func printCutover(name, dir, kube string) {
	fmt.Printf("Review and approve the cutover in your terminal:\n  cub mini deploy-from-hub %s --variant live --repo %s --kube-context %s --change-order %s-live/connect --approve\n",
		name, shellQuote(dir), shellQuote(kube), name)
}

// startersFromHub is the starters adopt chooses from once the hub has been
// read: the hub's accepted versions, then the folder's files for names the
// hub does not hold. What a person should know is said first.
func startersFromHub(c cubclient.Client, files []*starter.Manifest, fromPackage, migrate bool) ([]*starter.Manifest, error) {
	state, err := starter.ReadHub(c)
	if err != nil {
		// No hub to read, as for a dry run before one is started: the
		// files are all there is.
		return files, nil
	}
	hub, notes, err := state.Accepted()
	for _, n := range notes {
		fmt.Printf("Starter: %s.\n", n)
	}
	if err != nil {
		return nil, err
	}
	if migrate && len(hub) > 0 && hub[0].Hub != nil && hub[0].Hub.SpaceName() == starter.HubSpace {
		moved, merr := starter.MigrateHub(c, hub)
		if merr != nil {
			fmt.Printf("Starter: %v.\n", merr)
		} else if moved != nil {
			fmt.Printf("Starter: your hub kept its starters (%s) as Units of the Space %s. They are now also made as the Component %s, whose approved Variant is the Space %s, waiting for your approval. Until you approve them, the versions are read from %s as before. Approve them with:\n  %s\n", strings.Join(moved.Names, ", "), starter.HubSpace, starter.StarterComponent, starter.ApprovedSpace, starter.HubSpace, moved.Approve)
		}
	}
	combine := starter.Combine
	if fromPackage {
		combine = starter.CombinePackage
	}
	all, notes, err := combine(hub, files)
	for _, n := range notes {
		fmt.Printf("Starter: %s.\n", n)
	}
	return all, err
}

// catchUp writes, once, what an accepted version of a starter the hub
// keeps changes in its Unit of defaults, and says what it wrote and left.
func catchUp(c cubclient.Client, m *starter.Manifest, dry bool) error {
	t, err := starter.CatchUp(c, m, starter.Upstream(m), dry)
	if err != nil {
		return err
	}
	verb := "wrote"
	if dry {
		verb = "would write"
	}
	for _, d := range t.Wrote {
		fmt.Printf("  Starter %s, version %d, %s %s=%s in %s (it held version %d): %s\n", m.Starter, m.Version, verb, d.Key, d.Value, starter.Upstream(m), t.From, d.Reason)
	}
	for _, l := range t.Left {
		fmt.Printf("  Starter %s, version %d, left %s alone in %s: someone in the hub set it to %s, so it stays theirs.\n", m.Starter, m.Version, l.Key, starter.Upstream(m), l.Value)
	}
	return nil
}

func wiresText(w starter.Wires) string {
	parts := []string{"approval " + w.Approval}
	if w.Reader != "" {
		parts = append(parts, "reader "+w.Reader)
	}
	switch d := w.Delivery; {
	case d.Controller != "":
		parts = append(parts, "controller "+d.Controller)
	case d.Addon != "":
		parts = append(parts, "add-on "+d.Addon+" to "+d.Target)
	}
	return strings.Join(parts, ", ")
}

// connectAgainUnder is connecting again an app two starters connected: the
// starter beneath, at a newer version, is written once in its own Unit, as
// the top one would be, and reaches the app through the Unit that follows
// it; the top starter's values are not touched.
func connectAgainUnder(c cubclient.Client, plan *starter.Plan, app string, dry, carrying bool) error {
	b, top := plan.Under.Starter, plan.Starter
	held := starter.ConnectedOrder(c, app)
	was, known := held[b.Starter]
	if known && b.Version <= was {
		fmt.Printf("Starter: %s was connected with %s, version %d, beneath %s, already; it writes nothing for %s.\n", app, b.Starter, was, top.Starter, b.Starter)
		return nil
	}
	fmt.Printf("Starter: %s, version %d, beneath %s, is newer than the version %s was connected with. It writes once, in %s, and changes nothing %s set.\n", b.Starter, b.Version, top.Starter, app, starter.Upstream(b), top.Starter)
	if dry {
		fmt.Printf("  With --dry-run nothing was written.\n")
		return nil
	}
	if b.Hub != nil {
		if err := catchUp(c, b, dry); err != nil {
			return err
		}
	}
	if _, err := starter.EnsureDefaults(c, b); err != nil {
		return err
	}
	if _, err := c.Run("component", "update", "--patch", app, "--annotation", starter.OrderAnnotation+"="+plan.OrderText()); err != nil {
		return fmt.Errorf("could not record the order on %s: %w", app, err)
	}
	if !carrying {
		fmt.Printf("  %s takes it by cub mini upgrade %s, which %s follows, then cub mini upgrade %s; each keeps what %s and a person set.\n", app, starter.Upstream(b), starter.Upstream(top), starter.Upstream(top), top.Starter)
	}
	return nil
}
