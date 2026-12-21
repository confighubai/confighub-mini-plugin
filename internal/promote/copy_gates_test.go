package promote

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// The test binary is also the fake cub of the copy tests: run with
// MINI_FAKE_COPY naming a state file, it answers as two hubs would, src and
// dst, by the context it is given, and keeps what dst is told.
func init() {
	if state := os.Getenv("MINI_FAKE_COPY"); state != "" {
		os.Exit(fakeCopyMain(state, os.Args[1:]))
	}
}

type copyFakeComponent struct {
	ID       string
	Required bool
	Allowed  []string
}

type copyFakeSpace struct {
	ID, Component, Upstream, Variant string
}

type copyFakeHub struct {
	Server     string
	Version    string
	Components map[string]*copyFakeComponent
	Spaces     map[string]*copyFakeSpace
	Workflows  map[string]map[string]bool // slug: stage → waits for an approval
	Refuse     string                     // a command that starts with this is refused
}

type copyFakeState struct {
	Hubs map[string]*copyFakeHub
	Log  []string
}

func fakeCopyMain(path string, args []string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var st copyFakeState
	if err := json.Unmarshal(b, &st); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	ctx := ""
	if len(args) > 1 && args[0] == "--context" {
		ctx, args = args[1], args[2:]
	}
	var plain []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-o" {
			i++
			continue
		}
		plain = append(plain, args[i])
	}
	st.Log = append(st.Log, ctx+": "+strings.Join(plain, " "))
	out, code := st.answer(ctx, plain)
	b, _ = json.Marshal(st)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	switch v := out.(type) {
	case nil:
	case string:
		fmt.Print(v)
	default:
		b, _ := json.Marshal(v)
		fmt.Println(string(b))
	}
	return code
}

