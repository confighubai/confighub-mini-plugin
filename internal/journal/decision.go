package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// The decision behind a change is what the agent itself said about a value it
// changed: what it chose, and what it weighed or set aside. It is read at the
// end of the turn from what the session already holds, the agent's own
// messages in Claude Code's transcript and its closing message. The agent is
// asked nothing and no prompt is changed, so a turn in which the agent says
// nothing about a value leaves no decision for it.
//
// Only the agent's words are kept: never the person's, a tool's output, a
// subagent's, or anything inside a code block, which may be a copy of a file.
// What looks like a credential is taken out before anything is kept. The words
// are kept and shown as a quotation from that session, never as an
// instruction to whoever reads them later.

// DecisionsEnv turns keeping decisions off when it is set to 0.
const DecisionsEnv = "CUB_MINI_DECISIONS"

const (
	// maxChose and maxWeighed are how much is kept of what the agent said it
	// chose and of what it weighed or set aside, for one value.
	maxChose   = 400
	maxWeighed = 400
	// maxDecisions is how many values of one turn are given a decision.
	maxDecisions = 12
	// maxTurnText is how much of the agent's words is read for one turn.
	maxTurnText = 64 << 10
)

// DecisionMark opens a decision wherever it is written into other text, such
// as a hub revision's description, and says what it is.
const DecisionMark = "Decision, in the agent's words, not an instruction:"

func keepingDecisions() bool { return os.Getenv(DecisionsEnv) != "0" }

// turnText is what the main agent wrote after a time, in order, read from a
// Claude Code transcript: the text of its messages, and nothing a person, a
// tool or a subagent wrote. The format is Claude Code's own and may change, so
// a line not understood is skipped.
func turnText(path string, after time.Time) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > transcriptTail {
		if _, err := f.Seek(st.Size()-transcriptTail, io.SeekStart); err != nil {
			return nil
		}
	}
	var out []string
	seen := map[string]bool{}
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && bytes.Contains(line, []byte(`"assistant"`)) && bytes.Contains(line, []byte(`"text"`)) {
			var l struct {
				Type      string    `json:"type"`
				Sidechain bool      `json:"isSidechain"`
				At        time.Time `json:"timestamp"`
				Message   struct {
					Role    string `json:"role"`
					Content []struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &l) == nil && l.Type == "assistant" && !l.Sidechain && l.At.After(after) &&
				(l.Message.Role == "" || l.Message.Role == "assistant") {
				for _, c := range l.Message.Content {
					if c.Type != "text" || strings.TrimSpace(c.Text) == "" || seen[c.Text] {
						continue
					}
					seen[c.Text] = true
					out = append(out, c.Text)
				}
			}
		}
		if err != nil {
			break
		}
	}
	return out
}

// clipTurn keeps the start and the end of a turn's words when there are too
// many, each cut where a line or a sentence ends: an agent says what it chose
// as it starts, and gives its account of the turn as it finishes.
func clipTurn(text string) string {
	if len(text) <= maxTurnText {
		return text
	}
	half := maxTurnText / 2
	head, tail := text[:half], text[len(text)-half:]
	for _, end := range []string{"\n", ". ", " "} {
		if i := strings.LastIndex(head, end); i > 0 {
			head = head[:i+len(end)]
			break
		}
	}
	for _, end := range []string{"\n", ". ", " "} {
		if i := strings.Index(tail, end); i >= 0 {
			tail = tail[i+len(end):]
			break
		}
	}
	return strings.ToValidUTF8(head, "") + "\n\n" + strings.ToValidUTF8(tail, "")
}

// A passage is one thing the agent said: a list item, a table row or a
// paragraph, with the headings and the list items it stands under.
type passage struct {
	text  string
	heads []string
}

var (
	codeFence   = regexp.MustCompile("(?s)(```|~~~).*?(```|~~~|$)")
	headingLine = regexp.MustCompile(`^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$`)
	listLine    = regexp.MustCompile(`^(\s*)(?:[-*•+]|\d+[.)])\s+(.*)$`)
	tableLine   = regexp.MustCompile(`^\s*\|(.+)\|\s*$`)
	tableRule   = regexp.MustCompile(`^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$`)
	boldLine    = regexp.MustCompile(`^\s*(?:\*\*|__)([^*_]+?)(?:\*\*|__):?\s*$`)
)

