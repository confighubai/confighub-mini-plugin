package starter

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// A starter kept in the hub is a Unit in the Space HubSpace, named as the
// starter is, whose data is the manifest file byte for byte (toolchain
// AppConfig/Text, which the hub keeps as it is given). Each revision of the
// Unit is a proposal; a revision counts as a version of the starter once a
// person whose approval the rule names has approved it. The rule is the
// ChangeWorkflow HubWorkflow in the Space workflows: whoever its approval
// prerequisite names. Nothing here writes to the hub.
const (
	HubSpace    = "starters"
	HubWorkflow = "starters-approval"
	// A hub that keeps starters as ConfigHub keeps an app has the Component
	// StarterComponent: its base space, ProposedSpace, is where a version is
	// proposed, and its approved Variant, ApprovedSpace, is where a version
	// waits for approval and is read from. The rule for the Variant is the
	// ChangeWorkflow ApprovedWorkflow.
	StarterComponent = "starters"
	ProposedSpace    = "starters-base"
	ApprovedSpace    = "starters-approved"
	ApprovedWorkflow = "starters-approved-approval"
	// HubToolchain keeps the manifest as data the hub's own functions read
	// and set, comments kept.
	HubToolchain = "AppConfig/YAML"
	// LegacyToolchain is how a starter was first kept: as text, which
	// cub function cannot read one default of.
	LegacyToolchain = "AppConfig/Text"
	// SourceAnnotation is on the Component of an app connected from a
	// starter the hub keeps: starters/NAME@REVISION, the revision whose
	// version connected it or that it last took.
	SourceAnnotation = "confighub-mini.starter-source"
)

// Refusals that only a starter kept in the hub can meet.
const (
	VersionBackwards Refusal = "version-backwards"
	NotCounted       Refusal = "approval-not-counted"
	HubFileDisagree  Refusal = "hub-and-file-disagree"
	StarterGone      Refusal = "starter-gone"
	NameDiffers      Refusal = "unit-name-differs"
	NoRule           Refusal = "no-approval-rule"
)

// HubCopy is where an accepted version of a starter is kept in the hub.
type HubCopy struct {
	Unit       string
	Revision   int
	ApprovedBy string
	Reason     string
	// Waiting is the newest revision no counted approval covers yet, a
	// proposal, with its number, author and reason; 0 when there is none.
	Waiting       int
	WaitingBy     string
	WaitingReason string
	// Space is the Space the version is read from.
	Space string
	// Text is true for a starter whose Unit is held as text.
	Text bool
	// Earlier is each version accepted before this one, oldest first.
	Earlier []*Manifest
}

// Same says whether two manifests are the same starter: every field the
// author writes is equal, whatever the file's layout. The hub keeps a
// starter as data and lays it out as its toolchain does, so the bytes of a
// copy differ from the file it came from.
func (m *Manifest) Same(o *Manifest) bool {
	a, err1 := yaml.Marshal(m)
	b, err2 := yaml.Marshal(o)
	return err1 == nil && err2 == nil && bytes.Equal(a, b)
}

// SpaceName is the Space the version is read from; a version made before
// the Component existed was read from HubSpace.
func (h *HubCopy) SpaceName() string {
	if h == nil || h.Space == "" {
		return HubSpace
	}
	return h.Space
}

// proposeSpace is where a new version of the starter is written: the base
// of the Component for a hub that keeps starters as one, and the Space the
// versions are read from otherwise.
func (h *HubCopy) proposeSpace() string {
	if h.SpaceName() == ApprovedSpace {
		return ProposedSpace
	}
	return HubSpace
}

// Where says where the manifest was read from, for a person.
func (m *Manifest) Where() string {
	if m.Hub != nil {
		return fmt.Sprintf("%s/%s revision %d", m.Hub.SpaceName(), m.Hub.Unit, m.Hub.Revision)
	}
	if i := strings.LastIndex(m.File, "/"); i >= 0 {
		return m.File[i+1:]
	}
	return m.File
}

