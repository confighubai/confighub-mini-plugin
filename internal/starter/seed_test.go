package starter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// fakeHub is a cub that keeps Spaces, Components and ChangeWorkflows as files
// in a folder, logs every command, and fails the commands that contain fail.
func fakeHub(t *testing.T, fail string, has ...string) (cubclient.Client, string, func() []string) {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, h := range has {
		if err := os.WriteFile(filepath.Join(state, h), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(dir, "log")
	script := `#!/bin/sh
shift 2
S="` + state + `"
echo "$*" >> "` + log + `"
case "$*" in *"` + fail + `"*) [ -n "` + fail + `" ] && { echo "failed" >&2; exit 1; } ;; esac
case "$1 $2" in
  "context get") echo '"owner@example.com"' ;;
  "space get") [ -e "$S/space-$3" ] ;;
  "space create") [ "$4" = "--allow-exists" ] && { touch "$S/space-$3"; exit 0; }; [ -e "$S/space-$3" ] && exit 1; touch "$S/space-$3" ;;
  "space delete") rm "$S/space-$3" ;;
  "component get") [ -e "$S/component-$3" ] ;;
  "component create") [ -e "$S/component-$3" ] && exit 1; touch "$S/component-$3" ;;
  "component delete") rm "$S/component-$3" ;;
  "changeworkflow get") [ -e "$S/workflow-$5" ] ;;
  "changeworkflow delete") rm "$S/workflow-$5" ;;
  "variant create") touch "$S/space-starters-approved" ;;
  "mini require-approval") touch "$S/workflow-starters-approved-approval" ;;
esac
`
	cub := filepath.Join(dir, "cub")
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return cubclient.Client{Cub: cub, Config: dir, Context: "hub"}, state, func() []string {
		b, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

func exists(state, name string) bool {
	_, err := os.Stat(filepath.Join(state, name))
	return err == nil
}

// An app named starters owns the Component starters and the Space
// starters-base. Bringing the starters in refuses, naming them, and deletes
// nothing of the app's.
func TestSeedingRefusesWhereAnAppOwnsTheNames(t *testing.T) {
	c, state, log := fakeHub(t, "", "component-starters", "space-starters-base", "space-starters-live")
	_, err := SeedHub(c, shipped(t))
	if err == nil || !strings.Contains(err.Error(), "the Component starters") || !strings.Contains(err.Error(), "the Space starters-base") {
		t.Errorf("not refused by name: %v", err)
	}
	for _, h := range []string{"component-starters", "space-starters-base", "space-starters-live"} {
		if !exists(state, h) {
			t.Errorf("the app's %s was deleted", h)
		}
	}
	for _, l := range log() {
		if strings.Contains(l, "delete") || strings.Contains(l, "create") {
			t.Errorf("wrote to the hub: %s", l)
		}
	}
}

// A seeding that fails takes back what it made in this run, and only that:
// the Space workflows, which it did not make, stays.
func TestAFailedSeedingDeletesOnlyWhatItMade(t *testing.T) {
	for _, at := range []string{"component create", "space create starters-base", "unit create", "variant create", "mini require-approval"} {
		t.Run(at, func(t *testing.T) {
			c, state, log := fakeHub(t, at, "space-workflows", "space-other-base")
			if _, err := SeedHub(c, shipped(t)); err == nil {
				t.Fatal("no error")
			}
			for _, h := range []string{"component-starters", "space-starters-base", "space-starters-approved", "workflow-starters-approved-approval"} {
				if exists(state, h) {
					t.Errorf("%s was left", h)
				}
			}
			if !exists(state, "space-workflows") || !exists(state, "space-other-base") {
				t.Errorf("deleted what it did not make")
			}
			made := map[string]bool{}
			for _, l := range log() {
				if f := strings.Fields(l); len(f) > 2 && f[1] == "create" {
					made[f[0]+" "+f[2]] = true
				}
				if f := strings.Fields(l); len(f) > 2 && f[1] == "delete" {
					name := f[2]
					if f[0] == "changeworkflow" {
						name = f[4]
					}
					if f[0] == "space" && !made["space "+name] && !(name == ApprovedSpace && made["variant approved"]) {
						t.Errorf("deleted the Space %s, which it did not make: %s", name, l)
					}
					if f[0] == "component" && !made["component "+name] {
						t.Errorf("deleted the Component %s, which it did not make", name)
					}
				}
			}
		})
	}
}

// migratedHub is a cub for a hub that kept its starters as Units of the Space
// starters, under workflows/starters-approval, and has them also as the
// Component's Variant, under workflows/starters-approved-approval. The
// legacy web is version 1, approved by the owner; the Variant's web is
// version 2, approved by variantBy.
func migratedHub(t *testing.T, legacyRule, newRule, variantBy string) cubclient.Client {
	t.Helper()
	dir := t.TempDir()
	v1, v2 := filepath.Join(dir, "v1.yaml"), filepath.Join(dir, "v2.yaml")
	if err := os.WriteFile(v1, webFile(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v2, bump(t, "2", "3"), 0o644); err != nil {
		t.Fatal(err)
	}
	rule := func(ids string) string {
		return `{"ChangeWorkflow":{"AttestationPrerequisites":[{"FromUserIDs":[` + ids + `]}]}}`
	}
	script := `#!/bin/sh
shift 2
case "$*" in
  "component list -o json"|"user list -o json"|"unit list --space starters-base -o json"|"attestation list --space starters-base -o json") echo '[]' ;;
  "space get "*) exit 0 ;;
  "changeworkflow get --space workflows starters-approval -o json") echo '` + rule(legacyRule) + `' ;;
  "changeworkflow get --space workflows starters-approved-approval -o json") echo '` + rule(newRule) + `' ;;
  "attestation list --space starters -o json") echo '[{"Attestation":{"AttestationID":"a0","UserID":"owner-id","Type":"Approval","Result":"Pass"}}]' ;;
  "attestation list --space starters-approved -o json") echo '[{"Attestation":{"AttestationID":"a1","UserID":"` + variantBy + `","Type":"Approval","Result":"Pass"}}]' ;;
  "unit list --space starters -o json"|"unit list --space starters-approved -o json") echo '[{"Unit":{"Slug":"web","ToolchainType":"AppConfig/YAML"}}]' ;;
  "revision list web --space starters -o json") echo '[{"Revision":{"RevisionNum":2,"UserID":"bot-id","Attestations":{"a0":{}}}}]' ;;
  "revision list web --space starters-approved -o json") echo '[{"Revision":{"RevisionNum":1,"UserID":"bot-id"}},{"Revision":{"RevisionNum":2,"UserID":"bot-id","Attestations":{"a1":{}}}}]' ;;
  "revision data web 2 --space starters") cat "` + v1 + `" ;;
  "revision data web 2 --space starters-approved") cat "` + v2 + `" ;;
  "revision data "*) ;;
  *) exit 1 ;;
esac
`
	cub := filepath.Join(dir, "cub")
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return cubclient.Client{Cub: cub, Config: dir, Context: "hub"}
}

func acceptedWeb(t *testing.T, c cubclient.Client) *Manifest {
	t.Helper()
	s, err := ReadHub(c)
	if err != nil {
		t.Fatal(err)
	}
	ms, _, err := s.Accepted()
	if err != nil || len(ms) != 1 {
		t.Fatalf("%v %v", ms, err)
	}
	return ms[0]
}

// Someone removed from the Variant's rule, whom the old rule still names,
// cannot make a revision in the Variant a version: an approval counts only
// under the rule that governs the revision. The legacy version stays the
// starter.
func TestAnApprovalCountsOnlyUnderTheRuleOfItsRevision(t *testing.T) {
	m := acceptedWeb(t, migratedHub(t, `"owner-id","old-id"`, `"owner-id"`, "old-id"))
	if m.Version != 1 || m.Hub.SpaceName() != HubSpace {
		t.Fatalf("an approval the Variant's rule does not name made version %d in %s", m.Version, m.Hub.SpaceName())
	}
	if m := acceptedWeb(t, migratedHub(t, `"owner-id","old-id"`, `"owner-id"`, "owner-id")); m.Version != 2 || m.Hub.SpaceName() != ApprovedSpace {
		t.Fatalf("the owner's approval in the Variant did not count: version %d in %s", m.Version, m.Hub.SpaceName())
	}
}

// An approval in the Variant that does not count, such as an agent's own,
// does not take the starter from where it was kept.
func TestAnApprovalThatDoesNotCountLeavesTheLegacyStarter(t *testing.T) {
	m := acceptedWeb(t, migratedHub(t, `"owner-id"`, `"owner-id"`, "bot-id"))
	if m.Version != 1 || m.Hub.SpaceName() != HubSpace {
		t.Fatalf("an agent's approval moved the starter: version %d in %s", m.Version, m.Hub.SpaceName())
	}
}