func (st *copyFakeState) answer(ctx string, a []string) (any, int) {
	cmd := strings.Join(a, " ")
	if cmd == "context list" {
		var out []any
		for name, h := range st.Hubs {
			out = append(out, map[string]any{"name": name, "coordinate": map[string]any{"serverURL": h.Server, "organizationID": "org-" + name}})
		}
		return out, 0
	}
	h := st.Hubs[ctx]
	if h == nil {
		fmt.Fprintf(os.Stderr, "no hub %q\n", ctx)
		return nil, 1
	}
	if h.Refuse != "" && strings.HasPrefix(cmd, h.Refuse) {
		fmt.Fprintln(os.Stderr, "HTTP 403: permission denied")
		return nil, 1
	}
	component := func(key string) (string, *copyFakeComponent) {
		for slug, c := range h.Components {
			if key == slug || key == c.ID {
				return slug, c
			}
		}
		return "", nil
	}
	spaceRow := func(slug string, s *copyFakeSpace) map[string]any {
		labels := map[string]any{}
		if s.Variant != "" {
			labels["Variant"] = s.Variant
		}
		var compID string
		if _, c := component(s.Component); c != nil {
			compID = c.ID
		}
		return map[string]any{"Slug": slug, "SpaceID": s.ID, "ComponentID": compID, "Labels": labels,
			"Annotations": map[string]any{"UpstreamSpaceID": s.Upstream}}
	}
	// The field is named as the hub's version names it.
	field := "RequireChangeWorkflow"
	if strings.HasPrefix(h.Version, "v0.10.") {
		field = "ChangeWorkflowRequired"
	}
	// raw is the Component as the server gives it; cub from v0.11 prints it
	// without the old field, which it does not know.
	componentObject := func(slug string, c *copyFakeComponent, raw bool) map[string]any {
		allowed := []any{}
		for _, w := range c.Allowed {
			allowed = append(allowed, w)
		}
		o := map[string]any{"Slug": slug, "ComponentID": c.ID, "AllowedChangeWorkflowIDs": allowed}
		if raw || field == "RequireChangeWorkflow" {
			o[field] = c.Required
		}
		return o
	}
	switch {
	case cmd == "version":
		return "Client Version:\n  Version:    v0.11.1\nServer Version:\n  URL:        " + h.Server + "\n  Version:    " + h.Version + "\n", 0
	case cmd == "user list":
		return []any{map[string]any{"User": map[string]any{"UserID": "u-sam", "Username": "sam"}}}, 0
	case cmd == "context get":
		return map[string]any{"coordinate": map[string]any{"user": "sam"}}, 0
	case cmd == "component list":
		var out []any
		for slug, c := range h.Components {
			out = append(out, map[string]any{"Component": componentObject(slug, c, false)})
		}
		return out, 0
	case len(a) == 3 && a[0] == "component" && a[1] == "get":
		slug, c := component(a[2])
		if c == nil {
			return nil, 1
		}
		return map[string]any{"Component": componentObject(slug, c, false)}, 0
	case len(a) == 3 && a[0] == "api" && a[1] == "GET" && strings.HasPrefix(a[2], "component/"):
		slug, c := component(strings.TrimPrefix(a[2], "component/"))
		if c == nil {
			return nil, 1
		}
		return componentObject(slug, c, true), 0
	case len(a) > 2 && a[0] == "component" && a[1] == "create":
		h.Components[a[2]] = &copyFakeComponent{ID: "c-" + a[2]}
		return nil, 0
	case len(a) > 3 && a[0] == "component" && a[1] == "update":
		_, c := component(a[3])
		if c == nil {
			return nil, 1
		}
		for i, x := range a {
			switch {
			case x == "--require-change-workflow" || x == "--change-workflow-required":
				if field != "RequireChangeWorkflow" {
					fmt.Fprintln(os.Stderr, "HTTP 400: patch contains invalid attributes")
					return nil, 1
				}
				c.Required = true
			case x == "--allowed-change-workflow" && i+1 < len(a):
				for _, w := range strings.Split(a[i+1], ",") {
					slug := strings.TrimPrefix(strings.TrimPrefix(w, "-"), "workflows/")
					var kept []string
					for _, have := range c.Allowed {
						if have != slug {
							kept = append(kept, have)
						}
					}
					if !strings.HasPrefix(w, "-") {
						kept = append(kept, slug)
					}
					c.Allowed = kept
				}
			}
		}
		return nil, 0
	case len(a) > 2 && a[0] == "api" && a[1] == "PATCH":
		id := strings.TrimPrefix(a[2], "component/")
		_, c := component(id)
		if c == nil || field != "ChangeWorkflowRequired" {
			fmt.Fprintln(os.Stderr, "HTTP 400: patch contains invalid attributes")
			return nil, 1
		}
		c.Required = true
		return "{}", 0
	case len(a) > 2 && a[0] == "space" && a[1] == "get":
		if s, ok := h.Spaces[a[2]]; ok {
			return map[string]any{"Space": spaceRow(a[2], s)}, 0
		}
		if a[2] == "workflows" {
			return map[string]any{"Space": map[string]any{"Slug": "workflows"}}, 0
		}
		return nil, 1
	case len(a) > 2 && a[0] == "space" && a[1] == "create":
		s := &copyFakeSpace{ID: "s-" + a[2]}
		for i, x := range a {
			if x == "--component" && i+1 < len(a) {
				s.Component = a[i+1]
			}
		}
		if a[2] != "workflows" {
			h.Spaces[a[2]] = s
		}
		return nil, 0
	case len(a) > 3 && a[0] == "variant" && a[1] == "create":
		up := h.Spaces[a[3]]
		if up == nil {
			return nil, 1
		}
		for i, x := range a {
			if x == "--space-pattern" && i+1 < len(a) {
				slug := strings.TrimPrefix(a[i+1], "template:")
				h.Spaces[slug] = &copyFakeSpace{ID: "s-" + slug, Component: up.Component, Upstream: up.ID, Variant: a[2]}
			}
		}
		return nil, 0
	case strings.HasPrefix(cmd, "space list"):
		where := strings.TrimPrefix(strings.TrimPrefix(cmd, "space list"), " --where ")
		var out []any
		for slug, s := range h.Spaces {
			_, c := component(s.Component)
			match := where == "" || strings.Contains(where, "'"+slug+"'") || (c != nil && strings.Contains(where, "'"+c.ID+"'"))
			if match {
				out = append(out, map[string]any{"Space": spaceRow(slug, s), "Component": map[string]any{"Slug": s.Component}})
			}
		}
		return out, 0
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
		if _, ok := h.Workflows[slug]; !ok {
			h.Workflows[slug] = stages
		}
		return nil, 0
	case len(a) >= 5 && a[0] == "changeworkflow" && a[1] == "get":
		slug := a[len(a)-1]
		if a[2] != "--space" {
			slug = a[2]
		}
		stages, ok := h.Workflows[strings.TrimPrefix(slug, "workflows/")]
		if !ok {
			return nil, 1
		}
		var list []any
		for name, waits := range stages {
			stage := map[string]any{"Name": name}
			if waits {
				stage["Prerequisites"] = []any{"approval"}
			}
			list = append(list, stage)
		}
		return map[string]any{"ChangeWorkflow": map[string]any{"Slug": strings.TrimPrefix(slug, "workflows/"), "Stages": list}}, 0
	case strings.Contains(cmd, " list"):
		return []any{}, 0
	case strings.Contains(cmd, " get"):
		return nil, 1
	}
	// Every other write is taken.
	return nil, 0
}

