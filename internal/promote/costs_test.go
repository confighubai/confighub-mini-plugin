package promote

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// cannedHub is a cub that answers each command with what a test put there,
// as a hub would, and an empty list otherwise.
type cannedHub struct {
	t   *testing.T
	dir string
}

func newCannedHub(t *testing.T) (cannedHub, cubclient.Client) {
	dir := t.TempDir()
	script := "#!/bin/sh\n[ \"$1\" = \"--context\" ] && shift 2\nkey=$(printf '%s_' \"$@\" | tr -c 'A-Za-z0-9' '_')\nif [ -f \"" + dir + "/$key\" ]; then cat \"" + dir + "/$key\"; else echo '[]'; fi\n"
	cub := filepath.Join(dir, "cub")
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return cannedHub{t, dir}, cubclient.Client{Cub: cub, Config: dir, Context: "test"}
}

var notKeyed = regexp.MustCompile(`[^A-Za-z0-9]`)

func (h cannedHub) answer(v any, args ...string) {
	h.t.Helper()
	key := ""
	for _, a := range append(args, "-o", "json") {
		key += notKeyed.ReplaceAllString(a, "_") + "_"
	}
	b, _ := json.Marshal(v)
	if err := os.WriteFile(filepath.Join(h.dir, key), b, 0o644); err != nil {
		h.t.Fatal(err)
	}
}

type obj = map[string]any

// costAt is a cost's claims, for a turn of a session started at a time.
func costAt(session string, start time.Time, calls int, in, cacheRead, out int64, sub ...int64) map[string]string {
	c := journal.TurnCost{Key: session + "@" + start.UTC().Format(time.RFC3339Nano), Session: session, Start: start,
		Usage: journal.Usage{Models: []string{"claude-opus-5-5"}, Calls: calls, Input: in - cacheRead, CacheRead: cacheRead, Output: out}}
	if len(sub) == 2 {
		c.Sub = &journal.Usage{Models: []string{"claude-sonnet-5-5"}, Calls: 1, Input: sub[0], Output: sub[1]}
	}
	return c.Claims()
}

func cannedAttestation(id, typ string, claims map[string]string, extra obj) obj {
	a := obj{"AttestationID": id, "Type": typ, "Result": "Pass", "UserID": "u-owner", "CreatedAt": "2026-11-11T23:00:00Z", "Claims": claims}
	for k, v := range extra {
		a[k] = v
	}
	return obj{"Attestation": a}
}

func cannedRevision(unit string, n int, by, at, source, desc string, atts []string, orders ...string) obj {
	am, om := obj{}, obj{}
	for _, a := range atts {
		am[a] = ""
	}
	for _, o := range orders {
		om[o] = ""
	}
	return obj{"Revision": obj{"UnitSlug": unit, "UnitID": "unit-" + unit, "RevisionNum": n, "UserID": by, "CreatedAt": at, "Source": source,
		"Description": desc, "Attestations": am, "ChangeOrders": om}}
}

