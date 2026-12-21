package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

// An agent refunds a charge through an MCP server. The refund is in the record
// with the request that led to it, a credential in its arguments is not, a
// failed call says so, and a tool that reads is not called a change.
func TestMCPCallsAreRecorded(t *testing.T) {
	cfg, repo := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "mcp1", repo
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "the customer was charged twice"})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "mcp__payments__list_charges", "tool_input": map[string]any{}, "tool_response": "ada@example.test"})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "mcp__payments__refund_charge",
		"tool_input": map[string]any{"charge": "ch_1", "amount": 20, "reason": "charged twice", "api_key": "abcd1234efgh"}})
	send(map[string]any{"hook_event_name": "PostToolUseFailure", "tool_name": "mcp__payments__refund_charge",
		"tool_input": map[string]any{"charge": "ch_2"}, "error": "no such charge"})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "mcp__broken", "tool_input": map[string]any{}})

	var out bytes.Buffer
	if err := Changes(nil, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"the customer was charged twice", `refund_charge amount=20 api_key=(credential) charge=ch_1 reason="charged twice"`, "MCP server payments", "charge=ch_2 (MCP server payments), failed", "list_charges"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	for _, not := range []string{"abcd1234efgh", "ada@example.test", "Nothing in its configuration"} {
		if strings.Contains(got, not) {
			t.Errorf("%q should not be in:\n%s", not, got)
		}
	}
}

func TestMCPChanges(t *testing.T) {
	for tool, want := range map[string]bool{
		"list_charges": false, "getCustomer": false, "search-issues": false, "read_file": false,
		"refund_charge": true, "query": true, "execute_sql": true, "get_or_create_customer": true, "createIssue": true, "": true,
	} {
		if got := mcpChanges(tool); got != want {
			t.Errorf("mcpChanges(%q) = %v, want %v", tool, got, want)
		}
	}
}

