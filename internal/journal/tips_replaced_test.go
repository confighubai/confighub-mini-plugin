package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The most common way a plugin user loses a value: one session gives the api 4
// replicas for the sale, the next cuts it to 1, and Git keeps only the 1. At the
// end of that second turn the person, not the agent, is told what was set
// before and why, once; why and the review say it too, under their answers.
func TestTipWhenAnEarlierValueIsReplaced(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_TIPS", "")
	t.Setenv(KeepEnv, "")
	// A week on from the folder's first moment: with no hub here, the offer
	// of one waits that long.
	ageTips(t, proj)
	k8s := filepath.Join(proj, "k8s", "api.yaml")
	if err := os.MkdirAll(filepath.Dir(k8s), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(replicas string) {
		if err := os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: "+replicas+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	send := func(session string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = session, proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	turn := func(session, asked, from, to string) string {
		send(session, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": asked})
		send(session, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": k8s}})
		write(to)
		send(session, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
			"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: " + from, "new_string": "replicas: " + to}})
		return send(session, map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})
	}
	message := func(out string) string {
		var m struct {
			SystemMessage string `json:"systemMessage"`
		}
		_ = json.Unmarshal([]byte(out), &m)
		return m.SystemMessage
	}
	why := func() string {
		var out bytes.Buffer
		if err := Changes([]string{"--dir", proj, "--why", "replicas"}, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	write("2")
	if got := message(turn("first", "Friday's flash sale: give the api 4 replicas", "2", "4")); strings.Contains(got, "earlier agent session") {
		t.Errorf("a tip with no earlier session: %s", got)
	}
	if got := why(); strings.Contains(got, "confighub mini keeps") {
		t.Errorf("the line under why, with one session:\n%s", got)
	}

	got := message(turn("second", "We're over budget: cut the api to 1 replica", "4", "1"))
	for _, want := range []string{
		"ConfigHub plugin: Deployment/api/spec.replicas",
		`Deployment/api/spec.replicas in k8s/api.yaml is now 1. An earlier agent session set it to 4, when asked: "Friday's flash sale: give the api 4 replicas".`,
		"Git keeps only the latest value, and not why",
		"CUB_MINI_TIPS=0",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in the tip:\n%s", want, got)
		}
	}
	if again := message(turn("third", "Put it back to 2", "1", "2")); again != "" {
		t.Errorf("shown again within the week: %s", again)
	}

	if got := why(); !strings.Contains(got, "Git keeps only the latest of these values, and not why. confighub mini keeps each one with its reason") {
		t.Errorf("no line under why:\n%s", got)
	}
	t.Setenv("CUB_MINI_TIPS", "0")
	if got := why(); strings.Contains(got, "confighub mini keeps") {
		t.Errorf("the line under why with CUB_MINI_TIPS=0:\n%s", got)
	}
	t.Setenv("CUB_MINI_TIPS", "")
	t.Setenv(KeepEnv, "1")
	if got := why(); strings.Contains(got, "confighub mini keeps") {
		t.Errorf("the line under why while keeping changes in a hub:\n%s", got)
	}
}

// The terminal review says what a hub would keep under its "this change undoes"
// list (and not with tips off), while PR markdown comments stay clean and rely
// on the single bottom attribution footer.
func TestHubLineUnderTheReviewsUndos(t *testing.T) {
	t.Setenv("CUB_MINI_TIPS", "")
	t.Setenv(KeepEnv, "")
	undos := []reviewUndo{{file: "k8s/api.yaml", path: "Deployment/api/spec.replicas", to: "2",
		git: &earlier{commit: "accf5fd", author: "agent", date: "2026-10-26", reason: "Friday flash sale"}}}
	var termOut bytes.Buffer
	writeUndos(&termOut, undos, false)
	if !strings.Contains(termOut.String(), "confighub mini keeps each one with its reason") {
		t.Errorf("markdown=false: no line under the undos:\n%s", termOut.String())
	}
	var mdOut bytes.Buffer
	writeUndos(&mdOut, undos, true)
	if strings.Contains(mdOut.String(), "confighub mini") {
		t.Errorf("markdown=true should not inject legacy confighub mini nag into PR comments:\n%s", mdOut.String())
	}
	t.Setenv("CUB_MINI_TIPS", "0")
	var out bytes.Buffer
	writeUndos(&out, undos, false)
	if strings.Contains(out.String(), "confighub mini") {
		t.Errorf("the line with CUB_MINI_TIPS=0:\n%s", out.String())
	}
	out.Reset()
	writeUndos(&out, nil, true)
	if out.Len() != 0 {
		t.Errorf("a line with nothing undone: %q", out.String())
	}
}
