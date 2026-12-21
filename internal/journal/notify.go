package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// A notice tells the person, as soon as it happens, that an agent made a change
// they would want to hear of: it put a value back that an earlier session had
// changed, or it touched something the folder's watch file names. Nothing is
// blocked; the person can stop the agent or undo the change. Everything else
// stays silent, so that silence can be trusted. CUB_MINI_TELL=0 turns the
// notices off, with the rest of the telling.

// WatchFile names, one a line, what the person wants to hear of in this folder:
//
//	deploy/prod/**          a file, or every file under a folder
//	config.yaml:limits.rate one value of a file
//	run: terraform apply    a shell line holding these words
const WatchFile = ".confighub/watch"

// NotifyEnv names a command that is also given each notice on its standard
// input, for a person who is not watching the terminal.
const NotifyEnv = "CUB_MINI_NOTIFY"

type watch struct {
	files  []string
	values map[string][]string // by file
	runs   []string
}

func readWatch(project string) watch {
	w := watch{values: map[string][]string{}}
	f, err := os.Open(filepath.Join(project, WatchFile))
	if err != nil {
		return w
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "run:"):
			if run := strings.TrimSpace(strings.TrimPrefix(line, "run:")); run != "" {
				w.runs = append(w.runs, run)
			}
		default:
			if file, path, ok := strings.Cut(line, ":"); ok {
				w.values[file] = append(w.values[file], strings.TrimSpace(path))
			} else {
				w.files = append(w.files, line)
			}
		}
	}
	return w
}

func (w watch) coversFile(rel string) bool {
	rel = filepath.ToSlash(rel)
	if rel == WatchFile {
		return true
	}
	for _, p := range w.files {
		if dir, ok := strings.CutSuffix(p, "/**"); ok {
			if strings.HasPrefix(rel, dir+"/") {
				return true
			}
			continue
		}
		if ok, _ := filepath.Match(p, rel); ok {
			return true
		}
	}
	return false
}

func (w watch) coversValue(rel, path string) bool {
	for _, p := range w.values[filepath.ToSlash(rel)] {
		if p == path || fitsPath(p, path) {
			return true
		}
	}
	return false
}

func (w watch) run(line string) string {
	for _, r := range w.runs {
		if strings.Contains(line, r) {
			return r
		}
	}
	return ""
}

// notices are the lines for what this event changed, each told once a session.
func (s session) notices(e event, now time.Time) []string {
	if !telling() {
		return nil
	}
	w := readWatch(s.project)
	told := map[string]bool{}
	for _, en := range s.entries() {
		if en.What == "noticed" {
			told[en.Text] = true
		}
	}
	var lines []string
	say := func(id, line string) {
		if !told[hash(id)] {
			told[hash(id)] = true
			lines = append(lines, line)
			_ = s.add(Entry{At: now, What: "noticed", Text: hash(id)})
		}
	}
	switch {
	case e.Event == "PreToolUse" && e.Tool == "Bash":
		// Before the line runs. Claude Code shows this line only once the command
		// has ended; the person's own command gets it at once.
		var in struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(e.Input, &in)
		if noVerify.MatchString(quoted.ReplaceAllString(in.Command, "")) {
			say("skip\x00"+in.Command, fmt.Sprintf("An agent skipped the repository's checks: %s.", clipLine(wholeLine(s.clean(in.Command)), 160)))
		}
		if r := w.run(in.Command); r != "" {
			say("run\x00"+in.Command, fmt.Sprintf("An agent started a command you watch (%s): %s.", r, clipLine(wholeLine(s.clean(in.Command)), 160)))
		}
	case e.Event == "PostToolUse":
		for _, en := range s.entries() {
			if en.What != "change" || !en.At.Equal(now) || en.Outside != "" {
				continue
			}
			if en.Whole && w.coversFile(en.File) {
				say("file\x00"+en.File, fmt.Sprintf("An agent changed %s, a file you watch.", en.File))
			}
			for _, v := range en.Values {
				if line := s.valueNotice(w, en.File, v); line != "" {
					say("value\x00"+en.File+"\x00"+v.Path+"\x00"+v.New, line)
				}
			}
		}
		// A watched file that is not configuration has no record of its own.
		if file := editedFile(e); file != "" {
			if rel := relPath(s.project, file); Kind(rel, readHead(file)) == "" && w.coversFile(rel) {
				say("file\x00"+rel, fmt.Sprintf("An agent changed %s, a file you watch.", rel))
			}
		}
	}
	return lines
}

