package promote

import (
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Upgrade is cub mini upgrade: every app made from a pattern takes the
// pattern's next version, and keeps what it set itself. The hub's own upgrade
// keeps a value an app holds as its own only when it was set to be kept, as
// cub mini set keeps it. A value set any other way, such as by cub unit update,
// the pattern's next version writes over, and nothing says so. So, first, each
// value an app holds differently from the version it last took is kept as its
// own; then every app is upgraded in one command; then each is read again, and
// a change of the pattern's that did not reach an app it should have is named.
func Upgrade(cub string, args []string) error {
	flags := words.NewFlags("upgrade")
	reason := flags.String("change-desc", "", "why the pattern changed; recorded with each app's upgrade (required for SPACE/UNIT)")
	dry := flags.Bool("dry-run", false, "say what each app would keep as its own, and change nothing")
	fleet := flags.Bool("fleet", false, "after the bases take it, take it into every app's staging at once and ask for each app's production, each behind its own approval")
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
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if len(pos) == 1 && !strings.Contains(pos[0], "/") {
		if config == "" || context == "" {
			return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
		}
		c := cubclient.Client{Cub: cub, Config: config, Context: context}
		if exists, _, err := componentSpaces(c, pos[0]); err == nil && exists {
			return upgradeFromStarter(c, pos[0], strings.TrimSpace(*reason), *dry)
		}
		return fmt.Errorf("there is no app named %s here; say which app, cub mini upgrade APP, or which pattern, cub mini upgrade SPACE/UNIT --change-desc WHY", pos[0])
	}
	if len(pos) != 1 || !strings.Contains(pos[0], "/") {
		return fmt.Errorf("say which pattern: cub mini upgrade SPACE/UNIT --change-desc WHY")
	}
	if strings.TrimSpace(*reason) == "" && !*dry {
		return fmt.Errorf("say why the pattern changed: --change-desc \"...\"")
	}
	if config == "" || context == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	_, err := upgradePattern(c, pos[0], strings.TrimSpace(*reason), *dry, *fleet, carry{})
	return err
}

// upgraded is what an upgrade with --fleet carried: the apps whose staging
// took it, and those whose production now waits on a change order.
type upgraded struct {
	staged []string
	asked  []waits
}

// waits is a change order made for a copy, which waits for its owner.
type waits struct{ space, order string }

// carry is how another command uses an upgrade to carry a change on.
type carry struct {
	// on is set when that command says what happens to the pattern's own
	// copies, so they are not named here as left to promotion.
	on bool
	// leave is the base Spaces of apps the person may not change: they are
	// left out, for their owners to take.
	leave map[string]bool
}

// upgradePattern is cub mini upgrade SPACE/UNIT.
func upgradePattern(c cubclient.Client, target, reason string, dry, fleet bool, how carry) (upgraded, error) {
	carrying := how.on
	var done upgraded
	pos := []string{target}
	patternSpace, patternUnit, _ := strings.Cut(target, "/")
	pu, err := rows(c, "unit", "list", "--space", patternSpace, "--where", "Slug = '"+patternUnit+"'")
	if err != nil || len(pu) != 1 {
		return done, fmt.Errorf("%s has no Unit %s", patternSpace, patternUnit)
	}
	p := object(pu[0], "Unit")
	id, head := cubclient.String(p, "UnitID"), int(number(p, "HeadRevisionNum"))
	slugs, components := map[string]string{}, map[string]string{}
	patternComponent := ""
	if found, err := rows(c, "space", "list"); err == nil {
		for _, r := range found {
			sp := object(r, "Space")
			slugs[cubclient.String(sp, "SpaceID")] = cubclient.String(sp, "Slug")
			components[cubclient.String(sp, "SpaceID")] = cubclient.String(sp, "ComponentID")
			if cubclient.String(sp, "Slug") == patternSpace {
				patternComponent = cubclient.String(sp, "ComponentID")
			}
		}
	}
	apps, err := rows(c, "unit", "list", "--space", "*", "--where", "UpstreamUnitID = '"+id+"'")
	if err != nil {
		return done, err
	}
	if len(apps) == 0 {
		if !carrying {
			fmt.Printf("Nothing follows %s.\n", pos[0])
		}
		return done, nil
	}
	patternAt := map[int]map[string]string{}
	pattern := func(rev int) map[string]string {
		if m, ok := patternAt[rev]; ok {
			return m
		}
		out, _ := c.Run("revision", "data", patternUnit, strconv.Itoa(rev), "--space", patternSpace)
		m, _ := journal.Flat(patternUnit+".env", out)
		patternAt[rev] = m
		return m
	}
	var list []upgradeApp
	var protecting, skipped, skip, copies []string
	// Whether starters are on is read once: with the setting unset it asks
	// the hub, and the loop below would ask it for every key of every app.
	starters := startersOn(c)
	for _, r := range apps {
		u := object(r, "Unit")
		if how.leave[slugs[cubclient.String(u, "SpaceID")]] {
			skip = append(skip, cubclient.String(u, "UnitID"))
			continue
		}
		// When the pattern is itself an app, its own staging and live follow it
		// too. They take its change by promotion, live only once approved, and
		// never by an upgrade, which would write past that approval.
		if patternComponent != "" && components[cubclient.String(u, "SpaceID")] == patternComponent {
			copies = append(copies, slugs[cubclient.String(u, "SpaceID")])
			skip = append(skip, cubclient.String(u, "UnitID"))
			continue
		}
		a := upgradeApp{space: slugs[cubclient.String(u, "SpaceID")], unit: cubclient.String(u, "Slug"), took: int(number(u, "UpstreamRevisionNum"))}
		a.file = settingsFileFor(a.unit, cubclient.String(u, "ToolchainType"))
		if a.file == "" || a.space == "" {
			list = append(list, a)
			continue
		}
		now, err := c.Run("unit", "data", "--space", a.space, a.unit)
		if err != nil {
			return done, fmt.Errorf("%s/%s could not be read: %w", a.space, a.unit, hubError(err))
		}
		mine, _ := journal.Flat(a.file, now)
		was := pattern(a.took)
		// The resource is named by the configuration it holds, or NoName when
		// it names none, as a Unit cloned from the pattern does.
		name := "NoName"
		for _, l := range strings.Split(string(now), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "configHub.configName="); ok && v != "" {
				name = v
			}
		}
		protected := protectedKeys(c, a.space, a.unit)
		latest := pattern(head)
		var spec []string
		for k, v := range mine {
			if strings.HasPrefix(k, "configHub.") || protected[k] {
				continue
			}
			pv, had := was[k]
			_, adds := latest[k]
			// Its own: a value it holds differently from the version it took,
			// or a key it has that the pattern did not, and now adds.
			// With starters on, a value the app holds equal to the
			// pattern's latest is not taken as its own: it would take the
			// same value, and a person who gave their value to the starter
			// took its protection off so that the app follows the starter
			// from then on.
			if starters && latest[k] == v && adds {
				continue
			}
			if (had && pv != v) || (!had && adds) {
				a.kept = append(a.kept, k)
				spec = append(spec, "--protect", "NoSchema:"+name+":"+k)
			}
		}
		sort.Strings(a.kept)
		if len(spec) > 0 && !dry {
			if _, err := c.Run(append([]string{"unit", "set-protection", a.unit, "--space", a.space}, spec...)...); err != nil {
				// Left out of the upgrade, rather than have the pattern write
				// over what it set itself.
				skipped = append(skipped, fmt.Sprintf("%s: its own %s could not be kept: %s", a.space, strings.Join(a.kept, ", "), firstLine(hubError(err).Error())))
				skip = append(skip, cubclient.String(u, "UnitID"))
				continue
			}
		}
		if len(a.kept) > 0 {
			protecting = append(protecting, fmt.Sprintf("%s: %s", a.space, strings.Join(a.kept, ", ")))
		}
		list = append(list, a)
	}
	sort.Strings(protecting)
	sort.Strings(copies)
	ownCopies := func() {
		if len(copies) > 0 && !carrying {
			fmt.Printf("Not upgraded: %s, %s's own copies. They take its change by promotion, live only once approved: cub mini promote SPACE.\n", strings.Join(copies, ", "), strings.TrimSuffix(patternSpace, "-base"))
		}
	}
	if len(list) == 0 {
		if !carrying {
			fmt.Printf("Nothing follows %s but its own copies.\n", pos[0])
		}
		ownCopies()
		return done, nil
	}
	if dry {
		defer ownCopies()
		fmt.Printf("%s would take %s's version %d.\n", words.Count(len(list), "app"), pos[0], head)
		if len(protecting) > 0 {
			fmt.Println("Each would keep as its own what it holds differently and nothing kept yet:")
			for _, l := range protecting {
				fmt.Printf("  %s\n", l)
			}
		}
		return done, nil
	}
	where := "UpstreamUnitID = '" + id + "'"
	for _, u := range skip {
		where += " AND UnitID != '" + u + "'"
	}
	if _, err := c.Run("unit", "update", "--patch", "--space", "*", "--where", where, "--upgrade", "--change-desc", reason); err != nil {
		return done, fmt.Errorf("the upgrade: %w", hubError(err))
	}
	// Read each again: what the pattern changed since it last took a version
	// is there now, unless it is the app's own.
	latest := pattern(head)
	var missed []string
	for _, a := range list {
		if a.file == "" {
			continue
		}
		now, err := c.Run("unit", "data", "--space", a.space, a.unit)
		if err != nil {
			continue
		}
		mine, _ := journal.Flat(a.file, now)
		protected := protectedKeys(c, a.space, a.unit)
		var not []string
		for _, v := range journal.Compare(pattern(a.took), latest) {
			if protected[v.Path] || strings.HasPrefix(v.Path, "configHub.") {
				continue
			}
			if v.New != "" && mine[v.Path] != v.New {
				not = append(not, v.Path)
			}
		}
		if len(not) > 0 {
			sort.Strings(not)
			missed = append(missed, fmt.Sprintf("%s: %s", a.space, strings.Join(not, ", ")))
		}
	}
	fmt.Printf("%s took %s's version %d.\n", words.Count(len(list)-len(missed), "app"), pos[0], head)
	ownCopies()
	if len(protecting) > 0 {
		fmt.Println("Kept as their own, which each held differently and nothing had kept:")
		for _, l := range protecting {
			fmt.Printf("  %s\n", l)
		}
	}
	if len(skipped) > 0 {
		sort.Strings(skipped)
		fmt.Println("Not upgraded, so as not to write over what each set itself:")
		for _, l := range skipped {
			fmt.Printf("  %s\n", l)
		}
	}
	if len(missed) > 0 {
		sort.Strings(missed)
		fmt.Println("Did not take what the pattern changed, though nothing keeps it as its own; read each with cub unit data:")
		for _, l := range missed {
			fmt.Printf("  %s\n", l)
		}
	}
	if starters {
		recordStarterTaken(c, list, missed, slugs, components, pos[0])
	}
	if fleet {
		return fleetPromotion(c, list, missed, reason, carrying)
	}
	return done, nil
}

