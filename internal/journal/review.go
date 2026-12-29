package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// PluginURL is where the plugin that keeps the record is published.
const PluginURL = "https://github.com/confighubai/confighub-mini-plugin"

// Review prints the configuration changes between two commits, value by value,
// and why each was made where a record says: the records kept in the
// repository, and on this machine the hook's own. It needs no hub and no
// plugin, so that any CI job, a person or an agent can run it on any pull
// request, agent or not. A value no record explains is shown as such.
func Review(args []string, w io.Writer) error {
	CountFlow("P5")
	flags := words.NewFlags("review")
	dir := flags.String("dir", "", "the repository (default: the one you are in)")
	base := flags.String("base", "", "the commit to compare from (default: where HEAD left the default branch)")
	head := flags.String("head", "", "the commit to compare to (default: the files as they are now)")
	markdown := flags.Bool("markdown", false, "Markdown, for a pull request's description or a comment on it")
	asJSON := flags.Bool("json", false, "JSON, for recording the review in a hub or another tool")
	commitSummary := flags.Bool("commit-summary", false, "short plain-text summary for a commit message, PR/MR description, or Entire checkpoint")
	failOnLocked := flags.Bool("fail-on-locked", false, "exit non-zero if the diff modifies any key locked in confighub.starter.yaml or Space locks")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	cwd := *dir
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}
	root := gitRoot(cwd)
	if root == "" {
		return fmt.Errorf("%s is not in a Git repository", cwd)
	}
	git := func(args ...string) ([]byte, error) {
		return exec.Command("git", append([]string{"-C", root}, args...)...).Output()
	}
	if *base == "" {
		for _, b := range []string{"origin/main", "main", "origin/master", "master"} {
			if out, err := git("merge-base", "HEAD", b); err == nil {
				*base = strings.TrimSpace(string(out))
				break
			}
		}
		if *base == "" {
			return fmt.Errorf("say what to compare from: --base COMMIT")
		}
	}
	diff := []string{"diff", "--name-only", "-z", *base}
	if *head != "" {
		diff = append(diff, *head)
	}
	out, err := git(diff...)
	if err != nil {
		return fmt.Errorf("git diff %s: %w", *base, err)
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
	var records []string
	var changed []string
	for _, name := range strings.Split(string(out), "\x00") {
		if name == "" {
			continue
		}
		changed = append(changed, name)
		if strings.HasPrefix(name, RepoDir+"/") {
			records = append(records, name)
			continue
		}
		after, there := read(*head, name)
		before, was := read(*base, name)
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
		if okThen {
			f.baseValues = then
		}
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
				if (rv.why == nil || (rv.why.reason == "" && rv.why.outside == "")) && !v.Hidden && !plantedIs("review-no-commit-reason") {
					if mine == nil {
						mine = fileCommits(git, *base+".."+headRev(*head), name)
					}
					if commitWhy := mine.setNew(name, v); commitWhy != nil && commitWhy.reason != "" {
						// Prefer an explicit commit Reasons: entry or commit message when the
						// session record lacked a structured reason (preserving recorded asked
						// if the commit only has a generic subject).
						if rv.why == nil || rv.why.asked == "" || commitWhy.explicit {
							rv.why = commitWhy
						}
					}
				}
				if v.Old != "" && !v.Hidden {
					if past == nil {
						past = fileCommits(git, *base, name)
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
	// Changes made directly on a cluster or a hub, in the records the change
	// itself adds to the repository: a record already there before it counts
	// only for what it gained.
	var direct []Command
	for _, name := range records {
		b, ok := read(*head, name)
		if !ok {
			continue
		}
		r, ok := readRepoRecord(b)
		if !ok {
			continue
		}
		had := map[string]bool{}
		if old, ok := read(*base, name); ok {
			if was, ok := readRepoRecord(old); ok {
				for _, c := range was.Direct {
					k, _ := json.Marshal(c)
					had[string(k)] = true
				}
			}
		}
		for _, c := range r.Direct {
			if k, _ := json.Marshal(c); !had[string(k)] {
				direct = append(direct, c)
			}
		}
	}
	overlays := append(renderOverlays(root, *base, *head, changed, files), renderReleases(root, *base, *head, changed, files)...)
	undos := append(gitUndos(files), clusterUndos(project, files, func(name string) ([]byte, bool) { return read(*head, name) }, git)...)
	headTree, doneTree, err := treeAt(root, *head)
	var touches []touched
	if err == nil {
		touches = changeTouches(headTree, files)
		doneTree()
	}
	if *asJSON {
		summary := buildReviewSummary(*base, *head, files, overlays, len(undos))
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(summary)
	}
	if *commitSummary {
		writeCommitSummary(w, files, overlays)
		return nil
	}
	signed := repoRecordsLine(root, *markdown)
	// Load repo-committed locks from confighub.starter.yaml (base commit first so
	// a PR cannot silently delete a lock in the same commit) plus active Space locks.
	repoLocks := loadRepoLocksForReview(read, *base, *head, project)
	lockedViolations := findLockedReviewViolations(files, repoLocks)
	if *markdown {
		if len(lockedViolations) > 0 {
			writeLockedViolationsMarkdown(w, lockedViolations)
		}
		fmt.Fprintln(w, "### ConfigHub · Configuration changes, value by value")
		if signed != "" {
			fmt.Fprintf(w, "\n%s\n", signed)
		}
		writeUndos(w, undos, true)
		hasFileChanges, recordedAny, committedAny := writeReviewMarkdown(w, files, direct, len(overlays) > 0)
		writeTouches(w, touches, true)
		writeOverlaysMarkdown(w, overlays)
		if hasFileChanges || len(overlays) > 0 || len(lockedViolations) > 0 {
			_, hasStarter := read(*head, "confighub.starter.yaml")
			writeReviewFooter(w, hasStarter, recordedAny, committedAny, hasUnrecordedWhy(files, overlays))
		}
	} else {
		if len(lockedViolations) > 0 {
			writeLockedViolationsText(w, lockedViolations)
		}
		if signed != "" {
			fmt.Fprintf(w, "%s\n\n", signed)
		}
		writeUndos(w, undos, false)
		writeReview(w, files, direct)
		writeTouches(w, touches, false)
		writeOverlays(w, overlays)
	}
	if *failOnLocked && len(lockedViolations) > 0 {
		keys := make([]string, 0, len(lockedViolations))
		for _, lv := range lockedViolations {
			keys = append(keys, lv.file+":"+lv.path)
		}
		return fmt.Errorf("locked configuration modified in PR (%s) — update confighub.starter.yaml in an approved lock change or revert the edit", strings.Join(keys, ", "))
	}
	return nil
}

type lockedReviewViolation struct {
	file   string
	path   string
	oldVal string
	newVal string
	reason string
}

type reviewStarterYAML struct {
	Defaults []struct {
		Key    string `yaml:"key"`
		Value  string `yaml:"value"`
		Reason string `yaml:"reason"`
	} `yaml:"defaults"`
}

func loadRepoLocksForReview(read func(rev, name string) ([]byte, bool), base, head, project string) map[string]FieldLock {
	out := map[string]FieldLock{}
	var starterRaw []byte
	var ok bool
	if base != "" {
		starterRaw, ok = read(base, "confighub.starter.yaml")
	}
	if !ok {
		starterRaw, ok = read(head, "confighub.starter.yaml")
	}
	if ok && len(starterRaw) > 0 {
		var doc reviewStarterYAML
		if yaml.Unmarshal(starterRaw, &doc) == nil {
			for _, d := range doc.Defaults {
				k := strings.TrimSpace(d.Key)
				reason := strings.TrimSpace(d.Reason)
				if k == "" || strings.HasPrefix(reason, "Default from ") {
					continue
				}
				out[k] = FieldLock{Key: k, Reason: reason}
			}
		}
	}
	for _, fl := range ListLocks(project) {
		if _, exists := out[fl.Key]; !exists {
			out[fl.Key] = fl
		}
	}
	return out
}

func isExampleConfigFile(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	return base == ".env.example" || strings.HasSuffix(base, ".example") || strings.HasSuffix(base, ".sample") || strings.HasSuffix(base, ".template")
}

func findLockedReviewViolations(files []reviewedFile, locks map[string]FieldLock) []lockedReviewViolation {
	if len(locks) == 0 {
		return nil
	}
	var out []lockedReviewViolation
	for _, f := range files {
		if isExampleConfigFile(f.name) {
			continue
		}
		// Fail closed if a config file containing a locked key is deleted or made
		// unparseable (e.g., invalid JSON comments/trailing commas).
		if (f.removed || f.whole) && len(f.baseValues) > 0 {
			newState := "<unparseable>"
			if f.removed {
				newState = "<file deleted>"
			}
			for path, oldVal := range f.baseValues {
				for k, fl := range locks {
					if strings.EqualFold(path, k) || fitsPath(k, path) {
						out = append(out, lockedReviewViolation{
							file:   f.name,
							path:   path,
							oldVal: oldVal,
							newVal: newState,
							reason: fl.Reason,
						})
						break
					}
				}
			}
			continue
		}
		for _, v := range f.values {
			for k, fl := range locks {
				if strings.EqualFold(v.Path, k) || fitsPath(k, v.Path) {
					out = append(out, lockedReviewViolation{
						file:   f.name,
						path:   v.Path,
						oldVal: v.Old,
						newVal: v.New,
						reason: fl.Reason,
					})
					break
				}
			}
		}
	}
	return out
}

func writeLockedViolationsMarkdown(w io.Writer, violations []lockedReviewViolation) {
	fmt.Fprintln(w, "### ⛔ Locked configuration changed")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "| File | Setting | Change | Lock reason |")
	fmt.Fprintln(w, "|---|---|---|---|")
	for _, lv := range violations {
		reason := lv.reason
		if reason == "" {
			reason = "locked guardrail"
		}
		fmt.Fprintf(w, "| `%s` | `%s` | `%s → %s` | %s |\n", lv.file, lv.path, cell(lv.oldVal), cell(lv.newVal), cell(reason))
	}
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "> Enforced by the same lock file (`confighub.starter.yaml`) used by local agent hooks. To change a locked setting intentionally, update the lock in a reviewed commit or run `cub agent unlock <KEY>` + `cub agent starter --save`.")
	fmt.Fprintln(w, "")
}

func writeLockedViolationsText(w io.Writer, violations []lockedReviewViolation) {
	fmt.Fprintln(w, "LOCKED CONFIGURATION CHANGED:")
	for _, lv := range violations {
		fmt.Fprintf(w, "  - %s · %s (%s -> %s) — locked: %s\n", lv.file, lv.path, lv.oldVal, lv.newVal, lv.reason)
	}
	fmt.Fprintln(w)
}

// hasUnrecordedWhy reports whether any reviewed file or rendered overlay value
// lacked both a plugin record and a commit-message reason ("no record").
func hasUnrecordedWhy(files []reviewedFile, overlays []renderedOverlay) bool {
	for _, f := range files {
		for _, v := range f.values {
			if v.why == nil {
				return true
			}
		}
	}
	for _, o := range overlays {
		for _, v := range o.values {
			if v.why == nil {
				return true
			}
		}
	}
	return false
}

// whyText is a value's reason as the review gives it.
func whyText(v reviewedValue) string {
	switch {
	case v.why == nil:
		return "no record"
	case v.why.commit != "":
		return "commit " + v.why.commit + ": " + v.why.reason
	case v.why.outside != "":
		return "changed outside an agent session"
	case v.why.reason != "":
		return v.why.reason
	case v.why.asked != "":
		return v.why.asked
	}
	return "an agent's change; no reason given"
}

func writeOverlays(w io.Writer, overlays []renderedOverlay) {
	if len(overlays) == 0 {
		return
	}
	fmt.Fprintln(w, "\nWhat each overlay and release renders, before and after:")
	for _, o := range overlays {
		switch {
		case o.err != "":
			fmt.Fprintf(w, "  %s: not rendered: %s\n", o.dir, o.err)
		case len(o.values) == 0:
			fmt.Fprintf(w, "  %s: renders the same as before\n", o.dir)
		default:
			fmt.Fprintf(w, "  %s (%s)\n", o.dir, o.renderer)
			if o.note != "" {
				fmt.Fprintf(w, "      %s\n", o.note)
			}
			for _, v := range o.values {
				fmt.Fprintf(w, "      %-44s %s   %s\n", v.Path, change(v.Value), whyText(v))
			}
		}
		if o.err == "" && len(o.generated) > 0 {
			fmt.Fprintf(w, "      made anew at each render, not compared: %s\n", strings.Join(o.generated, ", "))
		}
	}
}

func writeOverlaysMarkdown(w io.Writer, overlays []renderedOverlay) {
	if len(overlays) == 0 {
		return
	}
	fmt.Fprintln(w, "\n### What each overlay and release renders")
	fmt.Fprintln(w, "\nEach Kustomize overlay, Flux HelmRelease and Argo CD Application with a Helm chart that the change reaches, rendered before and after and compared value by value: what each value becomes where it is deployed. A HelmRelease renders when its chart is in this repository, or comes from a HelmRepository or OCIRepository defined in it; an Application, when its chart is a folder of this repository or comes from a Helm repository. An ApplicationSet's Applications are rendered from its template: one for each entry its generators give from this repository's files, or, where only Argo CD knows the list, as for clusters, one for each file of this repository a templated value file names, such as each cluster's own values.")
	var same []string
	for _, o := range overlays {
		switch {
		case o.err != "":
			fmt.Fprintf(w, "\n`%s`: not rendered: %s\n", o.dir, cell(o.err))
		case len(o.values) == 0:
			same = append(same, "`"+o.dir+"`")
		default:
			fmt.Fprintf(w, "\n`%s`\n", o.dir)
			if o.note != "" {
				fmt.Fprintf(w, "\n%s\n", cell(o.note))
			}
			fmt.Fprint(w, "\n| Value | Change | Why |\n|---|---|---|\n")
			for _, v := range o.values {
				fmt.Fprintf(w, "| `%s` | %s | %s |\n", v.Path, cell(change(v.Value)), cell(whyText(v)))
			}
		}
		if o.err == "" && len(o.generated) > 0 {
			fmt.Fprintf(w, "\nThe chart makes these anew each time it renders, so they are not compared: `%s`.\n", strings.Join(o.generated, "`, `"))
		}
	}
	if len(same) > 0 {
		fmt.Fprintf(w, "\nRenders the same as before: %s.\n", strings.Join(same, ", "))
	}
}

type reviewedFile struct {
	name, kind     string
	added, removed bool
	whole          bool
	baseValues     map[string]string
	values         []reviewedValue
}

type reviewedValue struct {
	Value
	why *recorded
	was *earlier // what set the value it replaces
}

// A recorded change, as it explains a value.
type recorded struct {
	reason, asked, outside, session string
	// commit is the pull request's own commit whose message gave the reason,
	// where no record does. explicit is true when matched from a Reasons: block.
	commit   string
	explicit bool
}

type explainer map[string][]struct {
	new string
	r   recorded
}

// explanations gathers every recorded change to a value, from this machine's
// records and those in the repository, oldest first.
func explanations(project, root string) explainer {
	e := explainer{}
	// Files are named as Git names them, from the repository's root: this
	// machine's record names them from the folder the agent worked in.
	name := func(f string) string {
		if filepath.IsAbs(f) {
			return f
		}
		if rel := relPath(root, filepath.Join(project, f)); !filepath.IsAbs(rel) {
			return filepath.ToSlash(rel)
		}
		return f
	}
	for _, s := range records(project, false) {
		for _, t := range turns(s.entries) {
			for _, f := range t.files {
				fc := t.byFile[f]
				if fc == nil {
					continue
				}
				for _, v := range fc.values {
					if v.Hidden {
						continue
					}
					k := name(f) + "\x00" + v.Path
					e[k] = append(e[k], struct {
						new string
						r   recorded
					}{v.New, recorded{reason: v.Reason, asked: t.asked, outside: t.outside, session: short(s.id)}})
				}
			}
		}
	}
	return e
}

// of is the latest recorded change that set a value to what it now is.
func (e explainer) of(file string, v Value) *recorded {
	if v.Hidden {
		return nil
	}
	list := e[file+"\x00"+v.Path]
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].new == v.New {
			r := list[i].r
			return &r
		}
	}
	return nil
}

