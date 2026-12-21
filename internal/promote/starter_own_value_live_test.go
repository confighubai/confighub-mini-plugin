package promote

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// liveStarterHub is a hub of a live test's own, with its starters kept in the
// hub under the owner's approval, as the platform team's page keeps them.
type liveStarterHub struct {
	t        *testing.T
	cub, dir string
	folder   string
	versions map[string]int
}

func newStarterHub(t *testing.T, name string) *liveStarterHub {
	t.Helper()
	h := newBareStarterHub(t, name)
	os.MkdirAll(h.folder, 0o700)
	t.Setenv("CUB_MINI_STARTERS", h.folder)
	me := strings.Trim(strings.TrimSpace(h.run("user", "get", strings.Trim(strings.TrimSpace(h.run("context", "get", "-o", "jq=.coordinate.user")), `"`), "-o", "jq=.User.UserID")), `"`)
	h.run("space", "create", "starters", "--label", "Stage=starters")
	h.run("space", "create", "workflows", "--allow-exists")
	h.run("changeworkflow", "create", "--space", "workflows", "starters-approval", "--stage", "starters",
		"--attestation-prerequisite", "approval", "--attestation-prerequisite-from-users", "approval="+me, "--attestation-prerequisite-allow-authors", "approval=true", "--stage-prerequisites", "starters=approval")
	return h
}

// newBareStarterHub is a hub of a live test's own with starters off: no
// Space for them and no setting.
func newBareStarterHub(t *testing.T, name string) *liveStarterHub {
	t.Helper()
	pkg := os.Getenv("STARTER_LIVE_PACKAGE")
	if pkg == "" {
		t.Skip("set STARTER_LIVE_PACKAGE to an unpacked package for a starter on a hub")
	}
	// STARTER_LIVE_PLANT takes a fix out, to see this check fail without it.
	if fault := os.Getenv("STARTER_LIVE_PLANT"); fault != "" {
		t.Cleanup(starter.PlantFault(fault))
	}
	home, _ := os.UserHomeDir()
	work, err := os.MkdirTemp(home, ".confighub-mini-"+name+"-")
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(work, "cfg")
	h := &liveStarterHub{t: t, cub: filepath.Join(pkg, "bin/cub"), dir: work, folder: filepath.Join(work, "starters"), versions: map[string]int{}}
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("PATH", filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	if b, e := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", cfg).CombinedOutput(); e != nil {
		t.Fatalf("plugin: %v %s", e, b)
	}
	t.Cleanup(func() {
		if b, e := exec.Command(h.cub, "mini", "uninstall", "--name", name, "--delete-data").CombinedOutput(); e != nil {
			t.Errorf("cleanup retained %s: %v %s", work, e, b)
		} else {
			os.RemoveAll(work)
		}
	})
	h.run("mini", "install", "--name", name, "--use")
	var ctx map[string]any
	json.Unmarshal([]byte(h.run("context", "get", "-o", "json")), &ctx)
	t.Setenv("CUB_CONTEXT", ctx["name"].(string))
	t.Setenv("CUB_MINI_STARTERS", "")
	return h
}

func (h *liveStarterHub) run(args ...string) string {
	h.t.Helper()
	b, e := exec.Command(h.cub, args...).CombinedOutput()
	if e != nil {
		h.t.Fatalf("cub %v: %v\n%s", args, e, b)
	}
	return string(b)
}

// publish puts a starter's file in the hub as its next version, approved
// by the owner.
func (h *liveStarterHub) publish(name, body string) {
	h.t.Helper()
	file := filepath.Join(h.dir, name+".yaml")
	os.WriteFile(file, []byte(body), 0o600)
	h.versions[name]++
	v := h.versions[name]
	if v == 1 {
		toolchain := starter.HubToolchain
		if starter.Planted("starter-as-text") {
			toolchain = starter.LegacyToolchain
		}
		h.run("unit", "create", "--space", "starters", name, file, "--toolchain", toolchain, "--change-desc", "version 1")
	} else {
		h.run("unit", "update", "--space", "starters", name, file, "--change-desc", "the next version")
	}
	order := name + "-v" + string(rune('0'+v))
	h.run("changeorder", "create", "--space", "starters", order, "--in-scope-space", "starters", "--change-workflow", "workflows/starters-approval", "--description", "the next version")
	h.run("variant", "approve", "starters", "--change-order", "starters/"+order, "--note", "read it")
}

