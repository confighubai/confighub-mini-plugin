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

func TestAntigravityHookRecordsEditAndBlocksSilentUndo(t *testing.T) {
	t.Setenv("CUB_MINI_CHANGES_DIR", t.TempDir())
	t.Setenv("CUB_MINI_EARLIER_SESSIONS", "0")
	t.Setenv("CUB_MINI_TIPS", "0")

	proj := t.TempDir()
	envFile := filepath.Join(proj, ".env")
	if err := os.WriteFile(envFile, []byte("CACHE=false\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	call := func(payload map[string]any) map[string]any {
		t.Helper()
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		AntigravityHook(bytes.NewReader(b), &out)
		var resp map[string]any
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("invalid JSON from AntigravityHook: %v\nraw: %s", err, out.String())
		}
		return resp
	}

	// Session 1 (Worker A): user asks to enable CACHE for flash sale.
	call(map[string]any{
		"conversationId": "agy-worker-1",
		"cwd":            proj,
		"modelName":      "gemini-3-pro",
		"lastUserInput":  "Enable CACHE=true for Saturday flash sale",
		"hookEventName":  "PreInvocation",
	})

	// Worker A PreToolUse write_file -> allowed, snapshots before state.
	pre1 := call(map[string]any{
		"conversationId": "agy-worker-1",
		"cwd":            proj,
		"hookEventName":  "PreToolUse",
		"toolCall": map[string]any{
			"id":   "t1",
			"name": "write_file",
			"args": map[string]any{"Path": envFile, "Content": "CACHE=true\n"},
		},
	})
	if pre1["decision"] != "allow" {
		t.Fatalf("Worker A initial write should be allowed, got: %v", pre1)
	}

	// Perform the write and fire PostToolUse.
	if err := os.WriteFile(envFile, []byte("CACHE=true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	post1 := call(map[string]any{
		"conversationId": "agy-worker-1",
		"cwd":            proj,
		"hookEventName":  "PostToolUse",
		"toolCall": map[string]any{
			"id":   "t1",
			"name": "write_file",
			"args": map[string]any{"Path": envFile, "Content": "CACHE=true\n"},
		},
	})
	if _, hasOverwrite := post1["overwriteResult"]; hasOverwrite {
		t.Fatalf("PostToolUse must not overwrite tool result, got: %v", post1)
	}

	// Session 2 (Worker B): attempts to silently revert CACHE back to false via edit_file!
	call(map[string]any{
		"conversationId": "agy-worker-2",
		"cwd":            proj,
		"lastUserInput":  "Clean up non-default flags in .env",
		"hookEventName":  "PreInvocation",
	})
	pre2 := call(map[string]any{
		"conversationId": "agy-worker-2",
		"cwd":            proj,
		"hookEventName":  "PreToolUse",
		"toolCall": map[string]any{
			"id":   "t2",
			"name": "edit_file",
			"args": map[string]any{
				"Path":        envFile,
				"Target":      "CACHE=true",
				"Replacement": "CACHE=false",
			},
		},
	})
	if pre2["decision"] != "deny" {
		t.Fatalf("Worker B silent undo should be held (decision=deny), got: %v", pre2)
	}
	reason, _ := pre2["reason"].(string)
	if !strings.Contains(reason, "Saturday flash sale") {
		t.Fatalf("Worker B hold reason should quote Worker A's prompt, got: %q", reason)
	}

	// Stop event returns clean JSON without blocking exit.
	stopResp := call(map[string]any{
		"conversationId": "agy-worker-2",
		"cwd":            proj,
		"hookEventName":  "Stop",
	})
	if stopResp["decision"] == "continue" {
		t.Fatalf("Stop hook must not trap Antigravity loop, got: %v", stopResp)
	}
}

func TestAntigravityHookHaltFileDeniesPreToolUse(t *testing.T) {
	haltPath := filepath.Join(t.TempDir(), "halt")
	if err := os.WriteFile(haltPath, []byte("halted\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_MINI_HALT_FILE", haltPath)

	payload, _ := json.Marshal(map[string]any{
		"conversationId": "agy-halted",
		"cwd":            t.TempDir(),
		"hookEventName":  "PreToolUse",
		"toolCall": map[string]any{
			"id":   "t1",
			"name": "run_command",
			"args": map[string]any{"CommandLine": "echo hi"},
		},
	})
	var out bytes.Buffer
	AntigravityHook(bytes.NewReader(payload), &out)
	var resp map[string]any
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v (%s)", err, out.String())
	}
	if resp["decision"] != "deny" {
		t.Fatalf("halt file should deny PreToolUse, got: %v", resp)
	}
	reason, _ := resp["reason"].(string)
	if !strings.Contains(reason, "halt") {
		t.Fatalf("halt reason should explain halt file, got: %q", reason)
	}
}

