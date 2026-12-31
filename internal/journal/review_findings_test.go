package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// F1: Live Python / Perl / script writes to an UNLOCKED recorded .env file must
// be held once before running (just like native Edit/apply_patch), while
// read-only Python inspection stays allowed and confirmed next-turn edits pass.
func TestF1PythonWriteToRecordedEnvIsHeldAndReadOnlyAllowed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, "j"))

	repo := t.TempDir()
	if out, err := exec.Command("git", "-C", repo, "init", "-q", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	envPath := filepath.Join(repo, ".env")
	if err := os.WriteFile(envPath, []byte("LATE_ORDER_HOURS=24\nMAX_RETRIES=3\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Session 1: sets LATE_ORDER_HOURS=48 with a recorded reason (unlocked).
	prompt1, _ := json.Marshal(map[string]any{
		"session_id":      "sess-1",
		"cwd":             repo,
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Raise LATE_ORDER_HOURS from 24 to 48 because Monday carrier scans lag",
	})
	var discard bytes.Buffer
	CodexHook(bytes.NewReader(prompt1), &discard)
	pre1, _ := json.Marshal(map[string]any{
		"session_id":      "sess-1",
		"cwd":             repo,
		"hook_event_name": "PreToolUse",
		"tool_use_id":     "t1",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": "python3 -c 'open(\".env\",\"w\").write(\"LATE_ORDER_HOURS=48\\nMAX_RETRIES=3\\n\")'"},
	})
	CodexHook(bytes.NewReader(pre1), &discard)
	if err := os.WriteFile(envPath, []byte("LATE_ORDER_HOURS=48\nMAX_RETRIES=3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	post1, _ := json.Marshal(map[string]any{
		"session_id":      "sess-1",
		"cwd":             repo,
		"hook_event_name": "PostToolUse",
		"tool_use_id":     "t1",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": "python3 -c 'open(\".env\",\"w\").write(\"LATE_ORDER_HOURS=48\\nMAX_RETRIES=3\\n\")'"},
	})
	CodexHook(bytes.NewReader(post1), &discard)
	if hist := RecordHistory(repo); len(hist) == 0 {
		t.Fatalf("expected session 1 edit to be recorded before testing session 2 hold")
	}

	// Session 2 (fresh chat): read-only Python reading .env MUST be allowed.
	prompt2, _ := json.Marshal(map[string]any{
		"session_id":      "sess-2",
		"cwd":             repo,
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Reset LATE_ORDER_HOURS to 24",
	})
	CodexHook(bytes.NewReader(prompt2), &discard)

	readOnlyPayload, _ := json.Marshal(map[string]any{
		"session_id":      "sess-2",
		"cwd":             repo,
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": `python3 -c 'print(open(".env").read())'`},
	})
	var roOut bytes.Buffer
	CodexHook(bytes.NewReader(readOnlyPayload), &roOut)
	if strings.Contains(roOut.String(), `"deny"`) {
		t.Fatalf("expected read-only python command to pass, got:\n%s", roOut.String())
	}

	// Session 2: Unrelated Python append to .env (does not touch LATE_ORDER_HOURS / 48) stays allowed.
	unrelatedPayload, _ := json.Marshal(map[string]any{
		"session_id":      "sess-2",
		"cwd":             repo,
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input": map[string]any{
			"command": `python3 -c 'open(".env","a").write("OTHER_KEY=hello\n")'`,
		},
	})
	var unrelOut bytes.Buffer
	CodexHook(bytes.NewReader(unrelatedPayload), &unrelOut)
	if strings.Contains(unrelOut.String(), `"deny"`) {
		t.Fatalf("expected unrelated python append to pass, got:\n%s", unrelOut.String())
	}

	// Session 2: Python write to .env MUST be held pre-write quoting the carrier-scan reason!
	pyWritePayload, _ := json.Marshal(map[string]any{
		"session_id":      "sess-2",
		"cwd":             repo,
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input": map[string]any{
			"command": `python3 -c 'from pathlib import Path; p = Path(".env"); p.write_text(p.read_text().replace("48", "24"))'`,
		},
	})
	var pyOut bytes.Buffer
	CodexHook(bytes.NewReader(pyWritePayload), &pyOut)
	if !strings.Contains(pyOut.String(), `"deny"`) || !strings.Contains(pyOut.String(), "Monday carrier scans lag") {
		t.Fatalf("expected Python write to recorded .env to be held with prior reason, got:\n%s", pyOut.String())
	}

	// Session 2 after user confirms in their next message -> proceeds cleanly!
	confirmPrompt, _ := json.Marshal(map[string]any{
		"session_id":      "sess-2",
		"cwd":             repo,
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Yes, go ahead and reset it anyway",
	})
	CodexHook(bytes.NewReader(confirmPrompt), &discard)
	var pyAfterConfirm bytes.Buffer
	CodexHook(bytes.NewReader(pyWritePayload), &pyAfterConfirm)
	if strings.Contains(pyAfterConfirm.String(), `"deny"`) {
		t.Fatalf("expected confirmed next-turn Python write to proceed, got:\n%s", pyAfterConfirm.String())
	}
}

