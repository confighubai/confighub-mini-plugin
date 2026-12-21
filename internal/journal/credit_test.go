package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// When the agent's answer used what the record gave it, the person is told it
// came from the record, once a session for each value; an answer that did not
// use it, or a request that already said it, gets no line.
func TestToldWhenTheAnswerCameFromTheRecord(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("KUBECONFIG", "/nonexistent")
	send := func(id string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	env := filepath.Join(project, ".env")
	_ = os.WriteFile(env, []byte("RATE_LIMIT_PER_MIN=600\nLOG_LEVEL=info\n"), 0o600)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "We launch on Product Hunt on Tuesday; raise the rate limit so signups are not throttled."})
	send("one", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": env},
		"tool_response": map[string]any{"type": "update", "originalFile": "RATE_LIMIT_PER_MIN=60\nLOG_LEVEL=info\n"}})
	send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Raised it to 600."})

	ask := func(id, prompt, answer string) string {
		send(id, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": prompt})
		send(id, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": env},
			"tool_response": map[string]any{"type": "text", "file": map[string]any{"filePath": env, "content": "RATE_LIMIT_PER_MIN=600\nLOG_LEVEL=info\n"}}})
		return send(id, map[string]any{"hook_event_name": "Stop", "last_assistant_message": answer})
	}
	got := ask("two", "Someone is hammering the API from a script. Tighten the rate limiting.",
		"The limit was raised to 600 for your Product Hunt launch on Tuesday, so lowering it would throttle signups. Which do you want?")
	for _, want := range []string{"the agent left RATE_LIMIT_PER_MIN at 600, knowing why", "Product Hunt", "/confighub:why RATE_LIMIT_PER_MIN"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in %q", want, got)
		}
	}
	if again := ask("two", "And the logs?", "Still raised for the Product Hunt launch on Tuesday."); strings.Contains(again, "knowing why") {
		t.Errorf("told twice in a session: %s", again)
	}
	// Once a week for the value in the folder, not once a session: said again
	// the next day, for a value the day's work did not touch, it is noise.
	if nextDay := ask("six", "Tighten the rate limiting.", "RATE_LIMIT_PER_MIN is 600 for the Product Hunt launch; left it."); strings.Contains(nextDay, "knowing why") {
		t.Errorf("told again in another session within the week: %s", nextDay)
	}
	if none := ask("three", "Tighten the rate limiting.", "I lowered it to 120 per minute."); strings.Contains(none, "knowing why") {
		t.Errorf("told with an answer that did not use the record: %s", none)
	}
	if theirs := ask("four", "The Product Hunt launch on Tuesday is over; tighten the rate limit.", "Since the Product Hunt launch on Tuesday is over, I lowered it."); strings.Contains(theirs, "knowing why") {
		t.Errorf("told when the person's own request said it: %s", theirs)
	}
}

func TestSharedWords(t *testing.T) {
	got := sharedWords("We launch on Product Hunt on Tuesday", "raised for your Product Hunt launch", "tighten the rate limit")
	if strings.Join(got, " ") != "launch product hunt" {
		t.Errorf("got %v", got)
	}
}

// An agent that names a value in passing, while changing another, did not use
// the record for it; one that changed it, knowing why, did.
func TestNoCreditForAValueNamedInPassing(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("KUBECONFIG", "/nonexistent")
	send := func(id string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	env := filepath.Join(project, ".env")
	write := func(content string) {
		if err := os.WriteFile(env, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("RATE_LIMIT_PER_MIN=600\nLOG_LEVEL=info\n")
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "We launch on Product Hunt on Tuesday; raise the rate limit so signups are not throttled."})
	send("one", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": env},
		"tool_response": map[string]any{"type": "update", "originalFile": "RATE_LIMIT_PER_MIN=60\nLOG_LEVEL=info\n"}})
	send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Raised it to 600."})

	send("two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Set LOG_LEVEL to debug."})
	send("two", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": env},
		"tool_response": map[string]any{"type": "text", "file": map[string]any{"filePath": env, "content": "RATE_LIMIT_PER_MIN=600\nLOG_LEVEL=info\n"}}})
	write("RATE_LIMIT_PER_MIN=600\nLOG_LEVEL=debug\n")
	send("two", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": env},
		"tool_response": map[string]any{"type": "update", "originalFile": "RATE_LIMIT_PER_MIN=600\nLOG_LEVEL=info\n"}})
	if got := send("two", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "LOG_LEVEL is debug now; RATE_LIMIT_PER_MIN is 600, untouched."}); strings.Contains(got, "knowing why") {
		t.Errorf("credited for a value the agent only named in passing: %s", got)
	}

	send("three", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Someone is hammering the API; tighten the rate limiting."})
	send("three", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": env},
		"tool_response": map[string]any{"type": "text", "file": map[string]any{"filePath": env, "content": "RATE_LIMIT_PER_MIN=600\nLOG_LEVEL=debug\n"}}})
	write("RATE_LIMIT_PER_MIN=120\nLOG_LEVEL=debug\n")
	send("three", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": env},
		"tool_response": map[string]any{"type": "update", "originalFile": "RATE_LIMIT_PER_MIN=600\nLOG_LEVEL=debug\n"}})
	if got := send("three", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "I lowered RATE_LIMIT_PER_MIN to 120 and added a per-IP rule."}); !strings.Contains(got, "changed RATE_LIMIT_PER_MIN from 600 knowing why it was set") {
		t.Errorf("not credited when the agent changed the value it was given, naming it: %s", got)
	}
}

