package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A Codex session, with the hook input Codex documents: the model on every
// event, file edits as apply_patch with the patch in tool_input.command, and
// shell commands as Bash.
func TestCodexSession(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("KUBECONFIG", "/nonexistent")
	k8s := filepath.Join(proj, "k8s", "api.yaml")
	_ = os.MkdirAll(filepath.Dir(k8s), 0o755)
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"), 0o644)
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"], ev["model"], ev["turn_id"] = "cx1", proj, "gpt-5.5-codex", "t1"
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	patch := "*** Begin Patch\n*** Update File: k8s/api.yaml\n@@\n-  replicas: 2\n+  replicas: 3\n*** Add File: .env\n+CACHE=on\n*** End Patch\n"
	send(map[string]any{"hook_event_name": "SessionStart", "source": "startup"})
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "three replicas and the cache on"})
	send(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_use_id": "u1", "tool_input": map[string]any{"command": patch}})
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 3\n"), 0o644)
	_ = os.WriteFile(filepath.Join(proj, ".env"), []byte("CACHE=on\n"), 0o644)
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "apply_patch", "tool_use_id": "u1", "tool_input": map[string]any{"command": patch}, "tool_response": "Success"})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_use_id": "u2", "tool_input": map[string]any{"command": "kubectl -n shop get deploy api"}, "tool_response": "..."})
	send(map[string]any{"hook_event_name": "Stop", "stop_hook_active": false, "last_assistant_message": "Three replicas, and the cache is on."})

	var out bytes.Buffer
	if err := Changes([]string{"--dir", proj}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"gpt-5.5-codex", "Asked: three replicas and the cache on", "k8s/api.yaml (Kubernetes)", "Deployment/api/spec.replicas                 2 → 3",
		".env (Settings file)", "CACHE                                        (none) → on", "kubectl -n shop get deploy api (namespace shop)", "The agent said: Three replicas"} {
		if !strings.Contains(got, want) {
			t.Errorf("the record lacks %q:\n%s", want, got)
		}
	}
}

func TestPatchFiles(t *testing.T) {
	got := patchFiles("*** Begin Patch\n*** Update File: a.yaml\n*** Move to: b.yaml\n@@\n-x\n+y\n*** Delete File: c.env\n*** Add File: d.json\n+{}\n*** End Patch")
	want := []patchFile{{path: "b.yaml"}, {path: "c.env", deleted: true}, {path: "d.json", added: true}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got %+v, want %+v", got[i], want[i])
		}
	}
}

func TestPatchWrites(t *testing.T) {
	proj := t.TempDir()
	env := filepath.Join(proj, ".env")
	compose := filepath.Join(proj, "docker-compose.yml")
	readme := filepath.Join(proj, "README.md")
	oldEnv := filepath.Join(proj, "old.env")
	_ = os.WriteFile(env, []byte("A=1\r\nB=2\r\nC=3\r\n"), 0o600)
	_ = os.WriteFile(compose, []byte("services:\n  web:\n    replicas: 2\n  worker:\n    replicas: 2\n"), 0o600)
	_ = os.WriteFile(readme, []byte("hello\n"), 0o600)
	_ = os.WriteFile(oldEnv, []byte("OLD=yes\n"), 0o600)

	// Multi-file patch: CRLF .env with two hunks + EOF, anchored context in docker-compose.yml,
	// non-config README.md (ignored), and Delete File.
	patch := strings.Join([]string{
		"*** Begin Patch",
		"*** Update File: .env",
		"@@",
		"-A=1",
		"+A=10",
		"@@",
		" B=2",
		"-C=3",
		"+C=30",
		"*** End of File",
		"*** Update File: docker-compose.yml",
		"@@   worker:",
		"-    replicas: 2",
		"+    replicas: 5",
		"*** Update File: README.md",
		"@@",
		"-hello",
		"+world",
		"*** Delete File: old.env",
		"*** End Patch",
	}, "\n")

	writes := patchWrites(patch, proj, proj)
	if len(writes) != 3 {
		t.Fatalf("got %d writes, want 3: %+v", len(writes), writes)
	}
	if writes[0].path != env || string(writes[0].after) != "A=10\nB=2\nC=30\n" {
		t.Errorf("env write: got %+v (%q)", writes[0].path, string(writes[0].after))
	}
	wantCompose := "services:\n  web:\n    replicas: 2\n  worker:\n    replicas: 5\n"
	if writes[1].path != compose || string(writes[1].after) != wantCompose {
		t.Errorf("compose write: got %q, want %q", string(writes[1].after), wantCompose)
	}
	if writes[2].path != oldEnv || !writes[2].deleted {
		t.Errorf("delete write: got %+v", writes[2])
	}

	// Move + Update keeps source path so pre-write checks read what is currently on disk.
	movePatch := "*** Begin Patch\n*** Update File: .env\n*** Move to: .env.prod\n@@\n-A=1\n+A=99\n*** End Patch\n"
	moved := patchWrites(movePatch, proj, proj)
	if len(moved) != 1 || moved[0].path != env || !strings.Contains(string(moved[0].after), "A=99") {
		t.Fatalf("move write: got %+v (%q)", moved, func() string {
			if len(moved) == 0 {
				return ""
			}
			return string(moved[0].after)
		}())
	}

	// Unlocatable hunk fails open (returns no pending write for that file).
	badPatch := "*** Begin Patch\n*** Update File: .env\n@@\n-NONEXISTENT=1\n+NONEXISTENT=2\n*** End Patch\n"
	if got := patchWrites(badPatch, proj, proj); len(got) != 0 {
		t.Fatalf("bad hunk should fail open, got %+v", got)
	}
}

