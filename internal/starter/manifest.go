// Package starter reads starter manifests, finds the one that fits an app,
// and says what it would set and wire before anything is written. A starter
// is data: what to look for, the defaults it sets with a reason each, the
// keys it owns, and what it wires. Its author writes no program, so a
// manifest holds no template and no expression, and every test it asks for
// is a presence test that this package knows.
package starter

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// Manifest is one starter, as its author writes it in one YAML file.
type Manifest struct {
	Starter  string    `yaml:"starter"`
	Version  int       `yaml:"version"`
	About    string    `yaml:"about"`
	LooksFor LooksFor  `yaml:"looks_for"`
	Owns     []string  `yaml:"owns"`
	Defaults []Default `yaml:"defaults"`
	// Describes says, in one line each, what a key the starter owns and
	// sets no default for is for: a whole key in owns, or a prefix with no
	// default under it.
	Describes []Description `yaml:"describes"`
	Wires     Wires         `yaml:"wires"`
	// After names the starter whose defaults this one's go on top of, for
	// an app both fit: its Unit of defaults follows that starter's, so the
	// order is kept in the hub as an upstream. A plain list of names, one
	// for now; no condition and no expression.
	After []string `yaml:"after"`

	// File is where the manifest was read from; it is not written by the author.
	File string `yaml:"-"`
	// Raw is the manifest as it was read, byte for byte.
	Raw []byte `yaml:"-"`
	// Hub is where the hub keeps this version, for a starter read from the
	// hub; nil for one read from a file.
	Hub *HubCopy `yaml:"-"`

	// provider and deliverer are the add-ons the starter names, found in
	// the starters folder's add-ons when the folder is loaded.
	provider, deliverer *Addon
}

// LooksFor is what must be present for the starter to fit an app. Every
// test listed must hold.
type LooksFor struct {
	// Files must all be present in the app's folder.
	Files []string `yaml:"files"`
	// AnyFile needs one of these present in the app's folder.
	AnyFile []string `yaml:"any_file"`
	// FilesMatching needs, for each simple pattern, at least one file in
	// the app's folder whose name matches it, such as *.tfvars: * and ?
	// in the last part of the path only.
	FilesMatching []string `yaml:"files_matching"`
	// Absent must not be in the app's folder.
	Absent []string `yaml:"absent"`
	// Keys must each be set in a settings or JSON file of the app's folder,
	// to any value or to one literal value.
	Keys []KeyTest `yaml:"keys"`
	// GitOps is the kind of Git source that deploys the app on the cluster
	// the person names: argocd (an Argo CD Application) or flux (a Flux
	// Kustomization from a GitRepository).
	GitOps string `yaml:"gitops"`
	// Where is a condition in ConfigHub's --where-data language, a
	// conjunction of files.* = 'PATH' and keys.* = 'PATH:KEY' tests, which
	// the hub evaluates over a facts document of what the folder has.
	Where string `yaml:"where"`
	// Provider is the add-on whose link and marked stand-in show the
	// provider that holds the app's settings: its declaration says what to
	// look for.
	Provider string `yaml:"provider"`
}

// KeyTest is a key a file of the app's folder must set: a settings file
// of KEY=VALUE lines, or, for a file ending in .json, a JSON object, where a
// nested key is written with dots. With Equals, the value must be that
// literal; nothing is evaluated.
type KeyTest struct {
	File   string  `yaml:"file"`
	Key    string  `yaml:"key"`
	Equals *string `yaml:"equals"`
}

// Description is one line about a key the starter owns without a default.
type Description struct {
	Key         string `yaml:"key"`
	Description string `yaml:"description"`
}

// Default is one value a starter sets, with why.
type Default struct {
	Key    string `yaml:"key"`
	Value  string `yaml:"value"`
	Reason string `yaml:"reason"`
}

// Wires is what the starter connects once the app is in the hub.
type Wires struct {
	// Approval is the copy put behind the owner's approval; only "live".
	Approval string `yaml:"approval"`
	// Reader is the copy a scoped reader key may read for delivery; only
	// "live", or empty for none.
	Reader string `yaml:"reader"`
	// Delivery is empty for a starter that leaves delivery to the person.
	Delivery Delivery `yaml:"delivery"`
}

