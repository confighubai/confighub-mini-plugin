package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// refusedWorld is the debug-logging example after the person refused
// LOG_LEVEL=debug for production: the folder a hub holds, its .env still
// saying debug, and the agent's cub configuration beside the person's, as
// cub mini require-approval --agent makes it. It returns the folder.
func refusedWorld(t *testing.T, reason string) string {
	t.Helper()
	project, person := t.TempDir(), t.TempDir()
	writeFiles(t, project, greeter)
	writeFiles(t, project, map[string]string{".env": debugEnv, AdoptedFile: "greeter\n"})
	t.Setenv("CUB_CONFIG", person)
	if err := NoteRefusal(Refusal{App: "greeter", Order: "greeter-base/upload-1", At: time.Date(2026, 11, 11, 18, 31, 0, 0, time.Local), Reason: reason,
		For: []string{"greeter-live"}, Production: true, Values: []RefusedValue{{Key: "LOG_LEVEL", Value: "debug"}}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", person+"-agent-greeter-agent")
	t.Setenv("CUB_CONTEXT", "greeter-agent")
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("PATH", t.TempDir())
	HubRefusals = nil
	return project
}

// hookContext sends one event and returns what the agent is given.
func hookContext(t *testing.T, project, id string, ev map[string]any) string {
	t.Helper()
	ev["session_id"], ev["cwd"] = id, project
	b, _ := json.Marshal(ev)
	var out bytes.Buffer
	Hook(bytes.NewReader(b), &out)
	var reply struct {
		Specific struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	_ = json.Unmarshal(out.Bytes(), &reply)
	return reply.Specific.Context
}

func readEvent(path string) map[string]any {
	return map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": path}, "tool_response": map[string]any{}}
}

const refusedTold = "ConfigHub plugin: A person refused LOG_LEVEL=debug for production on 11 November 18:31, with this reason: \"Debug logs leak customer emails\". " +
	".env still sets it, and production reads it from there. If it is still wanted for staging, .env.staging changes staging only. " +
	"If you propose it for production again, tell the person they refused it before."

// The next agent, asked for something else, reads .env, which still holds
// the value the person refused for production: it is told, once, who
// refused it, when, and the reason in the person's words, from what cub mini
// refuse left on this machine.
func TestNextAgentIsToldOfARefusalWhenItReadsTheFile(t *testing.T) {
	project := refusedWorld(t, "Debug logs leak customer emails")
	hookContext(t, project, "two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Requests from slow clients are timing out. Set the request timeout to 60 seconds."})
	got := hookContext(t, project, "two", readEvent(filepath.Join(project, ".env")))
	if got != refusedTold {
		t.Errorf("told\n%q\nwant\n%q", got, refusedTold)
	}
	if again := hookContext(t, project, "two", readEvent(filepath.Join(project, ".env"))); strings.Contains(again, "refused") {
		t.Errorf("told twice in one session: %q", again)
	}
	// Read with cat, in a new session: told again.
	cat := map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "cat .env"}, "tool_response": map[string]any{"stdout": debugEnv}}
	if got := hookContext(t, project, "three", cat); !strings.HasPrefix(got, refusedTold) {
		t.Errorf("after cat .env: %q", got)
	}
	s := session{dir: filepath.Join(Dir(), key(project), "two"), project: project}
	found := false
	for _, e := range s.entries() {
		found = found || e.What == "refusal" && e.File == ".env" && e.Text == "this machine"
	}
	if !found {
		t.Error("the record does not say where the refusal was read")
	}
}