func (s session) valueNotice(w watch, file string, v Value) string {
	change := v.Path + " in " + file
	if v.Hidden {
		change += " (a credential)"
	} else {
		change += fmt.Sprintf(" from %s to %s", show(v.Old), show(v.New))
	}
	earlier := s.setBefore(file, v)
	reverted := earlier != nil && !v.Hidden && earlier.old == v.New
	// A value the person was just asked about, and allowed, needs no line.
	if (!reverted || s.askedBeforeUndo(file, v.Path)) && !w.coversFile(file) && !w.coversValue(file, v.Path) {
		return ""
	}
	line := "An agent changed " + change + "."
	if earlier != nil && !v.Hidden {
		why := earlier.why
		if why == "" {
			why = earlier.asked
		}
		if why != "" {
			set := "An earlier session set it"
			if reverted {
				set = "This puts back what an earlier session changed"
			}
			line += fmt.Sprintf(" %s: %q.", set, strings.TrimRight(firstSentence(why, 200), ".;: "))
		}
	}
	return line + fmt.Sprintf(" Every change to it: /confighub:why %s", lastSegment(v.Path))
}

// setBefore is the latest change to the value by another session, the one that
// gave it the value this change replaced.
func (s session) setBefore(file string, v Value) *hit {
	this := filepath.Base(s.dir)
	var ids []string
	var sets [][]Entry
	for _, r := range records(s.project, false) {
		if r.id == this || strings.HasPrefix(r.id, this+",") {
			continue
		}
		ids, sets = append(ids, r.id), append(sets, r.entries)
	}
	_, byValue := valueHistory(ids, sets, func(f, path string) bool { return f == file && path == v.Path })
	list := byValue[file+"\x00"+v.Path]
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].new == v.Old {
			return &list[i]
		}
	}
	return nil
}

func editedFile(e event) string {
	var in struct {
		File string `json:"file_path"`
	}
	_ = json.Unmarshal(e.Input, &in)
	return in.File
}

func readHead(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil || len(data) > maxFile {
		return nil
	}
	return data
}

// withNotices adds the lines to what the hook was going to say: one object on
// standard output, as Claude Code reads it.
func withNotices(said []byte, lines []string, out io.Writer) {
	if len(lines) == 0 {
		_, _ = out.Write(said)
		return
	}
	CountFlow("P7")
	text := strings.Join(lines, "\n")
	sendNotice(text)
	reply := map[string]any{}
	if t := bytes.TrimSpace(said); len(t) > 0 && json.Unmarshal(t, &reply) != nil {
		_, _ = out.Write(said)
		return
	}
	if m, ok := reply["systemMessage"].(string); ok && m != "" {
		text = m + "\n" + text
	}
	reply["systemMessage"] = text
	_ = json.NewEncoder(out).Encode(reply)
}

// sendNotice gives the line to the person's own command, and does not wait.
func sendNotice(text string) {
	line := strings.TrimSpace(os.Getenv(NotifyEnv))
	if line == "" {
		return
	}
	// A pipe holds this much without a reader, so the command outlives the hook.
	r, w, err := os.Pipe()
	if err != nil {
		logError(err)
		return
	}
	defer r.Close()
	_, _ = io.WriteString(w, clipLine(text, 4000)+"\n")
	w.Close()
	c := exec.Command("sh", "-c", line)
	c.Stdin = r
	if err := c.Start(); err != nil {
		logError(err)
		return
	}
	_ = c.Process.Release()
}