// A hub with an app, api, whose agent, night-agent, made four turns' worth
// of changes: one in staging, which needs no approval, and three proposals
// for live, one approved, one refused and one still waiting. Into it are
// planted the faults a hub's records can hold: the same turn kept twice,
// costs kept with revisions their turns did not make, figures that cannot be
// true, a cost withdrawn, and a revision removed after its cost was kept.
func cannedCosts(t *testing.T) (*costHub, []map[string]any) {
	h, c := newCannedHub(t)
	day := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	t3, t4, t5, t6 := day, day.Add(time.Hour), day.Add(2*time.Hour), day.Add(3*time.Hour)
	at := func(t time.Time) string { return t.Add(time.Minute).Format(time.RFC3339Nano) }
	h.answer([]obj{{"User": obj{"UserID": "u-owner", "Username": "priya@example.com"}}}, "user", "list")
	h.answer([]obj{{"ServiceAccount": obj{"Slug": "night-agent", "UserID": "u-agent"}}}, "serviceaccount", "list")
	h.answer([]obj{{"Component": obj{"ComponentID": "c-api", "Slug": "api"}}, {"Component": obj{"ComponentID": "c-web", "Slug": "web"}}}, "component", "list")
	h.answer([]obj{{"Space": obj{"Slug": "api-base", "ComponentID": "c-api"}}, {"Space": obj{"Slug": "api-staging", "ComponentID": "c-api"}},
		{"Space": obj{"Slug": "web-local", "ComponentID": "c-web"}}}, "space", "list")
	h.answer([]obj{
		{"ChangeOrder": obj{"ChangeOrderID": "o-checkout", "Slug": "ask-checkout", "SpaceSlug": "api-base", "State": "New"}},
		{"ChangeOrder": obj{"ChangeOrderID": "o-debug", "Slug": "ask-debug", "SpaceSlug": "api-base", "State": "New"}},
		{"ChangeOrder": obj{"ChangeOrderID": "o-sale", "Slug": "ask-sale", "SpaceSlug": "api-base", "State": "Aborted", "AbortedReason": "not during the freeze"}},
	}, "changeorder", "list")
	for _, s := range []string{"api-base", "api-staging", "web-local"} {
		h.answer([]obj{{"Unit": obj{"Slug": "app"}}}, "unit", "list", "--space", s)
	}
	staging := costAt("night-api", t3, 1, 3020, 3000, 50)
	debug := costAt("night-api", t6, 1, 6050, 6000, 100)
	h.answer([]obj{
		cannedAttestation("a-t3", CostType, staging, nil),
		// The same turn's cost kept a second time, beside another revision.
		cannedAttestation("a-t3-again", CostType, staging, nil),
		// A cost kept with a revision made before its turn started.
		cannedAttestation("a-wrong-before", CostType, debug, nil),
	}, "attestation", "list", "--space", "api-staging")
	h.answer([]obj{
		cannedRevision("app", 1, "u-owner", day.Add(-time.Hour).Format(time.RFC3339Nano), "CloneUnit", "Cloned", nil),
		cannedRevision("app", 2, "u-owner", day.Add(-time.Hour).Format(time.RFC3339Nano), "Invoke", "api's staging, from .env.staging", []string{"a-wrong-before"}),
		cannedRevision("app", 3, "u-agent", at(t3), "Invoke", "more headroom in staging", []string{"a-t3"}),
		cannedRevision("app", 4, "u-agent", t3.Add(2*time.Minute).Format(time.RFC3339Nano), "Invoke", "more headroom again", []string{"a-t3-again"}),
	}, "revision", "list", "--space", "api-staging", "app")
	impossible := costAt("night-api", t5, 1, 10, 0, 1)
	impossible[journal.ClaimTokensOut] = "-7"
	withdrawn := costAt("night-api", t4.Add(30*time.Minute), 9, 900000, 0, 9000)
	h.answer([]obj{
		cannedAttestation("a-t5", CostType, costAt("night-api", t5, 1, 5040, 5000, 90), nil),
		cannedAttestation("a-t6", CostType, debug, nil),
		cannedAttestation("a-t4", CostType, costAt("night-api", t4, 1, 4530, 4000, 80, 700, 30), nil),
		cannedAttestation("a-impossible", CostType, impossible, nil),
		cannedAttestation("a-withdrawn", CostType, withdrawn, nil),
		cannedAttestation("a-revoke", "ModelUse", nil, obj{"RevokedAttestationID": "a-withdrawn"}),
		cannedAttestation("a-approve", "Approval", nil, obj{"ChangeOrderID": "o-checkout"}),
		// A cost kept with a revision a removed Unit took with it.
		cannedAttestation("a-removed", CostType, func() map[string]string {
			cl := costAt("night-api", t6.Add(time.Hour), 1, 700, 0, 7)
			cl[claimUnit], cl[claimRevision] = "gone", "2"
			return cl
		}(), nil),
	}, "attestation", "list", "--space", "api-base")
	h.answer([]obj{
		cannedRevision("app", 1, "u-owner", day.Add(-time.Hour).Format(time.RFC3339Nano), "CloneUnit", "Cloned", []string{"a-impossible"}),
		cannedRevision("app", 2, "u-agent", at(t4), "Invoke", "the sale", []string{"a-t4"}, "o-sale"),
		cannedRevision("app", 3, "u-agent", at(t5), "Invoke", "the new checkout", []string{"a-t5", "a-withdrawn"}, "o-checkout"),
		cannedRevision("app", 4, "u-agent", at(t6), "Invoke", "debug logging", []string{"a-t6", "a-approve"}, "o-debug", "o-sale"),
	}, "revision", "list", "--space", "api-base", "app")
	ch, spaces, err := readCostHub(c)
	if err != nil {
		t.Fatal(err)
	}
	ch.orderStates(spaces)
	return ch, spaces
}

