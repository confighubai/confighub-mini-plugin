package starter

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Plan is what one starter would do for one app, decided before anything
// is written.
type Plan struct {
	Starter *Manifest
	// Annotations is true when the app is held as manifests: each default
	// is then an annotation on every resource, not a setting.
	Annotations bool
	Set         []Default
	LeftAlone   []Left
	// Considered is every starter and what its tests found.
	Considered []Match
	// Under is the plan of the starter this one is after, whose defaults
	// are beneath its own: its Unit of defaults follows that starter's.
	Under *Plan
}

// Left is a default the starter does not set, and who set the key
// already. Copy is the one copy it is set in, staging or live; empty, the
// key is set for the whole app.
type Left struct {
	Key, Value, By, Copy string
}

// Already is who has set each key already: the person, in a file of the
// app, or someone in the hub. A starter never sets a key where it is named
// here: for the whole app, or in the one copy that sets it.
type Already map[string][]Left

// Add notes that a key is set already.
func (a Already) Add(key string, l Left) {
	l.Key = key
	a[key] = append(a[key], l)
}

// whole says whether the key is set for the whole app.
func whole(ls []Left) bool {
	for _, l := range ls {
		if l.Copy == "" {
			return true
		}
	}
	return false
}

// Make chooses the starter for an app from what detection found. No match
// is no plan. Two matches are refused: with the keys both would claim when
// they overlap, and otherwise because one app takes one starter, unless
// one is after the other.
func Make(matches []Match, already Already) (*Plan, error) {
	var hit []*Manifest
	for _, m := range matches {
		if m.Matched {
			hit = append(hit, m.Starter)
		}
	}
	// A starter that found the app's cluster or provider says more about
	// the app than one that found only files: it is chosen over them.
	var specific []*Manifest
	for _, m := range hit {
		if (m.LooksFor.GitOps != "" || m.LooksFor.Provider != "") && !plantedIs("no-precedence") {
			specific = append(specific, m)
		}
	}
	if len(specific) > 0 {
		hit = specific
	} else if !plantedIs("no-precedence") {
		// Among starters that found only files, one that found every file
		// it names says more than one that found one of a list, such as
		// the web starter, which fits any app with a .env: it is chosen.
		var named []*Manifest
		for _, m := range hit {
			if m.NamesFiles() {
				named = append(named, m)
			}
		}
		if len(named) > 0 {
			hit = named
		}
	}
	// A starter another fitting starter is after goes beneath it, so it
	// is not a second choice for the app.
	if len(hit) > 1 && !plantedIs("no-after") {
		beneath := map[string]bool{}
		for _, m := range hit {
			for _, a := range m.After {
				beneath[a] = true
			}
		}
		var top []*Manifest
		for _, m := range hit {
			if !beneath[m.Starter] {
				top = append(top, m)
			}
		}
		if len(top) > 0 {
			hit = top
		} else if !plantedIs("cycle") {
			var names []string
			for _, m := range hit {
				names = append(names, m.Starter+" is after "+strings.Join(m.After, ", "))
			}
			return &Plan{Considered: matches}, &Refused{Problems: []Problem{{AfterCycle, strings.Join(names, "; ") + ": the order goes round"}}}
		}
	}
	switch {
	case len(hit) == 0:
		return nil, nil
	case len(hit) > 1:
		r := &Refused{}
		for i := 0; i < len(hit); i++ {
			for j := i + 1; j < len(hit); j++ {
				if o := Overlap(hit[i], hit[j]); len(o) > 0 && !plantedIs("overlap") {
					r.Problems = append(r.Problems, Problem{TwoStarters, fmt.Sprintf("%s and %s both claim %s", hit[i].Starter, hit[j].Starter, strings.Join(o, ", "))})
				}
			}
		}
		if len(r.Problems) == 0 {
			var names []string
			for _, m := range hit {
				names = append(names, m.Starter)
			}
			r.Problems = append(r.Problems, Problem{TwoDeliveries, "more than one starter fits this app (" + strings.Join(names, ", ") + "); one app takes one starter, or two when one names the other in after: take the others' manifests out of the folder, add after to one of them, or name the cluster or provider that decides"})
		}
		return &Plan{Considered: matches}, r
	}
	m := hit[0]
	p := plan(m, already, matches)
	under, err := order(m, matches)
	if err != nil {
		return &Plan{Considered: matches}, err
	}
	if under != nil && !plantedIs("no-after") {
		p.Under = plan(under, already, matches)
	}
	return p, nil
}

func plan(m *Manifest, already Already, matches []Match) *Plan {
	p := &Plan{Starter: m, Annotations: m.Wires.Delivery.Controller != "", Considered: matches}
	for _, d := range m.Defaults {
		ls := already[d.Key]
		if plantedIs("no-back-off") {
			ls = nil
		}
		p.LeftAlone = append(p.LeftAlone, ls...)
		if !whole(ls) {
			p.Set = append(p.Set, d)
		}
	}
	return p
}