// HubApproval is one approval recorded on a revision.
type HubApproval struct {
	By     string
	Type   string
	Result string
}

// HubRevision is one revision of a starter's Unit.
type HubRevision struct {
	Num    int
	Author string
	// Authors are those who wrote the revision, and the revision it was
	// promoted from: an approval by one of them counts only where the rule
	// allows authors, as the hub's own gate decides.
	Authors     []string
	Description string
	Approvals   []HubApproval
	Data        []byte
}

// HubUnit is one starter's Unit and its revisions.
type HubUnit struct {
	// Space is where the Unit is: ApprovedSpace, or HubSpace for a hub that
	// kept its starters as Units of one Space.
	Space string
	Slug  string
	// Toolchain is the Unit's toolchain: HubToolchain for a starter held
	// as data, LegacyToolchain for one held as text.
	Toolchain string
	Revisions []HubRevision
}

// HubState is what the hub holds about starters, read with ordinary cub
// commands: the Space, whose approval counts, each starter's revisions, the
// names of the people, and which apps name a starter kept here.
type HubState struct {
	HasSpace bool
	HasRule  bool
	// Approvers is, for each rule by name, the people whose approval it
	// counts. An approval counts only under the rule that governs its
	// revision: a person a newer rule no longer names cannot approve under
	// it because an older rule still does.
	Approvers map[string]map[string]bool
	// AllowAuthors is, for each rule by name, whether an approval by one who
	// wrote the change counts. A rule that does not say refuses it.
	AllowAuthors map[string]bool
	Names        map[string]string
	Units        []HubUnit
	// Named is, for each starter name, the apps whose Component says a
	// version kept in the hub connected them.
	Named map[string][]string
}

// hasVersion says whether a revision of the Unit has an approval that
// counts under the Unit's rule.
func (s HubState) hasVersion(u HubUnit) bool {
	for _, r := range u.Revisions {
		for _, a := range r.Approvals {
			if s.counts(a, r, u) {
				return true
			}
		}
	}
	return false
}

func (u HubUnit) space() string {
	if u.Space == "" || plantedIs("legacy-space") {
		return HubSpace
	}
	return u.Space
}

// workflow is the rule that names who approves the Unit's versions.
func (u HubUnit) workflow() string {
	if u.space() == ApprovedSpace {
		return ApprovedWorkflow
	}
	return HubWorkflow
}

func (s HubState) name(id string) string {
	if n := s.Names[id]; n != "" {
		return n
	}
	return id
}

// counts says whether an approval makes a revision a version: an approval
// that passed, by someone the rule names.
func (s HubState) counts(a HubApproval, rev HubRevision, u HubUnit) bool {
	if a.Type != "Approval" || a.Result != "Pass" {
		return false
	}
	if !s.Approvers[u.workflow()][a.By] && !plantedIs("any-approver") {
		return false
	}
	if !s.AllowAuthors[u.workflow()] && !plantedIs("authors-count") {
		for _, w := range rev.Authors {
			if w == a.By {
				return false
			}
		}
	}
	return true
}

