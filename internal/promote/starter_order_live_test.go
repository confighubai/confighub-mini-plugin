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

// TestTwoStartersInOrderOnAHub connects one app with two starters, in the
// order a file declares: a small web service that is also delivered by the
// Vercel stand-in, with the Vercel starter after the web starter. The Vercel
// starter's Unit of defaults follows the web starter's, so the order is
// kept in the hub as an upstream; the app has web's defaults beneath and
// Vercel's on top, and the setup report credits each value to the starter
// that set it. Then a newer web file reaches the app through both Units
// without touching Vercel's values, and a newer Vercel file reaches it
// without touching web's. STARTER_LIVE_PACKAGE names an unpacked package.
func TestTwoStartersInOrderOnAHub(t *testing.T) {
	pkg := os.Getenv("STARTER_LIVE_PACKAGE")
	if pkg == "" {
		t.Skip("set STARTER_LIVE_PACKAGE to an unpacked package for two starters in order")
	}
	// STARTER_LIVE_PLANT takes a fix out, to see this check fail without it.
	if fault := os.Getenv("STARTER_LIVE_PLANT"); fault != "" {
		defer starter.PlantFault(fault)()
	}
	home, _ := os.UserHomeDir()
	work, err := os.MkdirTemp(home, ".confighub-mini-so-")
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(work, "cfg")
	cub := filepath.Join(pkg, "bin/cub")
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("PATH", filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	run := func(args ...string) string {
		t.Helper()
		b, e := exec.Command(cub, args...).CombinedOutput()
		if e != nil {
			t.Fatalf("cub %v: %v\n%s", args, e, b)
		}
		return string(b)
	}
	if b, e := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", cfg).CombinedOutput(); e != nil {
		t.Fatalf("plugin: %v %s", e, b)
	}
	defer func() {
		if b, e := exec.Command(cub, "mini", "uninstall", "--name", "st-order", "--delete-data").CombinedOutput(); e != nil {
			t.Errorf("cleanup retained %s: %v %s", work, e, b)
		} else {
			os.RemoveAll(work)
		}
	}()
	run("mini", "install", "--name", "st-order", "--use")
	var ctx map[string]any
	json.Unmarshal([]byte(run("context", "get", "-o", "json")), &ctx)
	t.Setenv("CUB_CONTEXT", ctx["name"].(string))

	repo := filepath.Join("..", "..", "starters")
	folder := filepath.Join(work, "starters")
	os.MkdirAll(folder, 0o700)
	web, _ := os.ReadFile(filepath.Join(repo, "web.yaml"))
	vercel, _ := os.ReadFile(filepath.Join(repo, "vercel.yaml"))
	vercelAfter := strings.Replace(string(vercel), "wires:", "after: [web]\nwires:", 1)
	os.WriteFile(filepath.Join(folder, "web.yaml"), web, 0o600)
	os.WriteFile(filepath.Join(folder, "vercel.yaml"), []byte(vercelAfter), 0o600)
	if out, err := exec.Command("cp", "-R", filepath.Join(repo, "addons"), folder).CombinedOutput(); err != nil {
		t.Fatalf("the add-ons: %v %s", err, out)
	}
	t.Setenv("CUB_MINI_STARTERS", folder)

	root := filepath.Join(work, "provider")
	app := filepath.Join(work, "shop")
	for p, body := range map[string]string{
		filepath.Join(root, ".vercel-contract-stand-in"): "ConfigHub CLI contract stand-in v1\n",
		filepath.Join(app, ".vercel/project.json"):       `{"projectId":"prj_fixture","orgId":"team_fixture"}`,
		filepath.Join(app, ".env"):                       "PORT=3000\nRELEASE=shop-1.0.0\n",
		filepath.Join(app, ".env.production"):            "LIMIT=120\nEDGE_REGION=fra1\n",
	} {
		os.MkdirAll(filepath.Dir(p), 0o700)
		os.WriteFile(p, []byte(body), 0o600)
	}
	results := map[string]any{}
	adopt := func() string {
		var e error
		said := capture(t, func() { e = Adopt(cub, []string{app, "--name", "shop", "--provider-root", root}) })
		said = strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(said, root, "PROVIDER"), app, "APP"), cfg, "CONFIG")
		if e != nil {
			t.Fatalf("adopt: %v\n%s", e, said)
		}
		return said
	}
	said := adopt()
	results["adopt_said"] = said
	if !strings.Contains(said, "Order: web (version 1, web.yaml), then vercel") {
		t.Errorf("adopt does not say the order:\n%s", said)
	}
	webID := strings.TrimSpace(run("unit", "get", "--space", "pattern-web", "web-service", "-o", "jq=.Unit.UnitID"))
	follows := strings.TrimSpace(run("unit", "get", "--space", "pattern-vercel", "vercel-service", "-o", "jq=.Unit.UpstreamUnitID"))
	results["order_kept_as_upstream"] = follows == webID
	if follows != webID {
		t.Errorf("pattern-vercel/vercel-service follows %q, not pattern-web/web-service (%s)", follows, webID)
	}
	base := envValues(run("unit", "data", "--space", "shop-base", "app"))
	results["base_after_connect"] = base
	for k, v := range map[string]string{"REPLICAS": "2", "PUBLIC": "false", "EDGE_MAX_DURATION": "10", "PORT": "3000"} {
		if base[k] != v {
			t.Errorf("shop-base %s=%q, not %s", k, base[k], v)
		}
	}
	var comp struct{ Component struct{ Annotations map[string]string } }
	json.Unmarshal([]byte(run("component", "get", "shop", "-o", "json")), &comp)
	results["order_on_component"] = comp.Component.Annotations[starter.OrderAnnotation]
	if comp.Component.Annotations[starter.OrderAnnotation] != "web@1 then vercel@1" {
		t.Errorf("shop's Component says the order is %q", comp.Component.Annotations[starter.OrderAnnotation])
	}
	results["order_in_the_hub"] = run("unit", "list", "--space", "pattern-vercel")
	report := run("mini", "receipts", "shop", "--setup")
	results["setup_report"] = report
	if !strings.Contains(report, "set by the starter web, version 1") || !strings.Contains(report, "set by the starter vercel, version 1") {
		t.Errorf("the setup report does not credit each starter:\n%s", report)
	}
	// The web starter, beneath, left the person's PORT alone: the report
	// credits it to their file, not to someone in the hub.
	if !strings.Contains(report, "PORT=3000 in shop-base, shop-live and shop-staging: the starter backed off: set by a person in the app's own file, .env.") {
		t.Errorf("the setup report does not credit the person's PORT, which the starter beneath left alone, to their file:\n%s", report)
	}

	// A newer web file adds a default; it reaches the app through both
	// Units, and Vercel's values stay.
	web2 := strings.Replace(strings.Replace(string(web), "version: 1", "version: 2", 1), "owns: [PORT, LOG_LEVEL, REPLICAS, RELEASE, PUBLIC]", "owns: [PORT, LOG_LEVEL, REPLICAS, RELEASE, PUBLIC, MEMORY_LIMIT]", 1)
	web2 = strings.Replace(web2, "wires:", "  - key: MEMORY_LIMIT\n    value: 512Mi\n    reason: A memory limit, so one leaking instance cannot starve the others.\nwires:", 1)
	os.WriteFile(filepath.Join(folder, "web.yaml"), []byte(web2), 0o600)
	results["adopt_again_web2"] = adopt()
	results["upgrade_web"] = run("mini", "upgrade", "pattern-web/web-service", "--change-desc", "web, version 2")
	results["upgrade_vercel"] = run("mini", "upgrade", "pattern-vercel/vercel-service", "--change-desc", "web, version 2, beneath vercel")
	base = envValues(run("unit", "data", "--space", "shop-base", "app"))
	results["base_after_web2"] = base
	if base["MEMORY_LIMIT"] != "512Mi" || base["EDGE_MAX_DURATION"] != "10" || base["EDGE_CACHE_SECONDS"] != "60" {
		t.Errorf("after web's version 2, shop-base holds %v", base)
	}

	// A newer Vercel file adds a default; it reaches the app, and web's
	// values stay.
	v2 := strings.Replace(vercelAfter, "version: 1", "version: 2", 1)
	v2 = strings.Replace(v2, "after:", "  - key: EDGE_LOG_DRAIN\n    value: \"off\"\n    reason: No log drain until the team names one.\nafter:", 1)
	os.WriteFile(filepath.Join(folder, "vercel.yaml"), []byte(v2), 0o600)
	results["adopt_again_vercel2"] = adopt()
	results["upgrade_vercel2"] = run("mini", "upgrade", "pattern-vercel/vercel-service", "--change-desc", "vercel, version 2")
	base = envValues(run("unit", "data", "--space", "shop-base", "app"))
	results["base_after_vercel2"] = base
	if base["EDGE_LOG_DRAIN"] != "off" || base["MEMORY_LIMIT"] != "512Mi" || base["REPLICAS"] != "2" || base["PORT"] != "3000" {
		t.Errorf("after Vercel's version 2, shop-base holds %v", base)
	}
	starterRecord(t, "two_starters_in_order", results)
}