// order is the starter the chosen one is after, if it names one: one the
// hub or the folder holds, not part of a cycle, claiming no key the chosen
// one claims, and holding settings, not annotations.
func order(m *Manifest, matches []Match) (*Manifest, error) {
	if len(m.After) == 0 {
		return nil, nil
	}
	all := map[string]*Manifest{}
	for _, x := range matches {
		all[x.Starter.Starter] = x.Starter
	}
	r := &Refused{}
	seen := map[string]bool{m.Starter: true}
	chain := []string{m.Starter}
	for at := m; len(at.After) > 0; {
		name := at.After[0]
		next, ok := all[name]
		if !ok && !plantedIs("after-unknown") {
			r.Problems = append(r.Problems, Problem{AfterUnknown, fmt.Sprintf("%s is after %s, which neither the hub nor the starters folder holds", at.Starter, name)})
			return nil, r
		} else if !ok {
			return nil, nil
		}
		if seen[name] {
			if plantedIs("cycle") {
				break
			}
			r.Problems = append(r.Problems, Problem{AfterCycle, fmt.Sprintf("%s, then %s again: the order goes round", strings.Join(chain, " is after "), name)})
			return nil, r
		}
		seen[name] = true
		chain = append(chain, name)
		at = next
	}
	under := all[m.After[0]]
	if under == nil {
		return nil, nil
	}
	if o := Overlap(m, under); len(o) > 0 && !plantedIs("overlap") {
		r.Problems = append(r.Problems, Problem{TwoStarters, fmt.Sprintf("%s is after %s, and both claim %s", m.Starter, under.Starter, strings.Join(o, ", "))})
		return nil, r
	}
	if m.Wires.Delivery.Controller != "" || under.Wires.Delivery.Controller != "" {
		r.Problems = append(r.Problems, Problem{UnknownValue, fmt.Sprintf("%s is after %s, and an order is for starters that hold settings, not annotations on manifests", m.Starter, under.Starter)})
		return nil, r
	}
	return under, nil
}

// Wired is what the plan connects, one line each, in the order applied.
func (p *Plan) Wired(app string) []string {
	m := p.Starter
	d := m.Wires.Delivery
	lines := []string{fmt.Sprintf("puts %s-live behind your approval, and opens the order %s-live/connect that you approve before anything is delivered", app, app)}
	if d.Controller == "" && d.Addon == "" {
		lines = []string{fmt.Sprintf("puts %s-live behind your approval, as adopt does; delivery is left to you", app)}
	}
	if m.Wires.Reader == "live" {
		lines = append(lines, fmt.Sprintf("makes the reader key %s-delivery, which can read %s-live and nothing else, for delivery", app, app))
	}
	switch {
	case d.Controller != "":
		lines = append(lines, fmt.Sprintf("names %s as the delivery target: after you approve, cub mini deploy-from-hub %s --variant live --controller %s points it at the approved copy", d.Controller, app, d.Controller))
	case d.Addon != "":
		lines = append(lines, fmt.Sprintf("names the %s add-on as what delivers %s-live to %s: after you approve, its apply reads the approved revision with the reader key", d.Addon, app, d.Target))
	}
	return lines
}