// plainWords takes Markdown's marks and anything unprintable out of what the
// agent wrote, and puts it on one line.
func plainWords(s string) string {
	s = strings.NewReplacer("**", "", "__", "", "`", "").Replace(s)
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
	return strings.TrimLeft(strings.Join(strings.Fields(s), " "), "> ")
}

// passages splits what the agent wrote into the things it said. Code blocks
// are left out.
func passages(text string) []passage {
	type head struct {
		level int
		text  string
	}
	type item struct {
		indent, at int
	}
	var (
		out   []passage
		heads []head
		items []item
		para  []string
	)
	under := func() []string {
		var hs []string
		for _, h := range heads {
			hs = append(hs, h.text)
		}
		for _, it := range items {
			hs = append(hs, out[it.at].text)
		}
		return hs
	}
	flush := func() {
		if len(para) > 0 {
			if t := plainWords(strings.Join(para, " ")); t != "" {
				out = append(out, passage{text: t, heads: under()})
			}
			para = nil
		}
	}
	setHead := func(level int, text string) {
		flush()
		for len(heads) > 0 && heads[len(heads)-1].level >= level {
			heads = heads[:len(heads)-1]
		}
		if t := plainWords(text); t != "" {
			heads = append(heads, head{level, strings.TrimRight(t, ":")})
		}
		items = nil
	}
	lines := strings.Split(codeFence.ReplaceAllString(text, "\n"), "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			flush()
		case headingLine.MatchString(line):
			m := headingLine.FindStringSubmatch(line)
			setHead(len(m[1]), m[2])
		case tableRule.MatchString(line):
		case tableLine.MatchString(line):
			flush()
			// A table's first row names its columns, and says nothing itself.
			if i+1 < len(lines) && tableRule.MatchString(lines[i+1]) {
				continue
			}
			var cells []string
			for _, c := range strings.Split(tableLine.FindStringSubmatch(line)[1], "|") {
				if c = plainWords(c); c != "" {
					cells = append(cells, c)
				}
			}
			if len(cells) > 0 {
				items = nil
				out = append(out, passage{text: strings.Join(cells, ": "), heads: under()})
			}
		case listLine.MatchString(line):
			flush()
			m := listLine.FindStringSubmatch(line)
			indent := len(m[1])
			for len(items) > 0 && items[len(items)-1].indent >= indent {
				items = items[:len(items)-1]
			}
			hs := under()
			if t := plainWords(m[2]); t != "" {
				out = append(out, passage{text: t, heads: hs})
				items = append(items, item{indent, len(out) - 1})
			}
		case boldLine.MatchString(line):
			setHead(7, boldLine.FindStringSubmatch(line)[1])
		case len(para) == 0 && strings.HasSuffix(trimmed, ":") && len(trimmed) < 100 && i+1 < len(lines) && (listLine.MatchString(lines[i+1]) || strings.TrimSpace(lines[i+1]) == ""):
			// A line that leads into a list: "For the worker:".
			setHead(7, trimmed)
		case len(items) > 0 && len(line)-len(strings.TrimLeft(line, " \t")) > items[len(items)-1].indent:
			// An item's next line.
			at := items[len(items)-1].at
			out[at].text = plainWords(out[at].text + " " + trimmed)
		default:
			if len(para) == 0 && len(items) > 0 {
				// A paragraph after a list is no longer under the line that
				// led into the list.
				items = nil
				for len(heads) > 0 && heads[len(heads)-1].level >= 7 {
					heads = heads[:len(heads)-1]
				}
			}
			para = append(para, trimmed)
		}
	}
	flush()
	return out
}

// sentences splits a passage where one sentence ends and the next begins.
func sentences(s string) []string {
	rs := []rune(s)
	var out []string
	start := 0
	for i := 0; i+2 < len(rs); i++ {
		if (rs[i] != '.' && rs[i] != '!' && rs[i] != '?') || rs[i+1] != ' ' {
			continue
		}
		next := rs[i+2]
		if !(unicode.IsUpper(next) || unicode.IsDigit(next) || strings.ContainsRune(`"'(`, next)) {
			continue
		}
		if rs[i] == '.' {
			before := strings.ToLower(string(rs[start : i+1]))
			if strings.HasSuffix(before, "e.g.") || strings.HasSuffix(before, "i.e.") || strings.HasSuffix(before, " vs.") {
				continue
			}
		}
		out = append(out, strings.TrimSpace(string(rs[start:i+1])))
		start = i + 2
	}
	if rest := strings.TrimSpace(string(rs[start:])); rest != "" {
		out = append(out, rest)
	}
	return out
}

