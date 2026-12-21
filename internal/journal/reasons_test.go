package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAskForReasons(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	// This is about asking for reasons; a tip that a hub would help is another test's.
	t.Setenv("CUB_MINI_TIPS", "0")
	send := func(ev map[string]any) string {
		ev["session_id"], ev["cwd"] = "r1", proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	k8s := filepath.Join(proj, "api.yaml")
	env := filepath.Join(proj, ".env")
	_ = os.WriteFile(k8s, []byte("kind: Deployment\napiVersion: apps/v1\nmetadata: {name: api}\nspec:\n  replicas: 3\n  replicasMax: 9\n"), 0o600)
	_ = os.WriteFile(env, []byte("LOG_LEVEL=info\n"), 0o600)
	turn := func(prompt string) {
		send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": prompt})
		send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": k8s},
			"tool_response": map[string]any{"type": "update", "originalFile": "kind: Deployment\napiVersion: apps/v1\nmetadata: {name: api}\nspec:\n  replicas: 2\n  replicasMax: 4\n"}})
		send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": env},
			"tool_response": map[string]any{"type": "update", "originalFile": "LOG_LEVEL=warn\n"}})
	}

	// Off: nothing is said, as before.
	turn("first")
	if out := send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."}); out != "" {
		t.Fatalf("said %q with asking off", out)
	}

	t.Setenv(AskEnv, "1")
	turn("more replicas for the sale")
	out := send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done: three replicas, nine at most, info logs."})
	var asked struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(out), &asked); err != nil || asked.Decision != "block" {
		t.Fatalf("not asked: %q", out)
	}
	for _, want := range []string{"api.yaml Deployment/api/spec.replicas: ", "api.yaml Deployment/api/spec.replicasMax: ", ".env LOG_LEVEL: "} {
		if !strings.Contains(asked.Reason, want) {
			t.Errorf("the question lacks %q:\n%s", want, asked.Reason)
		}
	}
	answer := "- `api.yaml Deployment/api/spec.replicasMax`: room for the sale's peak\n- **api.yaml Deployment/api/spec.replicas**: the sale next week, as asked\n.env LOG_LEVEL — I do not know why info was wanted"
	if out := send(map[string]any{"hook_event_name": "Stop", "stop_hook_active": true, "last_assistant_message": answer}); out != "" {
		t.Fatalf("asked again: %q", out)
	}
	// Another Stop hook keeping the agent going is never answered with a question.
	if out := send(map[string]any{"hook_event_name": "Stop", "stop_hook_active": true, "last_assistant_message": "ok"}); out != "" {
		t.Fatalf("asked a third time: %q", out)
	}

	var rec bytes.Buffer
	if err := Changes([]string{"--dir", proj}, &rec); err != nil {
		t.Fatal(err)
	}
	got := rec.String()
	for _, want := range []string{"why: the sale next week, as asked", "why: room for the sale's peak", "why: I do not know why info was wanted", "The agent said: Done: three replicas"} {
		if !strings.Contains(got, want) {
			t.Errorf("the record lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "The agent said: - ") {
		t.Errorf("the answer was taken as the agent's account:\n%s", got)
	}
	rec.Reset()
	_ = Changes([]string{"--dir", proj, "--markdown"}, &rec)
	if !strings.Contains(rec.String(), "| Value | Was | Now | Why |") || !strings.Contains(rec.String(), "| `Deployment/api/spec.replicas` | 2 | 3 | the sale next week, as asked |") {
		t.Errorf("markdown:\n%s", rec.String())
	}

	// The main path: the hint, once a turn, and the reasons in the answer.
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "back to normal after the sale"})
	_ = os.WriteFile(k8s, []byte("kind: Deployment\napiVersion: apps/v1\nmetadata: {name: api}\nspec:\n  replicas: 2\n  replicasMax: 9\n"), 0o600)
	hint := send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 3", "new_string": "replicas: 2"}})
	if !strings.Contains(hint, `"additionalContext"`) || !strings.Contains(hint, "For example: api.yaml Deployment/api/spec.replicas") {
		t.Fatalf("no hint: %q", hint)
	}
	_ = os.WriteFile(env, []byte("LOG_LEVEL=warn\n"), 0o600)
	if again := send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": env},
		"tool_response": map[string]any{"type": "update", "originalFile": "LOG_LEVEL=info\n"}}); again != "" {
		t.Fatalf("hinted twice: %q", again)
	}
	final := "Scaled replicas back from 3 to 2 and LOG_LEVEL back to warn.\n\n**Reasons**\n- api.yaml `replicas`: the sale is over\n- `LOG_LEVEL`: info was only for the sale"
	if out := send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": final}); out != "" {
		t.Fatalf("asked though the answer gave every reason: %q", out)
	}
	rec.Reset()
	_ = Changes([]string{"--dir", proj}, &rec)
	last := rec.String()[strings.LastIndex(rec.String(), "Asked: back to normal"):]
	for _, want := range []string{"why: the sale is over", "why: info was only for the sale"} {
		if !strings.Contains(last, want) {
			t.Errorf("the record lacks %q:\n%s", want, last)
		}
	}
	if strings.Contains(last, "why: back from") {
		t.Errorf("read a reason from outside the Reasons section:\n%s", last)
	}
}

