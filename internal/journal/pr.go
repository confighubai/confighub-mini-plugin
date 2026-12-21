package journal

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// PREnv turns on writing the record into the agent's pull requests. It is off
// unless set, as the other levels are.
const PREnv = "CUB_MINI_PULL_REQUEST"

func writingPRs() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(PREnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// The record sits between these markers in a pull request's description, so it
// can be replaced without touching anything the agent or a person wrote.
const (
	prStart = "<!-- cub mini changes: start -->"
	prEnd   = "<!-- cub mini changes: end -->"
	prMax   = 20000
)

var (
	prCreate = regexp.MustCompile(`(^|[;&|(\s])gh\s+pr\s+create\b`)
	prURL    = regexp.MustCompile(`https://[^\s/]+/[^\s/]+/[^\s/]+/pull/\d+`)
)

// pullRequests notes a pull request the agent opened, and starts writing the
// record into it. It is written again at the end of each turn, once the turn's
// reasons are in.
func (s session) pullRequests(command, stdout string, now time.Time) error {
	if !prCreate.MatchString(command) {
		return nil
	}
	u := prURL.FindString(stdout)
	if u == "" {
		return nil
	}
	if err := s.add(Entry{At: now, What: "pr", Text: u}); err != nil {
		return err
	}
	return writeLater(s.project, filepath.Base(s.dir), u)
}

func (s session) prs() []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range s.entries() {
		if e.What == "pr" && !seen[e.Text] {
			seen[e.Text] = true
			out = append(out, e.Text)
		}
	}
	return out
}

// writeLater writes the record into a pull request in the background, so that
// the agent does not wait for GitHub.
func writeLater(project, session, url string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Join(Dir(), key(project), session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(dir, "pr.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(self, "mini", "hook", "pr", project, session, url)
	cmd.Dir = project
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// WritePR puts the session's record into the pull request's description, in
// place of the one written before, and notes in the record what it did.
func WritePR(project, session, url string) {
	s := session0(project, session)
	note := func(text string) { _ = s.add(Entry{At: time.Now(), What: "pr-written", Text: url + ": " + text}) }
	section := PRSection(s.entries())
	gh := func(args ...string) ([]byte, error) {
		cmd := exec.Command("gh", args...)
		cmd.Dir = project
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("gh %s: %s", args[1], strings.TrimSpace(firstOf(stderr.String(), err.Error())))
		}
		return out, nil
	}
	body, err := gh("pr", "view", url, "--json", "body", "--jq", ".body")
	if err != nil {
		note("not written: " + err.Error())
		return
	}
	updated := withSection(strings.TrimRight(string(body), "\n"), section)
	if updated == strings.TrimRight(string(body), "\n") {
		return
	}
	f, err := os.CreateTemp("", "cub-mini-pr-*.md")
	if err != nil {
		note("not written: " + err.Error())
		return
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(updated); err != nil {
		note("not written: " + err.Error())
		return
	}
	f.Close()
	if _, err := gh("pr", "edit", url, "--body-file", f.Name()); err != nil {
		note("not written: " + err.Error())
		return
	}
	if section == "" {
		note("the record was taken out: nothing in its configuration is changed")
		return
	}
	note("the record was written into its description")
}

func firstOf(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return strings.SplitN(strings.TrimSpace(x), "\n", 2)[0]
		}
	}
	return ""
}

// withSection replaces the record in a description, adds it at the end, or
// takes it out when there is none to write.
func withSection(body, section string) string {
	if i := strings.Index(body, prStart); i >= 0 {
		if j := strings.Index(body[i:], prEnd); j >= 0 {
			rest := strings.TrimLeft(body[i+j+len(prEnd):], "\n")
			before := strings.TrimRight(body[:i], "\n")
			switch {
			case section == "" && rest == "":
				return before
			case section == "":
				return before + "\n\n" + rest
			case rest == "":
				return before + "\n\n" + section
			}
			return before + "\n\n" + section + "\n\n" + rest
		}
	}
	if section == "" {
		return body
	}
	if strings.TrimSpace(body) == "" {
		return section
	}
	return body + "\n\n" + section
}

// PRSection is the record as it goes into a pull request: each configuration
// value changed in the session, with its reason, and anything changed directly
// on a cluster or a hub. A pull request may be read by more people than the
// person who asked, so the request, the agent's own words and what it only
// looked at stay in the record and out of the pull request.
func PRSection(es []Entry) string {
	view := sessionView(es)
	direct := view.Direct
	var b strings.Builder
	for _, x := range view.Files {
		fmt.Fprintf(&b, "\n`%s` (%s)\n\n", x.File, x.Kind)
		if len(x.Values) == 0 {
			b.WriteString("Changed; not read as values.\n")
			continue
		}
		why := false
		for _, v := range x.Values {
			why = why || v.Reason != ""
		}
		if why {
			b.WriteString("| Value | Was | Now | Why |\n|---|---|---|---|\n")
		} else {
			b.WriteString("| Value | Was | Now |\n|---|---|---|\n")
		}
		for _, v := range x.Values {
			was, now := cell(show(v.Old)), cell(show(v.New))
			if v.Hidden {
				was, now = "not recorded", "changed; it looks like a credential"
			}
			if why {
				fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", v.Path, was, now, cell(v.Reason))
			} else {
				fmt.Fprintf(&b, "| `%s` | %s | %s |\n", v.Path, was, now)
			}
		}
	}
	if len(direct) > 0 {
		b.WriteString("\n**Changed directly, not in a file:**\n\n")
		for _, c := range direct {
			where := ""
			if c.Target != "" {
				where = " (" + c.Target + ")"
			}
			if c.Failed {
				where += ", failed"
			} else if c.LineFailed {
				where += ", in a line that failed"
			}
			if c.Via != "" {
				where += ", in " + c.Via
			}
			fmt.Fprintf(&b, "- `%s`%s\n", c.Command, where)
			for _, v := range c.Values {
				if c.Failed {
					break
				}
				fmt.Fprintf(&b, "    - `%s` %s\n", v.Path, setTo(v))
			}
		}
	}
	if b.Len() == 0 {
		return ""
	}
	body := b.String()
	if len(body) > prMax {
		cut := strings.LastIndex(body[:prMax], "\n")
		body = body[:cut] + "\n\n… more in the record: `cub mini changes`\n"
	}
	return prStart + "\n### What the agent changed in configuration, and why\n" + body +
		"\n<sub>Written from the agent's session by the [ConfigHub plugin](" + PluginURL + "), which records what agents change in configuration, and why; the whole record is on the machine it ran on (`cub mini changes`).</sub>\n" + prEnd
}