// Accepted is each starter's newest accepted version, decided from what the
// hub holds. Notes are what a person is told: a proposal that waits, or an
// approval that did not count, and why. A refusal stops adopt before it
// writes anything.
func (s HubState) Accepted() ([]*Manifest, []string, error) {
	var out []*Manifest
	var notes []string
	var waiting []string
	waitingRule := HubWorkflow
	r := &Refused{File: HubSpace}
	held := map[string]bool{}
	for _, u := range s.Units {
		// A starter made in the Component's Variant and not yet approved is
		// not yet where its versions are: until then, the one it was made
		// from is, and when that is gone the starter is gone.
		if u.space() == ApprovedSpace && !s.hasVersion(u) {
			continue
		}
		held[u.Slug] = true
	}
	for name, apps := range s.Named {
		if !held[name] && !plantedIs("starter-gone") {
			sort.Strings(apps)
			r.Problems = append(r.Problems, Problem{StarterGone, fmt.Sprintf("%s says the hub's starter %s connected it, and the hub no longer holds the starter %s; put it back from its file as its next version before connecting an app with it", strings.Join(apps, ", "), name, name)})
		}
	}
	if !s.HasSpace {
		if len(r.Problems) > 0 {
			return nil, nil, r
		}
		return nil, nil, nil
	}
	if !s.HasRule && len(s.Units) > 0 {
		r.Problems = append(r.Problems, Problem{NoRule, fmt.Sprintf("the hub keeps starters in %s, and has no workflows/%s saying whose approval makes a revision a version", s.Units[0].space(), s.Units[0].workflow())})
		return nil, nil, r
	}
	units := append([]HubUnit{}, s.Units...)
	sort.Slice(units, func(i, j int) bool { return units[i].Slug < units[j].Slug })
	for _, u := range units {
		revs := append([]HubRevision{}, u.Revisions...)
		sort.Slice(revs, func(i, j int) bool { return revs[i].Num < revs[j].Num })
		var last *Manifest
		lastNum := 0
		for _, rev := range revs {
			by := ""
			var others []string
			var authors []string
			for _, a := range rev.Approvals {
				if s.counts(a, rev, u) {
					by = s.name(a.By)
				} else if a.Type == "Approval" && a.Result == "Pass" {
					if s.Approvers[u.workflow()][a.By] {
						authors = append(authors, s.name(a.By))
					} else {
						others = append(others, s.name(a.By))
					}
				}
			}
			if by == "" {
				if len(others) > 0 {
					notes = append(notes, fmt.Sprintf("%s/%s revision %d was approved by %s, whose approval does not count for starters (workflows/%s names who approves); it is not a version", u.space(), u.Slug, rev.Num, strings.Join(others, ", "), u.workflow()))
				}
				if len(authors) > 0 {
					notes = append(notes, fmt.Sprintf("%s/%s revision %d was approved by %s, who wrote it, and workflows/%s does not count an author's approval, as the hub's own gate does not; it is not a version. Where one person proposes and approves, allow it: cub changeworkflow update --space workflows %s --attestation-prerequisite-allow-authors approval=true", u.space(), u.Slug, rev.Num, strings.Join(authors, ", "), u.workflow(), u.workflow()))
				}
				continue
			}
			m, err := Parse(fmt.Sprintf("%s/%s revision %d", u.space(), u.Slug, rev.Num), rev.Data)
			if err != nil {
				return nil, nil, err
			}
			if m.Starter != u.Slug {
				r.Problems = append(r.Problems, Problem{NameDiffers, fmt.Sprintf("%s/%s revision %d is the starter %s; a starter's Unit is named as the starter is", u.space(), u.Slug, rev.Num, m.Starter)})
				break
			}
			if last != nil && m.Version <= last.Version && !m.Same(last) && !plantedIs("version-backwards") {
				r.Problems = append(r.Problems, Problem{VersionBackwards, fmt.Sprintf("%s/%s revision %d says version %d, after revision %d was version %d; a new version has a higher number", u.space(), u.Slug, rev.Num, m.Version, lastNum, last.Version)})
				break
			}
			m.Hub = &HubCopy{Unit: u.Slug, Space: u.space(), Revision: rev.Num, ApprovedBy: by, Reason: rev.Description}
			if last != nil {
				m.Hub.Earlier = append(append([]*Manifest{}, last.Hub.Earlier...), last)
			}
			m.Hub.Text = u.Toolchain == LegacyToolchain
			last, lastNum = m, rev.Num
		}
		if last == nil {
			if len(revs) > 0 {
				waiting = append(waiting, u.space()+"/"+u.Slug)
				waitingRule = u.workflow()
			}
			continue
		}
		if n := len(revs); n > 0 && revs[n-1].Num > lastNum && len(bytes.TrimSpace(revs[n-1].Data)) > 0 {
			w := revs[n-1]
			last.Hub.Waiting, last.Hub.WaitingBy, last.Hub.WaitingReason = w.Num, s.name(w.Author), w.Description
		}
		if last.Hub.Text {
			notes = append(notes, fmt.Sprintf("%s/%s is held as text, so cub function cannot read or set one of its defaults; the next version, proposed with cub unit update --space %s %s FILE --toolchain %s --change-desc WHY, keeps it as data", u.space(), u.Slug, u.space(), u.Slug, HubToolchain))
		}
		out = append(out, last)
	}
	if len(waiting) == 1 {
		notes = append(notes, fmt.Sprintf("%s has no version yet: no revision of it is approved by someone workflows/%s names", waiting[0], waitingRule))
	} else if len(waiting) > 1 {
		notes = append(notes, fmt.Sprintf("%s have no version yet: no revision of them is approved by someone workflows/%s names", strings.Join(waiting, ", "), waitingRule))
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if o := Overlap(out[i], out[j]); len(o) > 0 && !plantedIs("hub-overlap") {
				r.Problems = append(r.Problems, Problem{TwoStarters, fmt.Sprintf("the hub's starters %s and %s both claim %s", out[i].Starter, out[j].Starter, strings.Join(o, ", "))})
			}
		}
	}
	if len(r.Problems) > 0 {
		return nil, notes, r
	}
	return out, notes, nil
}

