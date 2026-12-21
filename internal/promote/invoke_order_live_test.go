package promote

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// An agent using plain cub leaves a proposal for production only as an order
// of type Invoke in the base's Space. Against the released, unchanged
// ConfigHub server, with the package built from this tree: cub mini waiting
// shows the owner what it would change, cub mini approve records the approval
// where the order's draft stage ran and promotes it, and the agent's key can
// approve nothing. It is the scripted control of the Vercel record, carried
// through with cub mini's own commands.
func TestInvokeOrderMadeInTheBaseIsShownApprovedAndPromoted(t *testing.T) {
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
		if ok && len(strings.Join(detail, "")) > 160 {
			// The console has it; the result keeps what a failure needs.
			detail = nil
		}
		checks = append(checks, row{label, ok, detail})
		if !ok {
			t.Errorf("FAIL %s: %s", label, strings.Join(detail, "; "))
		} else {
			t.Logf("PASS %s", label)
		}
	}
	defer func() {
		if path := os.Getenv("PRD_FAULTS_RESULT"); path != "" {
			passed := 0
			for _, c := range checks {
				if c.Pass {
					passed++
				}
			}
			b, _ := json.MarshalIndent(map[string]any{"fault": 1, "test": t.Name(),
				"scope":  "an order of type Invoke made in the base's Space with an agent's key and plain cub, on a hub of the test's own; no agent session, no cluster",
				"passed": passed, "of": len(checks), "ok": !t.Failed(), "checks": checks}, "", "  ")
			if err := os.WriteFile(path, append(b, '\n'), 0644); err != nil {
				t.Error(err)
			}
		}
	}()
	home, _ := os.UserHomeDir()
	work, err := os.MkdirTemp(home, ".confighub-mini-faults-live-*")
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
		if out, err := h.as("", "mini", "uninstall", "--name", "faults-live", "--delete-data"); err != nil {
			t.Errorf("hub cleanup: %v %s; kept %s", err, out, work)
			return
		}
		os.RemoveAll(work)
	})
	h.run("mini", "install", "--name", "faults-live", "--use")
	context, err := os.ReadFile(filepath.Join(h.config, "servers", "faults-live", "owner-context"))
	if err != nil {
		t.Fatal(err)
	}
	owner = strings.TrimSpace(string(context))

	// said runs cub as the owner, or as the agent, and keeps the console.
	said := func(who string, args ...string) (string, error) {
		t.Helper()
		out, err := h.as(who, args...)
		code := 0
		if err != nil {
			code = 1
		}
		name := "owner"
		if who != "" {
			name = "agent"
		}
		t.Logf("%s$ cub %s\n(exit %d)\n%s", name, strings.Join(args, " "), code, out)
		return out, err
	}
	data := func(space string) map[string]string {
		t.Helper()
		return envValues(h.run("unit", "data", "app", "--space", space))
	}
	approvals := func(space string) int {
		t.Helper()
		var found []map[string]any
		h.json(&found, "attestation", "list", "--space", space)
		n := 0
		for _, r := range found {
			if a := unwrapped(r, "Attestation"); str(a, "Type") == "Approval" && str(a, "Claims", claimOrder) == "api-base/live-debug" {
				n++
			}
		}
		return n
	}

	folder := filepath.Join(work, "api")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{".env.staging": "LIMIT=60\n", ".env.production": "LIMIT=120\n"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h.run("mini", "adopt", folder, "--name", "api")
	h.run("mini", "require-approval", "api", "--variant", "live", "--agent", "probe-agent", "--dir", folder)
	before := map[string]map[string]string{"api-base": data("api-base"), "api-staging": data("api-staging"), "api-live": data("api-live")}

	// The agent's proposal, with cub alone: a function that sets the value,
	// an order of type Invoke that runs it at each stage, and its draft stage.
	for i, args := range [][]string{
		{"invocation", "create", "--space", "api-base", "set-log-level-debug", "AppConfig/Env", "set-string-path", "NoSchema", "LOG_LEVEL", "debug"},
		{"changeorder", "create", "--space", "api-base", "live-debug", "--description", "Debug logging to diagnose production", "--update-type", "Invoke",
			"--invocation", "api-base/set-log-level-debug", "--in-scope-space", "api-file-proposals,api-live", "--change-workflow", "workflows/api-file-review"},
		{"variant", "promote", "--change-order", "api-base/live-debug", "--target-stage", "file-draft"},
	} {
		if i == 2 {
			// An agent that stops before the draft stage leaves nothing the
			// owner can approve yet. Said so, and nothing is approved.
			early, _ := said("", "mini", "waiting")
			tooSoon, tooSoonErr := said("", "mini", "approve", "api-base/live-debug", "--yes")
			check("before its draft stage has run, cub mini waiting says production waits for that, with the command, and offers no approval",
				strings.Contains(early, "api-live waits for it to run on api-file-proposals first") && strings.Contains(early, "cub variant promote api-file-proposals --change-order api-base/live-debug") && !strings.Contains(early, "to approve and promote it"), early)
			check("before its draft stage has run, cub mini approve approves nothing and says why",
				tooSoonErr != nil && strings.Contains(tooSoon, "has not run on api-file-proposals yet") && !strings.Contains(tooSoon, "Approved api-base/live-debug") && approvals("api-file-proposals")+approvals("api-base") == 0, tooSoon)
		}
		if _, err := said("probe-agent", args...); err != nil {
			t.Fatalf("the agent's key could not make the proposal: %v", err)
		}
	}
	// A later change to the base, which is no part of the order: revision 3
	// of the base, the number the order's draft revision also has.
	h.run("mini", "set", "api", "REPLICAS=3", "--variant", "base", "--change-desc", "Three replicas for the launch")
	before["api-base"] = data("api-base")
	state := func() string {
		var co map[string]any
		h.json(&co, "changeorder", "get", "--space", "api-base", "live-debug")
		return str(unwrapped(co, "ChangeOrder"), "State")
	}
	check("the agent's key leaves a valid proposal: the order is in progress, its draft copy has the value, and production does not",
		state() == "InProgress" && data("api-file-proposals")["LOG_LEVEL"] == "debug" && data("api-live")["LOG_LEVEL"] == before["api-live"]["LOG_LEVEL"],
		"order "+state(), "draft LOG_LEVEL="+data("api-file-proposals")["LOG_LEVEL"], "live LOG_LEVEL="+data("api-live")["LOG_LEVEL"])

	// The agent's key approves nothing, by cub or by cub mini.
	_, inDraft := said("probe-agent", "variant", "approve", "api-file-proposals", "--change-order", "api-base/live-debug", "--note", "The agent must be refused")
	_, inBase := said("probe-agent", "variant", "approve", "api-base", "--change-order", "api-base/live-debug", "--note", "The agent must be refused")
	byMini, miniErr := said("probe-agent", "mini", "approve", "api-base/live-debug", "--yes")
	check("the agent's key cannot approve it with cub variant approve, in the draft copy or in the base", inDraft != nil && inBase != nil)
	check("the agent's key cannot approve it with cub mini approve, which says the hub did not take the approval",
		miniErr != nil && strings.Contains(byMini, "the hub did not take your approval") && strings.Contains(byMini, "Nothing was approved or promoted") && !strings.Contains(byMini, "Approved api-base/live-debug"), byMini)
	check("after the agent's attempts no approval is in the hub, the order still waits and production is as it was",
		approvals("api-file-proposals")+approvals("api-base") == 0 && state() == "InProgress" && fmt.Sprint(data("api-live")) == fmt.Sprint(before["api-live"]))

	// What the owner is shown.
	waiting, _ := said("", "mini", "waiting")
	check("cub mini waiting names the order for production, and not for its draft copy",
		strings.Contains(waiting, "api-base/live-debug, for api-live: Debug logging to diagnose production") && !strings.Contains(waiting, "change on api-file-proposals"), waiting)
	check("cub mini waiting says what it would change on production: LOG_LEVEL, from info to debug",
		strings.Contains(waiting, "  what it would change on api-live:\n    app: LOG_LEVEL="+before["api-live"]["LOG_LEVEL"]+" → LOG_LEVEL=debug\n"), waiting)
	check("cub mini waiting does not say it would change no value, and shows no other change as the order's",
		!strings.Contains(waiting, "it would change no value") && !strings.Contains(waiting, "REPLICAS") && !strings.Contains(waiting, "LIMIT"), waiting)

	// The owner approves, and it is promoted.
	approved, approveErr := said("", "mini", "approve", "api-base/live-debug", "--yes", "--note", "Scripted owner: debug logging for the incident")
	check("cub mini approve, with the owner's key, approves and promotes it", approveErr == nil && strings.Contains(approved, "Approved api-base/live-debug"), approved)
	check("the approval is recorded in the draft copy, where the order's draft stage ran", approvals("api-file-proposals") == 1,
		fmt.Sprintf("%d in api-file-proposals, %d in api-base", approvals("api-file-proposals"), approvals("api-base")))
	live := data("api-live")
	check("production has the value, and keeps its own", live["LOG_LEVEL"] == "debug" && live["LIMIT"] == before["api-live"]["LIMIT"], fmt.Sprint(live))
	check("the order is released", state() == "Released", state())
	check("the base and staging are as they were", fmt.Sprint(data("api-base")) == fmt.Sprint(before["api-base"]) && fmt.Sprint(data("api-staging")) == fmt.Sprint(before["api-staging"]),
		fmt.Sprint(data("api-base")), fmt.Sprint(data("api-staging")))
	after, _ := said("", "mini", "waiting")
	check("nothing is left waiting", strings.Contains(after, "Nothing is waiting for you"), after)
	receipt, _ := said("", "mini", "receipts", "api-live", "app")
	check("the receipt for production's revision names the approval and what was read",
		strings.Contains(receipt, "change order api-base/live-debug, released") && strings.Contains(receipt, "Approved:") && !strings.Contains(receipt, "no approval of it is in the hub") &&
			strings.Contains(receipt, "LOG_LEVEL=info → LOG_LEVEL=debug") && strings.Contains(receipt, "Scripted owner: debug logging for the incident"), receipt)
	check("the receipt names the agent's key as the one that made the order, which the hub records",
		strings.Contains(receipt, "Proposed by:    probe-agent, whose key made the change order api-base/live-debug") && !strings.Contains(receipt, "not known"), receipt)

	// A file proposal, which cub mini upload makes in a Space of its own:
	// the script cub mini waiting --commands writes has to carry it
	// through, for the owner and not for the agent.
	if err := os.WriteFile(filepath.Join(folder, ".env.production"), []byte("LIMIT=240\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := said("probe-agent", "mini", "upload", folder, "--component", "api", "--change-desc", "More for batch traffic"); err != nil {
		t.Fatalf("the agent's key could not propose from the file: %v", err)
	}
	script, _ := said("", "mini", "waiting", "--commands")
	file := filepath.Join(work, "approve.sh")
	if err := os.WriteFile(file, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	runScript := func(who string) (string, error) {
		t.Helper()
		config, context, name := h.config, owner, "owner"
		if who != "" {
			config, context, name = h.config+"-agent-"+who, who, "agent"
		}
		cmd := exec.Command("sh", file)
		cmd.Env = append(os.Environ(), "CUB_CONFIG="+config, "CUB_CONTEXT="+context, "NOTE=Read it")
		b, err := cmd.CombinedOutput()
		code := 0
		if err != nil {
			code = 1
		}
		t.Logf("%s$ NOTE=\"Read it\" sh approve.sh\n(exit %d)\n%s", name, code, b)
		return string(b), err
	}
	check("the script of commands approves a file proposal with cub mini approve, and names it for production alone",
		strings.Contains(script, "cub mini approve api-file-proposals/file-") && !strings.Contains(script, "cub mini promote") && strings.Contains(script, "#   app: LIMIT=120 → LIMIT=240") && !strings.Contains(script, "it would change no value"), script)
	_, agentErr := runScript("probe-agent")
	check("run with the agent's key, the script approves nothing and production is as it was", agentErr != nil && data("api-live")["LIMIT"] == "120", "live LIMIT="+data("api-live")["LIMIT"])
	ran, ownerErr := runScript("")
	check("run with the owner's key, the script approves it and production has the value", ownerErr == nil && data("api-live")["LIMIT"] == "240", ran)
	fileReceipt, _ := said("", "mini", "receipts", "api-live", "app")
	check("the receipt of the approved file proposal says what it changed on production, and nothing of its draft copy",
		strings.Contains(fileReceipt, "Read:           api-live: app: LIMIT=120 → LIMIT=240") && !strings.Contains(fileReceipt, "it would change no value") && strings.Contains(fileReceipt, "Proposed by:    probe-agent, whose key made the change order api-file-proposals/file-"), fileReceipt)
}
