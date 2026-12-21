package journal

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func withOSC7501Capture(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	osc7501Mu.Lock()
	prev := osc7501Writer
	osc7501Writer = &buf
	osc7501Mu.Unlock()
	t.Cleanup(func() {
		osc7501Mu.Lock()
		osc7501Writer = prev
		osc7501Mu.Unlock()
	})
	return &buf
}

func decodeOSC7501BlockedMsg(t *testing.T, seq string) string {
	t.Helper()
	const prefix = "\x1b]7501;state=blocked:kind=permission:app=confighub:id=confighub-hold:msg="
	const suffix = "\x1b\\"
	if !strings.HasPrefix(seq, prefix) {
		t.Fatalf("unexpected OSC 7501 blocked prefix: %q", seq)
	}
	if !strings.HasSuffix(seq, suffix) {
		t.Fatalf("unexpected OSC 7501 blocked terminator: %q", seq)
	}
	encoded := strings.TrimSuffix(strings.TrimPrefix(seq, prefix), suffix)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("invalid base64 in OSC 7501 msg %q: %v", encoded, err)
	}
	return string(raw)
}

func TestFormatOSC7501BlockedAndClear(t *testing.T) {
	msg := "ConfigHub: held revert of CACHE_SECONDS in .env"
	got := FormatOSC7501Blocked(msg)
	want := "\x1b]7501;state=blocked:kind=permission:app=confighub:id=confighub-hold:msg=" +
		base64.StdEncoding.EncodeToString([]byte(msg)) + "\x1b\\"
	if got != want {
		t.Fatalf("FormatOSC7501Blocked = %q, want %q", got, want)
	}
	if decoded := decodeOSC7501BlockedMsg(t, got); decoded != msg {
		t.Fatalf("decoded msg = %q, want %q", decoded, msg)
	}

	clearGot := FormatOSC7501Clear()
	clearWant := "\x1b]7501;state=clear:app=confighub:id=confighub-hold\x1b\\"
	if clearGot != clearWant {
		t.Fatalf("FormatOSC7501Clear = %q, want %q", clearGot, clearWant)
	}
}

func TestFormatOSC7501SanitizesTruncatesAndScrubs(t *testing.T) {
	// Multi-line + control chars + escape sequences collapsed to single line.
	decoded := decodeOSC7501BlockedMsg(t, FormatOSC7501Blocked("ConfigHub:\n\theld\x1b[31m revert\r\nof CACHE_SECONDS"))
	if strings.ContainsAny(decoded, "\r\n\t\x1b") {
		t.Fatalf("decoded message still contains control chars: %q", decoded)
	}
	if decoded != "ConfigHub: held [31m revert of CACHE_SECONDS" {
		t.Fatalf("unexpected sanitized msg: %q", decoded)
	}

	// Long UTF-8 string truncated cleanly to <= 120 runes.
	longMsg := "ConfigHub: held revert of " + strings.Repeat("α", 200)
	trunc := decodeOSC7501BlockedMsg(t, FormatOSC7501Blocked(longMsg))
	if utf8.RuneCountInString(trunc) > 120 {
		t.Fatalf("truncated rune count = %d, want <= 120 (%q)", utf8.RuneCountInString(trunc), trunc)
	}
	if !utf8.ValidString(trunc) || !strings.HasSuffix(trunc, "...") {
		t.Fatalf("truncated string malformed: %q", trunc)
	}

	// Credentials scrubbed even if passed directly.
	secretMsg := "ConfigHub: held API_KEY=supersecretvalue12345 and ghp_abcdefghijklmnopqrstuvwxyz123456"
	scrubbed := decodeOSC7501BlockedMsg(t, FormatOSC7501Blocked(secretMsg))
	if strings.Contains(scrubbed, "supersecretvalue12345") || strings.Contains(scrubbed, "ghp_abcdefghijklmnopqrstuvwxyz123456") {
		t.Fatalf("credential leaked into OSC 7501 msg: %q", scrubbed)
	}

	// Empty message falls back to default.
	fallback := decodeOSC7501BlockedMsg(t, FormatOSC7501Blocked("   \n\t  "))
	if fallback != osc7501DefaultMsg {
		t.Fatalf("empty fallback = %q, want %q", fallback, osc7501DefaultMsg)
	}
}

func TestEmitOSC7501OptOutAndGuards(t *testing.T) {
	buf := withOSC7501Capture(t)

	t.Setenv("CUB_MINI_OSC7501", "0")
	EmitOSC7501Blocked("ConfigHub: held revert of CACHE_SECONDS in .env")
	EmitOSC7501Clear()
	if buf.Len() != 0 {
		t.Fatalf("expected no OSC 7501 output with CUB_MINI_OSC7501=0, got %q", buf.String())
	}

	t.Setenv("CUB_MINI_OSC7501", "")
	EmitOSC7501Blocked("ConfigHub: held revert of CACHE_SECONDS in .env")
	if buf.Len() == 0 {
		t.Fatal("expected OSC 7501 output when enabled")
	}

	// Verify CI detection helper.
	t.Setenv("CI", "true")
	if !osc7501IsCI() {
		t.Fatal("osc7501IsCI() = false for CI=true")
	}
	t.Setenv("CI", "")
	if osc7501IsCI() {
		t.Fatal("osc7501IsCI() = true for empty CI")
	}
	// Under go test, TTY writes are suppressed automatically.
	if !osc7501SuppressedForTTY() {
		t.Fatal("osc7501SuppressedForTTY() = false under testing.Testing()")
	}
}