func writeReview(w io.Writer, files []reviewedFile, direct []Command) {
	if len(files) == 0 && len(direct) == 0 {
		fmt.Fprintln(w, "No configuration changed.")
		return
	}
	unexplained := 0
	for i, f := range files {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "%s (%s)%s\n", f.name, f.kind, fileNote(f))
		for _, v := range f.values {
			fmt.Fprintf(w, "  %-44s %s\n", v.Path, change(v.Value))
			switch {
			case v.why == nil:
				unexplained++
				fmt.Fprintln(w, "      no record")
			case v.why.outside != "":
				fmt.Fprintf(w, "      changed outside an agent session: %s\n", v.why.outside)
			case v.why.commit != "":
				fmt.Fprintf(w, "      why: %s\n", whyText(v))
			case v.why.reason != "":
				fmt.Fprintf(w, "      why: %s (agent session %s)\n", v.why.reason, v.why.session)
			case v.why.asked != "":
				fmt.Fprintf(w, "      asked: %s (agent session %s)\n", oneLine(v.why.asked), v.why.session)
			default:
				fmt.Fprintf(w, "      by an agent, session %s; no reason given\n", v.why.session)
			}
			if v.was != nil {
				fmt.Fprintf(w, "      it was %s\n", wasText(v))
			}
		}
	}
	if len(direct) > 0 {
		fmt.Fprintln(w, "\nChanged directly, not in a file:")
		for _, c := range direct {
			fmt.Fprintf(w, "  %s (%s)\n", c.Command, c.Target)
			for _, v := range c.Values {
				if c.Failed {
					break
				}
				fmt.Fprintf(w, "      %-40s %s\n", v.Path, setTo(v))
			}
		}
	}
	if unexplained > 0 {
		fmt.Fprintf(w, "\n%s with no record: changed by a person, or by an agent without the record.\n", words.Count(unexplained, "value"))
	}
}