// Delivery is where the approved copy goes. A controller is a GitOps
// controller cub mini already switches; an add-on is a program with the
// import, apply and compare contract, named, not given as a path, and
// found in the starters folder's add-ons.
type Delivery struct {
	Controller string `yaml:"controller"`
	Addon      string `yaml:"addon"`
	Target     string `yaml:"target"`
}

// Refusal names why a manifest, or a set of starters for one app, is
// refused. Each is decided before anything is written.
type Refusal string

const (
	UnknownField   Refusal = "unknown-field"
	OutsidePrefix  Refusal = "key-outside-prefix"
	BroadPrefix    Refusal = "prefix-too-broad"
	Credential     Refusal = "credential-default"
	LeavesFolder   Refusal = "path-leaves-folder"
	Template       Refusal = "template-or-expression"
	MissingField   Refusal = "missing-field"
	UnknownValue   Refusal = "unknown-value"
	DuplicateKey   Refusal = "duplicate-key"
	TwoStarters    Refusal = "two-starters-one-key"
	TwoDeliveries  Refusal = "two-starters-one-app"
	BroadPattern   Refusal = "pattern-too-broad"
	Undescribed    Refusal = "undescribed-key"
	AfterUnknown   Refusal = "after-unknown"
	AfterCycle     Refusal = "after-cycle"
	DuplicateName  Refusal = "duplicate-starter"
	UnreadableFile Refusal = "unreadable"
)

// Problem is one refusal, with what it is about.
type Problem struct {
	Refusal Refusal
	Detail  string
}

func (p Problem) String() string { return string(p.Refusal) + ": " + p.Detail }

// Refused is every reason a manifest or a plan is refused.
type Refused struct {
	File     string
	Problems []Problem
}

func (r *Refused) Error() string {
	var lines []string
	for _, p := range r.Problems {
		lines = append(lines, p.String())
	}
	where := "starter"
	if r.File != "" {
		where = r.File
	}
	return fmt.Sprintf("%s is refused, and nothing was written: %s", where, strings.Join(lines, "; "))
}

// Has says whether the refusal names this reason.
func (r *Refused) Has(want Refusal) bool {
	for _, p := range r.Problems {
		if p.Refusal == want {
			return true
		}
	}
	return false
}

// The GitOps kinds a manifest may name, which cub mini switches itself. A
// provider and the add-on that delivers to it are not listed here: each is
// an add-on in the starters folder, which a team adds without a change to
// cub mini.
var (
	gitopsKinds     = map[string]bool{"argocd": true, "flux": true}
	controllerKinds = map[string]bool{"argocd": true, "flux": true}
)

