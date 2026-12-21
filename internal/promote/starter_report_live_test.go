package promote

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// starterReportAgainstHub compares the starter part of a setup report with
// the hub, read here with plain cub: each copy's value from its Unit's data,
// whether the copy keeps it as its own from the copy's blame, who wrote the
// starter's Unit from that Unit's blame, and what the starter left alone
// from the Component. It returns each difference; none means the report
// says what the hub holds.
func starterReportAgainstHub(h liveHub, app string, r SetupReport) []string {
	var diffs []string
	var comp map[string]any
	h.json(&comp, "component", "get", app)
	annotations, _ := unwrapped(comp, "Component")["Annotations"].(map[string]any)
	name, version, ok := starter.ParseNamed(text(annotations[starter.StarterAnnotation]))
	if !ok {
		return []string{"the hub names no starter on " + app}
	}
	s := r.Starter
	if s == nil {
		return []string{"the report names no starter, and the hub names " + name}
	}
	if s.Name != name || s.Version != version {
		diffs = append(diffs, fmt.Sprintf("the starter: hub %s@%d, report %s@%d", name, version, s.Name, s.Version))
	}
	left := starter.ParseLeft(text(annotations[starter.LeftAnnotation]))
	pattern := h.run("unit", "data", "--space", "pattern-"+name, name+"-service")
	keys := map[string]bool{}
	for k := range envValues(pattern) {
		keys[k] = true
	}
	// Who last wrote each key of the starter's Unit.
	var pblame []map[string]any
	h.json(&pblame, "unit", "blame", name+"-service", "--space", "pattern-"+name)
	writer := map[string]string{}
	for _, f := range pblame {
		chain := list(f, "Chain")
		if len(chain) > 0 {
			writer[str(f, "Path")] = changeDescription(str(chain[len(chain)-1], "Description"))
		}
	}
	reported := map[string]StarterValue{}
	for _, v := range s.Values {
		for _, cp := range v.Copies {
			reported[v.Key+"@"+cp] = v
		}
	}
	for _, copy := range []string{"base", "staging", "live"} {
		space := app + "-" + copy
		values := envValues(h.run("unit", "data", "--space", space, "app"))
		var blame []map[string]any
		h.json(&blame, "unit", "blame", "app", "--space", space)
		own := map[string]bool{}
		for _, f := range blame {
			if isBlameMapProtected(f) {
				own[str(f, "Path")] = true
			}
		}
		var baseOwn map[string]bool
		if copy != "base" {
			var bb []map[string]any
			h.json(&bb, "unit", "blame", "app", "--space", app+"-base")
			baseOwn = map[string]bool{}
			for _, f := range bb {
				if isBlameMapProtected(f) {
					baseOwn[str(f, "Path")] = true
				}
			}
		}
		for key := range keys {
			v, held := values[key]
			rv, said := reported[key+"@"+space]
			if !held {
				if said {
					diffs = append(diffs, fmt.Sprintf("%s in %s: the report has %s, the hub nothing", key, space, rv.Value))
				}
				continue
			}
			if !said {
				diffs = append(diffs, fmt.Sprintf("%s in %s: the hub has %s, the report nothing", key, space, v))
				continue
			}
			if rv.Value != v {
				diffs = append(diffs, fmt.Sprintf("%s in %s: hub %s, report %s", key, space, v, rv.Value))
			}
			byPerson := false
			for _, l := range left {
				if l.Key == key && l.Value == v && strings.HasPrefix(l.By, "you, in ") && (l.Copy == copy || l.Copy == "") {
					byPerson = true
				}
			}
			kept := own[key] || baseOwn[key]
			want := "hub"
			switch w := writer[key]; {
			case byPerson && kept:
				want = "person-file"
			case own[key]:
				want = "hub"
			case pattern != "" && envValues(pattern)[key] == v && strings.HasPrefix(w, "Starter "+name+", "):
				want = "starter"
			case pattern != "" && envValues(pattern)[key] == v && strings.HasPrefix(w, "Starter "):
				want = "other-starter"
			}
			if rv.SetBy != want {
				diffs = append(diffs, fmt.Sprintf("%s=%s in %s: the hub says %s, the report %s", key, v, space, want, rv.SetBy))
			}
		}
	}
	sort.Strings(diffs)
	return diffs
}