// Report is what adopt prints: which starter matched, what it would set,
// what it leaves alone and why, and what it wires.
func (p *Plan) Report(app string, w io.Writer) {
	if p == nil || p.Starter == nil {
		return
	}
	m := p.Starter
	fmt.Fprintf(w, "Starter: %s (version %d, %s): %s\n", m.Starter, m.Version, m.Where(), m.About)
	if m.Hub != nil {
		fmt.Fprintf(w, "  Kept in the hub: version %d is %s/%s revision %d, approved by %s.\n", m.Version, m.Hub.SpaceName(), m.Hub.Unit, m.Hub.Revision, m.Hub.ApprovedBy)
		if m.Hub.Waiting > 0 {
			fmt.Fprintf(w, "  Revision %d, by %s, waits for approval and is not used: %s\n", m.Hub.Waiting, m.Hub.WaitingBy, m.Hub.WaitingReason)
		}
	}
	for _, c := range p.Considered {
		if c.Starter == m {
			fmt.Fprintf(w, "  It fits: %s.\n", strings.Join(c.Found, "; "))
		}
	}
	what := "a setting"
	if p.Annotations {
		what = "an annotation on every resource"
	}
	except := map[string][]string{}
	for _, l := range p.LeftAlone {
		if l.Copy != "" {
			except[l.Key] = append(except[l.Key], l.Copy)
		}
	}
	if len(p.Set) == 0 {
		fmt.Fprintf(w, "  It sets nothing: every key it has a default for is set already.\n")
	}
	for _, d := range p.Set {
		but := ""
		if c := except[d.Key]; len(c) > 0 {
			but = " (not in " + strings.Join(c, " or ") + ", which set it already)"
		}
		fmt.Fprintf(w, "  Sets %s=%s%s, as %s: %s\n", d.Key, d.Value, but, what, d.Reason)
	}
	for _, l := range p.LeftAlone {
		where := ""
		if l.Copy != "" {
			where = " in " + l.Copy
		}
		fmt.Fprintf(w, "  Leaves %s alone%s: it is set already, %s=%s, by %s.\n", l.Key, where, l.Key, l.Value, l.By)
	}
	for _, l := range p.Wired(app) {
		fmt.Fprintf(w, "  Wires: %s.\n", l)
	}
	if u := p.Under; u != nil {
		fits := "it fits this app too"
		for _, c := range p.Considered {
			if c.Starter == u.Starter && !c.Matched {
				fits = "it does not fit this app by itself, and its defaults are beneath all the same"
			}
		}
		fmt.Fprintf(w, "  Order: %s (version %d, %s), then %s: %s is after %s, so its defaults go on top of %s's; %s.\n", u.Starter.Starter, u.Starter.Version, u.Starter.Where(), m.Starter, m.Starter, u.Starter.Starter, u.Starter.Starter, fits)
		for _, d := range u.Set {
			fmt.Fprintf(w, "  Sets %s=%s, by %s: %s\n", d.Key, d.Value, u.Starter.Starter, d.Reason)
		}
		for _, l := range u.LeftAlone {
			fmt.Fprintf(w, "  Leaves %s alone for %s: it is set already, %s=%s, by %s.\n", l.Key, u.Starter.Starter, l.Key, l.Value, l.By)
		}
	}
}

// OrderText is the order kept on the app's Component: each starter at its
// version, beneath first.
func (p *Plan) OrderText() string {
	if p.Under == nil {
		return ""
	}
	return fmt.Sprintf("%s@%d then %s@%d", p.Under.Starter.Starter, p.Under.Starter.Version, p.Starter.Starter, p.Starter.Version)
}

// NoMatch is what adopt prints when starters are on and none fits.
func NoMatch(matches []Match, w io.Writer) {
	fmt.Fprintf(w, "Starter: none fits, so adopt goes on as without starters.\n")
	for _, c := range matches {
		fmt.Fprintf(w, "  %s: %s.\n", c.Starter.Starter, strings.Join(c.Missing, "; "))
	}
	// A GitOps starter whose files are all there misses only what adopt was
	// not told. Say how to tell it, since the folder cannot.
	for _, c := range matches {
		if k := c.Starter.LooksFor.GitOps; k != "" && len(c.Missing) == 1 && strings.HasPrefix(c.Missing[0], NoGitOpsInputs) {
			deploys := map[string]string{"argocd": "the Argo CD Application", "flux": "the Flux Kustomization"}[k]
			fmt.Fprintf(w, "  %s fits this folder's files. To look for the rest, run adopt with --kube-context CONTEXT --source NAME, NAME being %s that deploys the app; with --agent AGENT --attach CLUSTER it also attaches the cluster, makes the agent's key and opens the one order that moves delivery.\n", c.Starter.Starter, deploys)
		}
	}
}

// AnnotationsIn is each annotation key the app's manifests already set,
// with the file that sets it: in a resource's metadata, or a
// kustomization's commonAnnotations. A starter leaves each one alone.
func AnnotationsIn(dir string) (Already, error) {
	out := Already{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !(strings.HasSuffix(p, ".yaml") || strings.HasSuffix(p, ".yml")) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		dec := yaml.NewDecoder(bytes.NewReader(b))
		for {
			var doc map[string]any
			if err := dec.Decode(&doc); err != nil {
				break
			}
			for k, v := range annotationsOf(doc) {
				if _, ok := out[k]; !ok {
					out.Add(k, Left{Value: v, By: "you, in " + filepath.ToSlash(rel)})
				}
			}
		}
		return nil
	})
	return out, err
}

func annotationsOf(doc map[string]any) map[string]string {
	out := map[string]string{}
	take := func(m any) {
		if a, ok := m.(map[string]any); ok {
			for k, v := range a {
				out[k] = fmt.Sprint(v)
			}
		}
	}
	if md, ok := doc["metadata"].(map[string]any); ok {
		take(md["annotations"])
	}
	take(doc["commonAnnotations"])
	return out
}

// Keys is the plan's keys to set, sorted.
func (p *Plan) Keys() []string {
	var k []string
	for _, d := range p.Set {
		k = append(k, d.Key)
	}
	sort.Strings(k)
	return k
}
