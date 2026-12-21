package promote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const person, agentKey = "person-1", "agent-1"

func startingMark() StartingValues {
	return StartingValues{Unit: "app", Revision: 3, WrittenBy: "an agent in session 1a2b3c4d, 2026-11-11 10:02 UTC, in .env", Approvers: []string{person}}
}

func revisionsAbout(n int, ids ...string) []map[string]any {
	about := map[string]any{}
	for _, id := range ids {
		about[id] = ""
	}
	return []map[string]any{{"Revision": map[string]any{"RevisionNum": float64(n), "Attestations": about}}}
}

func attestation(id, user string, extra map[string]any) map[string]any {
	a := map[string]any{"AttestationID": id, "Type": "Approval", "Result": "Pass", "UserID": user, "CreatedAt": "2026-11-11T10:20:00Z"}
	for k, v := range extra {
		a[k] = v
	}
	return map[string]any{"Attestation": a}
}

// Only a person's approval of that exact revision counts: not another
// revision's, not a refusal, not the agent's key, not one withdrawn or
// expired, and not a record of a withdrawal.
func TestOnlyAPersonsApprovalOfThatExactRevisionCounts(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	m := startingMark()
	if by, _ := startingApproval(m, revisionsAbout(3, "a1"), []map[string]any{attestation("a1", person, nil)}, now); by != person {
		t.Fatal("the person's approval of the revision did not count")
	}
	cases := map[string]struct {
		revs []map[string]any
		atts []map[string]any
	}{
		"another revision":    {revisionsAbout(4, "a1"), []map[string]any{attestation("a1", person, nil)}},
		"a refusal":           {revisionsAbout(3, "a1"), []map[string]any{attestation("a1", person, map[string]any{"Result": "Fail"})}},
		"the agent's key":     {revisionsAbout(3, "a1"), []map[string]any{attestation("a1", agentKey, nil)}},
		"another kind":        {revisionsAbout(3, "a1"), []map[string]any{attestation("a1", person, map[string]any{"Type": "SecurityReview"})}},
		"withdrawn":           {revisionsAbout(3, "a1"), []map[string]any{attestation("a1", person, nil), attestation("a2", person, map[string]any{"RevokedAttestationID": "a1"})}},
		"a withdrawal itself": {revisionsAbout(3, "a2"), []map[string]any{attestation("a2", person, map[string]any{"RevokedAttestationID": "a0"})}},
		"expired":             {revisionsAbout(3, "a1"), []map[string]any{attestation("a1", person, map[string]any{"ExpiresAt": "2026-11-11T11:00:00Z"})}},
		"none about it":       {revisionsAbout(3), []map[string]any{attestation("a1", person, nil)}},
	}
	for name, c := range cases {
		if by, _ := startingApproval(m, c.revs, c.atts, now); by != "" {
			t.Errorf("%s counted as the person's approval", name)
		}
	}
}

func (f pullFixture) mark(t *testing.T, m StartingValues, attestations []map[string]any) {
	t.Helper()
	body, _ := json.Marshal(m)
	space, _ := json.Marshal(map[string]any{"Space": map[string]any{"Slug": "api-live", "Annotations": map[string]any{startingKey: string(body)}}})
	var ids []string
	for _, a := range attestations {
		ids = append(ids, a["Attestation"].(map[string]any)["AttestationID"].(string))
	}
	revs, _ := json.Marshal(revisionsAbout(m.Revision, ids...))
	atts, _ := json.Marshal(attestations)
	for name, content := range map[string][]byte{"space.json": space, "revisions.json": revs, "attestations.json": atts} {
		if err := os.WriteFile(filepath.Join(f.source, name), content, 0644); err != nil {
			t.Fatal(err)
		}
	}
}

// cub mini pull does not write starting values a person has not approved,
// and says why, who wrote them and the command that approves them; once the
// person approved that revision, it writes them.
func TestPullRefusesStartingValuesUntilAPersonApprovesThem(t *testing.T) {
	f := newPullFixture(t)
	m := startingMark()
	m.Revision = 5
	f.mark(t, m, nil)
	err := f.pull()
	if err == nil {
		t.Fatal("starting values nobody approved were pulled")
	}
	for _, said := range []string{"starting values, not approved", "revision 5 of app", m.WrittenBy, "cub mini approve api-live", "not pulled"} {
		if !strings.Contains(err.Error(), said) {
			t.Errorf("the refusal does not say %q: %v", said, err)
		}
	}
	if _, e := os.Stat(filepath.Join(f.dest, "app.env")); !os.IsNotExist(e) {
		t.Fatal("a file was written")
	}
	f.mark(t, m, []map[string]any{attestation("a1", agentKey, nil)})
	if f.pull() == nil {
		t.Fatal("the agent's key's approval let the starting values through")
	}
	f.mark(t, m, []map[string]any{attestation("a1", person, nil)})
	if err := f.pull(); err != nil {
		t.Fatalf("approved starting values were not pulled: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.dest, "app.env")); string(b) != "TIMEOUT=30\n" {
		t.Fatalf("pulled %q", b)
	}
}

// Where it cannot tell whether the starting values were approved, a pull
// writes nothing.
func TestPullWritesNothingWhenItCannotTellWhetherTheyWereApproved(t *testing.T) {
	f := newPullFixture(t)
	f.mark(t, startingMark(), nil)
	if err := os.WriteFile(filepath.Join(f.source, "attestations.json"), []byte("not json"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := f.pull(); err == nil || !strings.Contains(err.Error(), "not pulled") {
		t.Fatalf("pulled without knowing: %v", err)
	}
	if _, e := os.Stat(filepath.Join(f.dest, "app.env")); !os.IsNotExist(e) {
		t.Fatal("a file was written")
	}
}

// A Release is what a cluster pulls: none is published of starting values
// a person has not approved.
func TestNoReleaseOfStartingValuesNotApproved(t *testing.T) {
	f := newPullFixture(t)
	f.mark(t, startingMark(), nil)
	app := App{Name: "api", Cub: f.cub, Config: os.Getenv("CUB_CONFIG"), Context: "hub"}
	_, err := app.Publish(Review{}, "api-live")
	if err == nil || !strings.Contains(err.Error(), "no Release was published") || !strings.Contains(err.Error(), "starting values, not approved") {
		t.Fatalf("a Release of unapproved starting values was attempted: %v", err)
	}
}
