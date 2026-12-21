package journal

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// RepoEnv turns on keeping the record in the repository, with each commit the
// agent makes. It is off unless set, as the other levels are.
const RepoEnv = "CUB_MINI_RECORD_IN_REPO"

func writingRepo() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(RepoEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// RepoDir is where in a repository the records are kept, one file a session.
const RepoDir = ".cub-mini/changes"

// RepoExt names a record kept in a repository. A record is JSON, but it is not
// named .json: Argo CD, Flux and kubectl apply -R take each .json file in the
// folders they sync for a Kubernetes object, and a record is not one, so a
// sync of the whole repository would fail on it. Records named .json, as
// earlier versions wrote them, are still read.
const RepoExt = ".record"

var gitCommit = regexp.MustCompile(`(^|[;&|(\s])git(\s+-C\s+\S+)?(\s+-c\s+\S+)*\s+commit\b`)

// A RepoRecord is what a session changed in configuration, as it is kept in
// the repository and read by anyone with a checkout. Like a pull request, it
// may be read by many, so it carries each value changed and its reason, and
// what was changed directly on a cluster or a hub; the request, the agent's
// own words and what it only looked at stay on the machine it ran on.
type RepoRecord struct {
	Format  string           `json:"format"`
	Session string           `json:"session"`
	Model   string           `json:"model,omitempty"`
	From    time.Time        `json:"from"`
	To      time.Time        `json:"to"`
	Files   []RepoFile       `json:"files,omitempty"`
	Direct  []Command        `json:"direct,omitempty"`
	Origin  *Origin          `json:"origin,omitempty"`
	Sources []SelectedSource `json:"sources,omitempty"`
}

type RepoFile struct {
	File   string  `json:"file"`
	Kind   string  `json:"kind"`
	Values []Value `json:"values,omitempty"`
	Whole  bool    `json:"whole,omitempty"`
}

// sessionView is the whole session at once: each file's values, from where
// they started to where they ended, with the latest reason given for each,
// whichever turn gave it; and each command that changed something directly.
func sessionView(es []Entry) RepoRecord {
	r := RepoRecord{Format: "cub-mini-changes/1"}
	byFile := map[string]*RepoFile{}
	var order []string
	reasons := map[string]string{}
	for _, e := range es {
		if r.From.IsZero() || e.At.Before(r.From) {
			r.From = e.At
		}
		if e.At.After(r.To) {
			r.To = e.At
		}
		switch e.What {
		case "model":
			r.Model = e.Text
		case "change":
			// The record in the repository is of what the agent did.
			if e.Outside != "" {
				continue
			}
			f := byFile[e.File]
			if f == nil {
				f = &RepoFile{File: e.File, Kind: e.Kind}
				byFile[e.File] = f
				order = append(order, e.File)
			}
			f.Values = merge(f.Values, e.Values)
			f.Whole = f.Whole || e.Whole
		case "reason":
			for _, v := range e.Values {
				reasons[e.File+"\x00"+v.Path] = v.Reason
			}
		case "command":
			if e.Command != nil && e.Command.Changes {
				r.Direct = append(r.Direct, *e.Command)
			}
		}
	}
	for _, name := range order {
		f := byFile[name]
		for i := range f.Values {
			if why := reasons[name+"\x00"+f.Values[i].Path]; why != "" {
				f.Values[i].Reason = why
			}
		}
		if len(f.Values) > 0 || f.Whole {
			r.Files = append(r.Files, *f)
		}
	}
	for i := range r.Direct {
		vs := append([]Value(nil), r.Direct[i].Values...)
		for j := range vs {
			if why := reasons[onTheCluster+"\x00"+vs[j].Path]; why != "" {
				vs[j].Reason = why
			}
		}
		r.Direct[i].Values = vs
	}
	return r
}

// commitRecord runs just before the agent's git commit: it reads any reasons
// the commit message gives, writes the session's record into the repository,
// and stages it, so that the record goes into the commit with the change.
func (s session) commitRecord(command string, now time.Time) error {
	if section := reasonsSection(commitMessage(command)); section != "" {
		if err := s.reasonsFrom(section, now); err != nil {
			return err
		}
	}
	written, err := s.writeRepoRecord()
	if err != nil || written == "" {
		return err
	}
	if out, err := exec.Command("git", append([]string{"-C", gitRoot(s.project), "add", "--"}, repoRecordFiles(gitRoot(s.project), written)...)...).CombinedOutput(); err != nil {
		return fmt.Errorf("git add %s: %s", written, strings.TrimSpace(string(out)))
	}
	return s.add(Entry{At: now, What: "in-repo", Text: written})
}

// writeRepoRecord writes the session's record into the repository's working
// tree, and returns its path from the repository's root, or "" when there is
// nothing to write.
func (s session) writeRepoRecord() (string, error) {
	r := sessionView(s.entries())
	r.Origin = localOrigin(s.project)
	r.Sources = selectedSources(s.project)
	if r.From.IsZero() && len(r.Sources) > 0 {
		r.From, r.To = r.Sources[0].At, r.Sources[len(r.Sources)-1].At
	}
	if len(r.Files) == 0 && len(r.Direct) == 0 && len(r.Sources) == 0 {
		return "", nil
	}
	r.Session = filepath.Base(s.dir)
	root := gitRoot(s.project)
	if root == "" {
		return "", nil
	}
	for i := range r.Files {
		// Named from the repository's root, as Git names them.
		// The two may name one folder differently, through a symlink, as
		// macOS's /tmp and /var are.
		if rel := relPath(root, filepath.Join(s.project, r.Files[i].File)); !filepath.IsAbs(rel) {
			r.Files[i].File = filepath.ToSlash(rel)
		}
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	rel := filepath.Join(RepoDir, r.Session+RepoExt)
	path := filepath.Join(root, rel)
	// This session's record, written by an earlier version, is moved.
	if old := filepath.Join(RepoDir, r.Session+".json"); exists(filepath.Join(root, old)) {
		_ = os.Remove(filepath.Join(root, old))
		_ = exec.Command("git", "-C", root, "rm", "-q", "--cached", "--ignore-unmatch", "--", old).Run()
	}
	if old, err := os.ReadFile(path); err == nil && sameRecord(old, r) {
		s.signRepoLogged(path)
		return rel, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		return "", err
	}
	s.signRepoLogged(path)
	return rel, nil
}

// signRepoLogged signs the record in the repository; a failure is logged, and
// leaves the record as it is, unsigned.
func (s session) signRepoLogged(path string) {
	if _, err := s.signRepoRecord(path); err != nil {
		logError(err)
	}
}

// repoRecordFiles are the record in the repository and its signature, when it
// has one, to stage together.
func repoRecordFiles(root, rel string) []string {
	files := []string{rel}
	if exists(filepath.Join(root, rel+repoSigExt)) {
		files = append(files, rel+repoSigExt)
	}
	return files
}

// reasonsFrom reads reasons for any value changed in the session, from the
// Reasons section of a commit message.
func (s session) reasonsFrom(section string, now time.Time) error {
	var cs []changed
	seen := map[changed]bool{}
	for _, e := range s.entries() {
		if e.What != "change" {
			continue
		}
		for _, v := range e.Values {
			c := changed{e.File, v.Path}
			if !seen[c] {
				seen[c] = true
				cs = append(cs, c)
			}
		}
	}
	reasons := readReasons(s.clean(section), cs)
	byFile := map[string][]Value{}
	var files []string
	for _, c := range cs {
		if r, ok := reasons[c]; ok {
			if _, there := byFile[c.file]; !there {
				files = append(files, c.file)
			}
			byFile[c.file] = append(byFile[c.file], Value{Path: c.path, Reason: r})
		}
	}
	for _, f := range files {
		if err := s.add(Entry{At: now, What: "reason", File: f, Values: byFile[f]}); err != nil {
			return err
		}
	}
	return nil
}

func gitRoot(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// RepoRecords reads the records kept in a repository, oldest first.
func RepoRecords(project string) []RepoRecord {
	root := gitRoot(project)
	if root == "" {
		root = project
	}
	paths, _ := filepath.Glob(filepath.Join(root, RepoDir, "*"+RepoExt))
	older, _ := filepath.Glob(filepath.Join(root, RepoDir, "*.json"))
	paths = append(paths, older...)
	var out []RepoRecord
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var r RepoRecord
		if json.Unmarshal(b, &r) == nil && r.Session != "" {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].From.Before(out[j].From) })
	return out
}

// entries turns a record kept in a repository back into a session's record,
// so that it is shown as one kept on this machine is.
func (r RepoRecord) entries() []Entry {
	es := []Entry{{At: r.From, What: "model", Text: r.Model}}
	for _, f := range r.Files {
		es = append(es, Entry{At: r.From, What: "change", File: f.File, Kind: f.Kind, Values: f.Values, Whole: f.Whole})
	}
	for i := range r.Direct {
		c := r.Direct[i]
		es = append(es, Entry{At: r.To, What: "command", Command: &c})
	}
	return es
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// sameRecord says whether a record already written says what r says. When it
// was written, the session's model and its end may not have been known yet;
// those alone are not a change, so a record committed with the change is not
// written again, and does not turn up in someone else's next commit.
func sameRecord(old []byte, r RepoRecord) bool {
	var was RepoRecord
	if json.Unmarshal(old, &was) != nil {
		return false
	}
	was.Model, was.From, was.To = r.Model, r.From, r.To
	a, _ := json.Marshal(was)
	b, _ := json.Marshal(r)
	return string(a) == string(b)
}

// commitMessage is the message a git commit command gives, from its -m and
// --message arguments or the heredoc they read, and nothing of the commands
// around it: an agent often chains "&& git status" after a commit.
func commitMessage(command string) string {
	loc := gitCommit.FindStringIndex(command)
	if loc == nil {
		return ""
	}
	rest := command[loc[1]:]
	// A message from a heredoc, as in -m "$(cat <<'EOF' ... EOF)".
	if m := commitHeredoc.FindStringSubmatchIndex(rest); m != nil {
		tag := rest[m[2]:m[3]]
		body := rest[m[1]:]
		if i := strings.Index(body, "\n"+tag+"\n"); i >= 0 {
			return strings.TrimPrefix(body[:i], "\n")
		}
		if strings.HasSuffix(body, "\n"+tag) {
			return strings.TrimPrefix(strings.TrimSuffix(body, "\n"+tag), "\n")
		}
	}
	words := commandWords(rest)
	var parts []string
	for i := 0; i < len(words); i++ {
		w := words[i]
		switch {
		case w == "-m" || w == "--message":
			if i+1 < len(words) {
				parts = append(parts, words[i+1])
				i++
			}
		case strings.HasPrefix(w, "--message="):
			parts = append(parts, strings.TrimPrefix(w, "--message="))
		case strings.HasPrefix(w, "-m") && len(w) > 2:
			parts = append(parts, w[2:])
		}
	}
	return strings.Join(parts, "\n\n")
}

var commitHeredoc = regexp.MustCompile(`<<-?\s*['"]?([A-Za-z_]+)['"]?[^\n]*`)

// commandWords splits a command into words as a shell would, honouring quotes
// and backslashes, up to the first unquoted ;, &, | or newline, where the
// command ends.
func commandWords(s string) []string {
	var words []string
	var cur strings.Builder
	in := false
	var quote rune
	escaped := false
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case r == '\\' && quote != '\'':
			escaped = true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == ';' || r == '&' || r == '|' || r == '\n':
			if in {
				words = append(words, cur.String())
			}
			return words
		case r == ' ' || r == '\t':
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if in {
		words = append(words, cur.String())
	}
	return words
}
