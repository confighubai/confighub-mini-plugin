package promote

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// The test binary is also the fake cub of these tests: run with MINI_FAKE_HUB
// naming a state file, it answers as a hub would and keeps what it is told,
// so that a test can run commands in one order and then in another, and see
// the rights each key holds after each.
func init() {
	if state := os.Getenv("MINI_FAKE_HUB"); state != "" {
		os.Exit(fakeHubMain(state, os.Args[1:]))
	}
}

type fakeSpace struct {
	ID, ComponentID, Upstream string
	Labels                    map[string]string
	Perms                     map[string]map[string]bool
}

type fakeLink struct {
	Slug       string
	AutoUpdate bool
}

type fakeState struct {
	Spaces    map[string]*fakeSpace
	Component struct {
		ID, Slug string
		Required bool
		Allowed  []string
	}
	Workflows map[string]map[string]bool // slug: stage → waits for an approval
	Accounts  map[string]string          // slug → user ID
	Links     map[string][]fakeLink      // Space → its Links
}

func fakeHubMain(path string, args []string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var st fakeState
	if err := json.Unmarshal(b, &st); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(args) > 1 && args[0] == "--context" {
		args = args[2:]
	}
	var plain []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-o" {
			i++
			continue
		}
		plain = append(plain, args[i])
	}
	out, code := st.answer(plain)
	if code == 0 {
		b, _ := json.Marshal(st)
		if err := os.WriteFile(path, b, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	if out != nil {
		b, _ := json.Marshal(out)
		fmt.Println(string(b))
	}
	return code
}

func (st *fakeState) space(s *fakeSpace, slug string) map[string]any {
	perms := map[string]any{}
	for a, ids := range s.Perms {
		got := map[string]any{}
		for id, ok := range ids {
			if ok {
				got[id] = true
			}
		}
		perms[a] = map[string]any{"UserIDs": got}
	}
	return map[string]any{"Slug": slug, "SpaceID": s.ID, "ComponentID": s.ComponentID, "Labels": s.Labels,
		"Annotations": map[string]any{"UpstreamSpaceID": s.Upstream}, "Permissions": perms}
}

func (st *fakeState) answer(a []string) (any, int) {
	cmd := strings.Join(a, " ")
	switch {
	case cmd == "user list":
		return []any{map[string]any{"User": map[string]any{"UserID": "u-sam", "Username": "sam"}}}, 0
	case cmd == "context get":
		return map[string]any{"coordinate": map[string]any{"user": "sam"}}, 0
	case cmd == "serviceaccount list":
		var out []any
		for slug, id := range st.Accounts {
			out = append(out, map[string]any{"ServiceAccount": map[string]any{"Slug": slug, "UserID": id}})
		}
		return out, 0
	case strings.HasPrefix(cmd, "space list --where "):
		where := strings.TrimPrefix(cmd, "space list --where ")
		var out []any
		for slug, s := range st.Spaces {
			if where == "Slug = '"+slug+"'" || (s.ComponentID != "" && where == "ComponentID = '"+s.ComponentID+"'") {
				out = append(out, map[string]any{"Space": st.space(s, slug)})
			}
		}
		return out, 0
	case len(a) == 3 && a[0] == "space" && a[1] == "get":
		s, ok := st.Spaces[a[2]]
		if !ok {
			fmt.Fprintf(os.Stderr, "space %q not found\n", a[2])
			return nil, 1
		}
		return map[string]any{"Space": st.space(s, a[2])}, 0
	case len(a) > 2 && a[0] == "space" && a[1] == "update":
		rest := a[2:]
		if rest[0] == "--patch" {
			rest = rest[1:]
		}
		s, ok := st.Spaces[rest[0]]
		if !ok {
			return nil, 1
		}
		for i := 1; i < len(rest); i++ {
			grant := ""
			switch {
			case rest[i] == "--label" && i+1 < len(rest):
				k, v, _ := strings.Cut(rest[i+1], "=")
				if s.Labels == nil {
					s.Labels = map[string]string{}
				}
				s.Labels[k] = v
				i++
				continue
			case rest[i] == "--permission" && i+1 < len(rest):
				grant = rest[i+1]
				i++
			case strings.HasPrefix(rest[i], "--permission="):
				grant = strings.TrimPrefix(rest[i], "--permission=")
			default:
				continue
			}
			remove := strings.HasPrefix(grant, "-")
			action, who, _ := strings.Cut(strings.TrimPrefix(grant, "-"), ":")
			id := st.Accounts[strings.TrimPrefix(who, "serviceaccount:")]
			if s.Perms == nil {
				s.Perms = map[string]map[string]bool{}
			}
			if s.Perms[action] == nil {
				s.Perms[action] = map[string]bool{}
			}
			if remove {
				delete(s.Perms[action], id)
			} else {
				s.Perms[action][id] = true
			}
		}
		return nil, 0
	case len(a) == 3 && a[0] == "component" && a[1] == "get" && (a[2] == st.Component.ID || a[2] == st.Component.Slug):
		var allowed []any
		for _, w := range st.Component.Allowed {
			allowed = append(allowed, w)
		}
		return map[string]any{"Component": map[string]any{"Slug": st.Component.Slug, "ComponentID": st.Component.ID,
			"ChangeWorkflowRequired": st.Component.Required, "AllowedChangeWorkflowIDs": allowed}}, 0
	case len(a) > 2 && a[0] == "component" && a[1] == "update" && os.Getenv("MINI_FAKE_REFUSE_COMPONENT") != "":
		fmt.Fprintln(os.Stderr, "HTTP 403: you may not change this Component")
		return nil, 1
	case len(a) > 2 && a[0] == "component" && a[1] == "update":
		for i, x := range a {
			switch {
			case x == "--change-workflow-required" || x == "--require-change-workflow":
				st.Component.Required = true
			case x == "--allowed-change-workflow" && i+1 < len(a):
				// As cub does: each one named is added, and one named with a
				// leading "-" is no longer allowed.
				for _, w := range strings.Split(a[i+1], ",") {
					slug := strings.TrimPrefix(strings.TrimPrefix(w, "-"), "workflows/")
					var kept []string
					for _, have := range st.Component.Allowed {
						if have != slug {
							kept = append(kept, have)
						}
					}
					if !strings.HasPrefix(w, "-") {
						kept = append(kept, slug)
					}
					st.Component.Allowed = kept
				}
			}
		}
		return nil, 0
	case len(a) > 4 && a[0] == "changeworkflow" && a[1] == "create":
		slug, stages := a[4], map[string]bool{}
		for i, x := range a {
			if x == "--stage" && i+1 < len(a) {
				stages[a[i+1]] = false
			}
			if x == "--stage-prerequisites" && i+1 < len(a) {
				name, _, _ := strings.Cut(a[i+1], "=")
				stages[name] = true
			}
		}
		if _, ok := st.Workflows[slug]; !ok {
			st.Workflows[slug] = stages
		}
		return nil, 0
	case len(a) == 5 && a[0] == "changeworkflow" && a[1] == "get":
		stages, ok := st.Workflows[a[4]]
		if !ok {
			return nil, 1
		}
		var list []any
		for name, waits := range stages {
			stage := map[string]any{"Name": name}
			if waits {
				stage["Prerequisites"] = []any{map[string]any{"Kind": "approval"}}
			}
			list = append(list, stage)
		}
		return map[string]any{"ChangeWorkflow": map[string]any{"Slug": a[4], "Stages": list}}, 0
	case len(a) == 6 && a[0] == "link" && a[1] == "list":
		var out []any
		for _, l := range st.Links[a[3]] {
			if a[5] == "Slug = '"+l.Slug+"'" {
				out = append(out, map[string]any{"Link": map[string]any{"Slug": l.Slug, "AutoUpdate": l.AutoUpdate}})
			}
		}
		return out, 0
	case len(a) > 4 && a[0] == "link" && a[1] == "update" && strings.Contains(cmd, "--no-auto-update"):
		for i, l := range st.Links[a[3]] {
			if l.Slug == a[4] {
				st.Links[a[3]][i].AutoUpdate = false
			}
		}
		return nil, 0
	}
	fmt.Fprintf(os.Stderr, "the fake hub does not know: %s\n", cmd)
	return nil, 1
}

// newFakeHub is an app, api, with a base and three copies made from it,
// staging, live and canary, none behind an approval yet; an agent's service
// account, bot, with no rights yet; and a pull key that reads live.
func newFakeHub(t *testing.T) (cubclient.Client, string) {
	t.Helper()
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cub := filepath.Join(dir, "cub")
	if err := os.WriteFile(cub, []byte("#!/bin/sh\nexec "+exe+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := fakeState{Spaces: map[string]*fakeSpace{
		"workflows": {ID: "sw"},
		"api-base":  {ID: "s0", ComponentID: "c1"},
	}, Workflows: map[string]map[string]bool{}, Accounts: map[string]string{"bot": "u-bot", "pull": "u-pull"},
		Links: map[string][]fakeLink{"api-live": {{Slug: "needs-postgres", AutoUpdate: true}}}}
	st.Component.ID, st.Component.Slug = "c1", "api"
	for i, v := range []string{"staging", "live", "canary"} {
		st.Spaces["api-"+v] = &fakeSpace{ID: fmt.Sprintf("s%d", i+1), ComponentID: "c1", Upstream: "s0", Labels: map[string]string{"Variant": v}}
	}
	st.Spaces["api-live"].Perms = map[string]map[string]bool{"View": {"u-pull": true}, "ViewChildren": {"u-pull": true}}
	state := filepath.Join(dir, "hub.json")
	b, _ := json.Marshal(st)
	if err := os.WriteFile(state, b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MINI_FAKE_HUB", state)
	t.Setenv("CUB_CONFIG", dir)
	t.Setenv("CUB_CONTEXT", "hub")
	return cubclient.Client{Cub: cub, Config: dir, Context: "hub"}, state
}

func rightsOf(t *testing.T, state, space, userID string) []string {
	t.Helper()
	b, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	var st fakeState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	var out []string
	for a, ids := range st.Spaces[space].Perms {
		if ids[userID] {
			out = append(out, a)
		}
	}
	sort.Strings(out)
	return out
}

func allowedOf(t *testing.T, state string) []string {
	t.Helper()
	b, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	var st fakeState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	return st.Component.Allowed
}

func gate(t *testing.T, c cubclient.Client, variant string, agent bool) string {
	t.Helper()
	var err error
	out := capture(t, func() { err = RequireApproval(c.Cub, []string{"api", "--variant", variant}, agent) })
	if err != nil {
		t.Fatalf("require-approval %s: %v\n%s", variant, err, out)
	}
	return out
}

func makeAgent(t *testing.T, c cubclient.Client, variant string) []string {
	t.Helper()
	gate(t, c, variant, true)
	grants, also, err := AgentGrants(c, "api", variant, "serviceaccount:bot")
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grants {
		if _, err := c.Run(g...); err != nil {
			t.Fatalf("%v: %v", g, err)
		}
	}
	return also
}

var readAndAsk = []string{"Use", "UseChildren", "View", "ViewChildren"}

func TestAgentKeyCanEditAnAssignedTryWithoutOpeningLive(t *testing.T) {
	c, state := newFakeHub(t)
	b, _ := os.ReadFile(state)
	var st fakeState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	st.Spaces["api-try-scratch"] = &fakeSpace{ID: "s-try", ComponentID: "c1", Upstream: "s1", Labels: map[string]string{"Variant": "try-scratch"}}
	st.Spaces["api-orphan"] = &fakeSpace{ID: "s-orphan", ComponentID: "c1", Upstream: "missing", Labels: map[string]string{"Variant": "orphan"}}
	b, _ = json.Marshal(st)
	if err := os.WriteFile(state, b, 0o600); err != nil {
		t.Fatal(err)
	}
	also := makeAgent(t, c, "live")
	if !contains(also, "api-try-scratch") {
		t.Fatalf("an existing open try was not assigned: %v", also)
	}
	if got := rightsOf(t, state, "api-try-scratch", "u-bot"); !contains(got, "Edit") {
		t.Fatalf("assigned try is not editable: %v", got)
	}
	if got := rightsOf(t, state, "api-live", "u-bot"); !reflect.DeepEqual(got, readAndAsk) {
		t.Fatalf("live rights widened: %v", got)
	}
	if got := rightsOf(t, state, "api-orphan", "u-bot"); len(got) > 0 {
		t.Fatalf("unrelated space assigned: %v", got)
	}
	gate(t, c, "try-scratch", false)
	if got := rightsOf(t, state, "api-try-scratch", "u-bot"); !reflect.DeepEqual(got, readAndAsk) {
		t.Fatalf("gating the try did not revoke writes: %v", got)
	}
}

func TestOpenCopiesDoNotGrantWritesWhenAWorkflowCannotBeRead(t *testing.T) {
	c, state := newFakeHub(t)
	b, _ := os.ReadFile(state)
	var st fakeState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	st.Component.Allowed = []string{"missing-workflow"}
	b, _ = json.Marshal(st)
	if err := os.WriteFile(state, b, 0o600); err != nil {
		t.Fatal(err)
	}
	open, err := OpenCopies(c, "api")
	if err != nil || len(open) != 0 {
		t.Fatalf("could not establish absence of a gate, but opened %v (%v)", open, err)
	}
}

// The agent's key made first, while live and canary wait for nothing, may
// change them; putting live behind an approval afterwards takes that away,
// and so does canary's later. The pull key keeps reading live.
func TestGatingACopyLaterTakesAwayTheAgentsRightToChangeIt(t *testing.T) {
	c, state := newFakeHub(t)
	if also := makeAgent(t, c, "staging"); !reflect.DeepEqual(also, []string{"api-canary", "api-live"}) {
		t.Fatalf("the key was made to change %v at once, want canary and live, which wait for nothing yet", also)
	}
	if got := rightsOf(t, state, "api-live", "u-bot"); !contains(got, "Edit") {
		t.Fatalf("before live is gated the key changes it, as it waits for nothing; got %v", got)
	}
	out := gate(t, c, "live", false)
	if got := rightsOf(t, state, "api-live", "u-bot"); !reflect.DeepEqual(got, readAndAsk) {
		t.Errorf("once live is behind an approval the agent's key holds %v on it, want only %v", got, readAndAsk)
	}
	if got := rightsOf(t, state, "api-live", "u-pull"); !reflect.DeepEqual(got, []string{"View", "ViewChildren"}) {
		t.Errorf("the pull key's rights on live changed to %v", got)
	}
	for _, want := range []string{
		"The key bot could change api-live with no approval; it no longer can.",
		"The agent bot may change api-base and api-canary at once; api-live and api-staging only by a change order that a person approves.",
		"api-live's Link to its postgres provider no longer updates it by itself",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("require-approval live does not say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "The key pull") {
		t.Errorf("the pull key, which only reads live, is named as changed:\n%s", out)
	}
	out = gate(t, c, "canary", false)
	if got := rightsOf(t, state, "api-canary", "u-bot"); !reflect.DeepEqual(got, readAndAsk) {
		t.Errorf("once canary is behind an approval the agent's key holds %v on it, want only %v", got, readAndAsk)
	}
	if want := "The agent bot may change api-base at once; api-canary and api-live and api-staging only by a change order that a person approves."; !strings.Contains(out, want) {
		t.Errorf("require-approval canary does not say %q:\n%s", want, out)
	}
	if got := rightsOf(t, state, "api-base", "u-bot"); !contains(got, "Edit") {
		t.Errorf("the agent lost its right to change the base: %v", got)
	}
}

// Live gated first, then the agent's key: it changes the base and canary,
// which waits for nothing, and not live; canary gated later leaves it the base.
func TestAKeyMadeAfterTheGateChangesOnlyWhatWaitsForNothing(t *testing.T) {
	c, state := newFakeHub(t)
	if out := gate(t, c, "live", false); strings.Contains(out, "The key") || strings.Contains(out, "The agent") {
		t.Errorf("no agent's key existed to change, yet:\n%s", out)
	}
	if allowed := allowedOf(t, state); !contains(allowed, "api-staging") || !contains(allowed, "api-canary") {
		t.Fatalf("gating live made no way into staging and canary that waits for nothing: %v", allowed)
	}
	if also := makeAgent(t, c, "staging"); !reflect.DeepEqual(also, []string{"api-canary"}) {
		t.Fatalf("the key was made to change %v at once, want canary only", also)
	}
	// The way into staging that waited for nothing would take a change order
	// past staging's approval; once staging is gated it is no longer allowed.
	if allowed := allowedOf(t, state); contains(allowed, "api-staging") || !contains(allowed, "api-staging-approval") || !contains(allowed, "api-canary") {
		t.Errorf("once staging is gated the Component allows %v; want its approval, and no way into it that waits for nothing", allowed)
	}
	for space, want := range map[string][]string{"api-live": nil, "api-staging": readAndAsk, "api-canary": {"Edit", "EditChildren", "View", "ViewChildren"}} {
		if got := rightsOf(t, state, space, "u-bot"); !reflect.DeepEqual(got, want) {
			t.Errorf("the key holds %v on %s, want %v", got, space, want)
		}
	}
	out := gate(t, c, "canary", false)
	if got := rightsOf(t, state, "api-canary", "u-bot"); !reflect.DeepEqual(got, readAndAsk) {
		t.Errorf("once canary is behind an approval the key holds %v on it, want %v", got, readAndAsk)
	}
	if got := rightsOf(t, state, "api-live", "u-bot"); got != nil {
		t.Errorf("gating canary gave the key %v on live, which it never had", got)
	}
	if want := "The agent bot may change api-base at once; api-canary and api-staging only by a change order that a person approves."; !strings.Contains(out, want) {
		t.Errorf("require-approval canary does not say %q:\n%s", want, out)
	}
	// A right given by hand, past the gate, is named by cub mini reach.
	if _, err := c.Run("space", "update", "api-live", "--permission", "Edit:serviceaccount:bot"); err != nil {
		t.Fatal(err)
	}
	lines := PastLines(c, []string{"api-base", "api-live"})
	if want := []string{"It can change api-live with no approval, though api-live waits for one: cub mini require-approval api --variant live takes that away."}; !reflect.DeepEqual(lines, want) {
		t.Errorf("reach's lines are %q, want %q", lines, want)
	}
	if line := AgentMayChange(c, "api", "u-bot", "bot"); !strings.Contains(line, "It can change api-live with no approval") {
		t.Errorf("what the agent may change does not name live, which it writes past the gate: %s", line)
	}
}
