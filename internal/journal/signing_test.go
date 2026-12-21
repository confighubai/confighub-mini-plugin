package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Each turn is signed at its end, with nothing shown and no time to speak of;
// verify then says the record is unchanged, and says so no longer once an
// entry is edited, a signature taken out, or a signature's payload altered.
func TestRecordSignedEachTurnAndTamperingShows(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_SIGN", "")
	t.Setenv("CUB_MINI_TIPS", "0")
	k8s := filepath.Join(proj, "k8s", "api.yaml")
	if err := os.MkdirAll(filepath.Dir(k8s), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(replicas string) {
		if err := os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: "+replicas+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	send := func(ev map[string]any) string {
		ev["session_id"], ev["cwd"] = "s1", proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	turn := func(asked, from, to string) (string, time.Duration) {
		send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": asked})
		send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": k8s}})
		write(to)
		send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
			"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: " + from, "new_string": "replicas: " + to}})
		start := time.Now()
		out := send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})
		return out, time.Since(start)
	}
	write("2")
	out, took := turn("Friday's sale: 4 replicas", "2", "4")
	if out != "" {
		t.Errorf("the end of the turn said something: %q", out)
	}
	if took > 500*time.Millisecond {
		t.Errorf("the end of the turn took %v", took)
	}
	turn("Now 6", "4", "6")

	dir := filepath.Join(Dir(), key(Project(proj)), "s1")
	lines := signedLines(dir)
	entryLines := strings.Count(mustRead(t, filepath.Join(dir, "entries.jsonl")), "\n")
	if len(lines) != entryLines {
		t.Fatalf("%d signatures for %d entries: each entry is signed as it is written", len(lines), entryLines)
	}
	st, err := openEnvelope(lines[0])
	if err != nil {
		t.Fatal(err)
	}
	if st.PredicateType != turnPredicate || st.Type != statementType || !strings.HasSuffix(st.Subject[0].Name, "entries.jsonl") {
		t.Errorf("statement: %+v", st)
	}
	var first turnStatement
	for _, l := range lines {
		st, _ := openEnvelope(l)
		var ts turnStatement
		_ = json.Unmarshal(st.Predicate, &ts)
		if len(ts.Values) > 0 {
			first = ts
			break
		}
	}
	if len(first.Values) != 1 || first.Values[0].New != "4" || first.Values[0].Path != "Deployment/api/spec.replicas" || first.Asked != 1 {
		t.Errorf("turn 1's change: %+v", first)
	}
	verify := func() string {
		var out bytes.Buffer
		Verify(Project(proj), &out)
		return out.String()
	}
	if got := verify(); !strings.Contains(got, "ok   session s1: 2 turns signed, unchanged since") {
		t.Errorf("verify:\n%s", got)
	}

	entries := filepath.Join(dir, "entries.jsonl")
	data, _ := os.ReadFile(entries)
	if err := os.WriteFile(entries, bytes.Replace(data, []byte(`"new":"4"`), []byte(`"new":"3"`), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := verify(); !strings.Contains(got, "NOT  session s1: changed after it was signed") {
		t.Errorf("an edited entry not caught:\n%s", got)
	}
	_ = os.WriteFile(entries, data, 0o600)

	signed := filepath.Join(dir, signedFile)
	all, _ := os.ReadFile(signed)
	if err := os.WriteFile(signed, append(lines[1], '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := verify(); !strings.Contains(got, "does not follow the one signed before it") {
		t.Errorf("a signature taken out not caught:\n%s", got)
	}
	var env envelope
	_ = json.Unmarshal(lines[0], &env)
	env.Payload = strings.Replace(env.Payload, env.Payload[10:14], "AAAA", 1)
	forged, _ := json.Marshal(env)
	_ = os.WriteFile(signed, append(append(forged, '\n'), all[len(lines[0])+1:]...), 0o600)
	if got := verify(); !strings.Contains(got, "NOT ") {
		t.Errorf("an altered signature not caught:\n%s", got)
	}
	_ = os.WriteFile(signed, all, 0o600)

	// The last signature taken out: the folder's list of signatures still
	// has it, so it is not taken for a write still under way.
	_ = os.WriteFile(signed, all[:bytes.LastIndex(bytes.TrimSuffix(all, []byte("\n")), []byte("\n"))+1], 0o600)
	if got := verify(); !strings.Contains(got, "NOT  session s1: cut back") {
		t.Errorf("the last signature taken out not caught:\n%s", got)
	}
	_ = os.WriteFile(signed, all, 0o600)

	// The record emptied, its signatures left.
	_ = os.WriteFile(entries, nil, 0o600)
	if got := verify(); !strings.Contains(got, "NOT  session s1: its record is gone") {
		t.Errorf("an emptied record not caught:\n%s", got)
	}
	_ = os.WriteFile(entries, data, 0o600)

	// Another key in the machine's key's place: what it signed is not this
	// machine's, and a turn signed with it does not follow the turns before.
	mine, _ := os.ReadFile(keyPath())
	_ = os.Remove(keyPath())
	if _, err := signingKey(); err != nil {
		t.Fatal(err)
	}
	if got := verify(); !strings.Contains(got, "not this machine's key") {
		t.Errorf("a record signed with another key not caught:\n%s", got)
	}
	turn("Now 8", "6", "8")
	_ = os.WriteFile(keyPath(), mine, 0o600)
	if got := verify(); !strings.Contains(got, "turn 3 (signature") || !strings.Contains(got, "was signed with key") {
		t.Errorf("a turn signed with another key not caught:\n%s", got)
	}
}

// A turn made with signing turned off, after turns that were signed, is said
// to be unsigned, and why; a record never signed is not a failure.
func TestSigningTurnedOffIsSaid(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_TIPS", "0")
	k8s := filepath.Join(proj, "api.yaml")
	turn := func(session, asked, to string) {
		send := func(ev map[string]any) {
			ev["session_id"], ev["cwd"] = session, proj
			b, _ := json.Marshal(ev)
			Hook(bytes.NewReader(b), &bytes.Buffer{})
		}
		send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": asked})
		send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": k8s}})
		_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: "+to+"\n"), 0o600)
		send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": k8s}})
		send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})
	}
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"), 0o600)
	t.Setenv("CUB_MINI_SIGN", "0")
	turn("never", "Friday: 3", "3")
	t.Setenv("CUB_MINI_SIGN", "")
	turn("signed", "Friday: 4", "4")
	t.Setenv("CUB_MINI_SIGN", "0")
	turn("signed", "now 6", "6")
	var out bytes.Buffer
	ok := Verify(Project(proj), &out)
	got := out.String()
	if ok || !strings.Contains(got, "not signed since") || !strings.Contains(got, "CUB_MINI_SIGN=0") {
		t.Errorf("signing turned off part way:\n%s", got)
	}
	if !strings.Contains(got, "--   session never: "+notSignedBefore) {
		t.Errorf("a record never signed:\n%s", got)
	}
}