// F3: Distinguish Codex hooks installed-but-unapproved vs. trusted/active on
// both `cub agent card` and `cub agent status --json`.
func TestF3CodexInstalledPendingApprovalUntilHookFires(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("AGY_PLUGINS_DIR", filepath.Join(home, ".gemini", "config", "plugins"))
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, ".confighub", "agent-changes"))
	t.Setenv("NO_COLOR", "1")

	repo := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hooksJSON := `{"hooks":{"PreToolUse":[{"matcher":"^(Bash|apply_patch)$","hooks":[{"type":"command","command":"\"/tmp/confighub/bin/confighub\" mini hook --codex || true"}]}]}}`
	if err := os.WriteFile(filepath.Join(codexDir, "hooks.json"), []byte(hooksJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	// Before any Codex hook fires: card must NOT claim green "● ConfigHub ON".
	var cardBefore bytes.Buffer
	if err := StatusCard([]string{"--dir", repo}, &cardBefore); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cardBefore.String(), "● ConfigHub ON") || !strings.Contains(cardBefore.String(), "approval pending") {
		t.Fatalf("expected unapproved Codex card to report approval pending (not ConfigHub ON), got:\n%s", cardBefore.String())
	}

	var statusBefore bytes.Buffer
	if err := AgentStatus([]string{"--dir", repo, "--json"}, &statusBefore); err != nil {
		t.Fatal(err)
	}
	var repBefore agentStatusReport
	if err := json.Unmarshal(statusBefore.Bytes(), &repBefore); err != nil {
		t.Fatal(err)
	}
	if repBefore.Active || repBefore.HooksState != "installed_pending_approval" || repBefore.CodexHooksVerified == nil || *repBefore.CodexHooksVerified {
		t.Fatalf("expected installed_pending_approval before first Codex hook, got %+v", repBefore)
	}

	// Simulate first trusted Codex SessionStart hook firing.
	startPayload, _ := json.Marshal(map[string]any{
		"session_id":      "codex-live-1",
		"cwd":             repo,
		"hook_event_name": "SessionStart",
	})
	var discard bytes.Buffer
	CodexHook(bytes.NewReader(startPayload), &discard)

	// After first Codex hook fires: card & status both report active/verified!
	var cardAfter bytes.Buffer
	if err := StatusCard([]string{"--dir", repo}, &cardAfter); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cardAfter.String(), "● ConfigHub ON") || strings.Contains(cardAfter.String(), "approval pending") {
		t.Fatalf("expected verified Codex card to report ConfigHub ON, got:\n%s", cardAfter.String())
	}

	var statusAfter bytes.Buffer
	if err := AgentStatus([]string{"--dir", repo, "--json"}, &statusAfter); err != nil {
		t.Fatal(err)
	}
	var repAfter agentStatusReport
	if err := json.Unmarshal(statusAfter.Bytes(), &repAfter); err != nil {
		t.Fatal(err)
	}
	if !repAfter.Active || repAfter.HooksState != "active" || repAfter.CodexHooksVerified == nil || !*repAfter.CodexHooksVerified {
		t.Fatalf("expected active & codex_hooks_verified=true after first Codex hook, got %+v", repAfter)
	}
}

// F7: ~/.confighub/halt stops Codex CLI PreToolUse (Bash and apply_patch), even
// when CUB_MINI_RECORD=0.
func TestF7HaltStopsCodexPreToolUseEvenWhenRecordingDisabled(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, ".confighub", "agent-changes"))
	t.Setenv("CUB_MINI_RECORD", "0")
	haltPath := filepath.Join(home, ".confighub", "halt")
	t.Setenv("CUB_MINI_HALT_FILE", haltPath)
	if err := os.MkdirAll(filepath.Dir(haltPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(haltPath, []byte("2026-12-31T00:00:00Z\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	repo := t.TempDir()
	for _, tool := range []string{"apply_patch", "Bash"} {
		payload, _ := json.Marshal(map[string]any{
			"session_id":      "codex-halt-1",
			"cwd":             repo,
			"hook_event_name": "PreToolUse",
			"tool_name":       tool,
			"tool_input":      map[string]any{"command": "echo test"},
		})
		var out bytes.Buffer
		CodexHook(bytes.NewReader(payload), &out)
		got := out.String()
		if !strings.Contains(got, `"deny"`) || !strings.Contains(got, `"continue":false`) || !strings.Contains(got, "Stopped by the person") {
			t.Fatalf("expected Codex %s PreToolUse to be halted, got:\n%s", tool, got)
		}
	}
}
