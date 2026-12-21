package journal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeRecord(t *testing.T, project, session string, entries ...Entry) {
	t.Helper()
	dir := filepath.Join(Dir(), key(project), session)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, e := range entries {
		b, _ := json.Marshal(e)
		lines = append(lines, string(b))
	}
	if err := os.WriteFile(filepath.Join(dir, "entries.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

// Which files an agent wrote is read from the record: the first change an
// agent made to one of them, with its session and model. A change made
// outside an agent session, to another file, or in another folder is not.
func TestAgentWroteReadsTheFirstAgentChangeFromTheRecord(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	project, other := t.TempDir(), t.TempDir()
	at := time.Date(2026, 11, 11, 10, 2, 0, 0, time.UTC)
	writeRecord(t, project, "outside-session", Entry{At: at.Add(-time.Hour), What: "change", File: filepath.Join(project, ".env"), Outside: "edited by hand"})
	writeRecord(t, project, "other-files", Entry{At: at.Add(-time.Minute), What: "change", File: filepath.Join(project, ".env.staging")})
	writeRecord(t, other, "other-folder", Entry{At: at.Add(-2 * time.Hour), What: "change", File: filepath.Join(other, ".env")})
	if _, wrote := AgentWrote(project, []string{".env", ".env.production"}); wrote {
		t.Fatal("a hand edit, another file or another folder was taken as an agent's write")
	}
	writeRecord(t, project, "1a2b3c4d5e6f", Entry{At: at, What: "model", Text: "claude-test"}, Entry{At: at, What: "change", File: filepath.Join(project, ".env")})
	w, wrote := AgentWrote(project, []string{".env", ".env.production"})
	if !wrote || w.Session != "1a2b3c4d5e6f" || w.File != ".env" || w.Model != "claude-test" {
		t.Fatalf("the agent's write was not found: %+v", w)
	}
	if who := w.Who(); who != "an agent (claude-test) in session 1a2b3c4d, 2026-11-11 10:02 UTC, in .env" {
		t.Fatalf("named as %q", who)
	}
}