func TestAntigravityHookMultiEditAndCrossWorktreeSwarm(t *testing.T) {
	t.Setenv("CUB_MINI_CHANGES_DIR", t.TempDir())
	t.Setenv("CUB_MINI_EARLIER_SESSIONS", "0")
	t.Setenv("CUB_MINI_TIPS", "0")

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}

	root := t.TempDir()
	mainDir := filepath.Join(root, "main")
	if err := os.MkdirAll(mainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit(mainDir, "init", "-b", "main")
	envMain := filepath.Join(mainDir, ".env")
	if err := os.WriteFile(envMain, []byte("CACHE=false\nREPLICAS=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(mainDir, "add", ".env")
	runGit(mainDir, "commit", "-m", "initial")

	wt2 := filepath.Join(root, "worker-2")
	runGit(mainDir, "worktree", "add", "-b", "worker-2-branch", wt2)

	call := func(payload map[string]any) map[string]any {
		t.Helper()
		b, _ := json.Marshal(payload)
		var out bytes.Buffer
		AntigravityHook(bytes.NewReader(b), &out)
		var resp map[string]any
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("invalid JSON: %v\nraw: %s", err, out.String())
		}
		return resp
	}

	// Worker 1 in main worktree sets CACHE=true and REPLICAS=3 via edit_file Edits[].
	call(map[string]any{
		"conversationId": "agy-wt-1",
		"workspacePaths": []string{mainDir},
		"lastUserInput":  "Scale up for Black Friday traffic spike",
		"hookEventName":  "PreInvocation",
	})
	editsArg := []map[string]any{
		{"Target": "CACHE=false", "Replacement": "CACHE=true"},
		{"Target": "REPLICAS=1", "Replacement": "REPLICAS=3"},
	}
	call(map[string]any{
		"conversationId": "agy-wt-1",
		"cwd":            mainDir,
		"hookEventName":  "PreToolUse",
		"toolCall": map[string]any{
			"id":   "e1",
			"name": "edit_file",
			"args": map[string]any{"Path": envMain, "Edits": editsArg},
		},
	})
	if err := os.WriteFile(envMain, []byte("CACHE=true\nREPLICAS=3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	call(map[string]any{
		"conversationId": "agy-wt-1",
		"cwd":            mainDir,
		"hookEventName":  "PostToolUse",
		"toolCall": map[string]any{
			"id":   "e1",
			"name": "edit_file",
			"args": map[string]any{"Path": envMain, "Edits": editsArg},
		},
	})

	// Worker 2 in sibling git worktree has synced .env and tries to revert REPLICAS via multi_replace_file_content.
	envWT2 := filepath.Join(wt2, ".env")
	if err := os.WriteFile(envWT2, []byte("CACHE=true\nREPLICAS=3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	call(map[string]any{
		"conversationId": "agy-wt-2",
		"cwd":            wt2,
		"lastUserInput":  "Tidy up environment defaults",
		"hookEventName":  "PreInvocation",
	})
	pre2 := call(map[string]any{
		"conversationId": "agy-wt-2",
		"cwd":            wt2,
		"hookEventName":  "PreToolUse",
		"toolCall": map[string]any{
			"id":   "e2",
			"name": "multi_replace_file_content",
			"args": map[string]any{
				"TargetFile": envWT2,
				"ReplacementChunks": []map[string]any{
					{"TargetContent": "REPLICAS=3", "ReplacementContent": "REPLICAS=1"},
				},
			},
		},
	})
	if pre2["decision"] != "deny" {
		t.Fatalf("Worker 2 cross-worktree silent undo should be denied, got: %v", pre2)
	}
	reason, _ := pre2["reason"].(string)
	if !strings.Contains(reason, "Black Friday traffic spike") {
		t.Fatalf("hold reason should cite Worker 1's cross-worktree reason, got: %q", reason)
	}
}

func TestAntigravityHookFailsOpenOnMalformedInput(t *testing.T) {
	for _, tc := range []string{"", "not json", `{"hookEventName":"UnknownEvent"}`} {
		var out bytes.Buffer
		AntigravityHook(strings.NewReader(tc), &out)
		var resp map[string]any
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("input %q produced invalid JSON: %v (%s)", tc, err, out.String())
		}
	}
}

func TestAntigravityHookSuppressesClaudeDotenvHintAndDedupesPreInvocation(t *testing.T) {
	t.Setenv("CUB_MINI_CHANGES_DIR", t.TempDir())
	t.Setenv("CUB_MINI_EARLIER_SESSIONS", "0")
	t.Setenv("CUB_MINI_TIPS", "0")

	proj := t.TempDir()
	payload, _ := json.Marshal(map[string]any{
		"conversationId": "agy-dedupe-1",
		"cwd":            proj,
		"lastUserInput":  "Update the copy about .env files on the homepage",
		"hookEventName":  "PreInvocation",
	})

	for i := 0; i < 3; i++ {
		var out bytes.Buffer
		AntigravityHook(bytes.NewReader(payload), &out)
		if strings.Contains(out.String(), "Claude's file tools") {
			t.Fatalf("Antigravity PreInvocation must not inject Claude-specific dotenv hint, got: %s", out.String())
		}
	}

	s := session0(Project(proj), "agy-dedupe-1")
	prompts := 0
	for _, en := range s.entries() {
		if en.What == "prompt" {
			prompts++
		}
	}
	if prompts != 1 {
		t.Fatalf("expected 1 deduplicated prompt entry across 3 mid-turn PreInvocation calls, got %d", prompts)
	}
}
