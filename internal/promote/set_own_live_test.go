package promote

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var ownOrderSaid = regexp.MustCompile(`mini approve ((?:api|tf)-file-proposals/own-[0-9]+)`)

// Production's own value in an app that is not one env file, here a
// Deployment's replicas, is proposed by cub mini set on the person's own
// sign-in with no terminal, as an agent runs it: production does not change,
// cub mini waiting shows what the one function would change there, and the
// approval brings it, leaving the base as it was.
// STARTER_LIVE_PACKAGE names an unpacked package.
func TestSettingProductionsOwnKubernetesValueIsProposed(t *testing.T) {
	h := newBareStarterHub(t, "setown")
	dir := filepath.Join(h.dir, "api")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	deploy := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api\nspec:\n  replicas: 2\n  selector:\n    matchLabels: {app: api}\n  template:\n    metadata:\n      labels: {app: api}\n    spec:\n      containers:\n      - name: api\n        image: nginx:1.27\n"
	if err := os.WriteFile(filepath.Join(dir, "api.yaml"), []byte(deploy), 0o600); err != nil {
		t.Fatal(err)
	}
	h.run("mini", "upload", dir, "--component", "api", "--variant", "live", "--target", "none", "--namespace", "shop", "--change-desc", "The api")
	h.run("mini", "require-approval", "api", "--variant", "live")
	replicas := func(space string) string {
		m := regexp.MustCompile(`(?m)^  replicas: (\d+)`).FindStringSubmatch(h.run("unit", "data", "--space", space, "api"))
		if m == nil {
			return ""
		}
		return m[1]
	}
	head := func() string {
		return h.run("unit", "get", "--space", "api-live", "api", "-o", "jq=.Unit.HeadRevisionNum")
	}
	null, _ := os.Open(os.DevNull)
	defer null.Close()
	stdin := os.Stdin
	os.Stdin = null
	defer func() { os.Stdin = stdin }()

	var err error
	before := head()
	said := capture(t, func() {
		err = Set(h.cub, []string{"api", "replicas", "4", "--variant", "live", "--change-desc", "Four for the launch"})
	})
	t.Logf("cub mini set said:\n%s%v", said, err)
	if err != nil {
		t.Fatal(err)
	}
	if got := replicas("api-live"); got != "2" || head() != before {
		t.Fatalf("setting production wrote it with no approval: replicas %s", got)
	}
	m := ownOrderSaid.FindStringSubmatch(said)
	if m == nil {
		t.Fatalf("no change order waits for the person:\n%s", said)
	}
	waiting := capture(t, func() { err = Waiting(h.cub, nil) })
	t.Logf("cub mini waiting:\n%s", waiting)
	if !strings.Contains(waiting, "api: spec.replicas: 2 → 4") || !strings.Contains(said, "api: spec.replicas: 2 → 4") {
		t.Errorf("cub mini waiting does not show what it would change on production:\n%s", waiting)
	}
	approved := capture(t, func() { err = Approve(h.cub, []string{m[1], "--yes", "--note", "Four for the launch"}) })
	if err != nil {
		t.Fatalf("approve: %v\n%s", err, approved)
	}
	if got := replicas("api-live"); got != "4" {
		t.Errorf("once approved, production has replicas %s, not 4:\n%s", got, approved)
	}
	if got := replicas("api-base"); got != "2" {
		t.Errorf("production's own value reached the base: replicas %s", got)
	}

	// Production now keeps 4 as its own, so a change to the base's replicas
	// does not reach it: nothing is asked for it, and nothing waits.
	said = capture(t, func() {
		err = Set(h.cub, []string{"api", "replicas", "3", "--variant", "base", "--change-desc", "Three in the base"})
	})
	t.Logf("cub mini set in the base said:\n%s%v", said, err)
	if err != nil || !strings.Contains(said, "Production keeps its own value there, so this change does not reach it") || strings.Contains(said, "mini approve") {
		t.Errorf("a base change production does not take was asked for, or not said: %v", err)
	}
	if out := h.run("changeorder", "list", "--space", "api-base", "--where", "State IN ('InProgress', 'New')", "--no-headers"); strings.TrimSpace(out) != "" {
		t.Errorf("a change order waits for a change production does not take:\n%s", out)
	}
	if got := replicas("api-base"); got != "3" {
		t.Errorf("the base has replicas %s, not 3", got)
	}

	// A change to the base that production follows is asked for.
	said = capture(t, func() {
		err = Set(h.cub, []string{"api", "container-image", "api", "nginx:1.28", "--variant", "base", "--change-desc", "The next nginx"})
	})
	t.Logf("cub mini set of the base's image said:\n%s%v", said, err)
	m = regexp.MustCompile(`mini approve (api-base/upload-[a-z0-9-]+)`).FindStringSubmatch(said)
	if err != nil || m == nil {
		t.Fatalf("a base change production follows was not asked for: %v", err)
	}
}