func TestHookEmitsOSC7501OnUndoHoldAndClearsOnPrompt(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_EARLIER_SESSIONS", "0")
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("CUB_MINI_OSC7501", "")

	project := t.TempDir()
	envPath := filepath.Join(project, ".env")
	if err := os.WriteFile(envPath, []byte("CACHE_SECONDS=60\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	send := func(session string, ev map[string]any) string {
		ev["session_id"] = session
		ev["cwd"] = project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}

	// Earlier session sets CACHE_SECONDS=120 for a recorded reason.
	send("s1", map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Raise CACHE_SECONDS to 120 for Tuesday's launch.",
	})
	if err := os.WriteFile(envPath, []byte("CACHE_SECONDS=120\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	send("s1", map[string]any{
		"hook_event_name": "PostToolUse",
		"tool_name":       "Edit",
		"tool_input":      map[string]any{"file_path": envPath, "old_string": "CACHE_SECONDS=60", "new_string": "CACHE_SECONDS=120"},
		"tool_response":   map[string]any{"originalFile": "CACHE_SECONDS=60\n"},
	})

	osc := withOSC7501Capture(t)

	// New session starts with UserPromptSubmit -> clears OSC 7501 status.
	promptOut := send("s2", map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Clean up non-default settings.",
	})
	if strings.Contains(promptOut, "\x1b]7501") {
		t.Fatalf("OSC 7501 leaked into hook stdout on UserPromptSubmit: %q", promptOut)
	}
	if osc.String() != FormatOSC7501Clear() {
		t.Fatalf("UserPromptSubmit OSC = %q, want clear %q", osc.String(), FormatOSC7501Clear())
	}
	osc.Reset()

	// PreToolUse Edit attempts to revert CACHE_SECONDS -> held + OSC 7501 blocked emitted.
	stdout := send("s2", map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"tool_input": map[string]any{
			"file_path":  envPath,
			"old_string": "CACHE_SECONDS=120",
			"new_string": "CACHE_SECONDS=60",
		},
	})
	if strings.Contains(stdout, "\x1b]7501") {
		t.Fatalf("OSC 7501 leaked into hook JSON stdout: %q", stdout)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
		t.Fatalf("hook stdout is not valid JSON: %v\n%s", err, stdout)
	}
	decoded := decodeOSC7501BlockedMsg(t, osc.String())
	want := "ConfigHub: held revert of CACHE_SECONDS in .env"
	if decoded != want {
		t.Fatalf("OSC 7501 undo hold msg = %q, want %q", decoded, want)
	}
}

func TestHookEmitsOSC7501OnProdHoldWithoutSecrets(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_EARLIER_SESSIONS", "0")
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("CUB_MINI_OSC7501", "")

	project := t.TempDir()
	osc := withOSC7501Capture(t)

	ev := map[string]any{
		"session_id":      "prod-1",
		"cwd":             project,
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input": map[string]any{
			"command": "fly secrets set STRIPE_SECRET=sk_" + "live_never_leak_99999 -a prod-api",
		},
	}
	b, _ := json.Marshal(ev)
	var out bytes.Buffer
	Hook(bytes.NewReader(b), &out)

	stdout := out.String()
	if strings.Contains(stdout, "\x1b]7501") {
		t.Fatalf("OSC 7501 leaked into hook stdout: %q", stdout)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
		t.Fatalf("hook stdout is not valid JSON: %v\n%s", err, stdout)
	}
	decoded := decodeOSC7501BlockedMsg(t, osc.String())
	want := "ConfigHub: held direct prod command (fly secrets on prod-api)"
	if decoded != want {
		t.Fatalf("OSC 7501 prod hold msg = %q, want %q", decoded, want)
	}
	if strings.Contains(decoded, "sk_" + "live_never_leak_99999") {
		t.Fatalf("secret value leaked into OSC 7501 msg: %q", decoded)
	}
}

func TestAntigravityHookEmitsOSC7501OnHaltFile(t *testing.T) {
	haltPath := filepath.Join(t.TempDir(), "halt")
	if err := os.WriteFile(haltPath, []byte("halted\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_MINI_HALT_FILE", haltPath)
	t.Setenv("CUB_MINI_OSC7501", "")

	osc := withOSC7501Capture(t)

	payload, _ := json.Marshal(map[string]any{
		"conversationId": "agy-halt-osc",
		"cwd":            t.TempDir(),
		"hookEventName":  "PreToolUse",
		"toolCall": map[string]any{
			"id":   "call-1",
			"name": "run_command",
			"args": map[string]any{"CommandLine": "echo hi"},
		},
	})
	var out bytes.Buffer
	AntigravityHook(bytes.NewReader(payload), &out)

	stdout := out.String()
	if strings.Contains(stdout, "\x1b]7501") {
		t.Fatalf("OSC 7501 leaked into Antigravity hook stdout: %q", stdout)
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(stdout), &resp); err != nil {
		t.Fatalf("invalid Antigravity JSON: %v\n%s", err, stdout)
	}
	if resp["decision"] != "deny" {
		t.Fatalf("expected deny decision, got %v", resp)
	}
	decoded := decodeOSC7501BlockedMsg(t, osc.String())
	if decoded != "ConfigHub: halted by ~/.confighub/halt" {
		t.Fatalf("OSC 7501 halt msg = %q, want %q", decoded, "ConfigHub: halted by ~/.confighub/halt")
	}
}
