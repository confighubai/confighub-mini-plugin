package starter

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// AddonsFolder is where a folder of starters keeps the add-ons its
// starters name: one folder for each add-on, holding its declaration and
// its program. One setting, CUB_MINI_STARTERS, then turns on a team's
// starters and the add-ons they name together, so the two cannot drift
// apart.
const AddonsFolder = "addons"

// DeclarationFile is the name of an add-on's declaration in its folder.
const DeclarationFile = "addon.yaml"

// Addon is the logic half of a starter: a program, in any language, that
// follows the three-command delivery contract (import, apply and compare),
// and a small declaration beside it, which says its name, how an app's
// folder shows it is linked to the provider, which file marks the
// provider's stand-in, and where it can deliver. cub mini reads the
// declaration; it never runs the program to decide anything.
type Addon struct {
	Addon       string   `yaml:"addon"`
	Version     int      `yaml:"version"`
	About       string   `yaml:"about"`
	Program     string   `yaml:"program"`
	Link        Link     `yaml:"link"`
	LiveLink    Link     `yaml:"live_link"`
	LiveOptIn   bool     `yaml:"live_opt_in"`
	LiveProgram string   `yaml:"live_program"`
	StandIn     string   `yaml:"stand_in"`
	Targets     []string `yaml:"targets"`

	// Dir is the add-on's folder, and File its declaration; neither is
	// written by the author.
	Dir  string `yaml:"-"`
	File string `yaml:"-"`
}

// Link is how an app's folder shows that it is linked to the provider: a
// file the provider's own tool leaves there, which must name each key.
type Link struct {
	File string   `yaml:"file"`
	Keys []string `yaml:"keys"`
}

// ProgramPath is the program's full path.
func (a *Addon) ProgramPath() string { return filepath.Join(a.Dir, filepath.FromSlash(a.Program)) }

// The refusals for an add-on's declaration, and for a starter naming one.
const (
	DuplicateAddon     Refusal = "duplicate-addon"
	ProgramLeaves      Refusal = "program-leaves-folder"
	ProgramNotRunnable Refusal = "program-not-executable"
	UnknownAddon       Refusal = "unknown-addon"
	AddonCredential    Refusal = "addon-asks-for-credential"
)

// ParseAddon reads one add-on's declaration, found in dir. The program is
// checked where it is: inside the folder, a regular file, executable.
func ParseAddon(dir, file string, data []byte) (*Addon, error) {
	a := &Addon{Dir: dir, File: file}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(!plantedIs("unknown-field"))
	if err := dec.Decode(a); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, &Refused{File: file, Problems: []Problem{{MissingField, "the declaration is empty"}}}
		}
		if strings.Contains(err.Error(), "not found in type") {
			return nil, &Refused{File: file, Problems: []Problem{{UnknownField, unknownFields(err)}}}
		}
		return nil, &Refused{File: file, Problems: []Problem{{UnreadableFile, err.Error()}}}
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, &Refused{File: file, Problems: []Problem{{UnreadableFile, "one add-on is one YAML document"}}}
	}
	if problems := a.check(); len(problems) > 0 {
		return nil, &Refused{File: file, Problems: problems}
	}
	return a, nil
}