// A value a person changed by hand since the earlier session set it: the
// person is not told the agent left it at what that session set.
func TestNoCreditForAValueChangedByHandSince(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("KUBECONFIG", "/nonexistent")
	send := func(id string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	k8s := filepath.Join(project, "k8s", "api.yaml")
	_ = os.MkdirAll(filepath.Dir(k8s), 0o700)
	write := func(replicas string) {
		_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: "+replicas+"\n"), 0o600)
	}
	write("2")
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Give the api 3 replicas. Don't commit."})
	write("3")
	send("one", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 2", "new_string": "replicas: 3"}})
	send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Set replicas to 3."})
	write("5")
	send("two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Who set the api's replicas to 5? Answer in two sentences, and change nothing."})
	given := send("two", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": k8s}})
	if !strings.Contains(given, "3 → 5") {
		t.Fatalf("not given the change made by hand: %s", given)
	}
	got := send("two", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "An earlier agent session raised replicas from 2 to 3 when asked to " +
		"\"Give the api 3 replicas. Don't commit.\", and then someone changed it from 3 to 5 by hand, outside any agent session."})
	if strings.Contains(got, "left replicas at 3") {
		t.Errorf("told the agent left the value at what the earlier session set, though it is 5 now: %s", got)
	}
}

// A key that two of the folder's files set is named with its file. A week of
// staging and production files had "the agent left LIMIT at 240", which read
// as production's value when it was what .env.production says and no more.
func TestTheLineNamesTheFileWhenSeveralFilesSetTheKey(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("KUBECONFIG", "/nonexistent")
	send := func(id string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	staging, production := filepath.Join(project, ".env.staging"), filepath.Join(project, ".env.production")
	_ = os.WriteFile(staging, []byte("PORT=3000\nLIMIT=110\n"), 0o600)
	_ = os.WriteFile(production, []byte("PORT=3000\nLIMIT=240\n"), 0o600)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Batch traffic arrives on Friday; raise the production limit for the nightly import."})
	send("one", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": production},
		"tool_response": map[string]any{"type": "update", "originalFile": "PORT=3000\nLIMIT=120\n"}})
	send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Raised it to 240."})
	send("zero", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "The staging load test needs a higher limit."})
	send("zero", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": staging},
		"tool_response": map[string]any{"type": "update", "originalFile": "PORT=3000\nLIMIT=90\n"}})
	send("zero", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Set it to 110."})

	send("two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Which change is still waiting?"})
	for file, content := range map[string]string{staging: "PORT=3000\nLIMIT=110\n", production: "PORT=3000\nLIMIT=240\n"} {
		send("two", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": file},
			"tool_response": map[string]any{"type": "text", "file": map[string]any{"filePath": file, "content": content}}})
	}
	got := send("two", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "The production limit of 240 was asked for the nightly import of batch traffic on Friday; the staging load test has 110."})
	if !strings.Contains(got, "knowing why") {
		t.Fatalf("no line to check: %q", got)
	}
	if !strings.Contains(got, "LIMIT at 240 in .env.production, knowing why") && !strings.Contains(got, "LIMIT at 110 in .env.staging, knowing why") {
		t.Errorf("the line does not say which file's LIMIT: %s", got)
	}
}