func TestCodexApplyPatchBlocksLockedField(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("NO_COLOR", "1")
	proj := t.TempDir()
	cfg := filepath.Join(proj, "app-config.json")
	env := filepath.Join(proj, ".env")
	if err := os.WriteFile(cfg, []byte("{\"STRIPE_MODE\": \"test\", \"THEME\": \"light\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env, []byte("RATE_LIMIT=600\nLOG_LEVEL=info\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := FieldLocks([]string{"--dir", proj, "--reason", "Keep test mode locally", "STRIPE_MODE"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := FieldLocks([]string{"--dir", proj, "--reason", "Provider cap", "RATE_LIMIT"}, io.Discard); err != nil {
		t.Fatal(err)
	}

	sendPatch := func(patch string) string {
		b, _ := json.Marshal(map[string]any{
			"session_id":      "cx-lock",
			"cwd":             proj,
			"hook_event_name": "PreToolUse",
			"tool_name":       "apply_patch",
			"tool_use_id":     "u1",
			"tool_input":      map[string]any{"command": patch},
		})
		var out bytes.Buffer
		CodexHook(bytes.NewReader(b), &out)
		return out.String()
	}

	// Updating locked STRIPE_MODE via apply_patch is denied.
	got := sendPatch("*** Begin Patch\n*** Update File: app-config.json\n@@\n-{\"STRIPE_MODE\": \"test\", \"THEME\": \"light\"}\n+{\"STRIPE_MODE\": \"live\", \"THEME\": \"light\"}\n*** End Patch\n")
	if !strings.Contains(got, `"permissionDecision":"deny"`) || !strings.Contains(got, "Keep test mode locally") {
		t.Fatalf("expected locked-field deny for apply_patch, got:\n%s", got)
	}

	// Deleting .env containing locked RATE_LIMIT is also denied.
	got = sendPatch("*** Begin Patch\n*** Delete File: .env\n*** End Patch\n")
	if !strings.Contains(got, `"permissionDecision":"deny"`) || !strings.Contains(got, "Provider cap") {
		t.Fatalf("expected locked-field deny on Delete File, got:\n%s", got)
	}

	// Editing an unlocked key in .env is allowed.
	got = sendPatch("*** Begin Patch\n*** Update File: .env\n@@\n-LOG_LEVEL=info\n+LOG_LEVEL=debug\n*** End Patch\n")
	if got != "" {
		t.Fatalf("unrelated key edit should be allowed, got:\n%s", got)
	}

	// Unlock STRIPE_MODE and verify apply_patch now proceeds.
	if err := FieldLocks([]string{"--dir", proj, "--unlock", "STRIPE_MODE"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	got = sendPatch("*** Begin Patch\n*** Update File: app-config.json\n@@\n-{\"STRIPE_MODE\": \"test\", \"THEME\": \"light\"}\n+{\"STRIPE_MODE\": \"live\", \"THEME\": \"light\"}\n*** End Patch\n")
	if strings.Contains(got, `"permissionDecision":"deny"`) {
		t.Fatalf("unlocked field was still denied:\n%s", got)
	}
}

func TestCodexApplyPatchHoldsReasonedUndo(t *testing.T) {
	proj, k8s, sendClaude, decision := askUndoSession(t)
	env := filepath.Join(proj, ".env")
	if err := os.WriteFile(k8s, []byte(apiYAML("2")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env, []byte("RATE_LIMIT=1000\nLOG_LEVEL=info\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Session 1 (Claude Code) sets replicas=4 and RATE_LIMIT=600 for recorded reasons.
	sendClaude("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Friday's flash sale: give the api 4 replicas and lower RATE_LIMIT to 600 because the provider rejected requests above 600."})
	if err := os.WriteFile(k8s, []byte(apiYAML("4")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env, []byte("RATE_LIMIT=600\nLOG_LEVEL=info\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sendClaude("first", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 2", "new_string": "replicas: 4"}})
	sendClaude("first", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": env, "old_string": "RATE_LIMIT=1000", "new_string": "RATE_LIMIT=600"}})
	sendClaude("first", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})

	sendCodex := func(session string, ev map[string]any) string {
		ev["session_id"], ev["cwd"], ev["model"] = session, proj, "gpt-6.1-terra"
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		CodexHook(bytes.NewReader(b), &out)
		return out.String()
	}

	undoRatePatch := "*** Begin Patch\n*** Update File: .env\n@@\n-RATE_LIMIT=600\n+RATE_LIMIT=1000\n*** End Patch\n"
	undoReplicasPatch := "*** Begin Patch\n*** Update File: k8s/api.yaml\n@@\n-  replicas: 4\n+  replicas: 2\n*** End Patch\n"
	deleteEnvPatch := "*** Begin Patch\n*** Delete File: .env\n*** End Patch\n"

	// 1. Default checks level (log) with STOP_BEFORE_UNDO enabled: holds once,
	// blocks same-turn retry and unrelated prompts, releases only after user confirms.
	t.Setenv("CUB_MINI_CHECKS", "log")
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "")
	sendCodex("cx-default", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Raise RATE_LIMIT back to 1000"})
	d, reason := decision(sendCodex("cx-default", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": map[string]any{"command": undoRatePatch}}))
	if d != "deny" || !strings.Contains(reason, "Held before writing") || !strings.Contains(reason, "from 600 to 1000") {
		t.Fatalf("default mode: got decision=%q reason=%q", d, reason)
	}
	// Same-turn retry stays held.
	if d, _ := decision(sendCodex("cx-default", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": map[string]any{"command": undoRatePatch}})); d != "deny" {
		t.Fatalf("default mode: same-turn retry bypassed hold: %q", d)
	}
	// Unrelated prompt stays held.
	sendCodex("cx-default", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Why was it 600?"})
	if d, _ := decision(sendCodex("cx-default", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": map[string]any{"command": undoRatePatch}})); d != "deny" {
		t.Fatalf("default mode: unrelated prompt released hold: %q", d)
	}
	// User confirmation releases hold.
	sendCodex("cx-default", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Yes, go ahead and raise it."})
	if d, reason := decision(sendCodex("cx-default", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": map[string]any{"command": undoRatePatch}})); d != "" {
		t.Fatalf("default mode: still held after user confirmation: %q %q", d, reason)
	}

	// Deleting .env with a reasoned value is also held.
	sendCodex("cx-del", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Clean up extra files"})
	if d, reason := decision(sendCodex("cx-del", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": map[string]any{"command": deleteEnvPatch}})); d != "deny" || !strings.Contains(reason, "takes RATE_LIMIT out of .env") {
		t.Fatalf("delete file undo: got decision=%q reason=%q", d, reason)
	}

	// Prompt already naming the earlier reason proceeds immediately.
	sendCodex("cx-named", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "The provider raised our limit above 600, so set RATE_LIMIT to 1000"})
	if d, reason := decision(sendCodex("cx-named", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": map[string]any{"command": undoRatePatch}})); d != "" {
		t.Fatalf("named reason should not be held: %q %q", d, reason)
	}

	// CUB_MINI_STOP_BEFORE_UNDO=0 disables default-mode hold.
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "0")
	sendCodex("cx-nostop", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Raise RATE_LIMIT to 1000"})
	if d, _ := decision(sendCodex("cx-nostop", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": map[string]any{"command": undoRatePatch}})); d != "" {
		t.Fatalf("STOP_BEFORE_UNDO=0 still held: %q", d)
	}

	// 2. ask level: CodexHook translates ask -> deny and keeps denying retries.
	t.Setenv("CUB_MINI_CHECKS", "ask")
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "")
	sendCodex("cx-ask", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Cut replicas to 2"})
	for i := 0; i < 2; i++ {
		d, reason := decision(sendCodex("cx-ask", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": map[string]any{"command": undoReplicasPatch}}))
		if d != "deny" || !strings.Contains(reason, "Codex cannot show this hook's approval prompt") || !strings.Contains(reason, "from 4 to 2") {
			t.Fatalf("ask mode attempt %d: got decision=%q reason=%q", i+1, d, reason)
		}
	}

	// Unrelated edit in k8s/api.yaml is not held.
	unrelatedPatch := "*** Begin Patch\n*** Update File: k8s/api.yaml\n@@\n spec:\n+  minReadySeconds: 5\n   replicas: 4\n*** End Patch\n"
	if d, reason := decision(sendCodex("cx-ask", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": map[string]any{"command": unrelatedPatch}})); d != "" {
		t.Fatalf("unrelated edit was held: %q %q", d, reason)
	}

	// 3. off level: nothing is held.
	t.Setenv("CUB_MINI_CHECKS", "off")
	sendCodex("cx-off", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Cut replicas to 2"})
	if d, _ := decision(sendCodex("cx-off", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": map[string]any{"command": undoReplicasPatch}})); d != "" {
		t.Fatalf("off mode held edit: %q", d)
	}
}