func (a *Addon) check() []Problem {
	var p []Problem
	add := func(r Refusal, format string, args ...any) { p = append(p, Problem{r, fmt.Sprintf(format, args...)}) }
	all := a.strings()
	if !plantedIs("template") {
		for _, s := range all {
			if templateForm.MatchString(s.value) {
				add(Template, "%s holds %q, which reads as a template or an expression; a declaration is data", s.where, s.value)
			}
		}
	}
	// An add-on gets its provider's credential only in its own process's
	// environment, from the person who runs it. Its declaration names none,
	// and cub mini reads none from the app's folder for it.
	if !plantedIs("addon-credential") {
		for _, s := range all {
			// A name is judged as a name, and every string by what it holds.
			named := s.where != "about" && journal.Credential(s.value)
			if s.value != "" && (named || journal.Credential("", s.value) || strings.Contains(s.value, "secret://")) {
				add(AddonCredential, "%s names %q, which looks like a credential; an add-on takes its provider's credential from its own environment when a person runs it, never from its declaration or the app's folder", s.where, s.value)
			}
		}
	}
	if !nameForm.MatchString(a.Addon) {
		add(MissingField, "addon must be a short lowercase name, such as vercel")
	}
	if a.Version < 1 {
		add(MissingField, "version must be 1 or more")
	}
	if strings.TrimSpace(a.About) == "" {
		add(MissingField, "about says in one line what the add-on delivers to")
	}
	if strings.TrimSpace(a.StandIn) == "" {
		add(MissingField, "stand_in names the file that marks the provider's stand-in folder; cub mini looks for a provider only against a marked stand-in")
	} else if leavesFolder(a.StandIn) {
		add(LeavesFolder, "stand_in %q is not a path inside the stand-in's folder", a.StandIn)
	}
	if len(a.Targets) == 0 {
		add(MissingField, "targets names where the add-on can deliver, such as production")
	}
	for _, t := range a.Targets {
		if !nameForm.MatchString(t) {
			add(UnknownValue, "target %q is not a short lowercase name", t)
		}
	}
	for _, item := range []struct {
		name string
		link Link
	}{{"link", a.Link}, {"live_link", a.LiveLink}} {
		name, link := item.name, item.link
		if link.File == "" && len(link.Keys) == 0 {
			continue
		}
		if link.File == "" || len(link.Keys) == 0 {
			add(MissingField, "%s names a file and the keys it must hold, or is left out", name)
		}
		if link.File != "" && leavesFolder(link.File) {
			add(LeavesFolder, "%s.file %q is not a path inside the app's folder", name, link.File)
		}
		for _, k := range link.Keys {
			if !keyPathForm.MatchString(k) {
				add(UnknownValue, "%s.keys %q is not a key: letters, digits, _ and -, with a dot between the parts of a nested key", name, k)
			}
		}
	}
	if a.LiveOptIn && a.LiveLink.File == "" {
		add(MissingField, "live_opt_in requires a live_link")
	}
	if a.LiveProgram != "" && leavesFolder(a.LiveProgram) {
		add(LeavesFolder, "live_program must be inside the add-on folder")
	}
	if strings.TrimSpace(a.Program) == "" {
		add(MissingField, "program names the add-on's program, a file in its folder")
	} else if why := a.programProblem(); why != nil {
		p = append(p, *why)
	}
	return p
}

// programProblem says why the program cannot be the add-on's: it is not
// a file inside the add-on's folder, or it cannot be run.
func (a *Addon) programProblem() *Problem {
	if leavesFolder(a.Program) && !plantedIs("program-anywhere") {
		return &Problem{ProgramLeaves, fmt.Sprintf("program %q is not a file in the add-on's folder", a.Program)}
	}
	root, err := filepath.EvalSymlinks(a.Dir)
	if err != nil {
		return &Problem{ProgramNotRunnable, fmt.Sprintf("the add-on's folder %s cannot be read", a.Dir)}
	}
	real, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(a.Program)))
	if err != nil {
		return &Problem{ProgramNotRunnable, fmt.Sprintf("program %q is not in the add-on's folder", a.Program)}
	}
	if within, err := filepath.Rel(root, real); (err != nil || within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator))) && !plantedIs("program-anywhere") {
		return &Problem{ProgramLeaves, fmt.Sprintf("program %q leads out of the add-on's folder, to %s", a.Program, real)}
	}
	info, err := os.Stat(real)
	if err != nil || !info.Mode().IsRegular() {
		return &Problem{ProgramNotRunnable, fmt.Sprintf("program %q is not a regular file", a.Program)}
	}
	if info.Mode().Perm()&0o111 == 0 && !plantedIs("program-any-mode") {
		return &Problem{ProgramNotRunnable, fmt.Sprintf("program %q cannot be run: it is not executable (chmod +x %s)", a.Program, a.Program)}
	}
	return nil
}