// TestStarterReportAgainstHub connects an app with the vercel starter on a
// hub of the test's own: the person set EDGE_REGION=fra1 in both of the
// app's files and EDGE_MAX_DURATION=10, equal to the default, in
// .env.production; someone in the hub set EDGE_CACHE_SECONDS=30 before the
// app arrived. The setup report is compared with the hub, and the
// comparison is seen to fail on planted differences. A person's value equal
// to the default is then shown to stay the person's when the team changes
// the starter's Unit; with that taken out (equal-follows), it does not.
func TestStarterReportAgainstHub(t *testing.T) {
	pkg := os.Getenv("STARTER_LIVE_PACKAGE")
	if pkg == "" {
		t.Skip("set STARTER_LIVE_PACKAGE to an unpacked package for the starter's report on a hub")
	}
	type row struct {
		Check  string   `json:"check"`
		Pass   bool     `json:"pass"`
		Detail []string `json:"detail,omitempty"`
	}
	run := func(name string, planted bool) (rows []row, said string) {
		check := func(label string, ok bool, detail ...string) {
			rows = append(rows, row{label, ok, detail})
		}
		home, _ := os.UserHomeDir()
		work, err := os.MkdirTemp(home, ".confighub-mini-sr-")
		if err != nil {
			t.Fatal(err)
		}
		owner := ""
		h := liveHub{t: t, cub: filepath.Join(pkg, "bin/cub"), config: filepath.Join(work, "cfg"), owner: &owner}
		t.Setenv("CUB_CONFIG", h.config)
		t.Setenv("CUB_CONTEXT", "")
		t.Setenv("CUB_MINI_TIPS", "0")
		t.Setenv("PATH", filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
		if b, e := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", h.config).CombinedOutput(); e != nil {
			t.Fatalf("plugin: %v %s", e, b)
		}
		defer func() {
			if out, err := h.as("", "mini", "uninstall", "--name", name, "--delete-data"); err != nil {
				t.Errorf("hub cleanup: %v %s; kept %s", err, out, work)
				return
			}
			os.RemoveAll(work)
		}()
		h.run("mini", "install", "--name", name, "--use")
		b, err := os.ReadFile(filepath.Join(h.config, "servers", name, "owner-context"))
		if err != nil {
			t.Fatal(err)
		}
		owner = strings.TrimSpace(string(b))
		t.Setenv("CUB_CONTEXT", owner)
		team := filepath.Join(work, "team.env")
		os.WriteFile(team, []byte("configHub.configName=app\nEDGE_CACHE_SECONDS=30\n"), 0o600)
		h.run("space", "create", "pattern-vercel")
		h.run("unit", "create", "--space", "pattern-vercel", "vercel-service", team, "--toolchain", "AppConfig/Env",
			"--change-desc", "Bob: thirty seconds, so that a price change shows before a sale starts")
		root, app := filepath.Join(work, "provider"), filepath.Join(work, "shop")
		for p, body := range map[string]string{
			filepath.Join(root, ".vercel-contract-stand-in"): "ConfigHub CLI contract stand-in v1\n",
			filepath.Join(app, ".vercel/project.json"):       `{"projectId":"prj_fixture","orgId":"team_fixture"}`,
			filepath.Join(app, ".env.staging"):               "LIMIT=60\nEDGE_REGION=fra1\n",
			filepath.Join(app, ".env.production"):            "LIMIT=120\nEDGE_REGION=fra1\nEDGE_MAX_DURATION=10\n",
		} {
			os.MkdirAll(filepath.Dir(p), 0o700)
			os.WriteFile(p, []byte(body), 0o600)
		}
		starters, _ := filepath.Abs(filepath.Join("..", "..", "starters"))
		t.Setenv("CUB_MINI_STARTERS", starters)
		if planted {
			defer starter.PlantFault("equal-follows")()
		}
		said = capture(t, func() { err = Adopt(h.cub, []string{app, "--name", "shop", "--provider-root", root}) })
		if err != nil {
			t.Fatalf("adopt: %v\n%s", err, said)
		}
		report := func() SetupReport {
			var r SetupReport
			if err := json.Unmarshal([]byte(h.run("mini", "receipts", "shop", "--setup", "--json")), &r); err != nil {
				t.Fatal(err)
			}
			return r
		}
		first := report()
		text := h.run("mini", "receipts", "shop", "--setup")
		said += "\n--- cub mini receipts shop --setup\n" + text
		d := starterReportAgainstHub(h, "shop", first)
		check("the report's starter part says what the hub holds", len(d) == 0, d...)
		check("the report names the starter and its version", strings.Contains(text, "Starter: vercel, version 1, connected shop"))
		check("the report says the starter backed off from the person's EDGE_REGION in staging and live", strings.Contains(text, "EDGE_REGION=fra1 in shop-live and shop-staging: the starter backed off: set by a person in the app's own file") ||
			strings.Contains(text, "EDGE_REGION=fra1 in shop-live: the starter backed off: set by a person in the app's own file, .env.production.") && strings.Contains(text, "EDGE_REGION=fra1 in shop-staging: the starter backed off: set by a person in the app's own file, .env.staging."))
		check("the report says the starter backed off from EDGE_CACHE_SECONDS, which someone set in the hub", strings.Contains(text, "EDGE_CACHE_SECONDS=30 in shop-base, shop-live and shop-staging: the starter backed off: set by someone in the hub, in pattern-vercel/vercel-service"))
		check("the report credits the person's EDGE_MAX_DURATION=10 in live, equal to the default, to the person", strings.Contains(text, "EDGE_MAX_DURATION=10 in shop-live: the starter backed off: set by a person in the app's own file, .env.production."))
		check("the report credits EDGE_MAX_DURATION=10 in base and staging to the starter, version 1", strings.Contains(text, "EDGE_MAX_DURATION=10 in shop-base and shop-staging: set by the starter vercel, version 1"))

		// Planted differences the comparison must find.
		doctored := first
		st := *first.Starter
		st.Values = append([]StarterValue{}, first.Starter.Values...)
		for i := range st.Values {
			if st.Values[i].SetBy == "person-file" {
				st.Values[i].SetBy = "starter"
				break
			}
		}
		doctored.Starter = &st
		d = starterReportAgainstHub(h, "shop", doctored)
		check("planted: a report that credits a person's value to the starter is found to differ", len(d) > 0, d...)
		st2 := *first.Starter
		st2.Values = nil
		for _, v := range first.Starter.Values {
			if v.SetBy != "hub" {
				st2.Values = append(st2.Values, v)
			}
		}
		doctored.Starter = &st2
		d = starterReportAgainstHub(h, "shop", doctored)
		check("planted: a report that leaves out a value the starter backed off from is found to differ", len(d) > 0, d...)
		h.run("mini", "set", "shop", "EDGE_MAX_DURATION=15", "--variant", "staging", "--change-desc", "Fifteen seconds in staging, to try a slow report")
		d = starterReportAgainstHub(h, "shop", first)
		check("planted: a value someone set in the hub after the report was read is found", len(d) > 0, d...)
		fresh := report()
		d = starterReportAgainstHub(h, "shop", fresh)
		check("a fresh report follows the hub", len(d) == 0, d...)
		check("and credits the new staging value to someone in the hub", strings.Contains(h.run("mini", "receipts", "shop", "--setup"), "EDGE_MAX_DURATION=15 in shop-staging: the starter backed off: set by someone in the hub, in shop-staging/app"))

		// The team changes the starter's Unit, and every app takes it: the
		// person's value equal to the old default stays the person's.
		h.run("function", "set", "--space", "pattern-vercel", "--unit", "vercel-service", "--toolchain", "AppConfig/Env",
			"--change-desc", "Twenty seconds: reports take longer now", "--", "set-string-path", "*", "EDGE_MAX_DURATION", "20")
		said += "\n--- cub mini upgrade pattern-vercel/vercel-service\n" + h.run("mini", "upgrade", "pattern-vercel/vercel-service", "--change-desc", "Twenty seconds for every app")
		live := envValues(h.run("unit", "data", "--space", "shop-live", "app"))
		base := envValues(h.run("unit", "data", "--space", "shop-base", "app"))
		check("after the team changes the starter's Unit, the base takes 20", base["EDGE_MAX_DURATION"] == "20", "base has "+base["EDGE_MAX_DURATION"])
		check("and live keeps the person's 10, set equal to the old default in .env.production", live["EDGE_MAX_DURATION"] == "10", "live has "+live["EDGE_MAX_DURATION"])
		after := report()
		d = starterReportAgainstHub(h, "shop", after)
		check("the report after the change still says what the hub holds", len(d) == 0, d...)

		// The same for a value set for the whole app: notes sets LOG_LEVEL=info
		// in its .env, equal to the web starter's default, and the team then
		// changes the default to warn and upgrades every app.
		notes := filepath.Join(work, "notes")
		os.MkdirAll(notes, 0o700)
		os.WriteFile(filepath.Join(notes, ".env"), []byte("LOG_LEVEL=info\nPORT=9000\n"), 0o600)
		out := capture(t, func() { err = Adopt(h.cub, []string{notes, "--name", "notes"}) })
		if err != nil {
			t.Fatalf("adopt notes: %v\n%s", err, out)
		}
		said += "\n--- cub mini adopt notes\n" + out
		h.run("function", "set", "--space", "pattern-web", "--unit", "web-service", "--toolchain", "AppConfig/Env",
			"--change-desc", "Warnings only: the logs are too long", "--", "set-string-path", "*", "LOG_LEVEL", "warn")
		said += "\n--- cub mini upgrade pattern-web/web-service\n" + h.run("mini", "upgrade", "pattern-web/web-service", "--change-desc", "Warnings only for every app")
		nb := envValues(h.run("unit", "data", "--space", "notes-base", "app"))
		check("a person's LOG_LEVEL=info in .env, equal to the web starter's default, stays info when the team changes the default to warn", nb["LOG_LEVEL"] == "info", "notes-base has "+nb["LOG_LEVEL"])
		var nrep SetupReport
		json.Unmarshal([]byte(h.run("mini", "receipts", "notes", "--setup", "--json")), &nrep)
		credited := ""
		if nrep.Starter != nil {
			for _, v := range nrep.Starter.Values {
				if v.Key == "LOG_LEVEL" && contains(v.Copies, "notes-base") {
					credited = v.SetBy
				}
			}
		}
		check("and the report credits it to the person, in .env", credited == "person-file", "credited to "+credited)
		return rows, said
	}
	before, said := run("sr-on", false)
	failed := 0
	for _, r := range before {
		if !r.Pass {
			failed++
			t.Errorf("FAIL %s: %s", r.Check, strings.Join(r.Detail, "; "))
		}
	}
	plantedRows, plantedSaid := run("sr-off", true)
	caught := 0
	for _, r := range plantedRows {
		if !r.Pass && !strings.HasPrefix(r.Check, "planted:") {
			caught++
		}
	}
	if caught == 0 {
		t.Errorf("with a person's equal value left to follow the starter, every check still passes:\n%s", plantedSaid)
	}
	starterRecord(t, "report_against_hub", map[string]any{"checks": before, "said": said,
		"equal_follows_planted": map[string]any{"checks": plantedRows, "failed": caught}})
}
