package promote

import (
	"bytes"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// gitDifference is one value where a commit of the team's Git is not what
// the hub has.
type gitDifference struct {
	file, path, git, hub string
}

// CheckGit compares what a commit of a Git checkout has for each copy with
// what the hub has for it, value by value: whether the files a pull request
// would merge are the copy the hub holds, which takes a change only once it
// is approved where an approval is required. With post, it sets the result
// as a status on the commit, with the person's own GitHub sign-in, so that
// branch protection can require it.
func CheckGit(w io.Writer, src cubclient.Client, b copyBundle, dir string, post bool) error {
	sha, err := gitOut(dir, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("%s is not a Git checkout: %w", dir, err)
	}
	prefix, _ := gitOut(dir, "rev-parse", "--show-prefix")
	tmp, err := os.MkdirTemp("", "confighub-mini-check-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := writeDir(io.Discard, src, b, tmp, "this hub", false); err != nil {
		return err
	}
	// Only the copies are compared: the Spaces they are made from hold
	// proposals that need not be approved yet.
	upstream := map[string]bool{}
	for _, s := range b.Spaces {
		upstream[s.Upstream] = true
	}
	approvals := approvalsIn(filepath.Join(tmp, "CHANGES.md"))
	for _, s := range b.Spaces {
		if upstream[s.Slug] || upstream[s.ID] {
			continue
		}
		var diffs []gitDifference
		var missing []string
		for _, u := range s.Units {
			name := s.Slug + "/" + u.Slug + ".yaml"
			hubData, _ := os.ReadFile(filepath.Join(tmp, name))
			gitData, err := gitOut(dir, "show", sha+":"+prefix+name)
			if err != nil {
				missing = append(missing, name)
				continue
			}
			hubValues, _ := journal.Flat(name, hubData)
			gitValues, _ := journal.Flat(name, []byte(gitData))
			for _, v := range journal.Compare(hubValues, gitValues) {
				diffs = append(diffs, gitDifference{name, v.Path, show(v.New), show(v.Old)})
			}
		}
		sort.Slice(diffs, func(i, j int) bool { return diffs[i].file+diffs[i].path < diffs[j].file+diffs[j].path })
		state, desc := "success", fmt.Sprintf("matches %s in the hub, value for value", s.Slug)
		if a := approvals[s.Slug]; a != "" {
			desc += "; " + a
		}
		switch {
		case len(missing) > 0:
			state, desc = "failure", fmt.Sprintf("%s in the hub has %s, which this commit does not", s.Slug, strings.Join(missing, ", "))
		case len(diffs) > 0:
			state, desc = "failure", fmt.Sprintf("%s %s from %s in the hub: %s is %s here, %s in the hub", words.Count(len(diffs), "value"), words.Agree(len(diffs), "differs", "differ"), s.Slug, diffs[0].path, diffs[0].git, diffs[0].hub)
		}
		fmt.Fprintf(w, "%s at %s: %s\n", s.Slug, sha[:7], desc)
		for _, d := range diffs {
			fmt.Fprintf(w, "  %s %s: %s here, %s in the hub\n", d.file, d.path, d.git, d.hub)
		}
		if post {
			if err := setStatus(dir, sha, "ConfigHub: "+s.Slug, state, desc); err != nil {
				return err
			}
			fmt.Fprintf(w, "  set as the status \"ConfigHub: %s\" (%s) on %s\n", s.Slug, state, sha[:7])
		}
		if state != "success" {
			err = fmt.Errorf("this commit is not what the hub has")
		}
	}
	return err
}

func show(v string) string {
	if v == "" {
		return "(none)"
	}
	return v
}

// approvalsIn reads, from the CHANGES.md a copy is written with, the latest
// approval of each Space's values: "approved by NAME: NOTE".
func approvalsIn(changes string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(changes)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(b), "\n") {
		cells := strings.Split(line, " | ")
		if len(cells) < 5 || !strings.HasPrefix(line, "| ") {
			continue
		}
		space := strings.TrimPrefix(cells[0], "| ")
		if i := strings.Index(cells[4], "approved by "); i >= 0 {
			out[space] = strings.TrimRight(cells[4][i:], ")")
		}
	}
	return out
}

// setStatus sets a commit status with the GitHub CLI, signed in as the
// person who runs it, on the repository the checkout's remote names.
func setStatus(dir, sha, context, state, desc string) error {
	if len(desc) > 140 {
		desc = desc[:137] + "..."
	}
	cmd := exec.Command("gh", "api", "-X", "POST", "repos/{owner}/{repo}/statuses/"+sha,
		"-f", "state="+state, "-f", "context="+context, "-f", "description="+desc)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if _, err := cmd.Output(); err != nil {
		return fmt.Errorf("set the status with gh: %s", strings.TrimSpace(stderr.String()))
	}
	return nil
}

func gitOut(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	return strings.TrimSpace(string(out)), err
}
