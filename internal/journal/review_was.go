package journal

import (
	"fmt"
	"strings"
)

// earlier is the change that gave a value the value a pull request replaces:
// the commit before the base that set it, and why, from the record, from the
// commit's message, or else its subject.
type earlier struct {
	commit, author, date, reason string
	undone                       bool // the change puts back what was there before that commit
}

// history is a file's commits up to the base, newest first, with the file's
// values at each, read only as far back as a value needs.
type history struct {
	git     func(...string) ([]byte, error)
	file    string
	commits []struct{ hash, author, date, body string }
	values  []map[string]string
}

func (h *history) at(i int) map[string]string {
	for len(h.values) <= i {
		b, _ := h.git("show", h.commits[len(h.values)].hash+":"+h.file)
		values, _ := Flat(h.file, b)
		h.values = append(h.values, values)
	}
	return h.values[i]
}

// maxHistory bounds how far back the review looks for why a value was set.
const maxHistory = 200

func fileCommits(git func(...string) ([]byte, error), base, file string) *history {
	h := &history{git: git, file: file}
	out, err := git("log", "-n", fmt.Sprint(maxHistory), "--format=%h%x1f%an%x1f%as%x1f%B%x1e", base, "--", file)
	if err != nil {
		return h
	}
	for _, rec := range strings.Split(string(out), "\x1e") {
		parts := strings.SplitN(strings.TrimLeft(rec, "\n"), "\x1f", 4)
		if len(parts) < 4 {
			continue
		}
		h.commits = append(h.commits, struct{ hash, author, date, body string }{parts[0], parts[1], parts[2], strings.TrimSpace(parts[3])})
	}
	return h
}

// setOld is the commit that set a value to what it was at the base: the
// oldest of the newest run of commits that have it so.
func (h *history) setOld(file string, v Value, why explainer) *earlier {
	if v.Old == "" || v.Hidden {
		return nil
	}
	at := -1
	for i := range h.commits {
		if h.at(i)[v.Path] != v.Old {
			break
		}
		at = i
	}
	if at < 0 {
		return nil
	}
	c := h.commits[at]
	e := &earlier{commit: c.hash, author: c.author, date: c.date}
	if at+1 < len(h.commits) {
		before := h.at(at + 1)[v.Path]
		e.undone = before != "" && before == v.New
	}
	if r := why.of(file, Value{Path: v.Path, New: v.Old}); r != nil && r.reason != "" {
		e.reason = r.reason
		return e
	}
	// An agent's commit says why each value changed, one line each, in a
	// section headed Reasons, with names shortened as agents shorten them.
	if _, section, ok := strings.Cut(c.body, "Reasons:"); ok {
		this := changed{file: file, path: v.Path}
		if r := readReasons(section, []changed{this})[this]; r != "" {
			e.reason = r
			return e
		}
	}
	e.reason, _, _ = strings.Cut(c.body, "\n")
	return e
}

// setNew is the reason a pull request's own commits give for a value it
// sets: the message of the oldest of the newest run of its commits that have
// the value so. h is the file's commits after the base, newest first.
func (h *history) setNew(file string, v Value) *recorded {
	at := -1
	for i := range h.commits {
		if h.at(i)[v.Path] != v.New {
			break
		}
		at = i
	}
	if at < 0 {
		return nil
	}
	c := h.commits[at]
	r := &recorded{commit: c.hash}
	if _, section, ok := strings.Cut(c.body, "Reasons:"); ok {
		this := changed{file: file, path: v.Path}
		r.reason = readReasons(section, []changed{this})[this]
		if r.reason != "" {
			r.explicit = true
		}
	}
	if r.reason == "" {
		r.reason, _, _ = strings.Cut(c.body, "\n")
	}
	if r.reason == "" {
		return nil
	}
	return r
}

// headRev is the commit a review compares to: HEAD for the files as they are.
func headRev(head string) string {
	if head == "" {
		return "HEAD"
	}
	return head
}

// wasText says where a replaced value came from.
func wasText(v reviewedValue) string {
	if v.was == nil {
		return ""
	}
	return show(v.Old) + " since commit " + v.was.commit + " by " + v.was.author + " on " + v.was.date + ": " + v.was.reason
}