// fleetPromotion carries a version the bases took on through every app as
// one set of changes with ConfigHub's own bulk update and change orders:
// each app's staging takes it at once, and each app's production gets a
// change order of its own, behind that app's own approval. An app whose
// base did not take everything is left out and named.
//
// carrying is set when another command carries the change on and gives the
// approve line for each order itself: then an order that would change
// nothing in an app's production, as for an app that keeps every changed
// value as its own, is given up, so the owner is not asked to approve nothing.
func fleetPromotion(c cubclient.Client, list []upgradeApp, missed []string, reason string, carrying bool) (upgraded, error) {
	var done upgraded
	left := map[string]bool{}
	for _, m := range missed {
		space, _, _ := strings.Cut(m, ":")
		left[space] = true
	}
	var apps, staging []string
	for _, a := range list {
		app, isBase := strings.CutSuffix(a.space, "-base")
		if !isBase || left[a.space] {
			continue
		}
		apps = append(apps, app)
		staging = append(staging, "'"+app+"-staging'")
	}
	sort.Strings(apps)
	sort.Strings(staging)
	if len(apps) == 0 {
		return done, nil
	}
	// What an app's base keeps as its own, its staging keeps too: protection
	// belongs to each Unit, and a merge from the base would otherwise bring
	// the starter's value past it. Only a value staging already holds as the
	// base does is kept that way: one set in the base since staging last took
	// it, such as a teammate's fix, is what staging is to take now, and
	// protecting it would keep staging's older value; and the hub refuses to
	// protect a path a Unit lacks.
	for _, app := range apps {
		keys := protectedKeys(c, app+"-base", "app")
		held, _, heldErr := unitValues(c, app+"-staging", "app")
		base, _, baseErr := unitValues(c, app+"-base", "app")
		var own []string
		for k := range keys {
			if v, ok := held[k]; heldErr == nil && baseErr == nil && (!ok || v != base[k]) {
				continue
			}
			own = append(own, "NoSchema:app:"+k)
		}
		sort.Strings(own)
		if len(own) == 0 {
			continue
		}
		spec := []string{"unit", "set-protection", "app", "--space", app + "-staging"}
		for _, o := range own {
			spec = append(spec, "--protect", o)
		}
		if _, err := c.Run(spec...); err != nil {
			return done, fmt.Errorf("%s's own values could not be kept in its staging: %w", app, hubError(err))
		}
	}
	spaces := strings.Join(staging, ", ")
	if starter.Planted("fleet-live-direct") {
		spaces += ", " + strings.ReplaceAll(strings.Join(staging, ", "), "-staging", "-live")
	}
	if _, err := c.Run("unit", "update", "--patch", "--space", "*", "--where", "Slug = 'app' AND Space.Slug IN ("+spaces+")", "--upgrade", "--change-desc", reason); err != nil {
		return done, fmt.Errorf("staging could not take it: %w", hubError(err))
	}
	done.staged = apps
	fmt.Printf("Staging took it now: %s.\n", strings.Join(apps, ", "))
	order := fmt.Sprintf("fleet-%d", time.Now().Unix())
	var asked []string
	for _, app := range apps {
		if _, err := c.Run("changeorder", "create", "--space", app+"-base", order, "--in-scope-space", app+"-live",
			"--change-workflow", "workflows/"+app+"-live-approval", "--description", reason); err != nil {
			fmt.Printf("  %s's production was not asked for: %v\n", app, firstLine(hubError(err).Error()))
			continue
		}
		if carrying && !changes(c, app+"-live", app+"-base", order) {
			if _, err := c.Run("changeorder", "update", order, "--space", app+"-base", "--aborted-reason", "It changes nothing in "+app+"-live, which keeps its own values"); err == nil {
				fmt.Printf("%s's production keeps its own values, so this changes nothing there; nothing was asked for it.\n", app)
				continue
			}
		}
		asked = append(asked, app+"-base/"+order)
		done.asked = append(done.asked, waits{app + "-live", app + "-base/" + order})
	}
	if len(asked) > 0 && !carrying {
		fmt.Printf("Production waits for each app's own approval: %s. cub mini waiting shows them, with the commands that approve each.\n", strings.Join(asked, ", "))
	}
	return done, nil
}

