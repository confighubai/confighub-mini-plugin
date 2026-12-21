package promote

import (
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

// CopiesDir is the folder, inside the one cub mini copies writes, that holds
// what it wrote, so that --from can tell what was edited since.
const CopiesDir = ".confighub-copies"

// Copies is "cub mini copies APP --to DIR" and "--from DIR". The first writes
// each copy of APP, staging and live and any other, as DIR/COPY/app.env, as the
// hub holds it, or as DIR/COPY/app.tfvars for an app adopted from Terraform
// var files. The second takes what was edited there since: each copy's edit
// becomes that copy's change, staging's and another copy's as its own at once,
// and live's onto the base, behind a change order that waits for an approval.
// A setting the hub changed differently since, a setting taken out, a
// credential, or a copy's folder removed is refused by name, and nothing is
// changed. Every step is an ordinary cub command.
func Copies(cub string, args []string) error {
	flags := words.NewFlags("copies")
	to := flags.String("to", "", "write each copy as DIR/COPY/app.env, or app.tfvars for a Terraform app")
	from := flags.String("from", "", "take what was edited in DIR since it was written")
	reason := flags.String("change-desc", "", "why, recorded with each change; required with --from")
	dry := flags.Bool("dry-run", false, "with --from, say what it would change, and change nothing")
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
	if len(pos) != 1 || (*to == "") == (*from == "") {
		return fmt.Errorf("say which app, and --to DIR or --from DIR: cub mini copies APP --to DIR")
	}
	app := pos[0]
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	copies, err := copiesOf(c, app)
	if err != nil {
		return err
	}
	format := settingsFormat(c, app)
	if format == "kustomize" {
		// An app adopted from a Kustomize repository holds manifests, not
		// settings: each copy is written as what it deploys, and is changed
		// value by value with cub mini set.
		if *to == "" {
			return fmt.Errorf("%s holds manifests, adopted from a Kustomize repository; a copy is changed with cub mini set %s FUNCTION ARG... --variant COPY --change-desc WHY, and an edited manifest is not taken back yet", app, app)
		}
		return writeManifests(c, app, copies, *to)
	}
	if *to != "" {
		return writeCopies(c, app, copies, *to, format)
	}
	if strings.TrimSpace(*reason) == "" && !*dry {
		return fmt.Errorf("say why: --change-desc \"...\"")
	}
	return takeCopies(c, app, copies, *from, strings.TrimSpace(*reason), *dry, format)
}

// settingsFormat is how an app's settings files are written, as adopt noted
// it on the Component: env unless it said otherwise.
func settingsFormat(c cubclient.Client, app string) string {
	if comp, err := c.Object("Component", "component", "get", app); err == nil {
		if f := cubclient.String(object(comp, "Annotations"), formatAnnotation); f != "" {
			return f
		}
	}
	return "env"
}

// copyFile is the file each copy is written as, in the person's own form.
func copyFile(format string) string {
	return "app." + format
}

// settingsText writes settings in the person's form: KEY=VALUE lines, or
// key = value lines with text in quotes for a Terraform var file.
func settingsText(format string, m map[string]string) string {
	if format != "tfvars" {
		return envText(m)
	}
	var b strings.Builder
	for _, k := range sortedKeys(m) {
		v := m[k]
		if !bareTfvars(v) {
			v = strconv.Quote(v)
		}
		b.WriteString(k + " = " + v + "\n")
	}
	return b.String()
}

var tfvarsNumber = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

// bareTfvars says a value is written without quotes in a var file: a number,
// true or false, or a list or map as it came from the file.
func bareTfvars(v string) bool {
	return v == "true" || v == "false" || tfvarsNumber.MatchString(v) || strings.HasPrefix(v, "[") || strings.HasPrefix(v, "{")
}

// readSettings reads a copy's file in the person's form.
func readSettings(path, format string) (map[string]string, bool) {
	if format != "tfvars" {
		return readEnv(path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return journal.Flat(path, b)
}

// copiesOf are the copies of app the hub holds: the Spaces named APP-COPY of
// its Component, other than its base.
func copiesOf(c cubclient.Client, app string) ([]string, error) {
	found, err := rows(c, "space", "list")
	if err != nil {
		return nil, err
	}
	component := ""
	for _, r := range found {
		sp := object(r, "Space")
		if cubclient.String(sp, "Slug") == app+"-base" {
			component = cubclient.String(sp, "ComponentID")
		}
	}
	if component == "" {
		return nil, fmt.Errorf("%s is not an app here: there is no %s-base", app, app)
	}
	var out []string
	for _, r := range found {
		sp := object(r, "Space")
		slug := cubclient.String(sp, "Slug")
		if cubclient.String(sp, "ComponentID") == component && strings.HasPrefix(slug, app+"-") && slug != app+"-base" {
			out = append(out, strings.TrimPrefix(slug, app+"-"))
		}
	}
	sort.Strings(out)
	return out, nil
}

// heldSettings is a copy's settings as the hub holds them, without the hub's
// own lines.
func heldSettings(c cubclient.Client, space string) (map[string]string, error) {
	out, err := c.Run("unit", "data", "--space", space, "app")
	if err != nil {
		return nil, fmt.Errorf("%s/app could not be read: %v", space, hubError(err))
	}
	return envValues(string(out)), nil
}

func envText(m map[string]string) string {
	var b strings.Builder
	for _, k := range sortedKeys(m) {
		b.WriteString(k + "=" + m[k] + "\n")
	}
	return b.String()
}

func readEnv(path string) (map[string]string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return envValues(string(b)), true
}

func writeCopies(c cubclient.Client, app string, copies []string, dir, format string) error {
	start, file := filepath.Join(dir, CopiesDir), copyFile(format)
	// What was written and not yet taken would be lost.
	for _, cp := range copies {
		was, ok1 := readEnv(filepath.Join(start, cp+".env"))
		now, ok2 := readSettings(filepath.Join(dir, cp, file), format)
		if ok1 && ok2 && envText(was) != envText(now) {
			return fmt.Errorf("%s has been edited since it was written; take it first with cub mini copies %s --from %s --change-desc WHY, or remove it", filepath.Join(dir, cp, file), app, dir)
		}
	}
	if err := os.MkdirAll(start, 0o755); err != nil {
		return err
	}
	for _, cp := range copies {
		held, err := heldSettings(c, app+"-"+cp)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(dir, cp), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, cp, file), []byte(settingsText(format, held)), 0o644); err != nil {
			return err
		}
		// What was written is kept as the hub holds it, whatever form the
		// person's copy is in.
		if err := os.WriteFile(filepath.Join(start, cp+".env"), []byte(envText(held)), 0o644); err != nil {
			return err
		}
	}
	_ = os.WriteFile(filepath.Join(start, "app"), []byte(app+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(start, "README"), []byte("What cub mini copies wrote, so that --from can tell what was edited since. Leave it as it is.\n"), 0o644)
	fmt.Printf("Wrote %s's copies in %s: %s.\n", app, dir, strings.Join(withFile(copies, file), ", "))
	fmt.Printf("  Edit the copy you mean. Then cub mini copies %s --from %s --change-desc WHY makes each edit that copy's change: staging's now, and live's once you approve.\n", app, dir)
	return nil
}

// writeManifests writes each copy of an app adopted from a Kustomize
// repository as DIR/COPY/app.yaml: the manifests that copy deploys, as the
// hub holds them, so that kubectl apply -f takes them as they are.
func writeManifests(c cubclient.Client, app string, copies []string, dir string) error {
	for _, cp := range copies {
		out, err := c.Run("unit", "data", "--space", app+"-"+cp, "app")
		if err != nil {
			return fmt.Errorf("%s-%s/app could not be read: %v", app, cp, hubError(err))
		}
		if err := os.MkdirAll(filepath.Join(dir, cp), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, cp, "app.yaml"), out, 0o644); err != nil {
			return err
		}
	}
	fmt.Printf("Wrote %s's copies in %s: %s, each what that copy deploys, as the hub holds it.\n", app, dir, strings.Join(withFile(copies, "app.yaml"), ", "))
	fmt.Printf("  A copy is changed with cub mini set %s FUNCTION ARG... --variant COPY --change-desc WHY; an edited manifest is not taken back yet.\n", app)
	return nil
}

func withFile(copies []string, file string) []string {
	var out []string
	for _, c := range copies {
		out = append(out, c+"/"+file)
	}
	return out
}

// copyPlan is what --from would do: for each copy, the settings it changes.
type copyPlan struct {
	changed map[string]map[string]string
	refused []string
}

// planCopies compares, for each copy, what was written (start), what the file
// holds now (mine) and what the hub holds now (now). A copy whose file is gone
// is in mine with a nil map. file is what each copy's file is called. base is
// what the base holds: live takes a change only from it, so a value live
// keeps as its own, which differs from the base's, cannot be changed that way
// and is refused with the command that can.
func planCopies(copies []string, start, mine, now map[string]map[string]string, file string, base map[string]string) copyPlan {
	p := copyPlan{changed: map[string]map[string]string{}}
	for _, cp := range copies {
		s, m, n := start[cp], mine[cp], now[cp]
		if s == nil {
			continue
		}
		if m == nil {
			p.refused = append(p.refused, fmt.Sprintf("%s/%s was removed; a copy is removed with cub variant delete, not by its file", cp, file))
			continue
		}
		ch := map[string]string{}
		for k := range union(s, m) {
			sv, sok := s[k]
			mv, mok := m[k]
			if sok == mok && sv == mv {
				continue
			}
			if !mok {
				p.refused = append(p.refused, fmt.Sprintf("%s was taken out of %s/%s, which this does not take", k, cp, file))
				continue
			}
			if secretSetting(k, mv) {
				p.refused = append(p.refused, fmt.Sprintf("%s in %s/%s is a credential; give the app where to read it instead", k, cp, file))
				continue
			}
			if nv, ok := n[k]; (ok || sok) && nv != sv && nv != mv {
				p.refused = append(p.refused, fmt.Sprintf("%s on %s was changed in the hub since, to %s, where the file has %s", k, cp, show(nv), show(mv)))
				continue
			}
			if nv, ok := n[k]; cp == "live" && ok && base != nil && base[k] != nv {
				p.refused = append(p.refused, fmt.Sprintf("%s is live's own, %s where the base has %s, which a change to the base does not reach; live changes it only by a change you approve, which this proposes: cub mini set APP %s=%s --variant live --change-desc WHY", k, show(nv), show(base[k]), k, mv))
				continue
			}
			ch[k] = mv
		}
		if len(ch) > 0 {
			p.changed[cp] = ch
		}
	}
	sort.Strings(p.refused)
	return p
}

func union(a, b map[string]string) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

// fileProposalsReady and proposeFileSettings are the production file-proposal
// path, here so that a test can stand in for the owner's setup.
var (
	fileProposalsReady  = FileProposalsReady
	proposeFileSettings = ProposeFileSettings
)

func takeCopies(c cubclient.Client, app string, copies []string, dir, reason string, dry bool, format string) error {
	startDir, file := filepath.Join(dir, CopiesDir), copyFile(format)
	if b, err := os.ReadFile(filepath.Join(startDir, "app")); err != nil || strings.TrimSpace(string(b)) != app {
		return fmt.Errorf("%s holds no copies of %s that cub mini copies wrote; write them first with cub mini copies %s --to %s", dir, app, app, dir)
	}
	start, mine, now := map[string]map[string]string{}, map[string]map[string]string{}, map[string]map[string]string{}
	base, err := heldSettings(c, app+"-base")
	if err != nil {
		return err
	}
	for _, cp := range copies {
		if s, ok := readEnv(filepath.Join(startDir, cp+".env")); ok {
			start[cp] = s
			mine[cp], _ = readSettings(filepath.Join(dir, cp, file), format)
			held, err := heldSettings(c, app+"-"+cp)
			if err != nil {
				return err
			}
			now[cp] = held
		}
	}
	// A folder with a copy's file that is no copy the hub holds.
	entries, _ := os.ReadDir(dir)
	var unknown []string
	for _, e := range entries {
		if _, ok := start[e.Name()]; e.IsDir() && !ok && e.Name() != CopiesDir {
			if _, err := os.Stat(filepath.Join(dir, e.Name(), file)); err == nil {
				unknown = append(unknown, e.Name())
			}
		}
	}
	// An edit to production's file is production's alone where the app has
	// production file proposals: then live's own value is proposed again, and
	// a value that differs from the base is no reason to refuse it.
	proposals := format == "env" && contains(copies, "live") && fileProposalsReady(c, app)
	ownBase := base
	if proposals {
		ownBase = nil
	}
	p := planCopies(copies, start, mine, now, file, ownBase)
	for _, u := range unknown {
		p.refused = append(p.refused, fmt.Sprintf("%s/%s is no copy %s has; a copy is made with cub variant create", u, file, app))
	}
	for i, r := range p.refused {
		p.refused[i] = strings.ReplaceAll(r, "cub mini set APP ", "cub mini set "+app+" ")
	}
	if len(p.refused) > 0 {
		fmt.Printf("Not taken, and nothing was changed:\n")
		for _, r := range p.refused {
			fmt.Printf("  %s\n", r)
		}
		return fmt.Errorf("nothing taken from %s", dir)
	}
	if len(p.changed) == 0 {
		fmt.Printf("Nothing to take: no copy in %s was edited since it was written.\n", dir)
		return nil
	}
	var lines []string
	for _, cp := range sortedCopies(p.changed) {
		if cp == "live" {
			lines = append(lines, "Live: "+pairs(p.changed[cp])+", once you approve.")
		} else {
			lines = append(lines, cases(cp)+": "+pairs(p.changed[cp])+", as "+cp+"'s own, now.")
		}
	}
	if dry {
		fmt.Printf("Without --dry-run, this takes from %s:\n", dir)
		for _, l := range lines {
			fmt.Printf("  %s\n", l)
		}
		return nil
	}
	// An edit to production's file is production's alone. Where the app has
	// production file proposals, it is proposed for production's own settings
	// and the shared base is not touched: set there, it stayed for every copy
	// that keeps no value of its own after the person refused it.
	liveOwn := len(p.changed["live"]) > 0 && proposals
	for _, cp := range sortedCopies(p.changed) {
		variant := cp
		if cp == "live" {
			if liveOwn {
				continue
			}
			// Live takes a change only from the base, by a change order that a
			// person approves.
			variant = "base"
		}
		for _, k := range sortedKeys(p.changed[cp]) {
			if _, err := c.Run("mini", "set", app, k+"="+p.changed[cp][k], "--variant", variant, "--unit", "app", "--change-desc", reason); err != nil &&
				!strings.Contains(err.Error(), "breaks the rules") {
				return fmt.Errorf("the hub did not take %s for %s: %v", k, cp, hubError(err))
			}
		}
	}
	fmt.Printf("Taken from %s: %s\n", dir, reason)
	stopped := map[string]bool{}
	for _, cp := range sortedCopies(p.changed) {
		space := app + "-" + cp
		if cp == "live" {
			if liveOwn {
				continue
			}
			space = app + "-base"
		}
		if broken := rulesBroken(c, space); len(broken) > 0 {
			fmt.Printf("  %s: the team's rules stop it (%s), so it will not be released until it is changed to fit.\n", cases(cp), strings.Join(broken, ", "))
			stopped[cp] = true
		}
	}
	waits := false
	if ch, ok := p.changed["live"]; ok && len(ch) > 0 && liveOwn {
		order, err := proposeFileSettings(c, app, ch, reason)
		if err != nil {
			return fmt.Errorf("could not ask for live's approval: %v", hubError(err))
		}
		if order != "" {
			waits = true
			fmt.Print(fileProposalSaid(sortedKeys(ch), order))
		}
	} else if ch, ok := p.changed["live"]; ok && len(ch) > 0 {
		if !stopped["live"] {
			order := fmt.Sprintf("copies-%d", time.Now().Unix())
			if _, err := c.Run("changeorder", "create", "--space", app+"-base", order, "--in-scope-space", app+"-live",
				"--change-workflow", "workflows/"+app+"-live-approval", "--description", reason); err != nil {
				return fmt.Errorf("could not ask for live's approval: %v", hubError(err))
			}
			waits = true
			fmt.Printf("  Live: %s waits for your approval. cub mini waiting shows it, with the commands that approve it.\n", pairs(ch))
		}
	}
	for _, cp := range sortedCopies(p.changed) {
		if cp != "live" {
			if !stopped[cp] {
				fmt.Printf("  %s now: %s, as %s's own.\n", cases(cp), pairs(p.changed[cp]), cp)
			}
		}
	}
	if !waits {
		if _, ok := p.changed["live"]; !ok {
			fmt.Printf("  Live: unchanged.\n")
		}
	}
	// What was taken is the copy's from now on, so that it is not taken again.
	for _, cp := range sortedCopies(p.changed) {
		_ = os.WriteFile(filepath.Join(startDir, cp+".env"), []byte(envText(mine[cp])), 0o644)
	}
	return nil
}

func sortedCopies(m map[string]map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func cases(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
