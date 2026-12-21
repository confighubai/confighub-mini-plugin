package journal

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The record from before the plugin. Claude Code keeps its own transcript of
// every session, for 30 days by default, on this machine. The first time the
// plugin works in a folder, it reads the transcripts of that folder's earlier
// sessions and records what they changed in configuration files, with the
// request behind each change and what the agent said, as if it had been
// there. So the record is worth looking at on the first day, and the first
// agent is told the reasons for changes made before the plugin was installed.
// Nothing leaves the machine. Only edits made with Claude Code's own edit
// tools are read; a value changed by a shell command is not.

const backfillDays = 30

// backfillMark is the file that says a folder's earlier sessions were read,
// and how many changes they gave. It is kept beside the folder's record, not
// in it, so a record the person forgets is not read back in.
func backfillMark(project string) string {
	return filepath.Join(Dir(), "backfilled-"+key(project))
}

// claudeTranscripts is where Claude Code keeps the transcripts of a folder's
// sessions: its projects folder, under the folder's path with every character
// but letters, digits and dashes made a dash.
func claudeTranscripts(project string) string {
	base := os.Getenv("CLAUDE_CONFIG_DIR")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".claude")
	}
	return filepath.Join(base, "projects", regexp.MustCompile(`[^A-Za-z0-9-]`).ReplaceAllString(project, "-"))
}

// backfill reads a folder's earlier sessions into its record, once, and says
// how many changes it found.
func backfill(project, current string, now time.Time) (int, error) {
	if !readingEarlierSessions() {
		return 0, nil
	}
	mark := backfillMark(project)
	if _, err := os.Stat(mark); err == nil {
		return 0, nil
	}
	var files []string
	seenTranscript := map[string]bool{}
	for _, alias := range projectPathAliases(project) {
		matches, _ := filepath.Glob(filepath.Join(claudeTranscripts(alias), "*.jsonl"))
		for _, m := range matches {
			base := filepath.Base(m)
			if seenTranscript[base] {
				continue
			}
			seenTranscript[base] = true
			files = append(files, m)
		}
	}
	found := 0
	for _, f := range files {
		info, err := os.Stat(f)
		if err != nil || now.Sub(info.ModTime()) > backfillDays*24*time.Hour || info.Size() > 64<<20 {
			continue
		}
		id := strings.TrimSuffix(filepath.Base(f), ".jsonl")
		if id == current {
			continue
		}
		s := session{dir: filepath.Join(Dir(), key(project), id), project: project}
		if _, err := os.Stat(s.dir); err == nil {
			// The plugin was there; its own record is the better one.
			continue
		}
		n, err := s.replay(f)
		if err != nil {
			logError(err)
		}
		found += n
	}
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return found, err
	}
	return found, os.WriteFile(mark, []byte(strconv.Itoa(found)+"\n"), 0o600)
}

