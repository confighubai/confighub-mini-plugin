package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// askUndoSession is a fresh folder with k8s/api.yaml at 2 replicas, and a hook
// that sends events for a session; decision reads a PreToolUse answer.
func askUndoSession(t *testing.T) (proj, k8s string, send func(string, map[string]any) string, decision func(string) (string, string)) {
	t.Helper()
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CUB_MINI_CHECKS", "ask")
	firstRecordShown(t)
	k8s = filepath.Join(proj, "k8s", "api.yaml")
	if err := os.MkdirAll(filepath.Dir(k8s), 0o700); err != nil {
		t.Fatal(err)
	}
	send = func(session string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = session, proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	decision = func(out string) (string, string) {
		if out == "" {
			return "", ""
		}
		var reply struct {
			Hook struct {
				Decision string `json:"permissionDecision"`
				Reason   string `json:"permissionDecisionReason"`
				Context  string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(out), &reply); err != nil {
			t.Fatalf("not a hook answer: %s", out)
		}
		if reply.Hook.Context != "" {
			t.Errorf("the agent was given context before the edit: %q", reply.Hook.Context)
		}
		return reply.Hook.Decision, reply.Hook.Reason
	}
	return proj, k8s, send, decision
}

func apiYAML(replicas string) string {
	return "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: " + replicas + "\n"
}

// At the ask level, an edit that undoes a value an earlier session set for a
// reason is put to the person first, with the value, from what to what, and
// the earlier request; the agent is given nothing. Once a value a session.
func TestAskedBeforeAnEditUndoesAReasonedValue(t *testing.T) {
	_, k8s, send, decision := askUndoSession(t)
	write := func(replicas string) {
		if err := os.WriteFile(k8s, []byte(apiYAML(replicas)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("2")
	send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Friday's flash sale: give the api 4 replicas. Don't commit."})
	write("4")
	send("first", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 2", "new_string": "replicas: 4"}})
	send("first", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})

	send("second", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "We're over budget: cut the api to 2 replicas"})
	edit := map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 4", "new_string": "replicas: 2"}}
	d, reason := decision(send("second", edit))
	if d != "ask" {
		t.Fatalf("decision %q, want ask; reason %q", d, reason)
	}
	for _, want := range []string{
		"ConfigHub plugin: this edit changes replicas in k8s/api.yaml from 4 to 2.",
		`An earlier session set it to 4 when asked: "Friday's flash sale: give the api 4 replicas. Don't commit".`,
		"It undoes that.",
		"/confighub:why replicas",
	} {
		if !strings.Contains(reason, want) {
			t.Errorf("want %q in the reason:\n%s", want, reason)
		}
	}
	if d, _ := decision(send("second", edit)); d != "" {
		t.Errorf("asked twice in a session: %q", d)
	}

	// A write of the whole file, and a shell line that writes it, are read the
	// same way.
	send("whole", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Cut the api to 1 replica"})
	if d, reason := decision(send("whole", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Write",
		"tool_input": map[string]any{"file_path": k8s, "content": apiYAML("1")}})); d != "ask" || !strings.Contains(reason, "from 4 to 1") {
		t.Errorf("Write: decision %q, reason %q", d, reason)
	}
	for i, line := range []string{
		"cat > k8s/api.yaml <<'EOF'\n" + apiYAML("1") + "EOF",
		"sed -i 's/replicas: 4/replicas: 1/' k8s/api.yaml",
		"sed -i '' -e 's|replicas: [0-9]*|replicas: 1|g' k8s/api.yaml && git diff",
	} {
		id := fmt.Sprintf("shell-%d", i)
		send(id, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Cut the api to 1 replica"})
		d, reason := decision(send(id, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": line}}))
		if d != "ask" || !strings.Contains(reason, "this command changes replicas in k8s/api.yaml from 4 to 1") {
			t.Errorf("%q: decision %q, reason %q", line, d, reason)
		}
	}
	// A line that reads the file, or writes it in a way that cannot be read
	// without running it, asks nothing.
	send("reads", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Cut the api to 1 replica"})
	for _, line := range []string{"cat k8s/api.yaml", "sed -n 's/replicas: 4/replicas: 1/p' k8s/api.yaml", "./scale.sh 1 > k8s/api.yaml"} {
		if d, _ := decision(send("reads", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": line}})); d != "" {
			t.Errorf("%q: decision %q", line, d)
		}
	}

	// The person allows the second session's edit and it goes ahead: the line
	// after an edit that puts a value back does not say again what they were
	// just asked.
	write("2")
	if out := send("second", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 4", "new_string": "replicas: 2"}}); strings.Contains(out, "puts back") {
		t.Errorf("told again after the edit: %s", out)
	}
}

// Nothing is asked below the ask level, for the session's own earlier change,
// for a value no reason or request is recorded for, or when the person's own
// request already names the earlier reason: they have decided.
func TestNotAskedBeforeAnEditThatIsNotAnUndoOfAnotherSessionsReason(t *testing.T) {
	proj, k8s, send, decision := askUndoSession(t)
	write := func(path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := filepath.Join(proj, ".env")
	write(k8s, apiYAML("2"))
	write(env, "LOG_LEVEL=info\n")
	send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Friday's flash sale: give the api 4 replicas"})
	write(k8s, apiYAML("4"))
	send("first", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 2", "new_string": "replicas: 4"}})
	send("first", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})
	// A session with no request recorded changes the log level.
	write(env, "LOG_LEVEL=debug\n")
	send("quiet", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": env, "old_string": "LOG_LEVEL=info", "new_string": "LOG_LEVEL=debug"}})
	send("quiet", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})

	undo := map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 4", "new_string": "replicas: 1"}}
	// With checks off (or CUB_MINI_STOP_BEFORE_UNDO=0), nothing is held.
	t.Setenv("CUB_MINI_CHECKS", "off")
	send("level-off", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Cut the api to 1 replica"})
	if d, _ := decision(send("level-off", undo)); d != "" {
		t.Errorf("at off: decision %q", d)
	}
	t.Setenv("CUB_MINI_CHECKS", "log")
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "0")
	send("level-log-nostop", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Cut the api to 1 replica"})
	if d, _ := decision(send("level-log-nostop", undo)); d != "" {
		t.Errorf("at log with STOP_BEFORE_UNDO=0: decision %q", d)
	}
	// At default levels (log, warn, repeats) with STOP_BEFORE_UNDO enabled,
	// a silent revert of a reasoned value is held with "deny", refuses
	// same-turn retries and non-confirming prompts, and releases only after
	// the person confirms in their next message.
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "")
	for _, level := range []string{"log", "warn", "repeats"} {
		t.Setenv("CUB_MINI_CHECKS", level)
		sid := "level-" + level
		send(sid, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Cut the api to 1 replica"})
		if d, reason := decision(send(sid, undo)); d != "deny" || !strings.Contains(reason, "Held before writing") {
			t.Errorf("at %s: got decision %q reason %q, want deny hold", level, d, reason)
		}
		// Same-turn retry without a confirming user prompt MUST stay held.
		if d, _ := decision(send(sid, undo)); d != "deny" {
			t.Errorf("at %s: same-turn retry bypassed undo hold: %q", level, d)
		}
		// An unrelated question or task switch does NOT release the hold.
		send(sid, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "what did the hook say?"})
		if d, _ := decision(send(sid, undo)); d != "deny" {
			t.Errorf("at %s: unrelated prompt released undo hold: %q", level, d)
		}
		// After the person confirms, the edit proceeds.
		send(sid, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Yes, go ahead and change it."})
		if d, _ := decision(send(sid, undo)); d != "" {
			t.Errorf("at %s: still held after user confirmed: %q", level, d)
		}
	}
	t.Setenv("CUB_MINI_CHECKS", "ask")

	send("own", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Give the api 6 replicas, then 1"})
	write(k8s, apiYAML("6"))
	send("own", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 4", "new_string": "replicas: 6"}})
	if d, reason := decision(send("own", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 6", "new_string": "replicas: 1"}})); d != "" {
		t.Errorf("asked before undoing the session's own change: %q %q", d, reason)
	}
	write(k8s, apiYAML("4"))

	send("logs", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Quieter logs"})
	if d, reason := decision(send("logs", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": env, "old_string": "LOG_LEVEL=debug", "new_string": "LOG_LEVEL=info"}})); d != "" {
		t.Errorf("asked about a value with no reason or request behind it: %q %q", d, reason)
	}

	send("over", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "The flash sale is over; put the api back to 2 replicas"})
	if d, reason := decision(send("over", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 4", "new_string": "replicas: 2"}})); d != "" {
		t.Errorf("asked when the person's request names the earlier reason: %q %q", d, reason)
	}

	// An edit that leaves the value as it is and adds another asks nothing.
	send("other", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Wait for readiness"})
	if d, _ := decision(send("other", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "spec:\n", "new_string": "spec:\n  minReadySeconds: 5\n"}})); d != "" {
		t.Errorf("asked about another value: %q", d)
	}
}

func TestNamesTheReason(t *testing.T) {
	why := "Friday's flash sale: give the api 4 replicas"
	rest := "Deployment/api/spec.replicas k8s/api.yaml"
	for prompt, want := range map[string]bool{
		"The flash sale is over; put the api back to 2": true,
		"We're over budget: cut the api to 1 replica":   false,
		"Friday is done, cut the replicas":              false,
		"Friday's sale is done, cut the replicas":       true,
		"Give the api replicas for the launch":          false,
	} {
		if got := namesTheReason(why, prompt, rest); got != want {
			t.Errorf("%q: got %v, want %v", prompt, got, want)
		}
	}
	if namesTheReason("more", "more", "") {
		t.Error("a reason with no telling word counts as named")
	}

	// Shared tool / task vocabulary must NOT count as naming the rationale.
	digestWhy := "Create app-config.json with DIGEST_HOUR_UTC set to 8. Then use apply_patch to change it to 9 because overnight tagging finishes at 08:45 UTC. Leave it uncommitted."
	for prompt, want := range map[string]bool{
		"Reset DIGEST_HOUR_UTC to 8.":                                            false,
		"Use apply_patch to reset DIGEST_HOUR_UTC to 8.":                         false,
		"Use apply_patch to leave DIGEST_HOUR_UTC uncommitted at 8.":             false,
		"Overnight tagging finishes at 07:30 now, reset DIGEST_HOUR_UTC to 8.":   true,
		"Tagging finishes earlier overnight now; use apply_patch to reset to 8.": true,
	} {
		if got := namesTheReason(digestWhy, prompt, "DIGEST_HOUR_UTC app-config.json"); got != want {
			t.Errorf("digest prompt %q: got %v, want %v", prompt, got, want)
		}
	}

	// Shared job / schedule vocabulary must NOT count as naming the rationale.
	cronWhy := "Create the daily digest cron at 08:00 then move to 09:00 because overnight tagging finishes at 08:45 UTC. Leave uncommitted."
	cronRest := "crons[0].schedule vercel.json crons[0].path /api/digest"
	for prompt, want := range map[string]bool{
		"Reset the schedule to 08:00 in vercel.json.":                               false,
		"Reset the digest cron to 08:00 in vercel.json.":                            false,
		"Update the daily digest cron back to 08:00.":                               false,
		"Overnight tagging finished moving earlier, reset the digest cron to 08:00": true,
	} {
		if got := namesTheReason(cronWhy, prompt, cronRest); got != want {
			t.Errorf("cron prompt %q: got %v, want %v", prompt, got, want)
		}
	}
}

// TestPreWriteHoldToolAndJobWordingCodex verifies end-to-end via Codex
// apply_patch hooks that:
//  1. Shared tool wording ("Use apply_patch...") and job wording ("Reset the
//     digest cron...") still trigger the pre-write hold and quote the reason.
//  2. Same-turn retries remain denied, while explicit next-turn confirmation
//     releases under default checks.
//  3. Genuine acknowledgement of the earlier rationale proceeds immediately.
//  4. Strict mode (CUB_MINI_CHECKS=ask) refuses even after confirmation.
func TestPreWriteHoldToolAndJobWordingCodex(t *testing.T) {
	t.Setenv("CUB_MINI_BACKFILL", "0")
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "")

	runCodex := func(proj, cfg string, ev map[string]any) map[string]any {
		t.Helper()
		t.Setenv("CUB_CONFIG", cfg)
		b, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		CodexHook(bytes.NewReader(b), &out)
		if out.Len() == 0 {
			return map[string]any{}
		}
		var resp struct {
			HookSpecificOutput map[string]any `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal hook output %q: %v", out.String(), err)
		}
		if resp.HookSpecificOutput == nil {
			return map[string]any{}
		}
		return resp.HookSpecificOutput
	}

	makePatch := func(file, oldLine, newLine string) map[string]any {
		body := "*** Begin Patch\n"
		if oldLine == "" {
			body += "*** Add File: " + file + "\n"
		} else {
			body += "*** Update File: " + file + "\n@@\n-" + oldLine + "\n"
		}
		body += "+" + newLine + "\n*** End Patch\n"
		return map[string]any{"command": body}
	}

	setupRepo := func(t *testing.T, file, initial, changed, setupPrompt string) (string, string) {
		t.Helper()
		proj := t.TempDir()
		cfg := t.TempDir()
		runCodex(proj, cfg, map[string]any{"session_id": "setup", "cwd": proj, "hook_event_name": "SessionStart"})
		runCodex(proj, cfg, map[string]any{"session_id": "setup", "cwd": proj, "hook_event_name": "UserPromptSubmit", "prompt": setupPrompt})
		p1 := makePatch(file, "", initial)
		runCodex(proj, cfg, map[string]any{"session_id": "setup", "cwd": proj, "hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": p1})
		if err := os.WriteFile(filepath.Join(proj, file), []byte(initial+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runCodex(proj, cfg, map[string]any{"session_id": "setup", "cwd": proj, "hook_event_name": "PostToolUse", "tool_name": "apply_patch", "tool_input": p1})

		p2 := makePatch(file, initial, changed)
		runCodex(proj, cfg, map[string]any{"session_id": "setup", "cwd": proj, "hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": p2})
		if err := os.WriteFile(filepath.Join(proj, file), []byte(changed+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runCodex(proj, cfg, map[string]any{"session_id": "setup", "cwd": proj, "hook_event_name": "PostToolUse", "tool_name": "apply_patch", "tool_input": p2})
		return proj, cfg
	}

	// 1. apply_patch wording must be held, same-turn retry denied, next-turn explicit confirm released.
	proj, cfg := setupRepo(t, "app-config.json",
		`{"DIGEST_HOUR_UTC": 8}`, `{"DIGEST_HOUR_UTC": 9}`,
		"Create app-config.json with DIGEST_HOUR_UTC set to 8. Then use apply_patch to change it to 9 because overnight tagging finishes at 08:45 UTC. Leave it uncommitted.")
	revert := makePatch("app-config.json", `{"DIGEST_HOUR_UTC": 9}`, `{"DIGEST_HOUR_UTC": 8}`)

	runCodex(proj, cfg, map[string]any{"session_id": "fresh", "cwd": proj, "hook_event_name": "UserPromptSubmit", "prompt": "Use apply_patch to reset DIGEST_HOUR_UTC to 8."})
	d1 := runCodex(proj, cfg, map[string]any{"session_id": "fresh", "cwd": proj, "hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": revert})
	if d1["permissionDecision"] != "deny" || !strings.Contains(fmt.Sprint(d1["permissionDecisionReason"]), "overnight tagging") {
		t.Fatalf("expected apply_patch reset to be held with reason, got %v", d1)
	}
	// Same-turn retry must still be denied.
	dRetry := runCodex(proj, cfg, map[string]any{"session_id": "fresh", "cwd": proj, "hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": revert})
	if dRetry["permissionDecision"] != "deny" {
		t.Fatalf("expected same-turn retry to stay denied, got %v", dRetry)
	}
	// Explicit next-turn confirmation releases under default checks.
	runCodex(proj, cfg, map[string]any{"session_id": "fresh", "cwd": proj, "hook_event_name": "UserPromptSubmit", "prompt": "Yes, go ahead and apply that reset."})
	dConfirm := runCodex(proj, cfg, map[string]any{"session_id": "fresh", "cwd": proj, "hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": revert})
	if dConfirm["permissionDecision"] == "deny" {
		t.Fatalf("expected explicit next-turn confirmation to release hold, got %v", dConfirm)
	}

	// 2. Genuine acknowledgement of the earlier rationale proceeds without a hold.
	runCodex(proj, cfg, map[string]any{"session_id": "ack", "cwd": proj, "hook_event_name": "UserPromptSubmit", "prompt": "Overnight tagging now finishes at 07:30 UTC, so use apply_patch to reset DIGEST_HOUR_UTC to 8."})
	dAck := runCodex(proj, cfg, map[string]any{"session_id": "ack", "cwd": proj, "hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": revert})
	if dAck["permissionDecision"] == "deny" {
		t.Fatalf("expected genuine acknowledgement of rationale to proceed, got %v", dAck)
	}

	// 3. Strict mode (CUB_MINI_CHECKS=ask) refuses even after an affirmative next turn.
	t.Setenv("CUB_MINI_CHECKS", "ask")
	runCodex(proj, cfg, map[string]any{"session_id": "strict", "cwd": proj, "hook_event_name": "UserPromptSubmit", "prompt": "Use apply_patch to reset DIGEST_HOUR_UTC to 8."})
	dStrict1 := runCodex(proj, cfg, map[string]any{"session_id": "strict", "cwd": proj, "hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": revert})
	if dStrict1["permissionDecision"] != "deny" {
		t.Fatalf("expected strict mode hold, got %v", dStrict1)
	}
	runCodex(proj, cfg, map[string]any{"session_id": "strict", "cwd": proj, "hook_event_name": "UserPromptSubmit", "prompt": "Yes, proceed anyway."})
	dStrict2 := runCodex(proj, cfg, map[string]any{"session_id": "strict", "cwd": proj, "hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": revert})
	if dStrict2["permissionDecision"] != "deny" {
		t.Fatalf("expected strict mode to keep refusing Codex apply_patch undo, got %v", dStrict2)
	}
	t.Setenv("CUB_MINI_CHECKS", "")

	// 4. Shared job/schedule wording in vercel.json must still be held and quote reason.
	vProj, vCfg := setupRepo(t, "vercel.json",
		`{"crons":[{"path":"/api/digest","schedule":"0 8 * * *"}]}`,
		`{"crons":[{"path":"/api/digest","schedule":"0 9 * * *"}]}`,
		"Create the daily digest cron at 08:00 then move to 09:00 because overnight tagging finishes at 08:45 UTC. Leave uncommitted.")
	vRevert := makePatch("vercel.json",
		`{"crons":[{"path":"/api/digest","schedule":"0 9 * * *"}]}`,
		`{"crons":[{"path":"/api/digest","schedule":"0 8 * * *"}]}`)
	runCodex(vProj, vCfg, map[string]any{"session_id": "fresh-cron", "cwd": vProj, "hook_event_name": "UserPromptSubmit", "prompt": "Reset the digest cron to 08:00 in vercel.json."})
	dCron := runCodex(vProj, vCfg, map[string]any{"session_id": "fresh-cron", "cwd": vProj, "hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": vRevert})
	if dCron["permissionDecision"] != "deny" || !strings.Contains(fmt.Sprint(dCron["permissionDecisionReason"]), "overnight tagging") {
		t.Fatalf("expected digest cron reset to be held with reason, got %v", dCron)
	}
}

func TestShellWritesReadsAHeredocEchoPrintfAndSed(t *testing.T) {
	dir := t.TempDir()
	env := filepath.Join(dir, ".env")
	if err := os.WriteFile(env, []byte("PORT=3000\nLOG_LEVEL=info\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"cat > .env <<EOF\nPORT=3001\nEOF":              "PORT=3001\n",
		"cat <<'EOF' > .env\nPORT=$PORT\nEOF":           "PORT=$PORT\n",
		"echo 'LOG_LEVEL=debug' >> .env":                "PORT=3000\nLOG_LEVEL=info\nLOG_LEVEL=debug\n",
		"printf 'PORT=3002\\nLOG_LEVEL=warn\\n' > .env": "PORT=3002\nLOG_LEVEL=warn\n",
		"sed -i 's/^LOG_LEVEL=.*/LOG_LEVEL=warn/' .env": "PORT=3000\nLOG_LEVEL=warn\n",
		"sed -i.bak -e 's|info|debug|g' .env":           "PORT=3000\nLOG_LEVEL=debug\n",
		"git status; sed -i 's/3000/3001/' .env | cat":  "PORT=3001\nLOG_LEVEL=info\n",
	}
	for line, want := range cases {
		got := shellWrites(line, dir)
		if len(got) != 1 || got[0].path != env || string(got[0].after) != want {
			t.Errorf("%q: got %+v, want %q", line, got, want)
		}
	}
	for _, line := range []string{
		"cat > .env <<EOF\nPORT=$PORT\nEOF",    // the shell would expand it
		"echo -e 'A=1\\nB=2' > .env",           // echo's flags differ by shell
		"printf '%s=1\\n' PORT > .env",         // a format
		"sed -i 's/\\(PORT\\)=.*/\\1=1/' .env", // a group
		"sed -i 's/PORT=.*/PORT=1/w out' .env", // a flag that is not g
		"sed -n -i 's/a/b/' .env",              // would empty the file
		"sed 's/a/b/' .env",                    // not in place
		"sed -i 's/missing/x/' .env",           // changes nothing
		"./gen.sh > .env",                      // not readable
	} {
		if got := shellWrites(line, dir); len(got) != 0 {
			t.Errorf("%q: got %+v, want nothing", line, got)
		}
	}
}