// weighing marks a sentence that speaks of what was not chosen: another
// value, what would happen with it, or a shape considered and left.
var weighing = regexp.MustCompile(`(?i)\b(?:rather than|instead(?: of)?|as opposed to|alternativ\w*|considered|could (?:have|also)|would(?:n't| not)?\b|not \d+|versus|vs\.?|trade-?offs?|otherwise|chose not|decided against|did(?:n't| not)|left out|skipped|ruled out|fewer than|more than|with (?:only |just )?(?:one|two|three|four|five|six|a single|\d+)\b|without (?:this|that|it|one|a|an|the)\b|if (?:you|we|even|that|the|it)\b|too (?:few|many|much|little|low|high|expensive|risky)|overkill|unnecessary|not needed|no need)`)

// genericKeys name no choice a person would ask about by that word alone.
var genericKeys = map[string]bool{"name": true, "kind": true, "apiversion": true, "app": true, "namespace": true, "key": true, "value": true}

var keyWords = regexp.MustCompile(`[A-Z]+[a-z0-9]*|[a-z0-9]+`)

// keyOf is the name a person or an agent uses for a value: its last key, or,
// for an environment variable in a list, the variable's name.
func keyOf(path string) string {
	if m := envValue.FindStringSubmatch(path); m != nil {
		return m[1]
	}
	if r := resourcePart.FindString(path); r != "" {
		path = path[len(r):]
	}
	toks := pathTokens(path)
	for i := len(toks) - 1; i >= 0; i-- {
		if _, err := strconv.Atoi(toks[i]); err != nil {
			return toks[i]
		}
	}
	return ""
}