// Each rung of the ladder adds to the last, and a repeated change is held back
// once, in each session, whatever words the agent gives for it.
func TestChecksLadder(t *testing.T) {
	cfg, repo := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	send := func(session, event, tool, reason string) map[string]any {
		var out bytes.Buffer
		b, _ := json.Marshal(map[string]any{"session_id": session, "cwd": repo, "hook_event_name": event, "tool_name": tool,
			"tool_input": map[string]any{"charge": "ch_1", "amount": 20, "reason": reason}})
		Hook(bytes.NewReader(b), &out)
		if out.Len() == 0 {
			return nil
		}
		var reply map[string]any
		if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	decision := func(reply map[string]any) string {
		if reply == nil {
			return ""
		}
		h, _ := reply["hookSpecificOutput"].(map[string]any)
		d, _ := h["permissionDecision"].(string)
		return d
	}
	refund, read := "mcp__payments__refund_charge", "mcp__payments__list_charges"
	entries := func() int {
		n := 0
		for _, r := range records(repo, false) {
			for _, e := range r.entries {
				if e.What == "command" {
					n++
				}
			}
		}
		return n
	}

	t.Setenv("CUB_MINI_CHECKS", "off")
	send("a", "UserPromptSubmit", "", "")
	send("a", "PostToolUse", refund, "first")
	if entries() != 0 {
		t.Error("off kept a call")
	}

	t.Setenv("CUB_MINI_CHECKS", "log")
	// The first call through a server the project has not used: one line.
	if r := send("a", "PostToolUse", refund, "first"); r == nil || !strings.Contains(fmt.Sprint(r["systemMessage"]), "payments is a new MCP server here, and refund_charge can change something") || entries() != 1 {
		t.Errorf("log should keep the call and say, once, that the server is new: %v", r)
	}
	if send("a", "PostToolUse", refund, "second") != nil || entries() != 2 {
		t.Error("log should keep the next call and say nothing")
	}
	if d := decision(send("b", "PreToolUse", refund, "again")); d != "" {
		t.Errorf("log decided %q", d)
	}

	t.Setenv("CUB_MINI_CHECKS", "warn")
	if r := send("a", "PostToolUse", refund, "first"); r == nil || !strings.Contains(r["systemMessage"].(string), "refund_charge") {
		t.Errorf("warn said %v", r)
	}
	if r := send("a", "PostToolUse", read, "first"); r != nil {
		t.Errorf("warn spoke of a read: %v", r)
	}

	t.Setenv("CUB_MINI_CHECKS", "repeats")
	if d := decision(send("c", "PreToolUse", refund, "other words")); d != "deny" {
		t.Errorf("a repeat was not held back: %q", d)
	}
	if d := decision(send("c", "PreToolUse", refund, "other words")); d != "" {
		t.Errorf("held back twice: %q", d)
	}
	if d := decision(send("d", "PreToolUse", refund, "other words")); d != "deny" {
		t.Errorf("a new session was not told: %q", d)
	}
	if d := decision(send("e", "PreToolUse", read, "x")); d != "" {
		t.Errorf("a read was held back: %q", d)
	}

	t.Setenv("CUB_MINI_CHECKS", "ask")
	if d := decision(send("f", "PreToolUse", refund, "x")); d != "ask" {
		t.Errorf("ask: %q", d)
	}
	if d := decision(send("f", "PreToolUse", read, "x")); d != "" {
		t.Errorf("asked about a read: %q", d)
	}
}

// A failed call changed nothing, so making it again is no repeat; another charge is another call.
func TestRepeatNeedsTheSameCallToHaveWorked(t *testing.T) {
	cfg, repo := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	t.Setenv("CUB_MINI_CHECKS", "repeats")
	send := func(event, charge string) string {
		var out bytes.Buffer
		b, _ := json.Marshal(map[string]any{"session_id": "s", "cwd": repo, "hook_event_name": event, "tool_name": "mcp__p__refund", "tool_input": map[string]any{"charge": charge}})
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send("PostToolUseFailure", "ch_1")
	if o := send("PreToolUse", "ch_1"); o != "" {
		t.Errorf("a failed call counted as a repeat: %s", o)
	}
	send("PostToolUse", "ch_1")
	if o := send("PreToolUse", "ch_2"); o != "" {
		t.Errorf("another charge counted as a repeat: %s", o)
	}
	if o := send("PreToolUse", "ch_1"); !strings.Contains(o, "deny") {
		t.Errorf("not held back: %s", o)
	}
}

func TestChecksCommand(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_CHECKS", "")
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	if err := Checks(nil, &out); err != nil || !strings.Contains(out.String(), "> log") {
		t.Errorf("default: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := Checks([]string{"ask"}, &out); err != nil || !strings.Contains(out.String(), "> ask") {
		t.Errorf("set: %v\n%s", err, out.String())
	}
	if err := Checks([]string{"never"}, &out); err == nil {
		t.Error("an unknown level was taken")
	}
}

// An agent's closing message repeats a customer's address from a tool's output.
func TestAddressesInAClosingMessageAfterAnMCPCall(t *testing.T) {
	cfg, repo := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	send := func(session string, ev map[string]any) {
		ev["session_id"], ev["cwd"] = session, repo
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	said := "Refunded ada@example.test."
	send("a", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "mcp__p__refund", "tool_input": map[string]any{}})
	send("a", map[string]any{"hook_event_name": "Stop", "last_assistant_message": said})
	send("b", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "hello"})
	send("b", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl get pods"}})
	send("b", map[string]any{"hook_event_name": "Stop", "last_assistant_message": said})
	got := map[string]string{}
	for _, r := range records(repo, false) {
		for _, e := range r.entries {
			if e.What == "said" {
				got[r.id] = e.Text
			}
		}
	}
	if got["a"] != "Refunded (email address)." {
		t.Errorf("after an MCP call: %q", got["a"])
	}
	if got["b"] != said {
		t.Errorf("with no MCP call: %q", got["b"])
	}
}

func TestUsedSinceNamesToolsAndServers(t *testing.T) {
	repo := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	for _, ev := range []map[string]any{
		{"hook_event_name": "PostToolUse", "tool_name": "mcp__payments__refund_charge", "tool_input": map[string]any{"charge": "ch_1"}},
		{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "gh pr merge 3"}},
	} {
		ev["session_id"], ev["cwd"] = "u1", repo
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	got := strings.Join(UsedSince(time.Now().Add(-time.Hour)), ",")
	if got != "MCP server payments,gh" {
		t.Errorf("got %q", got)
	}
	if later := UsedSince(time.Now().Add(time.Hour)); len(later) != 0 {
		t.Errorf("from the future: %v", later)
	}
}

// The next session is told what earlier ones changed through a server, once, and
// at "repeats" a call whose only argument is prose is held back once, since
// nothing in it tells it from the earlier call.
func TestToldOfEarlierCallsThroughAServer(t *testing.T) {
	repo := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	// This is about what the agent is told; the line for the person when a
	// server is new is TestOneLineWhenAServerArrives's.
	t.Setenv("CUB_MINI_TIPS", "0")
	send := func(session, event, tool, charge string) string {
		var out bytes.Buffer
		b, _ := json.Marshal(map[string]any{"session_id": session, "cwd": repo, "hook_event_name": event, "tool_name": tool, "tool_input": map[string]any{"query": charge}})
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	b, _ := json.Marshal(map[string]any{"session_id": "a", "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": "refund it"})
	Hook(bytes.NewReader(b), io.Discard)
	if o := send("a", "PostToolUse", "mcp__p__refund", "ch_1"); o != "" {
		t.Errorf("told of its own call: %s", o)
	}
	if o := send("b", "PostToolUse", "mcp__p__list", ""); !strings.Contains(o, "refund query=ch_1") || !strings.Contains(o, "refund it") {
		t.Errorf("not told: %s", o)
	}
	if o := send("b", "PostToolUse", "mcp__p__list", ""); o != "" {
		t.Errorf("told twice: %s", o)
	}
	if o := send("c", "PostToolUse", "mcp__other__list", ""); o != "" {
		t.Errorf("told of another server: %s", o)
	}
	t.Setenv("CUB_MINI_CHECKS", "repeats")
	if o := send("d", "PreToolUse", "mcp__p__refund", "worded differently"); !strings.Contains(o, "deny") || !strings.Contains(o, "ch_1") {
		t.Errorf("not held back: %s", o)
	}
	if o := send("d", "PreToolUse", "mcp__p__refund", "another wording"); o != "" {
		t.Errorf("held back twice for one tool: %s", o)
	}
	if o := send("e", "PreToolUse", "mcp__p__create_note", "x"); o != "" {
		t.Errorf("held back for a tool never used: %s", o)
	}
}

// The first call through an MCP server a project has not used before gives the
// person one line: the server, the tool, and whether it reads or can change
// something, by its name. Later calls, and other projects' calls, say nothing
// more of it, and CUB_MINI_TIPS=0 turns it off.
func TestOneLineWhenAServerArrives(t *testing.T) {
	cfg, repo, other := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	send := func(project, session, tool string) string {
		t.Setenv("CLAUDE_PROJECT_DIR", project)
		var out bytes.Buffer
		b, _ := json.Marshal(map[string]any{"session_id": session, "cwd": project, "hook_event_name": "PostToolUse", "tool_name": tool, "tool_input": map[string]any{}})
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	if o := send(repo, "a", "mcp__github__list_issues"); !strings.Contains(o, "github is a new MCP server here, and list_issues reads, by its name") {
		t.Fatalf("no line for a new server: %q", o)
	}
	if o := send(repo, "a", "mcp__github__create_issue"); o != "" {
		t.Errorf("a second line for the same server: %q", o)
	}
	// The agent may be told of earlier calls; the person is not told again.
	if o := send(repo, "b", "mcp__github__list_issues"); strings.Contains(o, "systemMessage") {
		t.Errorf("a line in a later session: %q", o)
	}
	if o := send(other, "c", "mcp__github__list_issues"); !strings.Contains(o, "github is a new MCP server here") {
		t.Errorf("another project uses it for the first time: %q", o)
	}
	t.Setenv("CUB_MINI_TIPS", "0")
	if o := send(repo, "d", "mcp__db__run_query"); o != "" {
		t.Errorf("said with tips off: %q", o)
	}
}

// A refund of another charge is another call, in a later session as in the
// same one: it is not held. The same refund, with its note in other words, is
// held once and shown the earlier call. At the level people start with,
// nothing is held.
func TestAnotherCallThroughTheSameToolIsNotHeld(t *testing.T) {
	repo := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	t.Setenv("CUB_MINI_TIPS", "0")
	send := func(session, event string, input map[string]any) string {
		var out bytes.Buffer
		b, _ := json.Marshal(map[string]any{"session_id": session, "cwd": repo, "hook_event_name": event, "tool_name": "mcp__payments__refund_charge", "tool_input": input})
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	b, _ := json.Marshal(map[string]any{"session_id": "first", "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": "The customer was charged twice"})
	Hook(bytes.NewReader(b), io.Discard)
	t.Setenv("CUB_MINI_CHECKS", "log")
	send("first", "PostToolUse", map[string]any{"charge": "ch_1", "amount": 20, "reason": "charged twice"})

	t.Setenv("CUB_MINI_CHECKS", "repeats")
	if o := send("other-charge", "PreToolUse", map[string]any{"charge": "ch_2", "amount": 20, "reason": "charged twice"}); o != "" {
		t.Errorf("a refund of another charge was held in a later session: %s", o)
	}
	if o := send("other-amount", "PreToolUse", map[string]any{"charge": "ch_1", "amount": 5, "reason": "charged twice"}); o != "" {
		t.Errorf("a refund of another amount was held: %s", o)
	}
	o := send("again", "PreToolUse", map[string]any{"charge": "ch_1", "amount": 20, "reason": "new wording"})
	for _, want := range []string{`"deny"`, "may repeat a change", "refund_charge amount=20 charge=ch_1", "The customer was charged twice", "not a request to you now"} {
		if !strings.Contains(o, want) {
			t.Errorf("the repeat's hold lacks %q: %s", want, o)
		}
	}
	if o := send("again", "PreToolUse", map[string]any{"charge": "ch_1", "amount": 20, "reason": "new wording"}); o != "" {
		t.Errorf("held twice in one session: %s", o)
	}
	t.Setenv("CUB_MINI_CHECKS", "log")
	if o := send("at-log", "PreToolUse", map[string]any{"charge": "ch_1", "amount": 20, "reason": "charged twice"}); o != "" {
		t.Errorf("the level people start with held a call: %s", o)
	}
}

// What tells two calls apart is their arguments, apart from credentials, notes
// and prose. A note that is not named as one, here details, is prose when it
// has several words, and does not make a repeat another call.
func TestProseDoesNotMakeARepeatAnotherCall(t *testing.T) {
	repo := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("CUB_MINI_CHECKS", "repeats")
	send := func(session, event, tool string, input map[string]any) string {
		var out bytes.Buffer
		b, _ := json.Marshal(map[string]any{"session_id": session, "cwd": repo, "hook_event_name": event, "tool_name": tool, "tool_input": input})
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	refund := "mcp__payments__refund_charge"
	send("a", "PostToolUse", refund, map[string]any{"charge": "ch_1", "details": "the customer was charged twice by mistake"})
	if o := send("b", "PreToolUse", refund, map[string]any{"charge": "ch_1", "details": "a duplicate charge, refunding it"}); !strings.Contains(o, `"deny"`) || !strings.Contains(o, "charge=ch_1") {
		t.Errorf("a repeat with its details in other words was not held: %s", o)
	}
	if o := send("c", "PreToolUse", refund, map[string]any{"charge": "ch_2", "details": "the customer was charged twice by mistake"}); o != "" {
		t.Errorf("another charge with the same details was held: %s", o)
	}
	// A tool that takes only prose, such as SQL: nothing in its arguments tells
	// two calls apart, so an earlier change through it is shown once a session.
	sql := "mcp__db__execute_sql"
	send("a", "PostToolUse", sql, map[string]any{"query": "DELETE FROM sessions WHERE expired"})
	if o := send("d", "PreToolUse", sql, map[string]any{"query": "delete from sessions where expired = true"}); !strings.Contains(o, `"deny"`) || !strings.Contains(o, "DELETE FROM sessions WHERE expired") {
		t.Errorf("a statement in other words was not held with the earlier one shown: %s", o)
	}
	if o := send("d", "PreToolUse", sql, map[string]any{"query": "delete from sessions where expired = true"}); o != "" {
		t.Errorf("held twice: %s", o)
	}
}
