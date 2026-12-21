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
)

// liveHub runs cub, and cub mini from the package under test, against a hub
// of the test's own.
type liveHub struct {
	t      *testing.T
	cub    string
	config string
	owner  *string
}

func (h liveHub) as(context string, args ...string) (string, error) {
	cmd := exec.Command(h.cub, args...)
	config := h.config
	if context == "" {
		context = *h.owner
	} else {
		config = h.config + "-agent-" + context
	}
	cmd.Env = append(os.Environ(), "CUB_CONFIG="+config)
	if context != "" {
		cmd.Env = append(cmd.Env, "CUB_CONTEXT="+context)
	}
	b, err := cmd.CombinedOutput()
	return string(b), err
}

func (h liveHub) run(args ...string) string {
	h.t.Helper()
	out, err := h.as("", args...)
	if err != nil {
		h.t.Fatalf("cub %v: %v\n%s", args, err, out)
	}
	return out
}

func (h liveHub) json(v any, args ...string) {
	h.t.Helper()
	if err := json.Unmarshal([]byte(h.run(append(args, "-o", "json")...)), v); err != nil {
		h.t.Fatalf("cub %v: %v", args, err)
	}
}

// reportAgainstHub compares a setup report with the hub, read here with
// plain cub and, for an agent's rights, asked of the hub as that agent. It
// returns each difference; none means the report says what the hub holds.
func reportAgainstHub(h liveHub, r SetupReport) []string {
	var diffs []string
	var comp map[string]any
	h.json(&comp, "component", "get", r.App)
	comp = unwrapped(comp, "Component")
	if required := workflowRequired(comp); required != r.WorkflowRequired {
		diffs = append(diffs, fmt.Sprintf("the app takes changes only by change order: hub %t, report %t", required, r.WorkflowRequired))
	}
	var spaces []map[string]any
	h.json(&spaces, "space", "list")
	held := map[string]map[string]any{}
	for _, row := range spaces {
		sp := unwrapped(row, "Space")
		if str(sp, "ComponentID") == str(comp, "ComponentID") {
			held[str(sp, "Slug")] = sp
		}
	}
	reported := map[string]SetupCopy{}
	for _, cp := range r.Copies {
		reported[cp.Space] = cp
		if held[cp.Space] == nil {
			diffs = append(diffs, "the report has the copy "+cp.Space+", and the hub does not")
		}
	}
	names := []string{}
	for slug := range held {
		names = append(names, slug)
	}
	sort.Strings(names)
	for _, slug := range names {
		cp, ok := reported[slug]
		if !ok {
			diffs = append(diffs, "the hub has the copy "+slug+", and the report does not")
			continue
		}
		if got := strings.Trim(str(held[slug], "ReleaseTargetID"), "0-"); (got != "") != (cp.ReleaseTarget != "") || (got != "" && str(held[slug], "ReleaseTargetID") != cp.ReleaseTarget) {
			diffs = append(diffs, fmt.Sprintf("%s's delivery target: hub %q, report %q", slug, str(held[slug], "ReleaseTargetID"), cp.ReleaseTarget))
		}
		// What a change to the copy waits for, read from each workflow the
		// app allows.
		gate := ""
		for _, id := range list(comp, "AllowedChangeWorkflowIDs") {
			var wf map[string]any
			h.json(&wf, "changeworkflow", "get", "--space", "workflows", text(id))
			wf = unwrapped(wf, "ChangeWorkflow")
			for _, st := range list(wf, "Stages") {
				if str(st, "Name") == strings.TrimPrefix(slug, r.App+"-") && len(list(st, "Prerequisites")) > 0 {
					gate = "workflows/" + str(wf, "Slug")
				}
			}
		}
		if gate != cp.BehindApproval {
			diffs = append(diffs, fmt.Sprintf("%s is behind the approval: hub %q, report %q", slug, gate, cp.BehindApproval))
		}
		var units []map[string]any
		h.json(&units, "unit", "list", "--space", slug)
		own := []string{}
		for _, row := range units {
			unit := str(unwrapped(row, "Unit"), "Slug")
			var fields []map[string]any
			h.json(&fields, "unit", "blame", unit, "--space", slug)
			for _, f := range fields {
				if isBlameMapProtected(f) {
					own = append(own, unit+":"+str(f, "ResourceType")+"/"+str(f, "ResourceName")+":"+str(f, "Path"))
				}
			}
		}
		sort.Strings(own)
		if strings.Join(own, "\n") != strings.Join(cp.ProtectedPaths, "\n") {
			diffs = append(diffs, fmt.Sprintf("%s's own values: hub has %d, report has %d", slug, len(own), len(cp.ProtectedPaths)))
		}
	}
	// Each agent's key, asked of the hub as that agent: which copies it may
	// change. The report must name the same ones.
	for _, a := range r.Agents {
		out, err := h.as(a.Name, "space", "list", "--where-permission", "Edit", "-o", "json")
		if err != nil {
			diffs = append(diffs, "the hub did not answer as "+a.Name+": "+strings.TrimSpace(out))
			continue
		}
		var edits []map[string]any
		_ = json.Unmarshal([]byte(out), &edits)
		may := map[string]bool{}
		for _, row := range edits {
			may[str(unwrapped(row, "Space"), "Slug")] = true
		}
		for _, slug := range names {
			if may[slug] != a.writesCopy(slug) {
				diffs = append(diffs, fmt.Sprintf("%s may change %s: hub %t, report %t", a.Name, slug, may[slug], a.writesCopy(slug)))
			}
		}
	}
	return diffs
}

