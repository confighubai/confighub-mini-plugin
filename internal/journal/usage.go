package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Token use: at the end of each turn, the model calls the turn made are read
// from Claude Code's own transcript of the session and kept in the record, so
// that what a change cost is kept beside why it was made. Only the counts are
// kept: never a prompt, an answer or anything else from the transcript.

// Usage is the model calls of a turn, or of the part of it since the last
// time they were counted.
type Usage struct {
	Models     []string `json:"models,omitempty"`
	Calls      int      `json:"calls"`
	Input      int64    `json:"input"` // input tokens that were neither read from nor written to the cache
	CacheWrite int64    `json:"cacheWrite,omitempty"`
	CacheRead  int64    `json:"cacheRead,omitempty"`
	Output     int64    `json:"output"`
	// Sub is the calls of the subagents the turn started, apart from the
	// main agent's, so that what the agent itself did stays readable.
	Sub *Usage `json:"subagents,omitempty"`
	// Refused counts transcript lines not counted because their figures
	// cannot be true: a negative count, or more than any one call can use.
	Refused int `json:"refused,omitempty"`
}

// in is every input token, cached or not.
func (u Usage) in() int64 { return u.Input + u.CacheWrite + u.CacheRead }

func (u *Usage) addUp(o Usage) {
	u.Refused += o.Refused
	if o.Sub != nil {
		if u.Sub == nil {
			u.Sub = &Usage{}
		}
		u.Sub.addUp(*o.Sub)
	}
	u.Calls += o.Calls
	u.Input += o.Input
	u.CacheWrite += o.CacheWrite
	u.CacheRead += o.CacheRead
	u.Output += o.Output
	for _, m := range o.Models {
		found := false
		for _, have := range u.Models {
			found = found || have == m
		}
		if !found {
			u.Models = append(u.Models, m)
		}
	}
	sort.Strings(u.Models)
}

// keepingUsage says whether token use is kept: always, unless turned off.
func keepingUsage() bool { return os.Getenv("CUB_MINI_USAGE") != "0" }

// transcriptTail is how much of the end of a transcript is read: far more
// than one turn writes, and a bound on the time a long session's turn takes.
const transcriptTail = 16 << 20

// Bounds on what one call can use. A figure outside them is not true of any
// call Claude Code makes, so the line is refused rather than counted: a
// transcript that says otherwise was damaged or written by something else.
const (
	maxCallTokensIn  = 10_000_000
	maxCallTokensOut = 1_000_000
)

// modelName is what a model's name looks like. Anything else in its place,
// such as a key pasted where a name belongs, is not kept.
var modelName = regexp.MustCompile(`^[a-z][a-z0-9.\-_]{1,63}(\[[0-9a-z]{1,8}\])?$`)

// cleanModel is the model's name as it is kept, or "" when it does not look
// like one, or looks like a credential.
func cleanModel(m string) string {
	if !modelName.MatchString(m) || knownToken.MatchString(m) || longRun.MatchString(m) {
		return ""
	}
	return m
}

// longRun is a run of letters and digits longer than any model name has
// between its dashes, as a key or a token has.
var longRun = regexp.MustCompile(`[a-z0-9]{24,}`)

// transcriptUsage adds up the model calls the main agent made after a time,
// read from a Claude Code transcript, and those of the subagents started
// after it. Claude Code writes a line for each part of an answer, each with
// the call's usage, so each call is counted once, by its message ID; a line
// copied into the transcript again, as a compacted or resumed session does,
// is the same call. A subagent's calls are in a transcript of its own, beside
// the session's: those of a subagent started after the time are counted with
// the turn, apart from the main agent's. A subagent started in an earlier
// turn, still running, is not counted again.
func transcriptUsage(path string, after time.Time) Usage {
	seen := map[string]bool{}
	u := readUsage(path, after, seen, false)
	sub := Usage{}
	// The lines of subagents that older versions of Claude Code wrote into
	// the session's own transcript.
	sub.addUp(readUsage(path, after, seen, true))
	dir := strings.TrimSuffix(path, filepath.Ext(path))
	agents, _ := filepath.Glob(filepath.Join(dir, "subagents", "agent-*.jsonl"))
	for _, a := range agents {
		if started := transcriptStart(a); started.IsZero() || !started.After(after) {
			continue
		}
		sub.addUp(readUsage(a, after, seen, true))
	}
	if sub.Calls > 0 || sub.Refused > 0 {
		u.Refused += sub.Refused
		sub.Refused = 0
		u.Sub = &sub
	}
	return u
}