// With the record kept in the repository, its signature is written and staged
// beside it; the review says the records are signed and unchanged, and names
// one changed after.
func TestRepoRecordSignedAndReviewSaysSo(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_RECORD_IN_REPO", "1")
	t.Setenv("CUB_MINI_SIGN", "")
	t.Setenv("CUB_MINI_TIPS", "0")
	git := func(args ...string) {
		c := exec.Command("git", append([]string{"-C", proj, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	git("init", "-q")
	k8s := filepath.Join(proj, "api.yaml")
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"), 0o600)
	git("add", "-A")
	git("commit", "-qm", "api")
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "r1", proj
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), &bytes.Buffer{})
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "4 replicas for the sale"})
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 4\n"), 0o600)
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 2", "new_string": "replicas: 4"}})
	send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Set 4."})

	record := filepath.Join(proj, RepoDir, "r1"+RepoExt)
	if _, err := os.Stat(record + repoSigExt); err != nil {
		t.Fatalf("no signature beside the record: %v", err)
	}
	staged, _ := exec.Command("git", "-C", proj, "diff", "--cached", "--name-only").Output()
	if !strings.Contains(string(staged), "r1"+RepoExt+repoSigExt) {
		t.Errorf("the signature is not staged: %s", staged)
	}
	if got := repoRecordsLine(proj, false); got != "Records in the repository: 1 signed and unchanged." {
		t.Errorf("review line: %q", got)
	}
	b, _ := os.ReadFile(record)
	_ = os.WriteFile(record, bytes.Replace(b, []byte(`"4"`), []byte(`"3"`), 1), 0o644)
	if got := repoRecordsLine(proj, true); !strings.Contains(got, "changed after it was signed") || !strings.HasPrefix(got, "**") {
		t.Errorf("a changed record not named: %q", got)
	}
}

// CUB_MINI_SIGN=0 signs nothing.
func TestSigningOff(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("CUB_MINI_SIGN", "0")
	s := session{dir: filepath.Join(Dir(), key(proj), "off"), project: proj}
	if err := s.add(Entry{At: time.Now(), What: "prompt", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := s.signTurn(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, signedFile)); err == nil {
		t.Errorf("signed with CUB_MINI_SIGN=0")
	}
	if _, err := os.Stat(keyPath()); err == nil {
		t.Errorf("a key made with CUB_MINI_SIGN=0")
	}
}
