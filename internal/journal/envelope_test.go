package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestAgentHarnessDetected(t *testing.T) {
	for _, k := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CODEX_CI", "CODEX_SANDBOX", "CONFIGHUB_AGENT_MODE"} {
		t.Setenv(k, "")
	}
	if AgentHarnessDetected() {
		t.Fatal("expected false when no agent env vars are set")
	}

	t.Setenv("CLAUDECODE", "1")
	if !AgentHarnessDetected() {
		t.Fatal("expected true when CLAUDECODE=1")
	}
	t.Setenv("CLAUDECODE", "0")
	if AgentHarnessDetected() {
		t.Fatal("expected false when CLAUDECODE=0")
	}

	t.Setenv("CODEX_SANDBOX", "seatbelt")
	if !AgentHarnessDetected() {
		t.Fatal("expected true when CODEX_SANDBOX is set")
	}
}

func TestWriteChangesEnvelopeAndTruncation(t *testing.T) {
	base := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	var entries []Entry
	entries = append(entries, Entry{
		At:   base,
		What: "prompt",
		Text: "Set CACHE=on for Saturday's sale",
	})
	var vals []Value
	for i := 0; i < 60; i++ {
		vals = append(vals, Value{
			Path: fmt.Sprintf("KEY_%02d", i),
			Old:  "off",
			New:  "on",
		})
	}
	vals = append(vals, Value{
		Path:   "API_SECRET",
		Old:    "super-secret-old",
		New:    "super-secret-new",
		Hidden: true,
	})
	entries = append(entries, Entry{
		At:     base.Add(time.Second),
		What:   "change",
		File:   ".env",
		Values: vals,
	})

	// 1. Agent mode applies defaultAgentLimit (50) and writes stderr notice.
	var out, errBuf bytes.Buffer
	if err := writeChangesEnvelope(&out, &errBuf, "/tmp/demo", "", []string{"sess-1"}, [][]Entry{entries}, 0, true); err != nil {
		t.Fatalf("writeChangesEnvelope: %v", err)
	}
	var env ChangesEnvelope
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !env.AgentMode || !env.Truncated || env.Limit != defaultAgentLimit || env.Total != 61 || len(env.Changes) != defaultAgentLimit {
		t.Fatalf("unexpected agent-mode envelope: agentMode=%v truncated=%v limit=%d total=%d len=%d",
			env.AgentMode, env.Truncated, env.Limit, env.Total, len(env.Changes))
	}
	if !strings.Contains(errBuf.String(), "truncated to 50 of 61") {
		t.Fatalf("expected stderr truncation notice, got %q", errBuf.String())
	}

	// 2. Hidden values are redacted in JSON output.
	out.Reset()
	errBuf.Reset()
	if err := writeChangesEnvelope(&out, &errBuf, "/tmp/demo", "API_SECRET", []string{"sess-1"}, [][]Entry{entries}, 0, false); err != nil {
		t.Fatalf("writeChangesEnvelope query: %v", err)
	}
	var secretEnv ChangesEnvelope
	if err := json.Unmarshal(out.Bytes(), &secretEnv); err != nil {
		t.Fatalf("unmarshal secret query: %v", err)
	}
	if secretEnv.Total != 1 || len(secretEnv.Changes) != 1 {
		t.Fatalf("expected 1 match for API_SECRET, got %d", secretEnv.Total)
	}
	if !secretEnv.Changes[0].Hidden || secretEnv.Changes[0].From != "" || secretEnv.Changes[0].To != "" {
		t.Fatalf("expected hidden value to be redacted, got %+v", secretEnv.Changes[0])
	}
	if strings.Contains(out.String(), "super-secret") {
		t.Fatal("secret value leaked into JSON envelope")
	}

	// 3. Explicit --limit overrides defaultAgentLimit.
	out.Reset()
	errBuf.Reset()
	if err := writeChangesEnvelope(&out, &errBuf, "/tmp/demo", "", []string{"sess-1"}, [][]Entry{entries}, 5, true); err != nil {
		t.Fatalf("writeChangesEnvelope explicit limit: %v", err)
	}
	var limEnv ChangesEnvelope
	if err := json.Unmarshal(out.Bytes(), &limEnv); err != nil {
		t.Fatalf("unmarshal limited: %v", err)
	}
	if len(limEnv.Changes) != 5 || !limEnv.Truncated || limEnv.Limit != 5 {
		t.Fatalf("expected limit 5, got len=%d truncated=%v limit=%d", len(limEnv.Changes), limEnv.Truncated, limEnv.Limit)
	}
}