// Combine is the starters adopt chooses from: every version the hub
// accepted, then each file whose name the hub does not hold. Where both
// hold one name, the hub's is used: a file with the same bytes is the same
// starter, and one with a lower version is older and is said to be; any
// other file is refused, since two different starters would have one name.
func Combine(hub, files []*Manifest) ([]*Manifest, []string, error) {
	byName := map[string]*Manifest{}
	out := append([]*Manifest{}, hub...)
	for _, m := range hub {
		byName[m.Starter] = m
	}
	var notes []string
	r := &Refused{}
	for _, f := range files {
		h, ok := byName[f.Starter]
		switch {
		case !ok:
			out = append(out, f)
		case f.Same(h):
		case f.Version < h.Version:
			notes = append(notes, fmt.Sprintf("the hub's %s is version %d (%s); %s holds version %d, which is older and is not used", h.Starter, h.Version, h.Where(), f.Where(), f.Version))
		case plantedIs("hub-file-disagree"):
			out = append(out, f)
		default:
			r.Problems = append(r.Problems, Problem{HubFileDisagree, fmt.Sprintf("the hub's %s is version %d (%s), and %s, version %d, is a different file under the same name; the hub's is the starter. To make the file its next version, give it a higher version and propose it: cub unit update --space %s %s %s --change-desc WHY", h.Starter, h.Version, h.Where(), f.Where(), f.Version, h.Hub.proposeSpace(), h.Starter, f.File)})
		}
	}
	if len(r.Problems) > 0 {
		return nil, notes, r
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Starter < out[j].Starter })
	return out, notes, nil
}

// CombinePackage is Combine for the starters that came with the package: a
// file only stands in for a name the hub holds no version of. Where the hub
// holds the name, the hub's is the starter, and a package file that differs
// is never a refusal; one with a higher version is said, with the command
// that proposes it.
func CombinePackage(hub, files []*Manifest) ([]*Manifest, []string, error) {
	byName := map[string]*Manifest{}
	out := append([]*Manifest{}, hub...)
	for _, m := range hub {
		byName[m.Starter] = m
	}
	var notes []string
	for _, f := range files {
		h, ok := byName[f.Starter]
		switch {
		case !ok:
			out = append(out, f)
		case f.Version > h.Version && !f.Same(h):
			notes = append(notes, fmt.Sprintf("the package carries %s version %d, and the hub's is version %d; to propose it: cub unit update --space %s %s %s --change-desc WHY", h.Starter, f.Version, h.Version, h.Hub.proposeSpace(), h.Starter, f.File))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Starter < out[j].Starter })
	return out, notes, nil
}