var (
	nameForm = regexp.MustCompile(`^[a-z][a-z0-9-]{1,40}$`)
	// A key a settings file or a Kubernetes annotation can hold, with no
	// room for a placeholder.
	keyForm = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.\-/]*$`)
	// What a template or an expression looks like in any engine an author
	// might reach for: Go and Jinja braces, shell and JavaScript
	// substitution, ERB, Ruby interpolation, backticks, and CEL or JSONPath
	// selectors.
	templateForm = regexp.MustCompile("\\{\\{|\\}\\}|\\$\\{|\\$\\(|<%|%>|#\\{|`|\\{%|%\\}|\\$\\.[A-Za-z]|^=|\\bself\\.|\\bhas\\(")
	// A key inside a settings or JSON file: a name, or, in a JSON file,
	// names joined by dots for a nested key. No index, wildcard or filter:
	// it reads one value, as a path does, and is no query.
	keyPathForm = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*(\.[A-Za-z_][A-Za-z0-9_-]*){0,7}$`)
)

// planted is a fault a test plants, to see that the check it disables is
// what refuses or matches. It is empty outside tests.
var planted string

func plantedIs(fault string) bool { return planted == fault }

// Planted says whether a test in another package planted this fault.
func Planted(fault string) bool { return plantedIs(fault) }

// Parse reads one manifest. A field the format does not have is refused,
// as is anything the format allows but the rules do not.
func Parse(file string, data []byte) (*Manifest, error) {
	m := &Manifest{File: file, Raw: append([]byte{}, data...)}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(!plantedIs("unknown-field"))
	if err := dec.Decode(m); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, &Refused{File: file, Problems: []Problem{{MissingField, "the file is empty"}}}
		}
		if strings.Contains(err.Error(), "not found in type") {
			return nil, &Refused{File: file, Problems: []Problem{{UnknownField, unknownFields(err)}}}
		}
		return nil, &Refused{File: file, Problems: []Problem{{UnreadableFile, err.Error()}}}
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, &Refused{File: file, Problems: []Problem{{UnreadableFile, "one starter is one YAML document"}}}
	}
	if problems := m.check(); len(problems) > 0 {
		return nil, &Refused{File: file, Problems: problems}
	}
	return m, nil
}

// unknownFields turns the YAML decoder's error into the names of the fields.
func unknownFields(err error) string {
	var names []string
	for _, l := range strings.Split(err.Error(), "\n") {
		if i := strings.Index(l, "field "); i >= 0 {
			rest := l[i+len("field "):]
			if j := strings.Index(rest, " not found"); j >= 0 {
				names = append(names, rest[:j])
			}
		}
	}
	return "the format has no field " + strings.Join(names, ", ")
}

// Load reads one manifest file.
func Load(file string) (*Manifest, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	return Parse(file, b)
}

// LoadDir reads every *.yaml file in a folder of starters, and the
// add-ons in its addons folder, refusing the folder when any one is
// refused, two have one name, or a starter names an add-on that is not
// there.
func LoadDir(dir string) ([]*Manifest, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("the starters folder %s cannot be read: %w", dir, err)
	}
	addons, err := LoadAddons(filepath.Join(dir, AddonsFolder))
	if err != nil {
		return nil, err
	}
	var out []*Manifest
	seen := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		m, err := Load(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		if other, ok := seen[m.Starter]; ok {
			return nil, &Refused{File: m.File, Problems: []Problem{{DuplicateName, fmt.Sprintf("%s is also the starter in %s", m.Starter, other)}}}
		}
		if problems := m.resolve(addons); len(problems) > 0 {
			return nil, &Refused{File: m.File, Problems: problems}
		}
		seen[m.Starter] = m.File
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Starter < out[j].Starter })
	return out, nil
}

// check is every rule a single manifest must keep.
func (m *Manifest) check() []Problem {
	var p []Problem
	add := func(r Refusal, format string, args ...any) { p = append(p, Problem{r, fmt.Sprintf(format, args...)}) }

	// Nothing an author writes may be a template or an expression: every
	// string is checked, wherever it is.
	if !plantedIs("template") {
		for _, s := range m.strings() {
			if templateForm.MatchString(s.value) {
				add(Template, "%s holds %q, which reads as a template or an expression; a starter is data", s.where, s.value)
			}
		}
	}
	if !nameForm.MatchString(m.Starter) {
		add(MissingField, "starter must be a short lowercase name, such as kustomize-argocd")
	}
	if m.Version < 1 {
		add(MissingField, "version must be 1 or more")
	}
	if strings.TrimSpace(m.About) == "" {
		add(MissingField, "about says in one line what app the starter is for")
	}
	l := m.LooksFor
	if len(l.Files)+len(l.AnyFile)+len(l.FilesMatching)+len(l.Keys) == 0 && l.Where == "" && l.GitOps == "" && l.Provider == "" {
		if len(l.Absent) > 0 && !plantedIs("absent-alone") {
			add(MissingField, "looks_for needs a test of what is there, beside absent: a starter that looks only for what is missing fits almost every app")
		} else if len(l.Absent) == 0 {
			add(MissingField, "looks_for needs at least one presence test")
		}
	}
	paths := append(append(append([]string{}, l.Files...), l.AnyFile...), l.Absent...)
	for _, k := range l.Keys {
		paths = append(paths, k.File)
	}
	for _, f := range paths {
		if !plantedIs("leaves-folder") && leavesFolder(f) {
			add(LeavesFolder, "%q is not a path inside the app's folder", f)
		}
	}
	if l.Where != "" {
		if _, err := ParseWhere(l.Where); err != nil {
			add(BadWhere, "looks_for.where: %v", err)
		}
	}
	for _, f := range l.FilesMatching {
		if why, r := patternProblem(f); why != "" {
			add(r, "files_matching %q %s", f, why)
		}
	}
	for i, k := range l.Keys {
		where := fmt.Sprintf("looks_for.keys[%d]", i)
		if k.File == "" || k.Key == "" {
			add(MissingField, "%s names a file and a key in it", where)
			continue
		}
		if !keyPathForm.MatchString(k.Key) && !plantedIs("key-any-form") && !templateForm.MatchString(k.Key) {
			add(UnknownValue, "%s.key %q is not a key: a name of letters, digits, _ and -, with a dot between the parts of a nested key, at most eight deep; no index, wildcard or filter", where, k.Key)
		}
		if k.Equals != nil && !plantedIs("credential") && (journal.Credential(k.Key, *k.Equals) || strings.HasPrefix(*k.Equals, "secret://")) {
			add(Credential, "%s compares %s with a value that looks like a credential; a starter holds none", where, k.Key)
		}
	}
	if l.GitOps != "" && !gitopsKinds[l.GitOps] {
		add(UnknownValue, "looks_for.gitops is argocd or flux, not %q", l.GitOps)
	}
	if l.Provider != "" && !nameForm.MatchString(l.Provider) {
		add(UnknownValue, "looks_for.provider names an add-on by its name, such as vercel, not %q", l.Provider)
	}
	if len(m.Owns) == 0 {
		add(MissingField, "owns names the keys the starter owns: a prefix, such as EDGE_, or whole keys")
	}
	for _, o := range m.Owns {
		if !plantedIs("broad-prefix") && len(strings.Trim(o, "_./-")) < 3 {
			add(BroadPrefix, "owns %q would claim keys other starters and people use; name a prefix of three letters or more", o)
		} else if !keyForm.MatchString(o) {
			add(UnknownValue, "owns %q is not a key or the start of one", o)
		}
	}
	seen := map[string]bool{}
	for i, d := range m.Defaults {
		where := fmt.Sprintf("defaults[%d]", i)
		if !keyForm.MatchString(d.Key) {
			add(MissingField, "%s.key %q is not a key", where, d.Key)
			continue
		}
		if seen[d.Key] {
			add(DuplicateKey, "%s sets %s twice", where, d.Key)
		}
		seen[d.Key] = true
		if !plantedIs("outside-prefix") && !owns(m.Owns, d.Key) {
			add(OutsidePrefix, "%s is outside %s, the keys this starter owns", d.Key, strings.Join(m.Owns, ", "))
		}
		if strings.TrimSpace(d.Reason) == "" {
			add(MissingField, "%s (%s) has no reason", where, d.Key)
		}
		if !plantedIs("credential") && (journal.Credential(d.Key, d.Value) || strings.HasPrefix(d.Value, "secret://")) {
			add(Credential, "%s looks like a credential; a starter never sets one, or where one is kept", d.Key)
		}
	}
	described := map[string]bool{}
	for i, d := range m.Describes {
		where := fmt.Sprintf("describes[%d]", i)
		if !keyForm.MatchString(d.Key) {
			add(MissingField, "%s.key %q is not a key", where, d.Key)
			continue
		}
		if seen[d.Key] || described[d.Key] {
			add(DuplicateKey, "%s describes %s, which a default or another description already does; a default's reason describes its key", where, d.Key)
		}
		described[d.Key] = true
		if !plantedIs("outside-prefix") && !owns(m.Owns, d.Key) && !contains(m.Owns, d.Key) {
			add(OutsidePrefix, "%s describes %s, which is outside %s, the keys this starter owns", where, d.Key, strings.Join(m.Owns, ", "))
		}
		if strings.TrimSpace(d.Description) == "" {
			add(MissingField, "%s (%s) has no description", where, d.Key)
		}
	}
	// Every key the starter owns is described: by a default's reason, or
	// by a line of its own. A prefix is described by a default under it,
	// or a description of the prefix or a key under it.
	for _, o := range m.Owns {
		if plantedIs("undescribed") || !keyForm.MatchString(o) {
			continue
		}
		covered := seen[o] || described[o]
		if prefix(o) {
			for k := range seen {
				covered = covered || strings.HasPrefix(k, o)
			}
			for k := range described {
				covered = covered || strings.HasPrefix(k, o)
			}
		}
		if !covered {
			add(Undescribed, "owns %q has no default and no description; add one line under describes that says what it is for, so a person reading the key knows why it is the starter's", o)
		}
	}
	if len(m.After) > 1 {
		add(UnknownValue, "after names one starter for now, not %d", len(m.After))
	}
	for _, a := range m.After {
		if !nameForm.MatchString(a) {
			add(UnknownValue, "after %q is not a starter's name", a)
		} else if a == m.Starter && !plantedIs("cycle") {
			add(AfterCycle, "%s is after itself", a)
		}
	}
	w := m.Wires
	if w.Approval != "live" {
		add(MissingField, "wires.approval must be live: every starter puts live behind the owner's approval")
	}
	if w.Reader != "" && w.Reader != "live" {
		add(UnknownValue, "wires.reader is live or empty, not %q", w.Reader)
	}
	switch d := w.Delivery; {
	case d.Controller != "" && d.Addon != "":
		add(UnknownValue, "wires.delivery names a controller or an add-on, not both")
	case d.Controller != "":
		if !controllerKinds[d.Controller] {
			add(UnknownValue, "wires.delivery.controller is argocd or flux, not %q", d.Controller)
		}
		if l.GitOps == "" {
			add(MissingField, "a controller delivers an app it found on a cluster: looks_for.gitops is needed")
		}
	case d.Addon != "":
		if !plantedIs("leaves-folder") && strings.ContainsAny(d.Addon, "/\\.") {
			add(LeavesFolder, "wires.delivery.addon %q is an add-on's name, not a path", d.Addon)
		} else if !nameForm.MatchString(d.Addon) {
			add(UnknownValue, "wires.delivery.addon names an add-on by its name, such as vercel, not %q", d.Addon)
		}
		if d.Target == "" {
			add(MissingField, "wires.delivery.target names the provider's environment the live copy goes to")
		}
	}
	return p
}

type located struct{ where, value string }

// strings is every string an author wrote, with where it is.
func (m *Manifest) strings() []located {
	out := []located{{"starter", m.Starter}, {"about", m.About},
		{"looks_for.gitops", m.LooksFor.GitOps}, {"looks_for.provider", m.LooksFor.Provider},
		{"after", strings.Join(m.After, ",")}, {"wires.approval", m.Wires.Approval}, {"wires.reader", m.Wires.Reader},
		{"wires.delivery.controller", m.Wires.Delivery.Controller}, {"wires.delivery.addon", m.Wires.Delivery.Addon},
		{"wires.delivery.target", m.Wires.Delivery.Target}}
	for i, o := range m.Owns {
		out = append(out, located{fmt.Sprintf("owns[%d]", i), o})
	}
	out = append(out, located{"looks_for.where", m.LooksFor.Where})
	for i, f := range m.LooksFor.Files {
		out = append(out, located{fmt.Sprintf("looks_for.files[%d]", i), f})
	}
	for i, f := range m.LooksFor.AnyFile {
		out = append(out, located{fmt.Sprintf("looks_for.any_file[%d]", i), f})
	}
	for i, f := range m.LooksFor.FilesMatching {
		out = append(out, located{fmt.Sprintf("looks_for.files_matching[%d]", i), f})
	}
	for i, f := range m.LooksFor.Absent {
		out = append(out, located{fmt.Sprintf("looks_for.absent[%d]", i), f})
	}
	for i, k := range m.LooksFor.Keys {
		out = append(out, located{fmt.Sprintf("looks_for.keys[%d].file", i), k.File}, located{fmt.Sprintf("looks_for.keys[%d].key", i), k.Key})
		if k.Equals != nil {
			out = append(out, located{fmt.Sprintf("looks_for.keys[%d].equals", i), *k.Equals})
		}
	}
	for i, d := range m.Describes {
		out = append(out, located{fmt.Sprintf("describes[%d].key", i), d.Key}, located{fmt.Sprintf("describes[%d].description", i), d.Description})
	}
	for i, d := range m.Defaults {
		out = append(out, located{fmt.Sprintf("defaults[%d].key", i), d.Key},
			located{fmt.Sprintf("defaults[%d].value", i), d.Value},
			located{fmt.Sprintf("defaults[%d].reason", i), d.Reason})
	}
	return out
}

// leavesFolder says whether a path written in a manifest could name
// anything outside the app's folder.
func leavesFolder(p string) bool {
	if p == "" || strings.ContainsRune(p, '\\') || strings.ContainsRune(p, 0) || path.IsAbs(p) || filepath.IsAbs(p) || strings.HasPrefix(p, "~") {
		return true
	}
	clean := path.Clean(p)
	return clean == "." || clean == ".." || strings.HasPrefix(clean, "../")
}

// patternProblem says why a files_matching pattern is refused, if it is:
// it leaves the folder, holds more than * and ?, puts them anywhere but the
// last part of the path, or matches almost any file.
func patternProblem(p string) (string, Refusal) {
	if leavesFolder(p) && !plantedIs("leaves-folder") {
		return "is not a pattern inside the app's folder", LeavesFolder
	}
	if strings.ContainsAny(p, "[]{}\\") || strings.Contains(p, "**") {
		if !plantedIs("pattern-any-form") {
			return "holds more than * and ?: a pattern here is a name with * for any characters and ? for one", UnknownValue
		}
	}
	dir, last := path.Split(p)
	if strings.ContainsAny(dir, "*?") && !plantedIs("pattern-any-form") {
		return "has * or ? in a folder's name: only the file's name, the last part, may hold them", UnknownValue
	}
	literal := 0
	for _, r := range last {
		if r != '*' && r != '?' {
			literal++
		}
	}
	if literal < 3 && !plantedIs("broad-pattern") {
		return "would match almost any file; name three characters or more besides * and ?, such as *.tfvars", BroadPattern
	}
	return "", ""
}

// prefix says whether an entry of owns is the start of keys, ending in _,
// /, . or -, rather than one whole key.
func prefix(o string) bool {
	return strings.HasSuffix(o, "_") || strings.HasSuffix(o, "/") || strings.HasSuffix(o, ".") || strings.HasSuffix(o, "-")
}

// owns says whether a key is one an owns list claims.
func owns(list []string, key string) bool {
	for _, o := range list {
		if key == o || (prefix(o) && strings.HasPrefix(key, o)) {
			return true
		}
	}
	return false
}

// Overlap is the keys two starters would both claim: a default of one
// that the other owns, or entries of owns one inside the other.
func Overlap(a, b *Manifest) []string {
	var out []string
	for _, x := range a.Owns {
		for _, y := range b.Owns {
			if x == y || (prefix(x) && strings.HasPrefix(y, x)) || (prefix(y) && strings.HasPrefix(x, y)) {
				out = append(out, fmt.Sprintf("%q and %q", x, y))
			}
		}
	}
	for _, d := range a.Defaults {
		if owns(b.Owns, d.Key) && !contains(out, d.Key) {
			out = append(out, d.Key)
		}
	}
	for _, d := range b.Defaults {
		if owns(a.Owns, d.Key) && !contains(out, d.Key) {
			out = append(out, d.Key)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// PlantFault plants a fault for a test in another package, which sees a
// check fail with it; the function it returns takes the fault out.
func PlantFault(fault string) func() {
	planted = fault
	return func() { planted = "" }
}
