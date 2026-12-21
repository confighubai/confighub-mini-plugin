package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type SessionEvidence struct {
	EnvEdits int
	Prompt   string
}

// SessionView exposes only the already-redacted request and count of agent env
// edits. It neither reads a transcript nor exports a tool's returned content.
func SessionView(project, id string) SessionEvidence {
	var view SessionEvidence
	if id == "" || filepath.Base(id) != id || id == "." || id == ".." {
		return view
	}
	dir := filepath.Join(Dir(), key(project), id)
	if _, err := os.Stat(filepath.Join(dir, "entries.jsonl")); err != nil {
		for _, cand := range projectJournalDirs(project) {
			alt := filepath.Join(cand, id)
			if _, err := os.Stat(filepath.Join(alt, "entries.jsonl")); err == nil {
				dir = alt
				break
			}
		}
	}
	s := session{dir: dir, project: project}
	for _, entry := range s.entries() {
		if entry.What == "prompt" {
			view.Prompt = entry.Text
		}
		name := filepath.Base(entry.File)
		if entry.What == "change" && entry.Outside == "" && (name == ".env" || strings.HasPrefix(name, ".env.") || name == "app.env") {
			view.EnvEdits++
		}
	}
	return view
}

func HubSuggestionsDeclined(project string) bool { return hubSuggestionsOff(project) }

// AgentWrite is the first change an agent made, in this machine's record, to
// one of an app's settings files.
type AgentWrite struct {
	Session string
	At      time.Time
	File    string
	Model   string
}

// AgentWrote says whether the record kept in this cub configuration holds a
// change an agent made to one of files in project, and the first such. A
// change made outside an agent session is not an agent's. With no record,
// as where the plugin was installed after the files were written, it says
// no: the files are taken as the person's own.
func AgentWrote(project string, files []string) (AgentWrite, bool) {
	return AgentWroteIn(project, project, files)
}

// AgentWroteIn is AgentWrote for files in dir, read from the record kept for
// project, the folder the agent's session worked in, which holds dir.
func AgentWroteIn(project, dir string, files []string) (AgentWrite, bool) {
	want := map[string]bool{}
	for _, f := range files {
		want[f] = true
	}
	var first AgentWrite
	found := false
	canonDir := canonicalPath(dir)
	canonProject := canonicalPath(project)
	seen := map[string]bool{}
	for _, root := range projectJournalDirs(project) {
		for _, session := range sessionsIn(root) {
			base := filepath.Base(session)
			if seen[base] {
				continue
			}
			seen[base] = true
			model := ""
			for _, entry := range readEntries(filepath.Join(session, "entries.jsonl")) {
				if entry.What == "model" {
					model = entry.Text
				}
				if entry.What != "change" || entry.Outside != "" || !want[filepath.Base(entry.File)] {
					continue
				}
				// The record names a file in the project by its path from there.
				file := entry.File
				if !filepath.IsAbs(file) {
					file = filepath.Join(canonProject, file)
				}
				if d := canonicalPath(filepath.Dir(file)); d != canonDir {
					continue
				}
				if !found || entry.At.Before(first.At) {
					first = AgentWrite{Session: base, At: entry.At, File: filepath.Base(entry.File), Model: model}
					found = true
				}
			}
		}
	}
	return first, found
}

// Who names the agent and its session, for a person reading a receipt.
func (w AgentWrite) Who() string {
	session := w.Session
	if len(session) > 8 {
		session = session[:8]
	}
	who := "an agent"
	if w.Model != "" {
		who += " (" + w.Model + ")"
	}
	return fmt.Sprintf("%s in session %s, %s, in %s", who, session, w.At.UTC().Format("2006-01-02 15:04 UTC"), w.File)
}

// RecordAltered says whether this machine's record of project, kept in this
// cub configuration, was altered, as cub mini changes --verify reports it,
// and where. A record that was altered cannot say which files an agent did
// not write. A record never signed, or still being written, is not altered.
func RecordAltered(project string) (string, bool) {
	for _, v := range verifyFolder(project, verifyClock()) {
		if v.ok || v.pending || v.what == notSignedBefore || v.what == "not signed" || strings.HasPrefix(v.what, notSignedOff) {
			continue
		}
		return v.where, true
	}
	return "", false
}