// writeReviewMarkdown is the review for a pull request. More people read a
// pull request than asked for the change, so, as in the record written into
// one, the reasons are given and the requests are not.
func writeReviewMarkdown(w io.Writer, files []reviewedFile, direct []Command, hasOverlays bool) (hasChanges, recordedAny, committedAny bool) {
	if len(files) == 0 && len(direct) == 0 {
		if !hasOverlays {
			fmt.Fprintln(w, "\nNo configuration changed.")
		}
		return false, false, false
	}
	hasChanges = true
	for _, f := range files {
		fmt.Fprintf(w, "\n`%s` (%s)%s\n", f.name, f.kind, fileNote(f))
		if len(f.values) == 0 {
			continue
		}
		withWas := false
		for _, v := range f.values {
			withWas = withWas || v.was != nil
		}
		if withWas {
			fmt.Fprintln(w, "\n| Value | Change | Why | What it was, and why |\n|---|---|---|---|")
		} else {
			fmt.Fprintln(w, "\n| Value | Change | Why |\n|---|---|---|")
		}
		for _, v := range f.values {
			why := "no record"
			if v.why != nil && v.why.commit != "" {
				committedAny = true
				why = whyText(v)
			} else if v.why != nil {
				recordedAny = true
				switch {
				case v.why.outside != "":
					why = "changed outside an agent session"
				case v.why.reason != "":
					why = v.why.reason
				case v.why.asked != "":
					why = v.why.asked
				default:
					why = "an agent's change; no reason given"
				}
			}
			if withWas {
				was := wasText(v)
				if was == "" {
					was = "–"
				}
				fmt.Fprintf(w, "| `%s` | %s | %s | %s |\n", v.Path, cell(change(v.Value)), cell(why), cell(was))
			} else {
				fmt.Fprintf(w, "| `%s` | %s | %s |\n", v.Path, cell(change(v.Value)), cell(why))
			}
		}
	}
	if len(direct) > 0 {
		fmt.Fprint(w, "\nChanged directly, not in a file:\n\n")
		for _, c := range direct {
			fmt.Fprintf(w, "- `%s` (%s)\n", c.Command, c.Target)
			for _, v := range c.Values {
				if c.Failed {
					break
				}
				fmt.Fprintf(w, "    - `%s` %s\n", v.Path, cell(setTo(v)))
			}
		}
	}
	return hasChanges, recordedAny, committedAny
}