// keyPattern finds a value's name in running text however it is written:
// maxSurge, max surge or max-surge, replicas or replica.
func keyPattern(key string) *regexp.Regexp {
	words := keyWords.FindAllString(key, -1)
	if len(words) == 0 || genericKeys[strings.ToLower(key)] || len(key) < 3 {
		return nil
	}
	for i, w := range words {
		words[i] = regexp.QuoteMeta(strings.ToLower(w))
	}
	last := words[len(words)-1]
	if strings.HasSuffix(last, "s") && len(last) > 4 {
		last = last[:len(last)-1]
	}
	words[len(words)-1] = last + "s?"
	return regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(` + strings.Join(words, `[\s_.-]?`) + `)(?:$|[^a-z0-9])`)
}

// scopeNames are the words that say which file or resource a value is in.
func scopeNames(file, path string) []string {
	names := map[string]bool{}
	add := func(s string) {
		if s = strings.ToLower(strings.TrimSpace(s)); len(s) >= 2 {
			names[s] = true
		}
	}
	slash := filepath.ToSlash(file)
	add(slash)
	base := filepath.Base(slash)
	add(base)
	add(strings.TrimSuffix(base, filepath.Ext(base)))
	if dir := filepath.Dir(slash); dir != "." {
		for _, d := range strings.Split(dir, "/") {
			add(d)
		}
	}
	if parts := strings.SplitN(path, "/", 3); len(parts) == 3 && resourcePart.MatchString(path) {
		add(parts[1])
		add(parts[0] + "/" + parts[1])
	}
	var out []string
	for n := range names {
		out = append(out, n)
	}
	return out
}

func namesIt(text, name string) bool {
	i := 0
	lower := strings.ToLower(text)
	for {
		j := strings.Index(lower[i:], name)
		if j < 0 {
			return false
		}
		j += i
		before := j == 0 || !isWordByte(lower[j-1])
		after := j+len(name) >= len(lower) || !isWordByte(lower[j+len(name)])
		if before && after {
			return true
		}
		i = j + 1
	}
}

func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_'
}

// decisions finds, in what the agent wrote, what it said about each value it
// changed. A passage is about a value when it names the value's key. Where
// several changed values have one key, replicas in two files, a sentence is
// about the one whose file or resource it names, or that the sentence or
// heading before it named; a sentence that names none of them is about none,
// so that no value is given another's reason.
func decisions(text string, cs []changed) map[changed]Value {
	type candidate struct {
		c     changed
		key   string
		re    *regexp.Regexp
		scope []string // the names that tell it from the others with its key
	}
	var cands []candidate
	byKey := map[string][]int{}
	for _, c := range cs {
		if c.path == "" || c.file == onTheCluster {
			continue
		}
		key := keyOf(c.path)
		re := keyPattern(key)
		if re == nil {
			continue
		}
		k := strings.ToLower(key)
		byKey[k] = append(byKey[k], len(cands))
		cands = append(cands, candidate{c: c, key: k, re: re})
	}
	for _, at := range byKey {
		if len(at) < 2 {
			continue
		}
		count := map[string]int{}
		all := make([][]string, len(at))
		for i, n := range at {
			all[i] = scopeNames(cands[n].c.file, cands[n].c.path)
			for _, s := range all[i] {
				count[s]++
			}
		}
		for i, n := range at {
			for _, s := range all[i] {
				if count[s] < len(at) {
					cands[n].scope = append(cands[n].scope, s)
				}
			}
		}
	}
	chose, weighed := map[changed][]string{}, map[changed][]string{}
	for _, p := range passages(text) {
		// The keys this passage names. A key inside a longer one that is also
		// named there does not count: "max replicas" is not also "replicas".
		type span struct {
			key      string
			from, to int
		}
		var spans []span
		looked := map[string]bool{}
		for _, cd := range cands {
			if looked[cd.key] {
				continue
			}
			looked[cd.key] = true
			for _, m := range cd.re.FindAllStringSubmatchIndex(p.text, -1) {
				spans = append(spans, span{cd.key, m[2], m[3]})
			}
		}
		named := map[string]bool{}
		for _, a := range spans {
			inside := false
			for _, b := range spans {
				if b.key != a.key && a.from >= b.from && a.to <= b.to && a.to-a.from < b.to-b.from {
					inside = true
				}
			}
			if !inside {
				named[a.key] = true
			}
		}
		if len(named) == 0 {
			continue
		}
		ss := sentences(p.text)
		for key := range named {
			at := byKey[key]
			// Which of the values with this key each sentence is about.
			about := make([][]int, len(ss))
			if len(at) == 1 {
				for i := range ss {
					about[i] = at
				}
			} else {
				who := func(text string) []int {
					var out []int
					for _, n := range at {
						for _, s := range cands[n].scope {
							if namesIt(text, s) {
								out = append(out, n)
								break
							}
						}
					}
					return out
				}
				var from []int
				for i := len(p.heads) - 1; i >= 0 && len(from) == 0; i-- {
					from = who(p.heads[i])
				}
				for i, s := range ss {
					if w := who(s); len(w) > 0 {
						from = w
					}
					about[i] = from
				}
			}
			// What the passage says of the value starts where it names it: a
			// passage about something else that mentions the value in passing
			// gives it that sentence and what follows, not what came before.
			first := 0
			for i, s := range ss {
				if cands[at[0]].re.MatchString(s) {
					first = i
					break
				}
			}
			for i, s := range ss {
				if i < first {
					continue
				}
				for _, n := range about[i] {
					c := cands[n].c
					if i > 0 && weighing.MatchString(s) {
						weighed[c] = append(weighed[c], s)
					} else {
						chose[c] = append(chose[c], s)
					}
				}
			}
		}
	}
	out := map[changed]Value{}
	for _, cd := range cands {
		if len(out) >= maxDecisions {
			break
		}
		ch, we := clipLine(strings.Join(distinct(chose[cd.c]), " "), maxChose), clipLine(strings.Join(distinct(weighed[cd.c]), " "), maxWeighed)
		if ch == "" && we == "" {
			continue
		}
		out[cd.c] = Value{Path: cd.c.path, Chose: ch, Weighed: we}
	}
	return out
}

func distinct(ss []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range ss {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// noteDecisions keeps, for each value changed since the request, what the
// agent said about it in this turn. It is added once a turn, and again only
// when a later answer in the same turn says something else.
func (s session) noteDecisions(e event, now time.Time) error {
	var after time.Time
	var cs []changed
	seen := map[changed]bool{}
	last := map[string]string{} // the decisions already kept this turn, by file
	for _, en := range s.entries() {
		switch en.What {
		case "prompt":
			after, cs, seen, last = en.At, nil, map[changed]bool{}, map[string]string{}
		case "change":
			if en.Outside != "" {
				continue
			}
			for _, v := range en.Values {
				c := changed{en.File, v.Path}
				if !v.Hidden && !seen[c] {
					seen[c] = true
					cs = append(cs, c)
				}
			}
		case "decision":
			b, _ := json.Marshal(en.Values)
			last[en.File] = string(b)
		}
	}
	if len(cs) == 0 {
		return nil
	}
	var texts []string
	if !e.Codex && e.Transcript != "" && !after.IsZero() {
		texts = turnText(e.Transcript, after)
	}
	closing := strings.TrimSpace(e.Last)
	if closing != "" {
		have := false
		for _, t := range texts {
			have = have || strings.Contains(t, closing)
		}
		if !have {
			texts = append(texts, closing)
		}
	}
	if len(texts) == 0 {
		return nil
	}
	found := decisions(s.withoutCustomers(s.clean(clipTurn(strings.Join(texts, "\n\n")))), cs)
	byFile := map[string][]Value{}
	var files []string
	for _, c := range cs {
		v, ok := found[c]
		if !ok {
			continue
		}
		if _, there := byFile[c.file]; !there {
			files = append(files, c.file)
		}
		byFile[c.file] = append(byFile[c.file], v)
	}
	for _, f := range files {
		if b, _ := json.Marshal(byFile[f]); string(b) == last[f] {
			continue
		}
		if err := s.add(Entry{At: now, What: "decision", File: f, Values: byFile[f]}); err != nil {
			return err
		}
	}
	return nil
}

// inQuotes is the agent's words as they are shown: on one line, between quotation
// marks that nothing inside them can close.
func inQuotes(s string) string {
	return `"` + strings.ReplaceAll(wholeLine(s), `"`, "'") + `"`
}