// pastLine is what replay reads of one line of a Claude Code transcript.
type pastLine struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Cwd       string          `json:"cwd"`
	IsMeta    bool            `json:"isMeta"`
	Message   json.RawMessage `json:"message"`
	Result    json.RawMessage `json:"toolUseResult"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
}

// replay records one earlier session from its transcript, and says how many
// changes to configuration it recorded.
func (s session) replay(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	tools := map[string]block{}
	last, at := "", time.Time{}
	changes := 0
	endTurn := func() error {
		if last != "" && s.busySincePrompt("") {
			if err := s.add(Entry{At: at, What: "said", Text: clip(s.withoutCustomers(s.clean(last)))}); err != nil {
				return err
			}
		}
		last = ""
		return nil
	}
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		raw, err := r.ReadBytes('\n')
		if len(raw) > 0 {
			var l pastLine
			if json.Unmarshal(raw, &l) == nil {
				if t, e := time.Parse(time.RFC3339Nano, l.Timestamp); e == nil {
					at = t
				}
				var m struct {
					Content json.RawMessage `json:"content"`
				}
				_ = json.Unmarshal(l.Message, &m)
				var text string
				var blocks []block
				if json.Unmarshal(m.Content, &text) != nil {
					_ = json.Unmarshal(m.Content, &blocks)
				}
				switch l.Type {
				case "assistant":
					for _, b := range blocks {
						switch b.Type {
						case "text":
							last = b.Text
						case "tool_use":
							tools[b.ID] = b
						}
					}
				case "user":
					if prompt := typedPrompt(l, text, blocks); prompt != "" {
						if err := endTurn(); err != nil {
							return changes, err
						}
						if err := s.add(Entry{At: at, What: "prompt", Text: clip(s.clean(prompt))}); err != nil {
							return changes, err
						}
						continue
					}
					for _, b := range blocks {
						use, ok := tools[b.ToolUseID]
						if b.Type != "tool_result" || b.IsError || !ok {
							continue
						}
						n, err := s.replayEdit(use, l.Result, at)
						if err != nil {
							return changes, err
						}
						changes += n
						if use.Name == "Bash" {
							n, err := s.replayCommand(use, at)
							if err != nil {
								return changes, err
							}
							changes += n
						}
					}
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return changes, err
		}
	}
	return changes, endTurn()
}

// typedPrompt is the request a person typed, from a user line: not a tool's
// result, a slash command's echo, or a line Claude Code adds itself.
func typedPrompt(l pastLine, text string, blocks []block) string {
	if l.IsMeta || len(l.Result) > 0 {
		return ""
	}
	if text == "" {
		for _, b := range blocks {
			if b.Type == "tool_result" {
				return ""
			}
			if b.Type == "text" {
				text += b.Text
			}
		}
	}
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "<") || strings.HasPrefix(text, "Caveat:") {
		return ""
	}
	return text
}

// replayEdit records one edit from a transcript, with the file before and
// after worked out from what Claude Code kept of it, never from the file as it
// is now.
func (s session) replayEdit(use block, result json.RawMessage, at time.Time) (int, error) {
	if use.Name != "Edit" && use.Name != "Write" && use.Name != "MultiEdit" {
		return 0, nil
	}
	var in struct {
		File       string `json:"file_path"`
		Content    string `json:"content"`
		Old        string `json:"old_string"`
		New        string `json:"new_string"`
		ReplaceAll bool   `json:"replace_all"`
		Edits      []edit `json:"edits"`
	}
	var res struct {
		Original *string `json:"originalFile"`
		Type     string  `json:"type"`
	}
	if json.Unmarshal(use.Input, &in) != nil || in.File == "" || json.Unmarshal(result, &res) != nil {
		return 0, nil
	}
	if rel := relPath(s.project, in.File); strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return 0, nil
	}
	var before []byte
	if res.Original != nil {
		before = []byte(*res.Original)
	} else if !(use.Name == "Write" && res.Type == "create") {
		return 0, nil
	}
	var after string
	switch use.Name {
	case "Write":
		after = in.Content
	case "Edit":
		after = apply(string(before), in.Old, in.New, in.ReplaceAll)
	case "MultiEdit":
		after = string(before)
		for _, e := range in.Edits {
			after = apply(after, e.Old, e.New, e.ReplaceAll)
		}
	}
	if len(after) > maxFile {
		return 0, nil
	}
	n := len(s.entries())
	if err := s.record(in.File, []byte(after), before, true, "", at); err != nil {
		return 0, err
	}
	added := 0
	for _, e := range s.entries()[n:] {
		if e.What == "change" {
			added++
		}
	}
	return added, nil
}

// replayCommand records, from a transcript, a shell command that changed
// something outside the files: a kubectl scale, a helm upgrade, a value set
// in a service with vercel env add. Before, only edits were read, and a
// person who installed the plugin after setting a value in Vercel had it
// undone on day 3 with no word of the reason.
func (s session) replayCommand(use block, at time.Time) (int, error) {
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(use.Input, &in) != nil || strings.TrimSpace(in.Command) == "" {
		return 0, nil
	}
	added := 0
	for _, c := range Commands(in.Command) {
		if !c.Changes {
			continue
		}
		c.Command = s.clean(c.Command)
		if err := s.add(Entry{At: at, What: "command", Command: &c}); err != nil {
			return added, err
		}
		added++
	}
	return added, nil
}

func apply(text, old, new string, all bool) string {
	if all {
		return strings.ReplaceAll(text, old, new)
	}
	return strings.Replace(text, old, new, 1)
}

// historyLines is about what a screen holds of the history shown at the start
// of a session; the rest is left to /confighub:changes --summary.
const historyLines = 20

// historyAtStart shows the person, once a folder, at the start of the first
// session after its earlier sessions were read, what those sessions changed:
// every value by file, latest first, with the request behind each, as the
// summary shows them, cut to a screen. A person who installs the plugin into
// a folder they have worked in for weeks sees changes they had forgotten, at
// once; a count at the end of the first turn tells them nothing. It is a
// systemMessage, which Claude Code shows the person and does not give the
// agent, and the mark it leaves keeps the end-of-turn count from being shown
// as well.
func (s session) historyAtStart(now time.Time, out io.Writer) error {
	if !tipsOn() {
		return nil
	}
	mark := backfillMark(s.project)
	b, err := os.ReadFile(mark)
	if err != nil {
		return nil
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	told := mark + "-told"
	if _, err := os.Stat(told); err == nil || n == 0 {
		return nil
	}
	var sets [][]Entry
	var ids []string
	for _, r := range records(s.project, false) {
		sets, ids = append(sets, r.entries), append(ids, r.id)
	}
	order, byValue := latestFirst(ids, sets)
	if len(order) == 0 {
		return nil
	}
	if err := os.WriteFile(told, []byte(now.Format(time.RFC3339)+"\n"), 0o600); err != nil {
		return err
	}
	countTip("backfill", true, now)
	lines := []string{fmt.Sprintf("ConfigHub plugin: what your agents changed here in the last %d days, each with your request.", backfillDays), ""}
	file, shown := "", 0
	for _, k := range order {
		block := valueBlock(k, byValue[k])
		f, _, _ := strings.Cut(k, "\x00")
		if f != file {
			block = append([]string{f}, block...)
		}
		if shown > 0 && len(lines)+len(block) > historyLines {
			break
		}
		lines = append(lines, block...)
		file = f
		shown++
	}
	if more := len(order) - shown; more > 0 {
		lines = append(lines, fmt.Sprintf("and %d more values: /confighub:changes --summary", more))
	}
	lines = append(lines, "", "Agents are now told of these before changing them again. /confighub:changes --summary shows them; /confighub:help shows previews, prod gates, env sharing & OCI bundles. (Once; CUB_MINI_TIPS=0 for none.)")
	return json.NewEncoder(out).Encode(map[string]string{"systemMessage": strings.Join(lines, "\n")})
}

// backfillLine tells the person, once a folder, at the end of the first turn
// after its earlier sessions were read, what they gave, when the start of the
// session could not show them (the hook was cut short there, or tips were
// off then): one or the other, never both.
func (s session) backfillLine(now time.Time, out io.Writer) error {
	if !tipsOn() {
		return nil
	}
	mark := backfillMark(s.project)
	b, err := os.ReadFile(mark)
	if err != nil {
		return nil
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	told := mark + "-told"
	if _, err := os.Stat(told); err == nil || n == 0 {
		return nil
	}
	if err := os.WriteFile(told, []byte(now.Format(time.RFC3339)+"\n"), 0o600); err != nil {
		return err
	}
	countTip("backfill", true, now)
	what := "1 change"
	if n != 1 {
		what = fmt.Sprintf("%d changes", n)
	}
	msg := fmt.Sprintf("ConfigHub plugin: found %s your agents made to configuration here in the last %d days, from Claude Code's history, each with its request. Agents are now told of them. /confighub:changes shows them; /confighub:help shows previews, prod gates, env sharing & OCI bundles. (Once; CUB_MINI_TIPS=0 for none.)", what, backfillDays)
	return json.NewEncoder(out).Encode(map[string]string{"systemMessage": msg})
}