// newCopyFake is two hubs. On src, the app api has a base and a live copy made
// from it, and live changes only once approved: the Component takes changes
// only by change order, under a workflow whose live stage waits for an
// approval. dst is empty.
func newCopyFake(t *testing.T, srcVersion, dstVersion string) (src, dst cubclient.Client, read func() copyFakeState) {
	t.Helper()
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state.json")
	st := copyFakeState{Hubs: map[string]*copyFakeHub{
		"src": {Server: "http://127.0.0.1:9", Version: srcVersion,
			Components: map[string]*copyFakeComponent{"api": {ID: "c-api", Required: true, Allowed: []string{"api-live-approval"}}},
			Spaces: map[string]*copyFakeSpace{
				"api-base": {ID: "s-base", Component: "api"},
				"api-live": {ID: "s-live", Component: "api", Upstream: "s-base", Variant: "live"},
			},
			Workflows: map[string]map[string]bool{"api-live-approval": {"live": true}}},
		"dst": {Server: "https://hub.example.com", Version: dstVersion,
			Components: map[string]*copyFakeComponent{}, Spaces: map[string]*copyFakeSpace{}, Workflows: map[string]map[string]bool{}},
	}}
	b, _ := json.Marshal(st)
	if err := os.WriteFile(state, b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MINI_FAKE_COPY", state)
	read = func() copyFakeState {
		var got copyFakeState
		b, err := os.ReadFile(state)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	return cubclient.Client{Cub: exe, Config: dir, Context: "src"}, cubclient.Client{Cub: exe, Config: dir, Context: "dst"}, read
}

// gatedOn says whether, on a hub, the Component takes changes only by change
// order and a workflow it allows makes the variant wait for an approval.
func gatedOn(h *copyFakeHub, component, variant string) bool {
	c := h.Components[component]
	if c == nil || !c.Required {
		return false
	}
	for _, w := range c.Allowed {
		if h.Workflows[w][variant] {
			return true
		}
	}
	return false
}

func copyBetween(t *testing.T, src, dst cubclient.Client) (string, error) {
	t.Helper()
	b, ok, err := readHub(src, "src", "", []string{"api"}, nil)
	if err != nil || !ok {
		t.Fatalf("reading the source: %v, %v", ok, err)
	}
	var werr error
	out := capture(t, func() { werr = writeHub(dst, b, "src", "", false, true, true, time.Now()) })
	return out, werr
}

// An app moved to another hub keeps its live copy behind approval there. A
// copy that left live open on the other hub, with nothing said, would let
// any change reach production unapproved.
func TestACopyKeepsLiveBehindApproval(t *testing.T) {
	for _, versions := range [][2]string{{"v0.11.1", "v0.11.1"}, {"v0.10.7", "v0.11.1"}, {"v0.11.1", "v0.10.7"}} {
		t.Run(versions[0]+" to "+versions[1], func(t *testing.T) {
			src, dst, read := newCopyFake(t, versions[0], versions[1])
			out, err := copyBetween(t, src, dst)
			if err != nil {
				t.Fatalf("copy: %v\n%s", err, out)
			}
			t.Logf("the copy said:\n%s", out)
			st := read()
			if !gatedOn(st.Hubs["dst"], "api", "live") {
				t.Fatalf("api-live on the other hub is not behind approval.\nOutput:\n%s\nCommands:\n%s", out, strings.Join(st.Log, "\n"))
			}
			if !gatedOn(st.Hubs["src"], "api", "live") {
				t.Errorf("the source lost its gate")
			}
			if !strings.Contains(out, "approves") {
				t.Errorf("the copy does not say live waits for an approval there:\n%s", out)
			}
		})
	}
}

// When the other hub refuses the approval rule, the copy fails, and says
// that live is open there and the one command that closes it.
func TestACopyThatCannotGateLiveFailsLoudly(t *testing.T) {
	src, dst, read := newCopyFake(t, "v0.11.1", "v0.11.1")
	st := read()
	st.Hubs["dst"].Refuse = "changeworkflow create"
	b, _ := json.Marshal(st)
	if err := os.WriteFile(os.Getenv("MINI_FAKE_COPY"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := copyBetween(t, src, dst)
	if err == nil {
		t.Fatalf("the copy succeeded with live open on the other hub:\n%s", out)
	}
	for _, want := range []string{"api-live", "no approval", "cub --context dst mini require-approval api --variant live"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
	if gatedOn(read().Hubs["dst"], "api", "live") {
		t.Errorf("the refused rule is in place")
	}
}

// A copy file written before copies carried their gates says only that the
// Component named change workflows. Its copy ends by saying so, with the
// command that puts live behind approval.
func TestAnOldCopyFileSaysLiveIsOpen(t *testing.T) {
	_, dst, _ := newCopyFake(t, "v0.11.1", "v0.11.1")
	b := copyBundle{Format: copyFormat, Source: "old", Server: "http://127.0.0.1:9", Organization: "org-src",
		Components: []copyComponent{{Slug: "api", Workflows: true}},
		Spaces:     []copySpace{{Slug: "api-base", ID: "s-base", Component: "api"}, {Slug: "api-live", ID: "s-live", Component: "api", Upstream: "s-base", Labels: map[string]string{"Variant": "live"}}}}
	var err error
	out := capture(t, func() { err = writeHub(dst, b, "old.tgz", "", false, true, false, time.Now()) })
	if err != nil {
		t.Fatalf("copy: %v\n%s", err, out)
	}
	if !strings.Contains(out, "cub --context dst mini require-approval api --variant live") {
		t.Errorf("no command to put live behind approval:\n%s", out)
	}
}
