package promote

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// starterRecord keeps a result in STARTER_RECORD/result.json, under its
// name, when that setting names a folder.
func starterRecord(t *testing.T, name string, value any) {
	t.Helper()
	dir := os.Getenv("STARTER_RECORD")
	if dir == "" {
		return
	}
	file := filepath.Join(dir, "result.json")
	all := map[string]any{}
	if b, err := os.ReadFile(file); err == nil {
		json.Unmarshal(b, &all)
	}
	all[name] = value
	b, _ := json.MarshalIndent(all, "", "  ")
	// Where this machine keeps temporary files and homes is not part of a result.
	home, _ := os.UserHomeDir()
	tmp, _ := filepath.EvalSymlinks(os.TempDir())
	for _, p := range []string{strings.TrimRight(os.TempDir(), "/"), tmp, home} {
		if p != "" && p != "/" {
			b = []byte(strings.ReplaceAll(string(b), p, "~"))
		}
	}
	if err := os.WriteFile(file, append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// backOffRun is one adopt with the vercel starter on a hub of the test's
// own, where a person has set two of the starter's keys: EDGE_REGION in
// the app's Vercel settings for both environments, and EDGE_CACHE_SECONDS
// in the hub's Unit of the starter's defaults, before the app arrived. It
// gives what adopt printed and what each copy holds, or why it failed.
type backOffRun struct {
	Said   string                       `json:"said"`
	Copies map[string]map[string]string `json:"copies"`
	Hub    map[string]string            `json:"starter_defaults_in_hub"`
	Reason []string                     `json:"reasons_in_hub"`
	Failed []string                     `json:"failed"`
}

func runBackOff(t *testing.T, pkg, name string) backOffRun {
	t.Helper()
	home, _ := os.UserHomeDir()
	work, err := os.MkdirTemp(home, ".confighub-mini-st-")
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(work, "cfg")
	cub := filepath.Join(pkg, "bin/cub")
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("PATH", filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	run := func(args ...string) []byte {
		t.Helper()
		b, e := exec.Command(cub, args...).CombinedOutput()
		if e != nil {
			t.Fatalf("cub %v: %v\n%s", args, e, b)
		}
		return b
	}
	if b, e := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", cfg).CombinedOutput(); e != nil {
		t.Fatalf("plugin: %v %s", e, b)
	}
	defer func() {
		b, e := exec.Command(cub, "mini", "uninstall", "--name", name, "--delete-data").CombinedOutput()
		if e != nil {
			t.Errorf("cleanup retained %s: %v %s", work, e, b)
		} else {
			os.RemoveAll(work)
		}
	}()
	run("mini", "install", "--name", name, "--use")
	var ctx map[string]any
	if err = json.Unmarshal(run("context", "get", "-o", "json"), &ctx); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONTEXT", ctx["name"].(string))
	owner := cubclient.Client{Cub: cub, Config: cfg, Context: ctx["name"].(string)}

	// A person set the cache in the hub's Unit of the starter's defaults.
	team := filepath.Join(work, "team.env")
	os.WriteFile(team, []byte("configHub.configName=app\nEDGE_CACHE_SECONDS=30\n"), 0o600)
	run("space", "create", "pattern-vercel")
	run("unit", "create", "--space", "pattern-vercel", "vercel-service", team, "--toolchain", "AppConfig/Env",
		"--change-desc", "Bob: thirty seconds, so that a price change shows before a sale starts")

	// The add-on's import wrote the app's Vercel settings into its folder;
	// the person had set the region in both environments.
	root := filepath.Join(work, "provider")
	app := filepath.Join(work, "shop")
	for p, body := range map[string]string{
		filepath.Join(root, ".vercel-contract-stand-in"): "ConfigHub CLI contract stand-in v1\n",
		filepath.Join(app, ".vercel/project.json"):       `{"projectId":"prj_fixture","orgId":"team_fixture"}`,
		filepath.Join(app, ".env.staging"):               "LIMIT=60\nEDGE_REGION=fra1\n",
		filepath.Join(app, ".env.production"):            "LIMIT=120\nEDGE_REGION=fra1\nAPI_TOKEN=secret://vercel/api-token\n",
	} {
		os.MkdirAll(filepath.Dir(p), 0o700)
		os.WriteFile(p, []byte(body), 0o600)
	}
	starters, _ := filepath.Abs(filepath.Join("..", "..", "starters"))
	t.Setenv("CUB_MINI_STARTERS", starters)
	var r backOffRun
	r.Said = capture(t, func() { err = Adopt(cub, []string{app, "--name", "shop", "--provider-root", root}) })
	r.Said = strings.ReplaceAll(strings.ReplaceAll(r.Said, root, "PROVIDER"), app, "APP")
	r.Said = strings.ReplaceAll(r.Said, cfg, "CONFIG")
	if err != nil {
		t.Fatalf("adopt: %v\n%s", err, r.Said)
	}
	r.Copies = map[string]map[string]string{}
	for _, copy := range []string{"base", "staging", "live"} {
		out, err := owner.Run("unit", "data", "--space", "shop-"+copy, "app")
		if err != nil {
			t.Fatal(err)
		}
		r.Copies[copy] = envValues(string(out))
	}
	out, _ := owner.Run("unit", "data", "--space", "pattern-vercel", "vercel-service")
	r.Hub = envValues(string(out))
	if rows, err := rows(owner, "revision", "list", "vercel-service", "--space", "pattern-vercel"); err == nil {
		for _, row := range rows {
			rev, _ := row["Revision"].(map[string]any)
			if d, _ := rev["Description"].(string); d != "" {
				r.Reason = append(r.Reason, d)
			}
		}
	}

	want := func(ok bool, what string) {
		if !ok {
			r.Failed = append(r.Failed, what)
		}
	}
	for _, copy := range []string{"staging", "live"} {
		want(r.Copies[copy]["EDGE_REGION"] == "fra1", copy+" keeps EDGE_REGION=fra1, which the person set")
		want(r.Copies[copy]["EDGE_CACHE_SECONDS"] == "30", copy+" takes EDGE_CACHE_SECONDS=30, which a person set in the hub")
		want(r.Copies[copy]["EDGE_MAX_DURATION"] == "10", copy+" takes the starter's EDGE_MAX_DURATION=10, which nobody set")
	}
	want(r.Hub["EDGE_CACHE_SECONDS"] == "30", "the hub's Unit of defaults keeps EDGE_CACHE_SECONDS=30")
	want(strings.Contains(r.Said, "Leaves EDGE_REGION alone in staging: it is set already, EDGE_REGION=fra1, by you, in .env.staging."), "the plan says it leaves EDGE_REGION alone in staging")
	want(strings.Contains(r.Said, "Leaves EDGE_REGION alone in live: it is set already, EDGE_REGION=fra1, by you, in .env.production."), "the plan says it leaves EDGE_REGION alone in live")
	want(strings.Contains(r.Said, "Leaves EDGE_CACHE_SECONDS alone: it is set already, EDGE_CACHE_SECONDS=30, by someone in the hub, in pattern-vercel/vercel-service."), "the plan says it leaves EDGE_CACHE_SECONDS alone")
	want(strings.Contains(r.Said, "Sets EDGE_MAX_DURATION=10, as a setting"), "the plan says it sets EDGE_MAX_DURATION")
	return r
}

// TestTheStarterBacksOffOnAHub connects an app with the vercel starter on
// a hub of the test's own, where a person has set two of the starter's
// keys, and checks that the plan and the result leave both alone and say
// so. It runs again with the back-off taken out, and must then fail.
// STARTER_LIVE_PACKAGE names an unpacked experimental package.
func TestTheStarterBacksOffOnAHub(t *testing.T) {
	pkg := os.Getenv("STARTER_LIVE_PACKAGE")
	if pkg == "" {
		t.Skip("set STARTER_LIVE_PACKAGE to an unpacked package for the starter's back-off on a hub")
	}
	before := runBackOff(t, pkg, "st-on")
	if len(before.Failed) > 0 {
		t.Errorf("with the back-off: %s\n%s", strings.Join(before.Failed, "; "), before.Said)
	}
	undo := starter.PlantFault("no-back-off")
	after := runBackOff(t, pkg, "st-off")
	undo()
	if len(after.Failed) == 0 {
		t.Errorf("with the back-off taken out the checks still pass:\n%s", after.Said)
	}
	starterRecord(t, "back_off_on_a_hub", map[string]any{"with_back_off": before, "back_off_taken_out": after})
}