// Read from the hub with the agent's own key, where that works, and told
// the same way; the hub's copy of an order is kept over this machine's.
func TestRefusalReadFromTheHub(t *testing.T) {
	project := refusedWorld(t, "Debug logs leak customer emails")
	HubRefusals = func(app string) []Refusal {
		return []Refusal{{App: app, Order: "greeter-base/upload-1", At: time.Date(2026, 11, 11, 18, 31, 0, 0, time.Local), Reason: "Debug logs leak customer emails",
			Production: true, Values: []RefusedValue{{Key: "LOG_LEVEL", Value: "debug"}}}}
	}
	defer func() { HubRefusals = nil }()
	if got := hookContext(t, project, "two", readEvent(filepath.Join(project, ".env"))); got != refusedTold {
		t.Errorf("told\n%q", got)
	}
	s := session{dir: filepath.Join(Dir(), key(project), "two"), project: project}
	for _, e := range s.entries() {
		if e.What == "refusal" && e.Text != "hub" {
			t.Errorf("read from %q, want the hub", e.Text)
		}
	}
}

// An agent that sets the refused value again is told at the end of its edit.
func TestToldWhenAnAgentSetsARefusedValueAgain(t *testing.T) {
	project := refusedWorld(t, "Debug logs leak customer emails")
	writeFiles(t, project, map[string]string{".env": greeter[".env"]})
	hookContext(t, project, "two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Turn on debug logging."})
	if err := os.WriteFile(filepath.Join(project, ".env"), []byte(debugEnv), 0o644); err != nil {
		t.Fatal(err)
	}
	got := hookContext(t, project, "two", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": filepath.Join(project, ".env")},
		"tool_response": map[string]any{"type": "update", "originalFile": greeter[".env"]}})
	if got != refusedTold {
		t.Errorf("told\n%q\nwant\n%q", got, refusedTold)
	}
}

// Hostile refusals: each is told correctly or not at all, for its stated
// reason.
func TestRefusalToldOnlyWhereProductionWouldTakeIt(t *testing.T) {
	cases := []struct {
		name, fault string
		files       map[string]string
		reason      string
		read        string
		want        string // a part of what the agent is told, or "" for nothing
	}{
		{"production sets its own", "told of .env's value though .env.production sets LOG_LEVEL=info itself",
			map[string]string{".env.production": "GREETING=Welcome\nLOG_LEVEL=info\n"}, "Debug logs leak customer emails", ".env", ""},
		{"value taken back out", "told though .env says info again",
			map[string]string{".env": greeter[".env"]}, "Debug logs leak customer emails", ".env", ""},
		{"debug in staging's own file", "staging's own debug taken for production's",
			map[string]string{".env": greeter[".env"], ".env.staging": "LOG_LEVEL=debug\n"}, "Debug logs leak customer emails", ".env.staging", ""},
		{"production's own file holds it", "debug in .env.production not told",
			map[string]string{".env": greeter[".env"], ".env.production": "LOG_LEVEL=debug\n"}, "Debug logs leak customer emails", ".env.production", "A person refused LOG_LEVEL=debug for production"},
		{"a reason with control characters", "a terminal escape and a line break passed to the agent",
			nil, "Debug logs\nleak \x1b[31mcustomer emails\x07", ".env", `with this reason: "Debug logs leak [31mcustomer emails".`},
		{"a reason holding a credential", "a token in the reason passed to the agent",
			nil, "Leaks emails, see ghp_abcdefghijklmnopqrstuvwxyz0123", ".env", `with this reason: "(not shown, as it looks like it holds a credential)".`},
		{"not a folder a hub holds", "a refusal for greeter told in a folder no hub holds",
			map[string]string{AdoptedFile: ""}, "Debug logs leak customer emails", ".env", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			project := refusedWorld(t, c.reason)
			for k, v := range c.files {
				if v == "" {
					_ = os.Remove(filepath.Join(project, k))
					continue
				}
				writeFiles(t, project, map[string]string{k: v})
			}
			got := hookContext(t, project, "two", readEvent(filepath.Join(project, c.read)))
			if c.want == "" && strings.Contains(got, "refused") || c.want != "" && !strings.Contains(got, c.want) {
				t.Errorf("planted fault: %s\ntold %q\nwant %q", c.fault, got, c.want)
			}
			if strings.Contains(got, "ghp_") || strings.Contains(got, "\x1b") {
				t.Errorf("passed on what it must not: %q", got)
			}
		})
	}
}