// overridesKept checks one later cub mini command against the three things
// an expert changed with plain cub: its output must say each was kept, and
// the hub must still hold each.
func overridesKept(h liveHub, output, ruleHash string) []string {
	var failed []string
	for name, line := range map[string]string{
		"the approval rule": "the approval rule workflows/orders-live-approval",
		"a protected value": "orders-staging's own value: Deployment orders spec.replicas = 4",
		"the pattern":       "the pattern, orders-base: Deployment orders",
	} {
		_, after, said := strings.Cut(output, "Kept, as changed with cub since cub mini last changed orders:")
		if !said || !strings.Contains(after, line) {
			failed = append(failed, "the command does not say it kept "+name)
		}
	}
	var wf map[string]any
	h.json(&wf, "changeworkflow", "get", "--space", "workflows", "orders-live-approval")
	if str(unwrapped(wf, "ChangeWorkflow"), "Hash") != ruleHash {
		failed = append(failed, "the approval rule is not as the expert set it")
	}
	docs, _ := documents([]byte(h.run("unit", "data", "app", "--space", "orders-staging")))
	four := false
	for _, doc := range docs {
		if n, ok := at(doc, "spec", "replicas").(int); ok && str(doc, "kind") == "Deployment" && n == 4 {
			four = true
		}
	}
	if !four {
		failed = append(failed, "staging's protected replicas are not the expert's 4")
	}
	if !strings.Contains(h.run("unit", "data", "app", "--space", "orders-base"), "EXPERT_PATTERN") {
		failed = append(failed, "the pattern no longer has the expert's EXPERT_PATTERN")
	}
	sort.Strings(failed)
	return failed
}