// recordStarterTaken brings up to date, on each app's Component, the
// version of its starter that the app's base now holds, for apps a
// starter connected and made from the Unit just taken. Without it, an app
// that took a version by upgrade alone would still say the version before.
func recordStarterTaken(c cubclient.Client, list []upgradeApp, missed []string, slugs, components map[string]string, upstream string) {
	not := map[string]bool{}
	for _, m := range missed {
		space, _, _ := strings.Cut(m, ":")
		not[space] = true
	}
	componentOf := map[string]string{}
	for id, slug := range slugs {
		componentOf[slug] = components[id]
	}
	named := map[string]string{}
	if found, err := rows(c, "component", "list"); err == nil {
		for _, r := range found {
			comp := object(r, "Component")
			named[cubclient.String(comp, "ComponentID")] = cubclient.String(comp, "Slug")
		}
	}
	var hub []*starter.Manifest
	if state, err := starter.ReadHub(c); err == nil {
		hub, _, _ = state.Accepted()
	}
	done := map[string]bool{}
	for _, a := range list {
		appName := named[componentOf[a.space]]
		if appName == "" || not[a.space] || done[appName] {
			continue
		}
		done[appName] = true
		said, err := starter.RecordTaken(c, appName, upstream, hub)
		if err != nil {
			fmt.Printf("  %s took it, and its Component still names the version before: %v\n", appName, hubError(err))
		} else if said != "" {
			fmt.Printf("  %s\n", said)
		}
	}
}

// upgradeApp is one Unit an upgrade takes the pattern's version into.
type upgradeApp struct {
	space, unit, file string
	took              int
	kept              []string
}

// startersOn says whether the starters experiment is on: the setting is
// given, or the hub keeps starters.
func startersOn(c cubclient.Client) bool {
	return os.Getenv(startersSetting) != "" || starter.KeepsStarters(c)
}
