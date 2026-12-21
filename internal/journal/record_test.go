package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Two agent sessions change the replicas, one with a reason; a person changes
// them by hand, noticed by a third session; and the file is changed again after
// the last record. The history has each change in order, described by its
// reason, its request, or as changed outside a session, and the base is the
// file as it was before the first.
func TestRecordHistory(t *testing.T) {
	cfg, repo := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@x"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	k8s := filepath.Join(repo, "api.yaml")
	write := func(replicas string) {
		_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api\nspec:\n  replicas: "+replicas+"\n"), 0o644)
	}
	write("2")
	git("init", "-q")
	git("add", "-A")
	git("commit", "-qm", "start")
	send := func(session string, ev map[string]any) {
		ev["session_id"], ev["cwd"] = session, repo
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	edit := func(session, from, to string) {
		write(to)
		send(session, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: " + from, "new_string": "replicas: " + to}})
	}
	send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Four replicas for the sale."})
	edit("first", "2", "4")
	send("first", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done.\n\nReasons:\n- api.yaml Deployment/api/spec.replicas: the sale quadruples traffic"})
	time.Sleep(10 * time.Millisecond)
	send("second", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Over budget: one replica."})
	edit("second", "4", "1")
	time.Sleep(10 * time.Millisecond)
	write("3")
	send("third", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "anything"})
	time.Sleep(10 * time.Millisecond)
	write("6")

	if err := NoticeOutside(Project(repo)); err != nil {
		t.Fatal(err)
	}
	files := RecordHistory(Project(repo))
	if len(files) != 1 {
		t.Fatalf("%d files, not 1: %+v", len(files), files)
	}
	f := files[0]
	var got []string
	for _, st := range f.Steps {
		for _, v := range st.Values {
			got = append(got, v.Old+"→"+v.New+" "+ChangeDesc(st, v))
		}
	}
	want := []string{"2→4 ", "4→1 Asked: Over budget: one replica.", "1→3 Changed outside an agent session, by hand, or by another program", "3→6 Changed outside an agent session, by hand, or by another program"}
	if len(got) != len(want) {
		t.Fatalf("steps:\n%s", strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("step %d is %q, not %q...", i, got[i], want[i])
		}
	}
	if !strings.Contains(got[1], "(agent session second, ") || !strings.Contains(got[3], "(noticed ") {
		t.Errorf("no session, or when it was noticed: %s / %s", got[1], got[3])
	}
	if again := NoticeOutside(Project(repo)); again != nil || len(RecordHistory(Project(repo))[0].Steps) != 4 {
		t.Error("a change outside a session is recorded twice")
	}
	before, err := Before(f.KeepFile)
	if err != nil || !strings.Contains(string(before), "replicas: 2") {
		t.Errorf("the base is not the file before the first change: %v\n%s", err, before)
	}
	if args, why := SetArgsTo(f.KeepFile, f.Steps[1].Values[0]); why != "" || args[len(args)-1] != "1" {
		t.Errorf("not set to the change's value: %v %s", args, why)
	}

	if !CopiedThrough(Project(repo), "hub", "c").IsZero() {
		t.Error("copied before anything was")
	}
	at := f.Steps[1].At
	if err := NoteCopied(Project(repo), "hub", "c", at); err != nil {
		t.Fatal(err)
	}
	if !CopiedThrough(Project(repo), "hub", "c").Equal(at) || !CopiedThrough(Project(repo), "other", "c").IsZero() {
		t.Error("what was copied is not kept by hub and Component")
	}
}

func TestAgentNoteNamesTheModel(t *testing.T) {
	at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.Local)
	if got := AgentNote("claude-sonnet-5-5", "ab12", at); got != "(agent claude-sonnet-5-5, session ab12, 2 November 2026 09:00)" {
		t.Errorf("got %q", got)
	}
	if got := AgentNote("", "ab12", at); got != "(agent session ab12, 2 November 2026 09:00)" {
		t.Errorf("got %q", got)
	}
}