func (h *liveStarterHub) app(name string, files map[string]string) string {
	dir := filepath.Join(h.dir, name)
	for f, body := range files {
		p := filepath.Join(dir, f)
		os.MkdirAll(filepath.Dir(p), 0o700)
		os.WriteFile(p, []byte(body), 0o600)
	}
	return dir
}

func (h *liveStarterHub) adopt(dir string) string {
	h.t.Helper()
	var e error
	said := capture(h.t, func() { e = Adopt(h.cub, []string{dir}) })
	if e != nil {
		h.t.Fatalf("adopt %s: %v\n%s", dir, e, said)
	}
	return said
}

func (h *liveStarterHub) values(space string) map[string]string {
	return envValues(h.run("unit", "data", "--space", space, "app"))
}

// approveLive approves the order adopt left for an app's production, as its
// owner does.
func (h *liveStarterHub) approveLive(app, order string) string {
	h.t.Helper()
	return h.run("mini", "approve", app+"-base/"+order, "--yes", "--note", "read it")
}

const teamAPI = `starter: team-api
version: 1
about: An internal HTTP API described by an openapi.yaml, with its settings in .env.
looks_for:
  files: [openapi.yaml, .env]
owns: [API_]
defaults:
  - key: API_TIMEOUT_SECONDS
    value: "10"
    reason: A request stops after ten seconds, so one slow caller cannot hold every worker.
  - key: API_AUDIT_LOG
    value: "true"
    reason: Every change made through the API is logged with who made it.
wires:
  approval: live
`

// TestAPersonsValueReachesEveryCopyWithAStarter: a starter never replaces
// a value a person set. An API whose .env sets its own timeout, made from a
// team's starter that is not the web starter: staging has the person's
// value at once, an order waits for production, and once the owner approves
// it production has it too. The starter's next version, which changes the
// timeout, changes it in none of the copies, as it does not for a person
// who set the timeout equal to the starter's first default. The rules the
// app's copies read are only those that hold for any settings.
// STARTER_LIVE_PACKAGE names an unpacked package.
func TestAPersonsValueReachesEveryCopyWithAStarter(t *testing.T) {
	h := newStarterHub(t, "st-own")
	results := map[string]any{}
	h.publish("team-api", teamAPI)
	billing := h.app("billing", map[string]string{"openapi.yaml": "openapi: 3.0.0\n", ".env": "API_NAME=billing\nAPI_TIMEOUT_SECONDS=30\n", ".env.staging": "API_LOG=debug\n"})
	search := h.app("search", map[string]string{"openapi.yaml": "openapi: 3.0.0\n", ".env": "API_NAME=search\nAPI_TIMEOUT_SECONDS=10\n"})
	said := h.adopt(billing)
	results["adopt_billing"] = said
	if strings.Contains(said, "break the rules") {
		t.Errorf("an app the team's starter made is held to the web pattern's rules:\n%s", said)
	}
	if !strings.Contains(said, "Production takes the shared settings only after you approve them") {
		t.Errorf("adopt does not say production waits for the person's approval:\n%s", said)
	}
	results["adopt_search"] = h.adopt(search)
	results["rules_read"] = h.run("space", "get", "billing-base", "-o", "jq=.Space.WhereTrigger")
	orders := h.run("changeorder", "list", "--space", "billing-base")
	results["orders"] = orders
	if !strings.Contains(orders, "adopt") {
		t.Fatalf("no order waits for billing's production, so the person's timeout cannot reach it:\n%s", orders)
	}
	results["approve_billing"] = h.approveLive("billing", "adopt")
	results["approve_search"] = h.approveLive("search", "adopt")
	want := func(when string, wants map[string]string) {
		t.Helper()
		got := map[string]string{}
		for copy, w := range wants {
			app, _, _ := strings.Cut(copy, "-")
			v := h.values(copy)["API_TIMEOUT_SECONDS"]
			got[copy] = v
			if v != w {
				t.Errorf("%s: %s holds API_TIMEOUT_SECONDS=%q, not %s, which a person set in %s's .env", when, copy, v, w, app)
			}
		}
		results[when] = got
	}
	want("after approval", map[string]string{"billing-base": "30", "billing-staging": "30", "billing-live": "30", "search-base": "10", "search-staging": "10", "search-live": "10"})

	// The starter's next version changes its timeout and adds a default.
	v2 := strings.Replace(strings.Replace(teamAPI, "version: 1", "version: 2", 1), `value: "10"`, `value: "5"`, 1)
	v2 = strings.Replace(v2, "wires:", "  - key: API_RATE_LIMIT_PER_MINUTE\n    value: \"600\"\n    reason: One caller may make 600 requests a minute.\nwires:", 1)
	h.publish("team-api", v2)
	results["adopt_again"] = h.adopt(billing)
	results["upgrade"] = h.run("mini", "upgrade", "pattern-team-api/team-api-service", "--change-desc", "version 2")
	for _, app := range []string{"billing", "search"} {
		results["promote_"+app] = h.run("mini", "promote", app+"-staging", "--change-desc", "version 2")
		h.run("changeorder", "create", "--space", app+"-base", "v2", "--in-scope-space", app+"-live", "--change-workflow", "workflows/"+app+"-live-approval", "--description", "version 2")
		results["approve_v2_"+app] = h.approveLive(app, "v2")
	}
	want("after version 2", map[string]string{"billing-base": "30", "billing-staging": "30", "billing-live": "30", "search-base": "10", "search-staging": "10", "search-live": "10"})
	if v := h.values("billing-live")["API_RATE_LIMIT_PER_MINUTE"]; v != "600" {
		t.Errorf("billing-live did not take version 2's new default: API_RATE_LIMIT_PER_MINUTE=%q", v)
	}
	starterRecord(t, "persons_value_in_every_copy", results)
}

