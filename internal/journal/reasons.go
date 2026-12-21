package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// AskEnv turns on asking for reasons. It is off unless set, in Claude Code's
// settings ("env") or the environment Claude Code runs in.
const AskEnv = "CUB_MINI_ASK_REASONS"

// maxAsked is how many values one question names; past it, a reason is asked
// for each file instead.
const maxAsked = 30

func askingForReasons() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(AskEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// A changed value, named as the question names it.
type changed struct{ file, path string }

// onTheCluster stands in the question, and in the reasons given, for the file
// of a value a command set on a cluster.
const onTheCluster = "on the cluster"

// changedSincePrompt lists the values changed since the last request, each
// once, in the order they were first changed.
func (s session) changedSincePrompt() []changed {
	var out []changed
	seen := map[changed]bool{}
	for _, e := range s.entries() {
		switch e.What {
		case "prompt":
			out, seen = nil, map[changed]bool{}
		case "change":
			if e.Whole {
				c := changed{e.File, ""}
				if !seen[c] {
					seen[c] = true
					out = append(out, c)
				}
			}
			for _, v := range e.Values {
				c := changed{e.File, v.Path}
				if !seen[c] {
					seen[c] = true
					out = append(out, c)
				}
			}
		case "command":
			if e.Command == nil || !e.Command.Changes || e.Command.Failed {
				continue
			}
			for _, v := range e.Command.Values {
				c := changed{onTheCluster, v.Path}
				if !seen[c] {
					seen[c] = true
					out = append(out, c)
				}
			}
		}
	}
	return out
}

// awaitingAnswer says whether a question was asked this turn and its answer
// has not yet been read.
func (s session) awaitingAnswer() bool {
	waiting := false
	for _, e := range s.entries() {
		switch e.What {
		case "prompt", "reason":
			waiting = false
		case "asked":
			waiting = true
		}
	}
	return waiting
}

// sincePrompt says whether an entry of this kind was made since the last request.
func (s session) sincePrompt(what string) bool {
	found := false
	for _, e := range s.entries() {
		switch e.What {
		case "prompt":
			found = false
		case what:
			found = true
		}
	}
	return found
}

// hint is added to the agent's context once a turn, after its first change to
// configuration, so that its reasons come in its own answer and no question is
// needed.
const reasonsForm = "a section headed Reasons: one line for each configuration value you changed, as the file, the value's name, a colon, " +
	"and why, in a few words. Use the reason the person gave where there is one; if you do not know, say so."

// hint is what the agent is asked, for the levels that are on.
func hint() string {
	text := "This change to configuration is recorded."
	switch {
	case askingForReasons() && writingRepo():
		text += " When you finish, end your reply with " + reasonsForm + " When you commit it, end the commit message with the same section; the record is added to the commit."
	case askingForReasons():
		text += " When you finish, end your reply with " + reasonsForm
	case writingRepo():
		text += " When you commit it, end the commit message with " + reasonsForm + " The record is added to the commit."
	}
	return text
}

// hinted tells Claude Code, through PostToolUse's additional context, what
// the agent is to add to its answer, with one value named as the record names it.
func (s session) hinted(now time.Time) (string, error) {
	if err := s.add(Entry{At: now, What: "hinted"}); err != nil {
		return "", err
	}
	text := hint()
	if cs := s.changedSincePrompt(); len(cs) > 0 && cs[0].path != "" {
		text += fmt.Sprintf(" For example: %s %s: <why>", cs[0].file, cs[0].path)
	}
	return text, nil
}

// question is what the agent is asked, once, at the end of a turn whose
// answer left values without a reason: a line for each, in a form that can be
// read back.
func question(cs []changed) string {
	var b strings.Builder
	b.WriteString("Before you finish: for each configuration value below, give the reason you changed it in a few words, one line each, " +
		"as the file, the value's name exactly as listed, a colon, and the reason. Use the reason the person gave where there is one. " +
		"If you do not know why, say so. Reply with only these lines, and change nothing else.\n\n")
	byFile := len(cs) > maxAsked
	seen := map[string]bool{}
	for _, c := range cs {
		switch {
		case byFile && !seen[c.file]:
			seen[c.file] = true
			fmt.Fprintf(&b, "%s: \n", c.file)
		case !byFile && c.path == "":
			fmt.Fprintf(&b, "%s: \n", c.file)
		case !byFile:
			fmt.Fprintf(&b, "%s %s: \n", c.file, c.path)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// readReasons finds each value's reason in what the agent wrote, one line a
// value: a name, a colon or a dash, and the reason. Agents shorten names, so a
// name counts for a value when its parts come in order in the value's path and
// end with its last key, and no other changed value fits it. A line that names
// a file counts only for that file.
func readReasons(answer string, cs []changed) map[changed]string {
	out := map[changed]string{}
	for _, line := range strings.Split(answer, "\n") {
		m := reasonLine.FindStringSubmatch(strings.NewReplacer("`", "", "**", "", "\\[", "[", "\\]", "]").Replace(line))
		if m == nil {
			continue
		}
		name, reason := strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
		if reason == "" {
			continue
		}
		file := ""
		for _, c := range cs {
			if (name == c.file || strings.HasPrefix(name, c.file+" ") || strings.HasSuffix(name, " in "+c.file)) && len(c.file) > len(file) {
				file = c.file
			}
		}
		// The file named first, "api.yaml replicas", or after, "replicas in api.yaml".
		name = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(name, file), " in "+file))
		var fits []changed
		for _, c := range cs {
			if _, done := out[c]; done || (file != "" && c.file != file) {
				continue
			}
			if (c.path == "" && name == "") || (c.path != "" && name != "" && fitsPath(name, c.path)) {
				fits = append(fits, c)
			}
		}
		// One value, or the same value in a file and on the cluster.
		same := len(fits) > 0
		for _, c := range fits {
			same = same && c.path == fits[0].path
		}
		if same {
			for _, c := range fits {
				out[c] = clip(reason)
			}
		}
	}
	return out
}

var reasonLine = regexp.MustCompile(`^\s*(?:[-*•]|\d+[.)])?\s*(.+?)\s*(?::|—|–| - )\s*(.*)$`)

// fitsPath says whether a shortened name stands for a path. Agents and people
// write names many ways: Deployment/api/containers/api/resources.limits.memory,
// containers[api].resources.limits.memory, limits.memory, or, for an
// environment variable, just WORKER_CONCURRENCY. A name fits when its parts,
// split at dots, slashes and brackets, come in order in the path's and end with
// the same key; or when it names the environment variable the path is the
// value of. Where it names a resource, Kind/name/, the path's must be that one.
// A service, or a service and where in it, stands for every value set there.
func fitsPath(name, path string) bool {
	if m := envValue.FindStringSubmatch(path); m != nil && name == m[1] {
		return true
	}
	// A service, or a service and where in it, Vercel/production, stands for
	// every value set there.
	if first, _, _ := strings.Cut(name, "/"); serviceKinds[first] != "" && strings.HasPrefix(path, strings.TrimSuffix(name, "/")+"/") {
		return true
	}
	if r := resourcePart.FindString(name); r != "" {
		if !strings.HasPrefix(path, r) {
			return false
		}
		name, path = name[len(r):], strings.TrimPrefix(path, r)
	} else if r := resourcePart.FindString(path); r != "" {
		path = path[len(r):]
	}
	n, p := pathTokens(name), pathTokens(path)
	if len(n) == 0 || len(p) == 0 || n[len(n)-1] != p[len(p)-1] {
		return false
	}
	// A list item named by its position, containers[0], where the path names
	// it by its name, containers[api]: the position is left out.
	var kept []string
	for _, tok := range n {
		if _, err := strconv.Atoi(tok); err != nil {
			kept = append(kept, tok)
		}
	}
	if len(kept) > 0 {
		n = kept
	}
	k := 0
	for _, seg := range p {
		if k < len(n) && seg == n[k] {
			k++
		}
	}
	return k == len(n)
}

var (
	envValue     = regexp.MustCompile(`env\[([^\]]+)\]\.value$`)
	resourcePart = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*/[^/]+/`)
	tokenSplit   = regexp.MustCompile(`[./\[\]"]+`)
)

func pathTokens(s string) []string {
	var out []string
	for _, t := range tokenSplit.Split(s, -1) {
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

// onlyWhatChanged says whether a line about a value says only what it was
// changed from and to, such as "2 → 3" or "set to on", which is no reason.
func onlyWhatChanged(reason string, values ...string) bool {
	rest := " " + strings.ToLower(reason) + " "
	for _, v := range values {
		if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
			rest = strings.ReplaceAll(rest, v, " ")
		}
	}
	return strings.TrimSpace(whatChanged.ReplaceAllString(rest, " ")) == ""
}

// valuesSincePrompt gives the old and new text of each value changed since
// the last request.
func (s session) valuesSincePrompt() map[changed][]string {
	out := map[changed][]string{}
	for _, e := range s.sinceLastPrompt() {
		switch {
		case e.What == "change":
			for _, v := range e.Values {
				c := changed{e.File, v.Path}
				out[c] = append(out[c], v.Old, v.New)
			}
		case e.What == "command" && e.Command != nil:
			for _, v := range e.Command.Values {
				c := changed{onTheCluster, v.Path}
				out[c] = append(out[c], v.Old, v.New)
			}
		}
	}
	return out
}

var whatChanged = regexp.MustCompile(`(?:\b(?:from|to|now|was|is|set|changed|raised|lowered|increased|decreased|turned|updated|and|it|the|value|on|off|true|false|enabled|disabled)\b|[^\p{L}])+`)

// missing lists the values changed this turn that have no reason yet.
func (s session) missing() []changed {
	have := map[changed]bool{}
	for _, e := range s.sinceLastPrompt() {
		if e.What == "reason" {
			for _, v := range e.Values {
				have[changed{e.File, v.Path}] = true
			}
		}
	}
	var out []changed
	for _, c := range s.changedSincePrompt() {
		if !have[c] {
			out = append(out, c)
		}
	}
	return out
}

func (s session) sinceLastPrompt() []Entry {
	es := s.entries()
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].What == "prompt" {
			return es[i+1:]
		}
	}
	return es
}

var reasonsHeading = regexp.MustCompile(`(?im)^[#*\s]*reasons\b[*:\s]*`)

func reasonsSection(text string) string {
	loc := reasonsHeading.FindAllStringIndex(text, -1)
	if loc == nil {
		return ""
	}
	return text[loc[len(loc)-1][1]:]
}

// ask ends the turn by asking for reasons, through Claude Code's Stop hook: the
// agent is given the question and carries on to answer it.
func (s session) ask(cs []changed, now time.Time, out io.Writer) error {
	if err := s.add(Entry{At: now, What: "asked"}); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]string{"decision": "block", "reason": question(cs)})
}