func writeReviewFooter(w io.Writer, hasStarter, recordedAny, committedAny, anyUnrecorded bool) {
	introURL := "https://confighub.github.io/helm-expt/ai-agents/brief/intro.html"
	trustURL := "https://confighub.github.io/helm-expt/ai-agents/brief/trust.html"
	starterNote := ""
	if hasStarter {
		starterNote = " Cloned this repo? Restore non-secret defaults & locks offline via `cub agent starter apply`."
	}
	switch {
	case recordedAny:
		fmt.Fprintf(w, "\n<sub>Reasons recorded locally by [ConfigHub](%s) ([MIT source](%s), offline, zero credentials uploaded). Review the [security model](%s).%s</sub>\n", introURL, PluginURL, trustURL, starterNote)
	case committedAny:
		fmt.Fprintf(w, "\n<sub>Why each value changed is from the message of the commit that changed it. To attach AI-session intent locally without uploading credentials, see [ConfigHub](%s) ([MIT source](%s), [security model](%s), offline).%s</sub>\n", introURL, PluginURL, trustURL, starterNote)
	case anyUnrecorded:
		fmt.Fprintf(w, "\n<sub>Some values show `no record`. To attach AI-session reasons locally (offline, zero credentials uploaded), see [ConfigHub](%s) ([MIT source](%s), [security model](%s)).%s</sub>\n", introURL, PluginURL, trustURL, starterNote)
	default:
		fmt.Fprintf(w, "\n<sub>Reviewed by [ConfigHub](%s) ([MIT source](%s), [security model](%s), offline, zero credentials uploaded).%s</sub>\n", introURL, PluginURL, trustURL, starterNote)
	}
}