// transcriptStart is when a transcript's first line was written.
func transcriptStart(path string) time.Time {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	line, _ := bufio.NewReaderSize(f, 1<<16).ReadBytes('\n')
	var l struct {
		At time.Time `json:"timestamp"`
	}
	_ = json.Unmarshal(line, &l)
	return l.At
}

// readUsage adds up the calls in one transcript made after a time: the main
// agent's, or with sidechain, a subagent's.
func readUsage(path string, after time.Time, seen map[string]bool, sidechain bool) Usage {
	var u Usage
	f, err := os.Open(path)
	if err != nil {
		return u
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > transcriptTail {
		if _, err := f.Seek(st.Size()-transcriptTail, io.SeekStart); err != nil {
			return u
		}
	}
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && bytes.Contains(line, []byte(`"usage"`)) && bytes.Contains(line, []byte(`"assistant"`)) {
			var l struct {
				Type      string    `json:"type"`
				Sidechain bool      `json:"isSidechain"`
				At        time.Time `json:"timestamp"`
				Message   struct {
					ID    string `json:"id"`
					Model string `json:"model"`
					Usage struct {
						Input      int64 `json:"input_tokens"`
						CacheWrite int64 `json:"cache_creation_input_tokens"`
						CacheRead  int64 `json:"cache_read_input_tokens"`
						Output     int64 `json:"output_tokens"`
					} `json:"usage"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &l) == nil && l.Type == "assistant" && l.Sidechain == sidechain && l.At.After(after) &&
				l.Message.ID != "" && !seen[l.Message.ID] && !strings.HasPrefix(l.Message.Model, "<") {
				seen[l.Message.ID] = true
				mu := l.Message.Usage
				switch {
				case mu.Input < 0 || mu.CacheWrite < 0 || mu.CacheRead < 0 || mu.Output < 0,
					mu.Input+mu.CacheWrite+mu.CacheRead > maxCallTokensIn, mu.Output > maxCallTokensOut:
					u.Refused++
				default:
					var models []string
					if m := cleanModel(l.Message.Model); m != "" {
						models = []string{m}
					}
					u.addUp(Usage{Models: models, Calls: 1, Input: mu.Input, CacheWrite: mu.CacheWrite, CacheRead: mu.CacheRead, Output: mu.Output})
				}
			}
		}
		if err != nil {
			break
		}
	}
	return u
}

// noteUsage keeps the model calls made since the turn's request, or since
// they were last counted in this turn, when a Stop hook kept the agent going.
func (s session) noteUsage(transcript string, now time.Time) error {
	if transcript == "" {
		return nil
	}
	var after time.Time
	for _, e := range s.entries() {
		if e.What == "prompt" || e.What == "usage" {
			after = e.At
		}
	}
	if after.IsZero() {
		return nil
	}
	u := transcriptUsage(transcript, after)
	if u.Calls == 0 && u.Sub == nil && u.Refused == 0 {
		return nil
	}
	return s.add(Entry{At: now, What: "usage", Usage: &u})
}

// sessionUsage adds up the model calls kept in a session's record.
func sessionUsage(es []Entry) Usage {
	var u Usage
	for _, e := range es {
		if e.What == "usage" && e.Usage != nil {
			u.addUp(*e.Usage)
		}
	}
	return u
}

// usageLine says, in a sentence, what a session's model calls came to.
func usageLine(u Usage) string {
	if u.Calls == 0 && u.Sub == nil {
		return ""
	}
	line := callsLine(u)
	if u.Sub != nil && u.Sub.Calls > 0 {
		line += "; its subagents, " + callsLine(*u.Sub)
	}
	if u.Refused > 0 {
		line += fmt.Sprintf("; %s not counted, as no call uses what %s", words.Count(u.Refused, "transcript line"), map[bool]string{true: "it says", false: "they say"}[u.Refused == 1])
	}
	return line
}

func callsLine(u Usage) string {
	calls := "1 call"
	if u.Calls != 1 {
		calls = thousands(int64(u.Calls)) + " calls"
	}
	in := thousands(u.in()) + " tokens in"
	if u.CacheRead > 0 {
		in += " (" + thousands(u.CacheRead) + " from the cache)"
	}
	models := strings.Join(u.Models, " and ")
	if models == "" {
		models = "a model not named"
	}
	return fmt.Sprintf("%s, %s; %s, %s out", models, calls, in, thousands(u.Output))
}

func thousands(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// UsageReport prints the model calls of each session kept for a folder,
// latest first, and the total, for cub mini changes --usage; with prices, what
// they cost, about; with asJSON, the same as JSON.
func UsageReport(project string, w io.Writer, p Prices, pricesFile string, asJSON bool) error {
	type row struct {
		ID       string    `json:"session"`
		Start    time.Time `json:"start"`
		Asked    string    `json:"firstAsked,omitempty"`
		Usage    Usage     `json:"usage"`
		Dollars  float64   `json:"aboutDollars,omitempty"`
		Unpriced int       `json:"turnsNotPriced,omitempty"`
	}
	var rows []row
	var total Usage
	var dollars float64
	unpriced := 0
	for _, s := range records(project, false) {
		u := sessionUsage(s.entries)
		if u.Calls == 0 && u.Sub == nil {
			continue
		}
		r := row{ID: s.id, Usage: u}
		for _, e := range s.entries {
			if r.Start.IsZero() {
				r.Start = e.At
			}
			if e.What == "prompt" && r.Asked == "" {
				r.Asked = oneLine(e.Text)
			}
			// Priced a count at a time: each is one turn's calls, or part of one.
			if p != nil && e.What == "usage" && e.Usage != nil {
				if d, ok := p.of(*e.Usage); ok {
					r.Dollars += d
				} else {
					r.Unpriced++
				}
			}
		}
		rows = append(rows, r)
		total.addUp(u)
		dollars += r.Dollars
		unpriced += r.Unpriced
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Start.After(rows[j].Start) })
	if asJSON {
		if rows == nil {
			rows = []row{}
		}
		b, err := json.MarshalIndent(map[string]any{"folder": project, "sessions": rows, "total": total, "aboutDollars": dollars, "prices": pricesFile}, "", "  ")
		if err != nil {
			return err
		}
		_, err = w.Write(append(b, '\n'))
		return err
	}
	if len(rows) == 0 {
		fmt.Fprintf(w, "No model use is recorded for %s yet. This version of the plugin records it at the end of each turn.\n", project)
		return nil
	}
	money := func(d float64, n int) string {
		if p == nil {
			return ""
		}
		s := fmt.Sprintf("; about $%.2f", d)
		if n > 0 {
			s += fmt.Sprintf(", %s not priced", words.Count(n, "count"))
		}
		return s
	}
	fmt.Fprintf(w, "Model use in %s, by session, latest first\n", project)
	for _, r := range rows {
		fmt.Fprintf(w, "\n  %s, session %s\n    %s%s\n", r.Start.Local().Format("2 January 15:04"), short(r.ID), upper(usageLine(r.Usage)), money(r.Dollars, r.Unpriced))
		if r.Asked != "" {
			fmt.Fprintf(w, "    first asked: %s\n", clipTo(r.Asked, 100))
		}
	}
	fmt.Fprintf(w, "\nIn all, %s: %s%s.\n", words.Count(len(rows), "session"), usageLine(total), money(dollars, unpriced))
	if p != nil {
		fmt.Fprintf(w, "Dollars are about what the tokens cost at the prices in %s, which you keep.\n", pricesFile)
	}
	return nil
}

func clipTo(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