// answered records the reasons the agent gave, one entry for each file. In
// its own answer, only the section headed Reasons is read; an answer to the
// question is read whole.
func (s session) answered(answer string, now time.Time) error {
	// An answer with no section headed Reasons often still gives one line a
	// value, as a list of what was changed. Those lines are read too, as long
	// as a line says why and not only what changed, so that the person is
	// not shown a question the answer already answered.
	listed := false
	if !s.awaitingAnswer() {
		if section := reasonsSection(answer); section != "" {
			answer = section
		} else {
			listed = true
		}
	}
	cs := s.changedSincePrompt()
	if len(cs) > maxAsked {
		// The question asked for a reason for each file.
		var files []changed
		seen := map[string]bool{}
		for _, c := range cs {
			if !seen[c.file] {
				seen[c.file] = true
				files = append(files, changed{c.file, ""})
			}
		}
		cs = files
	}
	reasons := readReasons(s.clean(answer), cs)
	if listed {
		vals := s.valuesSincePrompt()
		for c, r := range reasons {
			if onlyWhatChanged(r, vals[c]...) {
				delete(reasons, c)
			}
		}
	}
	byFile := map[string][]Value{}
	var files []string
	for _, c := range cs {
		r, ok := reasons[c]
		if !ok {
			continue
		}
		if _, there := byFile[c.file]; !there {
			files = append(files, c.file)
		}
		byFile[c.file] = append(byFile[c.file], Value{Path: c.path, Reason: r})
	}
	for _, f := range files {
		if err := s.add(Entry{At: now, What: "reason", File: f, Values: byFile[f]}); err != nil {
			return err
		}
	}
	if len(files) == 0 && s.awaitingAnswer() {
		return s.add(Entry{At: now, What: "reason", Text: "no reasons given"})
	}
	return nil
}
