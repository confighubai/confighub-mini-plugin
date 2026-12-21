package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ReviewSummary is the redacted, machine-readable result of comparing two
// commits for configuration changes: every changed file and rendered overlay
// or release, value by value, with its reason and never any credential value.
type ReviewSummary struct {
	Base     string              `json:"base"`
	Head     string              `json:"head"`
	Files    []ReviewSummaryFile `json:"files,omitempty"`
	Rendered []ReviewSummaryFile `json:"rendered,omitempty"`
	Undone   int                 `json:"undone,omitempty"`
}

// ReviewSummaryFile is one changed configuration file or rendered target.
type ReviewSummaryFile struct {
	Name    string               `json:"name"`
	Kind    string               `json:"kind,omitempty"`
	Added   bool                 `json:"added,omitempty"`
	Removed bool                 `json:"removed,omitempty"`
	Whole   bool                 `json:"whole,omitempty"`
	Values  []ReviewSummaryValue `json:"values,omitempty"`
}

// ReviewSummaryValue is one changed configuration value. When Hidden is true,
// Old and New are always empty so credentials never leave the runner.
type ReviewSummaryValue struct {
	Path   string `json:"path"`
	Old    string `json:"old,omitempty"`
	New    string `json:"new,omitempty"`
	Hidden bool   `json:"hidden,omitempty"`
	Why    string `json:"why,omitempty"`
}

// ValueCount is the total number of changed values across Files.
func (s *ReviewSummary) ValueCount() int {
	n := 0
	for _, f := range s.Files {
		n += len(f.Values)
	}
	return n
}

// Digest is the canonical SHA-256 hex digest of the redacted ReviewSummary.
func (s *ReviewSummary) Digest() string {
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Scrub removes credentials from text, such as a commit message or reason.
func Scrub(text string) string { return scrub(text, nil) }

// ComputeReview computes the redacted configuration review between base and
// head in dir (a Git repository). Credentials are never included in the
// returned summary.
func ComputeReview(dir, base, head string) (*ReviewSummary, error) {
	cwd := dir
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}
	root := gitRoot(cwd)
	if root == "" {
		return nil, fmt.Errorf("%s is not in a Git repository", cwd)
	}
	git := func(args ...string) ([]byte, error) {
		return exec.Command("git", append([]string{"-C", root}, args...)...).Output()
	}
	if base == "" {
		for _, b := range []string{"origin/main", "main", "origin/master", "master"} {
			if out, err := git("merge-base", "HEAD", b); err == nil {
				base = strings.TrimSpace(string(out))
				break
			}
		}
		if base == "" {
			return nil, fmt.Errorf("say what to compare from: --base COMMIT")
		}
	}
	diff := []string{"diff", "--name-only", "-z", base}
	if head != "" {
		diff = append(diff, head)
	}
	out, err := git(diff...)
	if err != nil {
		return nil, fmt.Errorf("git diff %s: %w", base, err)
	}
	read := func(rev, name string) ([]byte, bool) {
		if rev == "" {
			b, err := os.ReadFile(filepath.Join(root, name))
			return b, err == nil
		}
		b, err := git("show", rev+":"+name)
		return b, err == nil
	}
	project := Project(root)
	why := explanations(project, root)
	var files []reviewedFile
	var changed []string
	for _, name := range strings.Split(string(out), "\x00") {
		if name == "" {
			continue
		}
		changed = append(changed, name)
		if strings.HasPrefix(name, RepoDir+"/") {
			continue
		}
		after, there := read(head, name)
		before, was := read(base, name)
		kind := Kind(name, after)
		if kind == "" {
			kind = Kind(name, before)
		}
		if kind == "" {
			continue
		}
		f := reviewedFile{name: name, kind: kind, removed: !there, added: !was}
		var past, mine *history
		then, okThen := Flat(name, before)
		now, okNow := Flat(name, after)
		switch {
		case !there:
		case (okThen || !was) && okNow:
			if !was {
				then = map[string]string{}
			}
			for _, v := range Compare(then, now) {
				if identifies(v) {
					continue
				}
				rv := reviewedValue{Value: v, why: why.of(name, v)}
				if rv.why == nil && !v.Hidden && !plantedIs("review-no-commit-reason") {
					if mine == nil {
						mine = fileCommits(git, base+".."+headRev(head), name)
					}
					rv.why = mine.setNew(name, v)
				}
				if v.Old != "" && !v.Hidden {
					if past == nil {
						past = fileCommits(git, base, name)
					}
					rv.was = past.setOld(name, v, why)
				}
				f.values = append(f.values, rv)
			}
			if kind == "Agent configuration" {
				f.values = collapseHooks(f.values, then, now)
			}
			if len(f.values) == 0 {
				continue
			}
		default:
			f.whole = true
		}
		files = append(files, f)
	}
	overlays := append(renderOverlays(root, base, head, changed, files), renderReleases(root, base, head, changed, files)...)
	undos := append(gitUndos(files), clusterUndos(project, files, func(name string) ([]byte, bool) { return read(head, name) }, git)...)
	return buildReviewSummary(base, head, files, overlays, len(undos)), nil
}

func buildReviewSummary(base, head string, files []reviewedFile, overlays []renderedOverlay, undone int) *ReviewSummary {
	s := &ReviewSummary{
		Base:   base,
		Head:   headRev(head),
		Undone: undone,
	}
	toValue := func(rv reviewedValue) ReviewSummaryValue {
		hidden := rv.Hidden || Credential(rv.Path, rv.New) || Credential(rv.Path, rv.Old)
		whyStr := scrub(whyText(rv), nil)
		if hidden {
			return ReviewSummaryValue{Path: rv.Path, Hidden: true, Why: whyStr}
		}
		return ReviewSummaryValue{
			Path:   rv.Path,
			Old:    rv.Old,
			New:    rv.New,
			Hidden: rv.Hidden,
			Why:    whyStr,
		}
	}
	for _, f := range files {
		sf := ReviewSummaryFile{Name: f.name, Kind: f.kind, Added: f.added, Removed: f.removed, Whole: f.whole}
		for _, v := range f.values {
			sf.Values = append(sf.Values, toValue(v))
		}
		s.Files = append(s.Files, sf)
	}
	for _, o := range overlays {
		if o.err != "" || len(o.values) == 0 {
			continue
		}
		sf := ReviewSummaryFile{Name: o.dir, Kind: o.renderer}
		for _, v := range o.values {
			sf.Values = append(sf.Values, toValue(v))
		}
		s.Rendered = append(s.Rendered, sf)
	}
	return s
}