// The three questions, answered from what the hub holds: each turn counted
// once, and every planted fault caught and named.
func TestCostQuestionsAreAnsweredFromTheHub(t *testing.T) {
	h, spaces := cannedCosts(t)
	var out bytes.Buffer
	if err := appCost(&out, h, spaces, "api", nil, "", true); err != nil {
		t.Fatal(err)
	}
	var app struct {
		ByAgentKey []costRow `json:"byAgentKey"`
		Total      costRow   `json:"total"`
		Costs      []Cost    `json:"costs"`
	}
	if err := json.Unmarshal(out.Bytes(), &app); err != nil {
		t.Fatal(err)
	}
	// Four turns by night-agent, and one whose revision was removed.
	want := map[string]costRow{
		"night-agent":        {Turns: 4, Calls: 5, TokensIn: 19340, CacheRead: 18000, TokensOut: 350},
		"(revision removed)": {Turns: 1, Calls: 1, TokensIn: 700, TokensOut: 7},
	}
	for _, r := range app.ByAgentKey {
		w := want[r.Name]
		w.Name = r.Name
		if r != w {
			t.Errorf("by key, %s: %+v, want %+v", r.Name, r, w)
		}
		delete(want, r.Name)
	}
	if len(want) > 0 {
		t.Errorf("by key, missing %v", want)
	}
	notCounted := map[string]string{}
	same := 0
	for _, c := range app.Costs {
		if c.Problem != "" {
			notCounted[c.Space+" r"+itoa(c.Revision)] = c.Problem
		}
		if c.Same {
			same++
		}
	}
	if same != 1 {
		t.Errorf("the turn kept twice: %d marked as counted elsewhere, want 1", same)
	}
	for where, why := range map[string]string{
		"api-staging r2": "made before the turn started",
		"api-base r1":    "cannot be true",
		"api-base r3":    "withdrawn",
	} {
		if !strings.Contains(notCounted[where], why) {
			t.Errorf("%s: not counted for %q, want %q (all: %v)", where, notCounted[where], why, notCounted)
		}
	}
	if len(notCounted) != 3 {
		t.Errorf("not counted: %v", notCounted)
	}

	out.Reset()
	if err := agentCost(&out, h, spaces, "night-agent", nil, "", true); err != nil {
		t.Fatal(err)
	}
	var agent struct {
		ByOutcome []costRow `json:"byOutcome"`
		Nowhere   int64     `json:"refusedOrWaitingTokens"`
	}
	if err := json.Unmarshal(out.Bytes(), &agent); err != nil {
		t.Fatal(err)
	}
	outcome := map[string]costRow{}
	for _, r := range agent.ByOutcome {
		outcome[r.Name] = r
	}
	for state, w := range map[string]costRow{
		stateRefused:  {Name: stateRefused, Turns: 1, Calls: 2, TokensIn: 5230, CacheRead: 4000, TokensOut: 110},
		stateWaiting:  {Name: stateWaiting, Turns: 1, Calls: 1, TokensIn: 6050, CacheRead: 6000, TokensOut: 100},
		stateApproved: {Name: stateApproved, Turns: 1, Calls: 1, TokensIn: 5040, CacheRead: 5000, TokensOut: 90},
		stateDirect:   {Name: stateDirect, Turns: 1, Calls: 1, TokensIn: 3020, CacheRead: 3000, TokensOut: 50},
	} {
		if outcome[state] != w {
			t.Errorf("%s: %+v, want %+v", state, outcome[state], w)
		}
	}
	if agent.Nowhere != 5340+6150 {
		t.Errorf("refused or waiting: %d tokens, want %d", agent.Nowhere, 5340+6150)
	}

	out.Reset()
	if err := agentCost(&out, h, spaces, "night-agent", nil, "", false); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"  refused                               1      2      5,230       4,000         110",
		"Refused or still waiting: 11,490 of 19,690 tokens (58%), in 2 of 4 turns.",
		"the same turn as a revision counted above, so counted once",
	} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("the agent's table does not say %q:\n%s", line, out.String())
		}
	}
}

// The one revision's line says what the whole turn that made it cost.
func TestOneRevisionsCost(t *testing.T) {
	h, _ := cannedCosts(t)
	lines := h.revisionCost("api-staging", obj{"UnitSlug": "app", "RevisionNum": float64(3)})
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "claude-opus-5-5, 1 call; 3,020 tokens in (3,000 from the cache), 50 out. The whole turn that made it: agent session night-ap") {
		t.Errorf("revision 3: %q", lines)
	}
	lines = h.revisionCost("api-staging", obj{"UnitSlug": "app", "RevisionNum": float64(2)})
	if len(lines) != 1 || !strings.Contains(lines[0], "not counted: it is kept with revision 2, made before the turn started") {
		t.Errorf("revision 2: %q", lines)
	}
	lines = h.revisionCost("api-base", obj{"UnitSlug": "app", "RevisionNum": float64(4)})
	if len(lines) != 1 || !strings.Contains(lines[0], "6,050 tokens in") {
		t.Errorf("revision 4: %q", lines)
	}
}

// Money only from the person's own file: about, a turn whose model the file
// does not price is said to be not priced, and a bad file is refused.
func TestPricesComeOnlyFromThePersonsFile(t *testing.T) {
	h, spaces := cannedCosts(t)
	path := filepath.Join(t.TempDir(), "prices.json")
	if err := os.WriteFile(path, []byte(`{"claude-opus-5-5": {"in": 5, "cacheRead": 0.5, "cacheWrite": 6.25, "out": 25}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := readPrices(path)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := appCost(&out, h, spaces, "api", p, path, false); err != nil {
		t.Fatal(err)
	}
	// The refused turn's subagent ran on a model the file does not price.
	for _, want := range []string{"About $", "(1 not priced)", "about what the tokens cost at the prices in " + path} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q:\n%s", want, out.String())
		}
	}
	if err := os.WriteFile(path, []byte(`{"claude-opus-5-5": {"in": -5}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readPrices(path); err == nil {
		t.Error("a price below zero was taken")
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