func fileNote(f reviewedFile) string {
	switch {
	case f.removed:
		return ": removed"
	case f.added && f.whole:
		return ": new"
	case f.whole:
		return ": changed; not read as values"
	}
	return ""
}

func change(v Value) string {
	if v.Hidden {
		return "changed; it looks like a credential"
	}
	return show(v.Old) + " → " + show(v.New)
}

// readRepoRecord reads one record kept in the repository.
func readRepoRecord(b []byte) (RepoRecord, bool) {
	var r RepoRecord
	if json.Unmarshal(b, &r) != nil || r.Session == "" {
		return r, false
	}
	return r, true
}

// identifies says whether a value only names what a new resource is, such as
// its kind and name, or a container's name in a list addressed by name. These
// come with each new resource, and are not settings anyone chose.
func identifies(v Value) bool {
	if v.Old != "" || v.Hidden {
		return false
	}
	parts := strings.SplitN(v.Path, "/", 3)
	if len(parts) < 3 {
		return false
	}
	field := parts[2]
	switch field {
	case "apiVersion", "kind", "metadata.name", "metadata.namespace":
		return true
	}
	// containers[api].name is api: the element's own name, by which it is addressed.
	if rest, ok := strings.CutSuffix(field, "].name"); ok {
		if i := strings.LastIndex(rest, "["); i >= 0 && rest[i+1:] == v.New {
			return true
		}
	}
	return false
}
