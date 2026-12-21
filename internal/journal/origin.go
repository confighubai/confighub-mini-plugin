package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Origin is the starting point observed before the first recorded request.
// It is provenance, not a claim that the repository was cloned in this session
// or that its contents were unmodified. Requests remain in the session record.
type Origin struct {
	At         time.Time `json:"at"`
	Session    string    `json:"session"`
	Repository string    `json:"repository,omitempty"`
	Commit     string    `json:"commit,omitempty"`
	Dirty      bool      `json:"dirty,omitempty"`
}

func originPath(project string) string {
	return filepath.Join(Dir(), key(project), "origin.record")
}

func localOrigin(project string) *Origin {
	for _, dir := range projectJournalDirs(project) {
		b, err := os.ReadFile(filepath.Join(dir, "origin.record"))
		if err != nil {
			continue
		}
		var o Origin
		if json.Unmarshal(b, &o) == nil {
			return &o
		}
	}
	return nil
}

// recordOrigin runs once, before the agent can change a file. The metadata is
// retained independently of the 30-day session history and removed by forget.
func (s session) recordOrigin(now time.Time) error {
	path := originPath(s.project)
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	o := Origin{At: now.UTC(), Session: filepath.Base(s.dir)}
	git := func(args ...string) string {
		b, err := exec.Command("git", append([]string{"-C", s.project}, args...)...).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	// No command asks a remote server anything. An empty or non-Git folder
	// simply has no revision; its first request remains in the usual record.
	o.Commit = git("rev-parse", "--verify", "HEAD")
	if o.Commit != "" {
		o.Repository = s.clean(originRepository(git("remote", "get-url", "origin")))
		o.Dirty = git("status", "--porcelain", "--untracked-files=normal") != ""
	}
	// An opt-in record carried with the repository keeps the earlier starting
	// point, rather than calling the recipient's current HEAD the origin.
	for _, r := range RepoRecords(s.project) {
		if r.Origin != nil && r.Origin.At.Before(o.At) {
			o = *r.Origin
		}
	}
	b, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	_, err = s.signRepoRecord(path)
	if err == nil {
		CountFlow("P13")
	}
	return err
}

// Keep a repository identifier, never URL passwords, tokens, fragments or
// local filesystem paths. SSH's user is transport authentication, not origin.
func originRepository(remote string) string {
	if !strings.Contains(remote, "://") {
		at := strings.Index(remote, "@")
		colon := strings.Index(remote, ":")
		if at < 0 || colon < at {
			return ""
		}
		remote = "ssh://" + remote[:colon] + "/" + remote[colon+1:]
	}
	u, err := url.Parse(remote)
	if err != nil || u.Host == "" {
		return ""
	}
	switch u.Scheme {
	case "https", "http", "ssh", "git":
	default:
		return ""
	}
	return strings.TrimSuffix(u.Host+u.EscapedPath(), ".git")
}

func writeOrigin(w io.Writer, o *Origin, markdown bool) {
	if o == nil {
		return
	}
	label := "Starting point:"
	if markdown {
		label = "**Starting point:**"
	}
	if o.Commit == "" {
		fmt.Fprintf(w, "%s no Git revision was available before the first recorded request.\n\n", label)
		return
	}
	repo := o.Repository
	if repo == "" {
		repo = "local Git repository"
	}
	state := ""
	if o.Dirty {
		state = "; uncommitted files were present"
	}
	fmt.Fprintf(w, "%s %s at %s (first observed %s%s).\n\n", label, repo, o.Commit, o.At.Format(time.RFC3339), state)
}