// An answer with no Reasons section, but a line for each value, answers for
// the values whose line says why. A line that says only what changed asks.
func TestListedReasonsWithoutASection(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv(AskEnv, "1")
	send := func(ev map[string]any) string {
		ev["session_id"], ev["cwd"] = "r2", proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	k8s := filepath.Join(proj, "api.yaml")
	env := filepath.Join(proj, ".env")
	_ = os.WriteFile(k8s, []byte("kind: Deployment\napiVersion: apps/v1\nmetadata: {name: api}\nspec:\n  replicas: 3\n"), 0o600)
	_ = os.WriteFile(env, []byte("LOG_LEVEL=info\nCACHE=on\n"), 0o600)
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "the sale next week will triple traffic"})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": k8s},
		"tool_response": map[string]any{"type": "update", "originalFile": "kind: Deployment\napiVersion: apps/v1\nmetadata: {name: api}\nspec:\n  replicas: 2\n"}})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": env},
		"tool_response": map[string]any{"type": "update", "originalFile": "LOG_LEVEL=warn\nCACHE=off\n"}})
	answer := "Done. I made two changes:\n\n- `replicas` in api.yaml: 2 → 3, for the extra traffic during next week's sale\n- `CACHE`: turned on, so repeat requests during the sale are served from the cache\n- `LOG_LEVEL`: warn → info"
	out := send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": answer})
	var asked struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(out), &asked); err != nil || asked.Decision != "block" {
		t.Fatalf("LOG_LEVEL's line says only what changed, so it is asked for: %q", out)
	}
	if !strings.Contains(asked.Reason, ".env LOG_LEVEL: ") || strings.Contains(asked.Reason, "replicas") || strings.Contains(asked.Reason, "CACHE") {
		t.Fatalf("asked for the wrong values:\n%s", asked.Reason)
	}
	var rec bytes.Buffer
	if err := Changes([]string{"--dir", proj}, &rec); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"why: 2 → 3, for the extra traffic during next week's sale", "why: turned on, so repeat requests during the sale are served from the cache"} {
		if !strings.Contains(rec.String(), want) {
			t.Errorf("the record lacks %q:\n%s", want, rec.String())
		}
	}

	if !onlyWhatChanged("2 → 3", "2", "3") || !onlyWhatChanged("set to on") || !onlyWhatChanged("warn → info", "warn", "info") || onlyWhatChanged("for the sale", "2", "3") {
		t.Fatal("onlyWhatChanged")
	}
}

func TestNamesAgentsWrite(t *testing.T) {
	path := "Deployment/api/spec.template.spec.containers[api].resources.limits.memory"
	for _, name := range []string{"Deployment/api/spec.template.spec.containers[0].resources.limits.memory", "containers[0].resources.limits.memory",
		"Deployment/api/containers[api].resources.limits.memory", "limits.memory"} {
		if !fitsPath(name, path) {
			t.Errorf("%s does not fit", name)
		}
	}
	if fitsPath("Deployment/api/spec.replicas", path) || fitsPath("requests.memory", path) {
		t.Error("a different value fits")
	}
}
