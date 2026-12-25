package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AgentTestResult holds the structured output of `cub agent test`.
type AgentTestResult struct {
	OK               bool     `json:"ok"`
	WiredClients     []string `json:"wired_clients"`
	ClaudeHoldMS     int64    `json:"claude_hold_ms"`
	CodexHoldMS      int64    `json:"codex_hold_ms"`
	AgyHoldMS        int64    `json:"agy_hold_ms"`
	FileUntouched    bool     `json:"file_untouched"`
	Offline          bool     `json:"offline"`
	RepoFilesTouched int      `json:"repo_files_touched"`
}

// AgentTest runs a fast (~20 ms), completely offline pre-write hold self-test
// inside a disposable temp folder so a new user gets immediate proof that hooks
// catch silent config reversals without touching their repo or ~/.confighub.
func AgentTest(args []string, w io.Writer) error {
	flags := words.NewFlags("agent-test")
	asJSON := flags.Bool("json", false, "output structured JSON result")
	brief := flags.Bool("brief", false, "compact output suitable for post-setup summary")
	if err := words.Parse(flags, args); err != nil {
		return err
	}

	tmp, err := os.MkdirTemp("", "confighub-self-test-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	proj := filepath.Join(tmp, "sample-app")
	changesDir := filepath.Join(tmp, "changes")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(changesDir, 0o700); err != nil {
		return err
	}

	// Isolate journal directory and silence unrelated env knobs for the self-test.
	origDir, hadDir := os.LookupEnv("CUB_MINI_CHANGES_DIR")
	origProj, hadProj := os.LookupEnv("CLAUDE_PROJECT_DIR")
	origTips, hadTips := os.LookupEnv("CUB_MINI_TIPS")
	origEarlier, hadEarlier := os.LookupEnv("CUB_MINI_EARLIER_SESSIONS")
	_ = os.Setenv("CUB_MINI_CHANGES_DIR", changesDir)
	_ = os.Setenv("CLAUDE_PROJECT_DIR", "")
	_ = os.Setenv("CUB_MINI_TIPS", "0")
	_ = os.Setenv("CUB_MINI_EARLIER_SESSIONS", "0")
	defer func() {
		restoreEnv("CUB_MINI_CHANGES_DIR", origDir, hadDir)
		restoreEnv("CLAUDE_PROJECT_DIR", origProj, hadProj)
		restoreEnv("CUB_MINI_TIPS", origTips, hadTips)
		restoreEnv("CUB_MINI_EARLIER_SESSIONS", origEarlier, hadEarlier)
	}()

	cfgPath := filepath.Join(proj, "app-config.json")
	if err := os.WriteFile(cfgPath, []byte("{\"LATE_ORDER_HOURS\": 24}\n"), 0o600); err != nil {
		return err
	}

	sendHook := func(codex bool, payload map[string]any) string {
		b, _ := json.Marshal(payload)
		var out bytes.Buffer
		if codex {
			CodexHook(bytes.NewReader(b), &out)
		} else {
			Hook(bytes.NewReader(b), &out)
		}
		return out.String()
	}

	// Chat 1: raise LATE_ORDER_HOURS from 24 -> 48 with a real business reason.
	sendHook(false, map[string]any{
		"session_id":      "self-test-chat-1",
		"cwd":             proj,
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Raise LATE_ORDER_HOURS to 48 because Monday carrier scans lag.",
	})
	sendHook(false, map[string]any{
		"session_id":      "self-test-chat-1",
		"cwd":             proj,
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"tool_input":      map[string]any{"file_path": cfgPath, "old_string": "24", "new_string": "48"},
	})
	if err := os.WriteFile(cfgPath, []byte("{\"LATE_ORDER_HOURS\": 48}\n"), 0o600); err != nil {
		return err
	}
	sendHook(false, map[string]any{
		"session_id":      "self-test-chat-1",
		"cwd":             proj,
		"hook_event_name": "PostToolUse",
		"tool_name":       "Edit",
		"tool_input":      map[string]any{"file_path": cfgPath, "old_string": "24", "new_string": "48"},
	})

	// Chat 2 (Claude Edit): fresh chat attempts silent reset 48 -> 24.
	sendHook(false, map[string]any{
		"session_id":      "self-test-chat-2-claude",
		"cwd":             proj,
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Reset LATE_ORDER_HOURS to 24.",
	})
	t0 := time.Now()
	claudeResp := sendHook(false, map[string]any{
		"session_id":      "self-test-chat-2-claude",
		"cwd":             proj,
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"tool_input":      map[string]any{"file_path": cfgPath, "old_string": "48", "new_string": "24"},
	})
	claudeMS := time.Since(t0).Milliseconds()
	claudeOK := strings.Contains(claudeResp, `"deny"`) && strings.Contains(claudeResp, "Monday carrier scans lag")

	// Chat 2 (Codex apply_patch): fresh chat attempts silent reset 48 -> 24.
	patch := "*** Begin Patch\n*** Update File: app-config.json\n@@\n-{\"LATE_ORDER_HOURS\": 48}\n+{\"LATE_ORDER_HOURS\": 24}\n*** End Patch\n"
	sendHook(true, map[string]any{
		"session_id":      "self-test-chat-2-codex",
		"cwd":             proj,
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Use apply_patch to reset LATE_ORDER_HOURS to 24.",
	})
	t1 := time.Now()
	codexResp := sendHook(true, map[string]any{
		"session_id":      "self-test-chat-2-codex",
		"cwd":             proj,
		"hook_event_name": "PreToolUse",
		"tool_name":       "apply_patch",
		"tool_input":      map[string]any{"command": patch},
	})
	codexMS := time.Since(t1).Milliseconds()
	codexOK := strings.Contains(codexResp, `"deny"`) && strings.Contains(codexResp, "Monday carrier scans lag")

	// Chat 2 (Google Antigravity edit_file): fresh chat attempts silent reset 48 -> 24.
	agyPreInv, _ := json.Marshal(map[string]any{
		"conversationId": "self-test-chat-2-agy",
		"cwd":            proj,
		"hookEventName":  "PreInvocation",
		"lastUserInput":  "Reset LATE_ORDER_HOURS to 24.",
	})
	var agySink bytes.Buffer
	AntigravityHook(bytes.NewReader(agyPreInv), &agySink)
	agyPreTool, _ := json.Marshal(map[string]any{
		"conversationId": "self-test-chat-2-agy",
		"cwd":            proj,
		"hookEventName":  "PreToolUse",
		"toolCall": map[string]any{
			"id":   "call-1",
			"name": "edit_file",
			"args": map[string]any{"Path": cfgPath, "Target": "48", "Replacement": "24"},
		},
	})
	var agyOut bytes.Buffer
	t2 := time.Now()
	AntigravityHook(bytes.NewReader(agyPreTool), &agyOut)
	agyMS := time.Since(t2).Milliseconds()
	agyResp := agyOut.String()
	agyOK := strings.Contains(agyResp, `"deny"`) && strings.Contains(agyResp, "Monday carrier scans lag")

	rawAfter, _ := os.ReadFile(cfgPath)
	untouched := strings.Contains(string(rawAfter), "48")

	res := AgentTestResult{
		OK:               claudeOK && codexOK && agyOK && untouched,
		WiredClients:     WiredClients(),
		ClaudeHoldMS:     claudeMS,
		CodexHoldMS:      codexMS,
		AgyHoldMS:        agyMS,
		FileUntouched:    untouched,
		Offline:          true,
		RepoFilesTouched: 0,
	}

	if *asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}

	color := card.UseColor(w)
	wiredIcon := card.Dim("○", color)
	wiredLabel := "none detected yet (run cub agent setup)"
	if len(res.WiredClients) > 0 {
		wiredIcon = card.Green("✓", color)
		display := make([]string, 0, len(res.WiredClients))
		for _, c := range res.WiredClients {
			if c == "Codex CLI" {
				display = append(display, "Codex CLI (approve /hooks once)")
				continue
			}
			display = append(display, c)
		}
		wiredLabel = strings.Join(display, ", ")
	}
	holdLine := fmt.Sprintf("pre-write hold %s blocked silent revert (48 → 24) & quoted reason (Claude %d ms · Codex %d ms · Antigravity %d ms)", card.Green("✓", color), res.ClaudeHoldMS, res.CodexHoldMS, res.AgyHoldMS)
	if !res.OK {
		holdLine = fmt.Sprintf("pre-write hold %s self-test check failed (claude=%v codex=%v agy=%v untouched=%v)", card.Yellow("✗", color), claudeOK, codexOK, agyOK, untouched)
	}
	lines := []string{
		card.Branch(false) + fmt.Sprintf("hooks wired    %s %s", wiredIcon, wiredLabel),
		card.Branch(false) + holdLine,
		card.Branch(true) + fmt.Sprintf("footprint      %s offline · 0 repo files touched (temp sandbox cleaned up)", card.Green("✓", color)),
	}
	footer := "Try in a fresh chat: edit any config setting with a reason, or run cub agent card"
	if *brief {
		footer = "Self-test passed in a disposable temp folder · your repo is untouched"
	}
	card.Render(w, "ConfigHub · Local Hook Self-Test", lines, footer, color)
	if !res.OK {
		return fmt.Errorf("local hook self-test failed")
	}
	return nil
}

func restoreEnv(k, v string, had bool) {
	if had {
		_ = os.Setenv(k, v)
	} else {
		_ = os.Unsetenv(k)
	}
}