// ReadHub reads what the hub holds about starters, with ordinary cub
// commands only.
func ReadHub(c cubclient.Client) (HubState, error) {
	s := HubState{Approvers: map[string]map[string]bool{}, AllowAuthors: map[string]bool{}, Names: map[string]string{}, Named: map[string][]string{}}
	list := func(args ...string) ([]map[string]any, error) {
		out, err := c.Run(append(args, "-o", "json")...)
		if err != nil {
			return nil, err
		}
		var rows []map[string]any
		if err := json.Unmarshal(out, &rows); err != nil {
			return nil, fmt.Errorf("cub %s: %w", strings.Join(args, " "), err)
		}
		return rows, nil
	}
	inner := func(row map[string]any, k string) map[string]any {
		if v, ok := row[k].(map[string]any); ok {
			return v
		}
		return row
	}
	comps, err := list("component", "list")
	if err != nil {
		return s, err
	}
	for _, r := range comps {
		comp := inner(r, "Component")
		a, _ := comp["Annotations"].(map[string]any)
		src, _ := a[SourceAnnotation].(string)
		for _, prefix := range []string{HubSpace + "/", ApprovedSpace + "/"} {
			if name, ok := strings.CutPrefix(src, prefix); ok {
				name, _, _ = strings.Cut(name, "@")
				s.Named[name] = append(s.Named[name], cubclient.String(comp, "Slug"))
			}
		}
	}
	for _, space := range []string{HubSpace, ApprovedSpace} {
		if _, err := c.Run("space", "get", space); err == nil {
			s.HasSpace = true
		}
	}
	if !s.HasSpace {
		return s, nil
	}
	for _, name := range []string{HubWorkflow, ApprovedWorkflow} {
		if wf, err := c.Object("ChangeWorkflow", "changeworkflow", "get", "--space", "workflows", name); err == nil {
			s.HasRule = true
			s.Approvers[name] = map[string]bool{}
			pre, _ := wf["AttestationPrerequisites"].([]any)
			for _, p := range pre {
				pm, _ := p.(map[string]any)
				if allow, _ := pm["AllowAuthors"].(bool); allow {
					s.AllowAuthors[name] = true
				}
				ids, _ := pm["FromUserIDs"].([]any)
				for _, id := range ids {
					s.Approvers[name][fmt.Sprint(id)] = true
				}
			}
		}
	}
	if users, err := list("user", "list"); err == nil {
		for _, r := range users {
			u := inner(r, "User")
			name := cubclient.String(u, "Username")
			if strings.Contains(name, "@serviceaccount.") {
				// A key's account is named by what its owner called it.
				name = strings.TrimSuffix(cubclient.String(u, "DisplayName"), " (Service Account)")
			}
			s.Names[cubclient.String(u, "UserID")] = name
		}
	}
	// readSpace reads each Unit of a Space with its revisions, their
	// approvals and, for the revisions that matter, their data.
	readSpace := func(space string) ([]HubUnit, map[string]HubApproval, error) {
		atts := map[string]HubApproval{}
		if rows, err := list("attestation", "list", "--space", space); err == nil {
			for _, r := range rows {
				a := inner(r, "Attestation")
				atts[cubclient.String(a, "AttestationID")] = HubApproval{By: cubclient.String(a, "UserID"), Type: cubclient.String(a, "Type"), Result: cubclient.String(a, "Result")}
			}
		}
		units, err := list("unit", "list", "--space", space)
		if err != nil {
			return nil, nil, err
		}
		var out []HubUnit
		for _, r := range units {
			slug := cubclient.String(inner(r, "Unit"), "Slug")
			u := HubUnit{Space: space, Slug: slug, Toolchain: cubclient.String(inner(r, "Unit"), "ToolchainType")}
			revs, err := list("revision", "list", slug, "--space", space)
			if err != nil {
				return nil, nil, err
			}
			for _, rr := range revs {
				rev := inner(rr, "Revision")
				h := HubRevision{Num: cubclient.Number(rev, "RevisionNum"), Author: cubclient.String(rev, "UserID"), Description: changeDesc(cubclient.String(rev, "Description"))}
				h.Authors = []string{h.Author}
				ids, _ := rev["Attestations"].(map[string]any)
				for id := range ids {
					if a, ok := atts[id]; ok {
						h.Approvals = append(h.Approvals, a)
					}
				}
				u.Revisions = append(u.Revisions, h)
			}
			sort.Slice(u.Revisions, func(i, j int) bool { return u.Revisions[i].Num < u.Revisions[j].Num })
			out = append(out, u)
		}
		return out, atts, nil
	}
	data := func(u *HubUnit, i int) error {
		d, err := c.Run("revision", "data", u.Slug, strconv.Itoa(u.Revisions[i].Num), "--space", u.space())
		if err != nil {
			return err
		}
		u.Revisions[i].Data = d
		return nil
	}
	// The Component's approved Variant, with the approvals given to a
	// revision in its base: a version promoted into the Variant keeps the
	// approval its proposal was given, since the change workflow asks for it
	// before it promotes.
	var fromComponent []HubUnit
	if _, err := c.Run("space", "get", ApprovedSpace); err == nil {
		units, _, err := readSpace(ApprovedSpace)
		if err != nil {
			return s, err
		}
		proposed, _, _ := readSpace(ProposedSpace)
		for _, u := range units {
			for i := range u.Revisions {
				// The revision a Unit starts with holds no data.
				_ = data(&u, i)
			}
			for _, p := range proposed {
				if p.Slug != u.Slug {
					continue
				}
				for j := range p.Revisions {
					if len(p.Revisions[j].Approvals) == 0 {
						continue
					}
					if err := data(&p, j); err != nil {
						continue
					}
					pm, perr := Parse("proposed", p.Revisions[j].Data)
					for i := range u.Revisions {
						if um, uerr := Parse("approved", u.Revisions[i].Data); perr == nil && uerr == nil && um.Same(pm) {
							u.Revisions[i].Approvals = append(u.Revisions[i].Approvals, p.Revisions[j].Approvals...)
							u.Revisions[i].Authors = append(u.Revisions[i].Authors, p.Revisions[j].Authors...)
						}
					}
				}
			}
			fromComponent = append(fromComponent, u)
		}
	}
	// The Variant takes a starter from the Space starters only once it holds
	// a version: a revision with an approval its rule counts. Any other
	// approval, such as an agent's own, leaves the starter where it was.
	took := map[string]bool{}
	for _, u := range fromComponent {
		if s.hasVersion(u) {
			took[u.Slug] = true
		}
	}
	legacy := map[string]bool{}
	if _, err := c.Run("space", "get", HubSpace); err == nil {
		units, _, err := readSpace(HubSpace)
		if err != nil {
			return s, err
		}
		for _, u := range units {
			// A starter the Component's Variant holds a version of is read
			// from there; one it does not yet is still read from here.
			if took[u.Slug] {
				continue
			}
			legacy[u.Slug] = true
			for i := range u.Revisions {
				if len(u.Revisions[i].Approvals) == 0 && i != len(u.Revisions)-1 {
					continue
				}
				if err := data(&u, i); err != nil {
					return s, err
				}
			}
			s.Units = append(s.Units, u)
		}
	}
	for _, u := range fromComponent {
		if !legacy[u.Slug] || took[u.Slug] {
			s.Units = append(s.Units, u)
		}
	}
	return s, nil
}

func changeDesc(d string) string {
	d, _, _ = strings.Cut(d, "| Functions:")
	return strings.TrimSpace(d)
}