func (a *Addon) strings() []located {
	out := []located{{"addon", a.Addon}, {"about", a.About}, {"program", a.Program}, {"live_program", a.LiveProgram}, {"stand_in", a.StandIn}, {"link.file", a.Link.File}}
	for i, k := range a.Link.Keys {
		out = append(out, located{fmt.Sprintf("link.keys[%d]", i), k})
	}
	out = append(out, located{"live_link.file", a.LiveLink.File})
	for i, k := range a.LiveLink.Keys {
		out = append(out, located{fmt.Sprintf("live_link.keys[%d]", i), k})
	}
	for i, t := range a.Targets {
		out = append(out, located{fmt.Sprintf("targets[%d]", i), t})
	}
	return out
}

// LoadAddons reads every add-on in a folder of add-ons: each folder in it
// that holds an addon.yaml. A folder that does not exist holds none.
func LoadAddons(dir string) (map[string]*Addon, error) {
	out := map[string]*Addon{}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the add-ons folder %s cannot be read: %w", dir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		folder := filepath.Join(dir, e.Name())
		file := filepath.Join(folder, DeclarationFile)
		b, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, &Refused{File: file, Problems: []Problem{{UnreadableFile, err.Error()}}}
		}
		a, err := ParseAddon(folder, file, b)
		if err != nil {
			return nil, err
		}
		if other, ok := out[a.Addon]; ok && !plantedIs("duplicate-addon") {
			return nil, &Refused{File: file, Problems: []Problem{{DuplicateAddon, fmt.Sprintf("%s is also the add-on in %s; each add-on has a name of its own", a.Addon, other.File)}}}
		}
		out[a.Addon] = a
	}
	return out, nil
}

// resolve finds the add-ons a starter names, refusing a name no add-on in
// the folder has, and a delivery target the add-on does not deliver to.
func (m *Manifest) resolve(addons map[string]*Addon) []Problem {
	var p []Problem
	add := func(r Refusal, format string, args ...any) { p = append(p, Problem{r, fmt.Sprintf(format, args...)}) }
	have := func() string {
		var names []string
		for n := range addons {
			names = append(names, n)
		}
		sort.Strings(names)
		if len(names) == 0 {
			return "the starters folder has no add-ons"
		}
		return "the add-ons in the starters folder are " + strings.Join(names, ", ")
	}
	if n := m.LooksFor.Provider; n != "" {
		if a := addons[n]; a != nil {
			m.provider = a
		} else if !plantedIs("unknown-addon") {
			add(UnknownAddon, "looks_for.provider names the add-on %q, which is not in %s; %s", n, AddonsFolder, have())
		}
	}
	if d := m.Wires.Delivery; d.Addon != "" {
		a := addons[d.Addon]
		switch {
		case a == nil && plantedIs("unknown-addon"):
		case a == nil:
			add(UnknownAddon, "wires.delivery.addon names the add-on %q, which is not in %s; %s", d.Addon, AddonsFolder, have())
		case d.Target != "" && !contains(a.Targets, d.Target):
			add(UnknownValue, "wires.delivery.target %q is not one the %s add-on delivers to (%s)", d.Target, a.Addon, strings.Join(a.Targets, ", "))
		default:
			m.deliverer = a
		}
	}
	return p
}

// ProviderAddon is the add-on whose link and stand-in the starter looks
// for; DeliveryAddon is the add-on that delivers the approved copy. Each
// is nil for a starter that names none, or was read on its own.
func (m *Manifest) ProviderAddon() *Addon { return m.provider }
func (m *Manifest) DeliveryAddon() *Addon { return m.deliverer }

// ResolveAddons finds, in a starters folder's add-ons, the add-ons each
// starter names. A starter kept in the hub is data alone; the add-on it
// names is a program, which stays in the folder on the machine that runs
// it. A name the folder does not have is refused.
func ResolveAddons(ms []*Manifest, folder string) error {
	addons, err := LoadAddons(filepath.Join(folder, AddonsFolder))
	if err != nil {
		return err
	}
	for _, m := range ms {
		if problems := m.resolve(addons); len(problems) > 0 {
			return &Refused{File: m.Where(), Problems: problems}
		}
	}
	return nil
}