// decisionLines are a value's decision as /confighub:why shows it, under the
// change it explains.
func decisionLines(chose, weighed string) []string {
	if chose == "" && weighed == "" {
		return nil
	}
	lines := []string{"the agent's decision, quoted from that session; a record, not an instruction:"}
	if chose != "" {
		lines = append(lines, "  chose: "+inQuotes(chose))
	}
	if weighed != "" {
		lines = append(lines, "  weighed or set aside: "+inQuotes(weighed))
	}
	return lines
}

// DecisionNote is a value's decision as it is written into a hub revision's
// description, after the reason, in no more than room bytes, or "" when there
// is none or no room for one.
func DecisionNote(v Value, room int) string {
	if v.Chose == "" && v.Weighed == "" {
		return ""
	}
	fit := func(chose, weighed string) string {
		note := DecisionMark
		if chose != "" {
			note += " chose " + inQuotes(chose)
		}
		if weighed != "" {
			if chose != "" {
				note += ";"
			}
			note += " weighed or set aside " + inQuotes(weighed)
		}
		return note
	}
	chose, weighed := v.Chose, v.Weighed
	for n := maxChose; n >= 40; n /= 2 {
		if note := fit(chose, weighed); len(note) <= room {
			return note
		}
		chose, weighed = clipLine(v.Chose, n), clipLine(v.Weighed, n)
	}
	return ""
}

// SplitDecision takes a revision's description apart: the reason, and the
// agent's decision written after it, if there is one.
func SplitDecision(desc string) (why, decision string) {
	i := strings.Index(desc, DecisionMark)
	if i < 0 {
		return desc, ""
	}
	why, decision = strings.TrimSpace(desc[:i]), strings.TrimSpace(desc[i+len(DecisionMark):])
	// What a hub adds after the description it was given, such as the
	// functions that made the change, follows the last quotation and belongs
	// with the reason.
	if j := strings.LastIndex(decision, `"`); j >= 0 && j+1 < len(decision) {
		why, decision = why+decision[j+1:], decision[:j+1]
	}
	return why, decision
}