// TestAPersonsValueStaysTheirsUnderTwoStarters: an app two starters
// connected, a team's starter after the web starter. The person set a key
// of each starter equal to its default, and one of the web starter's keys
// to a value of their own. Each stays the person's in every copy when the
// web starter's next version changes its default.
func TestAPersonsValueStaysTheirsUnderTwoStarters(t *testing.T) {
	h := newStarterHub(t, "st-own2")
	results := map[string]any{}
	web, err := os.ReadFile(filepath.Join("..", "..", "starters", "web.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	team := strings.NewReplacer("starter: team-api", "starter: team-svc", "API_", "SVC_", "wires:", "after: [web]\nwires:").Replace(teamAPI)
	h.publish("web", string(web))
	h.publish("team-svc", team)
	app := h.app("menu", map[string]string{"openapi.yaml": "openapi: 3.0.0\n", ".env": "LOG_LEVEL=info\nREPLICAS=3\nSVC_TIMEOUT_SECONDS=10\n"})
	said := h.adopt(app)
	results["adopt"] = said
	if !strings.Contains(said, "then team-svc") {
		t.Fatalf("adopt did not use the two starters in order:\n%s", said)
	}
	results["approve"] = h.approveLive("menu", "adopt")
	// The web starter's next version changes LOG_LEVEL and REPLICAS.
	web2 := strings.Replace(strings.Replace(strings.Replace(string(web), "version: 1", "version: 2", 1), "value: info", "value: warn", 1), `value: "2"`, `value: "1"`, 1)
	h.publish("web", web2)
	team2 := strings.Replace(strings.Replace(team, "version: 1", "version: 2", 1), `value: "10"`, `value: "5"`, 1)
	h.publish("team-svc", team2)
	results["adopt_again"] = h.adopt(app)
	results["upgrade_web"] = h.run("mini", "upgrade", "pattern-web/web-service", "--change-desc", "web, version 2")
	results["upgrade_team"] = h.run("mini", "upgrade", "pattern-team-svc/team-svc-service", "--change-desc", "web and team-svc, version 2")
	results["promote"] = h.run("mini", "promote", "menu-staging", "--change-desc", "version 2")
	h.run("changeorder", "create", "--space", "menu-base", "v2", "--in-scope-space", "menu-live", "--change-workflow", "workflows/menu-live-approval", "--description", "version 2")
	results["approve_v2"] = h.approveLive("menu", "v2")
	got := map[string]map[string]string{}
	for _, copy := range []string{"menu-base", "menu-staging", "menu-live"} {
		v := h.values(copy)
		got[copy] = v
		for k, w := range map[string]string{"LOG_LEVEL": "info", "REPLICAS": "3", "SVC_TIMEOUT_SECONDS": "10"} {
			if v[k] != w {
				t.Errorf("%s holds %s=%q, not %s, which a person set in .env", copy, k, v[k], w)
			}
		}
	}
	if got["menu-base"]["PORT"] != "8080" {
		t.Errorf("menu-base does not hold the web starter's PORT: %v", got["menu-base"])
	}
	results["copies"] = got
	starterRecord(t, "persons_value_under_two_starters", results)
}