// The setup report compared with the hub, and the expert's overrides kept and
// said, against the released, unchanged ConfigHub server, with the package
// built from this tree. Each check is run on a planted difference first.
func TestSetupReportAndOverridesAgainstReleasedServer(t *testing.T) {
	pkg := os.Getenv("PRD_LIVE_PACKAGE")
	if pkg == "" {
		t.Skip("set PRD_LIVE_PACKAGE to a package built from this tree")
	}
	type row struct {
		Check  string   `json:"check"`
		Pass   bool     `json:"pass"`
		Detail []string `json:"detail,omitempty"`
	}
	var checks []row
	check := func(label string, ok bool, detail ...string) {
		t.Helper()
		checks = append(checks, row{label, ok, detail})
		if !ok {
			t.Errorf("FAIL %s: %s", label, strings.Join(detail, "; "))
		}
	}
	defer func() {
		if path := os.Getenv("PRD_WP2_RESULT"); path != "" {
			passed := 0
			for _, c := range checks {
				if c.Pass {
					passed++
				}
			}
			b, _ := json.MarshalIndent(map[string]any{"work_package": "WP2", "scope": "setup report compared with the hub, and expert overrides kept and said; no agent session",
				"passed": passed, "of": len(checks), "ok": !t.Failed(), "checks": checks,
				"limits": []string{"One synthetic Kustomize app on a hub of the test's own; no cluster.",
					"The pattern is the adopted Kustomize base's contents, not another upstream relationship.",
					"A change made by a cub mini command other than adopt, set, upload and require-approval is listed as changed with cub too."}}, "", "  ")
			if err := os.WriteFile(path, append(b, '\n'), 0644); err != nil {
				t.Error(err)
			}
		}
	}()
	home, _ := os.UserHomeDir()
	work, err := os.MkdirTemp(home, ".confighub-mini-wp2-live-*")
	if err != nil {
		t.Fatal(err)
	}
	owner := ""
	h := liveHub{t: t, cub: filepath.Join(pkg, "bin/cub"), config: filepath.Join(work, "cfg"), owner: &owner}
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("PATH", filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	if b, e := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", h.config).CombinedOutput(); e != nil {
		t.Fatalf("plugin setup: %v %s", e, b)
	}
	t.Cleanup(func() {
		if out, err := h.as("", "mini", "uninstall", "--name", "wp2-live", "--delete-data"); err != nil {
			t.Errorf("hub cleanup: %v %s; kept %s", err, out, work)
			return
		}
		os.RemoveAll(work)
		os.RemoveAll(h.config + "-agent-bot")
	})
	h.run("mini", "install", "--name", "wp2-live", "--use")
	context, err := os.ReadFile(filepath.Join(h.config, "servers", "wp2-live", "owner-context"))
	if err != nil {
		t.Fatal(err)
	}
	owner = strings.TrimSpace(string(context))
	files := map[string]string{}
	for p, v := range kustomizeFixture {
		files[p] = v
	}
	repo := writeKustomizeFixture(t, files)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"-c", "user.name=p", "-c", "user.email=p@example.invalid", "commit", "-qm", "app"}} {
		if b, e := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); e != nil {
			t.Fatalf("git %v: %v %s", args, e, b)
		}
	}
	adopted := h.run("mini", "adopt", repo, "--name", "orders")
	h.run("mini", "require-approval", "orders", "--variant", "live", "--agent", "bot", "--dir", repo)
	report := func() SetupReport {
		t.Helper()
		var r SetupReport
		if err := json.Unmarshal([]byte(h.run("mini", "receipts", "orders", "--setup", "--json")), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}

	// The report, as adopt prints it and as receipts gives it later.
	text := h.run("mini", "receipts", "orders", "--setup")
	check("adopt prints the setup report, with why each default was chosen", strings.Count(adopted, "\n    Why: ") == 5, fmt.Sprintf("%d reasons", strings.Count(adopted, "\n    Why: ")))
	check("the same report is read later with cub mini receipts APP --setup", strings.Count(text, "\n    Why: ") == 5 && strings.Count(text, "\n    Change it: cub ") == 5)
	first := report()
	check("the report says what the hub holds", len(reportAgainstHub(h, first)) == 0, reportAgainstHub(h, first)...)
	check("the report names the agent's key, which cannot write live", len(first.Agents) == 1 && first.Agents[0].Name == "bot" && !first.Agents[0].writesCopy("orders-live") && first.Agents[0].writesCopy("orders-staging"))

	// Planted differences. The comparison has to find each one.
	doctored := first
	doctored.Copies = append([]SetupCopy{}, first.Copies[1:]...)
	d := reportAgainstHub(h, doctored)
	check("planted: a report with a copy left out is found to differ", len(d) > 0, d...)
	doctored = first
	doctored.Copies = append([]SetupCopy{}, first.Copies...)
	for i := range doctored.Copies {
		doctored.Copies[i].BehindApproval = ""
	}
	d = reportAgainstHub(h, doctored)
	check("planted: a report that leaves out the approval is found to differ", len(d) > 0, d...)
	h.run("function", "set", "--space", "orders-staging", "--resource", "Deployment/orders-staging/orders", "--toolchain", "Kubernetes/YAML", "--protect", "--change-desc", "Expert keeps four staging replicas", "--", "set-replicas", "4")
	d = reportAgainstHub(h, first)
	check("planted: a value protected in the hub after the report was read is found", len(d) > 0, d...)
	h.run("space", "update", "orders-live", "--permission", "Edit:serviceaccount:bot")
	d = reportAgainstHub(h, first)
	found := false
	for _, line := range d {
		found = found || strings.Contains(line, "bot may change orders-live")
	}
	check("planted: an agent key given the right to write live after the report was read is found", found, d...)
	planted := report()
	said := h.run("mini", "receipts", "orders", "--setup")
	check("a fresh report follows the hub, and names the key that can now write live", len(reportAgainstHub(h, planted)) == 0 && strings.Contains(said, "bot can write orders-live, which is behind an approval"), reportAgainstHub(h, planted)...)
	h.run("space", "update", "orders-live", "--permission", "-Edit:serviceaccount:bot")
	check("with the right taken away again, the report says the key cannot write live", len(reportAgainstHub(h, report())) == 0 && !report().Agents[0].writesCopy("orders-live"))

	// An expert changes three defaults with plain cub: the approval rule, a
	// protected value (the four replicas above) and the pattern.
	h.run("changeworkflow", "update", "--space", "workflows", "orders-live-approval", "--attestation-prerequisite-max-age", "approval=24h")
	h.run("function", "set", "--space", "orders-base", "--resource", "Deployment/orders", "--toolchain", "Kubernetes/YAML", "--protect", "--change-desc", "Expert's base pattern", "--", "set-env", "orders", "EXPERT_PATTERN=yes")
	var wf map[string]any
	h.json(&wf, "changeworkflow", "get", "--space", "workflows", "orders-live-approval")
	rule := str(unwrapped(wf, "ChangeWorkflow"), "Hash")

	later := map[string]string{}
	later["cub mini set"] = h.run("mini", "set", "orders", "container-image", "orders", "registry.k8s.io/pause:3.10", "--variant", "staging", "--change-desc", "A later change that touches none of the expert's")
	later["cub mini require-approval"] = h.run("mini", "require-approval", "orders", "--variant", "live")
	overlay := filepath.Join(repo, "overlays/staging/configmap.yaml")
	b, _ := os.ReadFile(overlay)
	if err := os.WriteFile(overlay, []byte(strings.Replace(string(b), "LOG_LEVEL: debug", "LOG_LEVEL: trace", 1)), 0644); err != nil {
		t.Fatal(err)
	}
	later["cub mini upload"] = h.run("mini", "upload", repo, "--component", "orders", "--change-desc", "Trace logging in staging for one test")
	for _, name := range []string{"cub mini set", "cub mini require-approval", "cub mini upload"} {
		failed := overridesKept(h, later[name], rule)
		check("after the expert's three changes, "+name+" keeps them and says so", len(failed) == 0, append(failed, strings.TrimSpace(later[name]))...)
	}

	// Planted: the line missing from an output that is otherwise right.
	for _, gone := range []string{"the approval rule workflows/orders-live-approval", "orders-staging's own value: Deployment orders spec.replicas = 4", "the pattern, orders-base: Deployment orders"} {
		var kept []string
		for _, line := range strings.Split(later["cub mini set"], "\n") {
			if !strings.Contains(line, gone) {
				kept = append(kept, line)
			}
		}
		failed := overridesKept(h, strings.Join(kept, "\n"), rule)
		check("planted: an output without the line for "+strings.SplitN(gone, ":", 2)[0]+" fails the check", len(failed) == 1, failed...)
	}
	// Planted: each change set back in the hub, as a command that did not
	// keep it would leave it. The check has to fail on each, and the next
	// cub mini command must not say it was kept.
	h.run("function", "set", "--space", "orders-staging", "--resource", "Deployment/orders-staging/orders", "--toolchain", "Kubernetes/YAML", "--protect", "--change-desc", "planted", "--", "set-replicas", "1")
	failed := overridesKept(h, later["cub mini set"], rule)
	check("planted: the protected value set back fails the check", len(failed) == 1 && strings.Contains(failed[0], "replicas"), failed...)
	h.run("function", "set", "--space", "orders-base", "--resource", "Deployment/orders", "--toolchain", "Kubernetes/YAML", "--change-desc", "planted", "--", "delete-path", "apps/v1/Deployment", "spec.template.spec.containers.0.env")
	failed = overridesKept(h, later["cub mini set"], rule)
	check("planted: the pattern set back fails the check", len(failed) == 2, failed...)
	h.run("changeworkflow", "update", "--space", "workflows", "orders-live-approval", "--attestation-prerequisite-max-age", "approval=48h")
	failed = overridesKept(h, later["cub mini set"], rule)
	check("planted: the approval rule changed again fails the check", len(failed) == 3, failed...)
	after := h.run("mini", "require-approval", "orders", "--variant", "live")
	failed = overridesKept(h, after, rule)
	check("after the three were changed again, the next command says what the hub holds now, not what the expert set", len(failed) >= 4 && !strings.Contains(after, "spec.replicas = 4") && strings.Contains(after, "spec.replicas = 1") && strings.Contains(after, "No longer as changed with cub: the pattern, orders-base"), append(failed, strings.TrimSpace(after))...)
}
