package starter

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const owner, bot = "owner-id", "bot-id"

func webFile(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "starters", "web.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// bump is the web starter at another version with one default changed.
func bump(t *testing.T, version, replicas string) []byte {
	s := strings.Replace(string(webFile(t)), "version: 1", "version: "+version, 1)
	return []byte(strings.Replace(s, `value: "2"`, `value: "`+replicas+`"`, 1))
}

func approved(by string) []HubApproval {
	return []HubApproval{{By: by, Type: "Approval", Result: "Pass"}}
}

func hubWith(units ...HubUnit) HubState {
	return HubState{HasSpace: true, HasRule: true, Approvers: map[string]map[string]bool{HubWorkflow: {owner: true}, ApprovedWorkflow: {owner: true}},
		Names: map[string]string{owner: "alice", bot: "helper-bot"}, Units: units, Named: map[string][]string{}}
}

func refusalsOf(err error) []Refusal {
	r, ok := err.(*Refused)
	if !ok {
		return nil
	}
	var out []Refusal
	for _, p := range r.Problems {
		out = append(out, p.Refusal)
	}
	return out
}

func has(rs []Refusal, want Refusal) bool {
	for _, r := range rs {
		if r == want {
			return true
		}
	}
	return false
}

// The newest version the owner approved is the starter; a later revision
// nobody approved is a proposal, said and not used.
func TestTheHubsStarterIsItsNewestApprovedRevision(t *testing.T) {
	s := hubWith(HubUnit{Slug: "web", Revisions: []HubRevision{
		{Num: 2, Author: owner, Data: webFile(t), Approvals: approved(owner), Description: "Version 1"},
		{Num: 3, Author: owner, Data: bump(t, "2", "3"), Approvals: approved(owner), Description: "Three instances"},
		{Num: 4, Author: bot, Data: bump(t, "3", "4"), Description: "Four"},
	}})
	ms, _, err := s.Accepted()
	if err != nil || len(ms) != 1 {
		t.Fatalf("%v %v", ms, err)
	}
	m := ms[0]
	if m.Version != 2 || m.Hub.Revision != 3 || m.Hub.ApprovedBy != "alice" || m.Hub.Waiting != 4 || m.Hub.WaitingBy != "helper-bot" {
		t.Fatalf("got version %d from %+v", m.Version, m.Hub)
	}
}

type hubCase struct {
	name    string
	refusal Refusal
	fault   string
	state   func(t *testing.T) HubState
	files   func(t *testing.T) []*Manifest
}

func hubCases() []hubCase {
	parsed := func(t *testing.T, name string, b []byte) *Manifest {
		m, err := Parse(name, b)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	return []hubCase{
		{"a manifest changed in the hub to claim a key outside its prefix", OutsidePrefix, "outside-prefix", func(t *testing.T) HubState {
			b := strings.Replace(string(webFile(t)), "key: PUBLIC", "key: AWS_REGION", 1)
			b = strings.Replace(b, "version: 1", "version: 2", 1)
			return hubWith(HubUnit{Slug: "web", Revisions: []HubRevision{{Num: 2, Data: webFile(t), Approvals: approved(owner)}, {Num: 3, Data: []byte(b), Approvals: approved(owner)}}})
		}, nil},
		{"a default that looks like a credential", Credential, "credential", func(t *testing.T) HubState {
			b := strings.Replace(string(webFile(t)), "value: none", "value: ghp_8f3k2Jd9sLq0Wm4Zx7Rt1Yv6Bn5Cp2Hu9Ke", 1)
			return hubWith(HubUnit{Slug: "web", Revisions: []HubRevision{{Num: 2, Data: []byte(b), Approvals: approved(owner)}}})
		}, nil},
		{"a version number that goes backwards", VersionBackwards, "version-backwards", func(t *testing.T) HubState {
			return hubWith(HubUnit{Slug: "web", Revisions: []HubRevision{{Num: 2, Data: bump(t, "3", "3"), Approvals: approved(owner)}, {Num: 3, Data: bump(t, "2", "4"), Approvals: approved(owner)}}})
		}, nil},
		{"a version proposed by an agent's key and approved by that key", NotCounted, "any-approver", func(t *testing.T) HubState {
			return hubWith(HubUnit{Slug: "web", Revisions: []HubRevision{{Num: 2, Data: webFile(t), Approvals: approved(owner)}, {Num: 3, Author: bot, Data: bump(t, "2", "9"), Approvals: approved(bot)}}})
		}, nil},
		{"two starters in the hub claiming one key", TwoStarters, "hub-overlap", func(t *testing.T) HubState {
			other := strings.Replace(strings.Replace(string(webFile(t)), "starter: web", "starter: web-two", 1), "owns: [PORT, LOG_LEVEL, REPLICAS, RELEASE, PUBLIC]", "owns: [PORT, LOG_LEVEL, REPLICAS, RELEASE, PUBLIC]", 1)
			return hubWith(HubUnit{Slug: "web", Revisions: []HubRevision{{Num: 2, Data: webFile(t), Approvals: approved(owner)}}},
				HubUnit{Slug: "web-two", Revisions: []HubRevision{{Num: 2, Data: []byte(other), Approvals: approved(owner)}}})
		}, nil},
		{"the hub's copy and the file's copy disagreeing", HubFileDisagree, "hub-file-disagree", func(t *testing.T) HubState {
			return hubWith(HubUnit{Slug: "web", Revisions: []HubRevision{{Num: 2, Data: webFile(t), Approvals: approved(owner)}}})
		}, func(t *testing.T) []*Manifest {
			return []*Manifest{parsed(t, "starters/web.yaml", []byte(strings.Replace(string(webFile(t)), "value: info", "value: warn", 1)))}
		}},
		{"a starter Unit deleted while apps name it", StarterGone, "starter-gone", func(t *testing.T) HubState {
			s := hubWith()
			s.Named = map[string][]string{"web": {"shop", "blog"}}
			return s
		}, nil},
		{"a manifest that grew an expression", Template, "template", func(t *testing.T) HubState {
			b := strings.Replace(string(webFile(t)), `value: "2"`, `value: "{{ .Replicas }}"`, 1)
			return hubWith(HubUnit{Slug: "web", Revisions: []HubRevision{{Num: 2, Data: []byte(b), Approvals: approved(owner)}}})
		}, nil},
	}
}

// decide is what adopt decides from a hub and the folder's files: the
// refusals, and, for an approval that does not count, the version in use.
func (h hubCase) decide(t *testing.T) []Refusal {
	ms, notes, err := h.state(t).Accepted()
	if err == nil && h.files != nil {
		_, _, err = Combine(ms, h.files(t))
	}
	rs := refusalsOf(err)
	// An approval that does not count refuses the revision as a version:
	// the starter stays at the one before, and says why.
	for _, n := range notes {
		if strings.Contains(n, "does not count") {
			for _, m := range ms {
				if m.Starter == "web" && m.Version == 1 {
					rs = append(rs, NotCounted)
				}
			}
		}
	}
	return rs
}

// Each hostile case of a starter kept in the hub is refused by name, and
// with the check that refuses it planted out, it is not: the check is seen
// to fail.
func TestHostileHubStartersAreRefusedByName(t *testing.T) {
	type result struct {
		Case, Refusal, Fault string
		Before, After        []Refusal
		Caught               bool
	}
	var results []result
	for _, h := range hubCases() {
		before := h.decide(t)
		if !has(before, h.refusal) {
			t.Errorf("%s: refused for %v, not %s", h.name, before, h.refusal)
		}
		var after []Refusal
		plant(h.fault, func() { after = h.decide(t) })
		caught := !has(after, h.refusal)
		if !caught {
			t.Errorf("%s: still refused for %s with %s planted", h.name, h.refusal, h.fault)
		}
		results = append(results, result{h.name, string(h.refusal), h.fault, before, after, caught})
	}
	record(t, "hostile_hub_starters", results)
}

// A file with the hub's bytes is the hub's starter; an older one is said
// and not used.
func TestAFileTheHubHoldsIsTheHubsStarter(t *testing.T) {
	hub, _, err := hubWith(HubUnit{Slug: "web", Revisions: []HubRevision{{Num: 2, Data: bump(t, "2", "3"), Approvals: approved(owner)}}}).Accepted()
	if err != nil {
		t.Fatal(err)
	}
	older, _ := Parse("web.yaml", webFile(t))
	all, notes, err := Combine(hub, []*Manifest{older})
	if err != nil || len(all) != 1 || all[0].Hub == nil || len(notes) != 1 {
		t.Fatalf("%v %v %v", all, notes, err)
	}
	same, _ := Parse("web.yaml", bump(t, "2", "3"))
	if all, notes, err = Combine(hub, []*Manifest{same}); err != nil || len(all) != 1 || len(notes) != 0 {
		t.Fatalf("%v %v %v", all, notes, err)
	}
}

// The hub holds a starter as data: the toolchain re-indents the YAML it is
// given, and that is the same starter, not a different file under its name.
func TestAStarterHeldAsDataIsTheSameStarterThoughReindented(t *testing.T) {
	indented := strings.ReplaceAll(string(webFile(t)), "\n  - key:", "\n- key:")
	indented = strings.ReplaceAll(indented, "\n    value:", "\n  value:")
	indented = strings.ReplaceAll(indented, "\n    reason:", "\n  reason:")
	if indented == string(webFile(t)) {
		t.Fatal("the test did not re-indent the file")
	}
	hub, _, err := hubWith(HubUnit{Slug: "web", Toolchain: HubToolchain, Revisions: []HubRevision{{Num: 2, Data: []byte(indented), Approvals: approved(owner)}}}).Accepted()
	if err != nil {
		t.Fatal(err)
	}
	file, _ := Parse("web.yaml", webFile(t))
	all, notes, err := Combine(hub, []*Manifest{file})
	if err != nil || len(all) != 1 || len(notes) != 0 {
		t.Fatalf("the same starter, re-indented, was not accepted: %v %v %v", all, notes, err)
	}
	// A different value under the same version is still a different file.
	other, _ := Parse("web.yaml", []byte(strings.Replace(string(webFile(t)), "value: info", "value: warn", 1)))
	if _, _, err := Combine(hub, []*Manifest{other}); !has(refusalsOf(err), HubFileDisagree) {
		t.Fatalf("a different default was not refused: %v", err)
	}
}

// A starter kept as text still works, and is told how to become data.
func TestAStarterHeldAsTextIsReadAndToldHowToBecomeData(t *testing.T) {
	text := hubWith(HubUnit{Slug: "web", Toolchain: LegacyToolchain, Revisions: []HubRevision{{Num: 2, Data: webFile(t), Approvals: approved(owner)}}})
	ms, notes, err := text.Accepted()
	if err != nil || len(ms) != 1 || !ms[0].Hub.Text {
		t.Fatalf("%v %v %v", ms, notes, err)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "--toolchain "+HubToolchain) || !strings.Contains(notes[0], "starters/web") {
		t.Fatalf("the note does not say how: %q", notes)
	}
	data := hubWith(HubUnit{Slug: "web", Toolchain: HubToolchain, Revisions: []HubRevision{{Num: 2, Data: webFile(t), Approvals: approved(owner)}}})
	ms, notes, err = data.Accepted()
	if err != nil || ms[0].Hub.Text || len(notes) != 0 {
		t.Fatalf("a starter held as data was called text: %v %v %v", ms, notes, err)
	}
}

// A starter kept as ConfigHub keeps an app is read from the Component's
// approved Variant, and an app connected from it names that Space. With the
// check planted out it is read from the Space starters, and this fails.
func TestAStarterInTheComponentsApprovedVariantIsReadFromThere(t *testing.T) {
	s := hubWith(HubUnit{Space: ApprovedSpace, Slug: "web", Toolchain: HubToolchain, Revisions: []HubRevision{{Num: 3, Data: webFile(t), Approvals: approved(owner)}}})
	check := func() error {
		ms, _, err := s.Accepted()
		if err != nil || len(ms) != 1 {
			return fmt.Errorf("%v %v", ms, err)
		}
		if ms[0].Hub.Space != ApprovedSpace || ms[0].Where() != "starters-approved/web revision 3" {
			return fmt.Errorf("read from %q: %s", ms[0].Hub.Space, ms[0].Where())
		}
		if got := SourceArgs(ms[0]); len(got) != 2 || !strings.HasSuffix(got[1], "=starters-approved/web@3") {
			return fmt.Errorf("the Component would be told %v", got)
		}
		return nil
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	plant("legacy-space", func() {
		if check() == nil {
			t.Errorf("with the Variant ignored the starter was still read from it")
		}
	})
}

// An approval by the one who wrote the revision counts only where the rule
// allows authors, as the hub's own gate decides. Seeded by the person who
// then approves, a rule that does not allow it leaves the starters unapproved,
// and adopt says how to allow it.
func TestAnAuthorsApprovalCountsOnlyWhereTheRuleAllowsIt(t *testing.T) {
	state := func(allow bool) HubState {
		s := hubWith(HubUnit{Space: ApprovedSpace, Slug: "web", Toolchain: HubToolchain, Revisions: []HubRevision{
			{Num: 2, Author: owner, Authors: []string{owner}, Data: webFile(t), Approvals: approved(owner)}}})
		s.AllowAuthors = map[string]bool{ApprovedWorkflow: allow}
		return s
	}
	ms, notes, err := state(false).Accepted()
	if err != nil || len(ms) != 0 {
		t.Fatalf("an author's approval counted where the rule does not allow it: %v %v", ms, err)
	}
	if len(notes) == 0 || !strings.Contains(strings.Join(notes, " "), "--attestation-prerequisite-allow-authors approval=true") {
		t.Fatalf("it is not said how to allow it: %v", notes)
	}
	if ms, _, err := state(true).Accepted(); err != nil || len(ms) != 1 {
		t.Fatalf("an author's approval did not count where the rule allows it: %v %v", ms, err)
	}
	// Someone else's approval counts either way.
	other := hubWith(HubUnit{Space: ApprovedSpace, Slug: "web", Toolchain: HubToolchain, Revisions: []HubRevision{
		{Num: 2, Author: bot, Authors: []string{bot}, Data: webFile(t), Approvals: approved(owner)}}})
	if ms, _, err := other.Accepted(); err != nil || len(ms) != 1 {
		t.Fatalf("the owner's approval of another's revision did not count: %v %v", ms, err)
	}
	plant("authors-count", func() {
		if ms, _, _ := state(false).Accepted(); len(ms) != 1 {
			t.Errorf("with the check planted out the author's approval was still refused")
		}
	})
}

// A starter made in the Component's Variant and not yet approved does not
// stand in for the one an app was connected from: with that one gone, the
// starter is gone, and adopt refuses.
func TestAnUnapprovedCopyInTheVariantDoesNotHoldAStarterAnAppNames(t *testing.T) {
	s := hubWith(HubUnit{Space: ApprovedSpace, Slug: "web", Toolchain: HubToolchain, Revisions: []HubRevision{{Num: 2, Data: webFile(t)}}})
	s.Named = map[string][]string{"web": {"shop"}}
	if _, _, err := s.Accepted(); !has(refusalsOf(err), StarterGone) {
		t.Fatalf("an unapproved copy held the starter: %v", err)
	}
	s.Units[0].Revisions[0].Approvals = approved(owner)
	if _, _, err := s.Accepted(); err != nil {
		t.Fatalf("an approved copy did not: %v", err)
	}
}
