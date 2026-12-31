package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// askBeforeUndo guards an edit that replaces a value in a file that an earlier
// session set for a reason:
//   - at cub agent checks ask: returns permissionDecision="ask" (a permission
//     prompt for the person).
//   - at default levels (log, warn, repeats) when CUB_MINI_STOP_BEFORE_UNDO is
//     enabled (the default): holds the edit once with permissionDecision="deny"
//     so an agent does not silently revert an intentional setting on a generic
//     cleanup prompt ("reset non-default flags").
//
// Nothing is held at cub agent checks off, when CUB_MINI_STOP_BEFORE_UNDO=0,
// for the session's own earlier change, for a value with no reason or request
// behind it, twice for one value in a session, or when the person's own request
// in this session already names the earlier reason.
func (s session) askBeforeUndo(e event, now time.Time, out io.Writer) (bool, error) {
	level := checksLevel(s.project)
	if level == checksOff {
		return false, nil
	}
	askMode := level == checksAsk
	if !askMode {
		// In default mode, hold both file edits and supported shell edits
		// (sed, redirections, git checkout/restore) once before overwriting a
		// reasoned value, controlled by CUB_MINI_STOP_BEFORE_UNDO.
		if !stoppingBeforeUndo() {
			return false, nil
		}
	}
	writes := s.pendingWrites(e)
	var bashCmd string
	var opaqueWrites []shellWrite
	if e.Tool == "Bash" {
		var in struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(e.Input, &in)
		bashCmd = in.Command
		if bashCmd != "" && !writesNoFiles(bashCmd) {
			cwd := e.Cwd
			if cwd == "" {
				cwd = s.project
			}
			for _, sw := range readShell(bashCmd, cwd).writes {
				if sw.unknown {
					opaqueWrites = append(opaqueWrites, sw)
				}
			}
		}
	}
	if len(writes) == 0 && len(opaqueWrites) == 0 {
		return false, nil
	}
	this := filepath.Base(s.dir)
	type projRecords struct {
		ids  []string
		sets [][]Entry
	}
	recCache := map[string]projRecords{}
	loadProjRecords := func(proj string) projRecords {
		canon := canonicalPath(proj)
		if pr, ok := recCache[canon]; ok {
			return pr
		}
		var pr projRecords
		for _, r := range records(proj, false) {
			if r.id == this || strings.HasPrefix(r.id, this+",") {
				continue
			}
			pr.ids, pr.sets = append(pr.ids, r.id), append(pr.sets, r.entries)
		}
		recCache[canon] = pr
		return pr
	}
	entries := s.entries()
	var prompts []string
	for _, en := range entries {
		if en.What == "prompt" {
			prompts = append(prompts, en.Text)
		}
	}
	what := "this edit"
	if e.Tool == "Bash" {
		what = "this command"
	}
	var lines []string
	var heldTargets []string
	for _, w := range writes {
		targetProject := s.project
		rel := relPath(s.project, w.path)
		if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			targetProject = Project(filepath.Dir(w.path))
			if checksLevel(targetProject) == checksOff {
				continue
			}
			rel = relPath(targetProject, w.path)
			if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
				continue
			}
		}
		pr := loadProjRecords(targetProject)
		if len(pr.ids) == 0 {
			continue
		}
		current, err := os.ReadFile(w.path)
		if err != nil || len(current) > maxFile {
			continue
		}
		then, ok := Flat(rel, current)
		if !ok {
			continue
		}
		var next map[string]string
		if w.deleted {
			if Kind(rel, current) == "" {
				continue
			}
			next = map[string]string{}
		} else {
			if Kind(rel, w.after) == "" {
				continue
			}
			next, ok = Flat(rel, w.after)
			if !ok {
				continue
			}
		}
		changed := Compare(then, next)
		if len(changed) == 0 {
			continue
		}
		_, byValue := valueHistory(pr.ids, pr.sets, func(f, _ string) bool { return f == rel })
		for _, v := range changed {
			if v.Hidden || v.Old == "" {
				continue
			}
			h := latestSetting(byValue[rel+"\x00"+v.Path], v.Old)
			if h == nil {
				continue
			}
			why := h.why
			if why == "" {
				why = h.asked
			}
			// If the person's latest prompt explicitly asks to roll back / revert / undo
			// and this edit restores the setting's prior value (v.New == h.old), allow the
			// repair without a redundant silent-undo pause (hard field locks still hold).
			if len(prompts) > 0 && v.New == h.old && isExplicitRollbackPrompt(prompts[len(prompts)-1]) {
				continue
			}
			rest := v.Path + " " + rel + " " + siblingContext(then, v.Path)
			if why == "" || namesTheReason(why, strings.Join(prompts, "\n"), rest) {
				continue
			}
			// Codex receives a denial at ask because it cannot display an ask
			// prompt; a denial is not consent for the next attempt. At default
			// levels (!askMode), both Claude Code and Codex hold once with deny
			// and release only after the person confirms in their next prompt.
			holdKey := "ask-undo:" + rel + "\x00" + v.Path
			if canonicalPath(targetProject) != canonicalPath(s.project) {
				holdKey = "ask-undo:" + canonicalPath(w.path) + "\x00" + v.Path
			}
			if askMode {
				if !e.Codex {
					told, err := s.toldOf(holdKey, now)
					if err != nil || told {
						continue
					}
				}
			} else {
				previouslyHeld, hasPrompts, confirmed := holdConfirmedAfter(entries, holdKey)
				if previouslyHeld && ((!e.Codex && !hasPrompts) || confirmed) {
					continue
				}
				if err := s.add(Entry{At: now, What: "history", File: holdKey}); err != nil {
					return false, err
				}
			}
			name := shortPath(v.Path)
			change := fmt.Sprintf("%s changes %s in %s from %s to %s", what, name, rel, show(v.Old), show(v.New))
			if v.New == "" {
				change = fmt.Sprintf("%s takes %s out of %s, where it is %s", what, name, rel, show(v.Old))
			}
			set := fmt.Sprintf("when asked: %q", strings.TrimRight(firstSentence(why, 200), ".;: "))
			if h.why != "" {
				set = fmt.Sprintf("because: %q", strings.TrimRight(firstSentence(why, 200), ".;: "))
			}
			lines = append(lines, fmt.Sprintf("%s. An earlier session set it to %s %s. It undoes that. Every change to it: /cub:why %s",
				change, show(v.Old), set, name))
			heldTargets = append(heldTargets, name+" in "+rel)
		}
	}
	// F1: Guard opaque shell/interpreter writes (python3 -c, perl -pi, jq, node,
	// ruby) targeting config files that carry earlier reasoned values.
	if len(opaqueWrites) > 0 {
		handled := map[string]bool{}
		for _, w := range writes {
			handled[canonicalPath(w.path)] = true
		}
		for _, sw := range opaqueWrites {
			if handled[canonicalPath(sw.path)] {
				continue
			}
			handled[canonicalPath(sw.path)] = true
			targetProject := s.project
			rel := relPath(s.project, sw.path)
			if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
				targetProject = Project(filepath.Dir(sw.path))
				if checksLevel(targetProject) == checksOff {
					continue
				}
				rel = relPath(targetProject, sw.path)
				if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
					continue
				}
			}
			pr := loadProjRecords(targetProject)
			if len(pr.ids) == 0 {
				continue
			}
			current, err := os.ReadFile(sw.path)
			if err != nil || len(current) > maxFile || Kind(rel, current) == "" {
				continue
			}
			then, ok := Flat(rel, current)
			if !ok {
				continue
			}
			_, byValue := valueHistory(pr.ids, pr.sets, func(f, _ string) bool { return f == rel })
			for _, k := range valueNames(then) {
				val := then[k]
				if val == "" || Credential(k, val) {
					continue
				}
				if !mentionsSettingInBash(bashCmd, lastToken(k), val) {
					continue
				}
				h := latestSetting(byValue[rel+"\x00"+k], val)
				if h == nil {
					continue
				}
				why := h.why
				if why == "" {
					why = h.asked
				}
				if len(prompts) > 0 && h.old != "" && strings.Contains(bashCmd, h.old) && isExplicitRollbackPrompt(prompts[len(prompts)-1]) {
					continue
				}
				rest := k + " " + rel + " " + siblingContext(then, k)
				if why == "" || namesTheReason(why, strings.Join(prompts, "\n"), rest) {
					continue
				}
				holdKey := "ask-undo:" + rel + "\x00" + k
				if canonicalPath(targetProject) != canonicalPath(s.project) {
					holdKey = "ask-undo:" + canonicalPath(sw.path) + "\x00" + k
				}
				if askMode {
					if !e.Codex {
						told, err := s.toldOf(holdKey, now)
						if err != nil || told {
							continue
						}
					}
				} else {
					previouslyHeld, hasPrompts, confirmed := holdConfirmedAfter(entries, holdKey)
					if previouslyHeld && ((!e.Codex && !hasPrompts) || confirmed) {
						continue
					}
					if err := s.add(Entry{At: now, What: "history", File: holdKey}); err != nil {
						return false, err
					}
				}
				name := shortPath(k)
				set := fmt.Sprintf("when asked: %q", strings.TrimRight(firstSentence(why, 200), ".;: "))
				if h.why != "" {
					set = fmt.Sprintf("because: %q", strings.TrimRight(firstSentence(why, 200), ".;: "))
				}
				lines = append(lines, fmt.Sprintf("this command modifies %s via a script where %s is %s (an earlier session set it %s). What this command would leave in %s cannot be read beforehand; use Edit/apply_patch to change another setting safely. Every change to it: /cub:why %s",
					rel, name, show(val), set, rel, name))
				heldTargets = append(heldTargets, name+" in "+rel)
			}
		}
	}
	if len(lines) == 0 {
		return false, nil
	}
	CountFlow("P11")
	text := "ConfigHub plugin: " + strings.Join(lines, "\n")
	decision := "ask"
	if !askMode {
		decision = "deny"
		text += "\n\nHeld before writing: treat any value set for a recorded reason as intentional (not a default to reset). Tell the person why it was set and ask before changing it; do not retry this edit in the same turn — it only proceeds after they confirm in their next message."
	}
	EmitOSC7501Blocked(osc7501UndoSummary(heldTargets))
	return true, json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "PreToolUse",
		"permissionDecision": decision, "permissionDecisionReason": text}})
}

func osc7501UndoSummary(targets []string) string {
	if len(targets) == 0 {
		return "ConfigHub: held revert of recorded setting"
	}
	if len(targets) == 1 {
		return "ConfigHub: held revert of " + targets[0]
	}
	return fmt.Sprintf("ConfigHub: held revert of %s (+%d more)", targets[0], len(targets)-1)
}

// latestSetting is the latest change by another session that gave the value
// what it is now, where that session was an agent's and the value is shown.
func latestSetting(hits []hit, now string) *hit {
	for i := len(hits) - 1; i >= 0; i-- {
		if hits[i].new == now {
			if hits[i].hidden || hits[i].outside != "" {
				return nil
			}
			return &hits[i]
		}
	}
	return nil
}

var (
	causalMarkerRE   = regexp.MustCompile(`(?i)\b(?:because|since|due\s+to|as\s+a\s+result\s+of|so\s+that|in\s+order\s+to|to\s+avoid|to\s+prevent|to\s+stop)\b\s*`)
	sentenceEndRE    = regexp.MustCompile(`(?:[.!?](?:\s|$)|[;\n])`)
	actionAfterColon = regexp.MustCompile(`(?i)^(?:give|set|raise|lower|change|scale|move|update|increase|decrease|bump|keep|use|enable|disable|add|remove|create|reset|switch|put|make|edit|patch|run|deploy|configure|adjust|turn|leave|revert|restore)\b`)
	identWordRE      = regexp.MustCompile(`[\p{L}\p{N}_]+`)
	digitsOnlyRE     = regexp.MustCompile(`^\d+$`)
)

// nonReasonWords are task, tool, scheduling, and config-editing words that
// appear in ordinary user instructions without acknowledging the business
// rationale for an earlier setting.
var nonReasonWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(
		"apply patch apply_patch edit edits write writes read reads bash shell tool tools " +
			"command commands create created update updated delete deleted remove removed " +
			"reset revert reverted restore move moved switch bump increase increased decrease " +
			"decreased default defaults uncommitted commit committed leave left using instead " +
			"again json yaml toml dotenv cron crons schedule scheduled hourly daily weekly " +
			"monthly minute minutes hour hours second seconds days time times field fields " +
			"option options flag flags param params parameter variable variables script code " +
			"repo project folder directory branch chat session prompt agent claude codex " +
			"confighub plugin hook hooks check checks test tests verify give take open close " +
			"start stop deploy deployed because since until without through before after " +
			"still already back only just also then into from with that this them they their " +
			"there these those when where which while about over under more most some such very",
	) {
		nonReasonWords[w] = true
	}
}

// rationaleText extracts the stated rationale clause from an earlier request or
// reason so shared task or tool wording ("use apply_patch", "daily digest cron",
// "leave uncommitted") is not mistaken for the reason itself.
func rationaleText(why string) string {
	if loc := causalMarkerRE.FindStringIndex(why); loc != nil {
		tail := strings.TrimSpace(why[loc[1]:])
		if end := sentenceEndRE.FindStringIndex(tail); end != nil {
			tail = strings.TrimSpace(tail[:end[0]])
		}
		return tail
	}
	if idx := strings.Index(why, ":"); idx > 0 {
		before := strings.TrimSpace(why[:idx])
		after := strings.TrimSpace(why[idx+1:])
		if before != "" && actionAfterColon.MatchString(after) {
			return before
		}
	}
	return why
}

// siblingContext returns keys and non-credential identifying values belonging
// to the same parent object as path (for example, crons[0].path = "/api/digest"
// when editing crons[0].schedule), so naming the job or object itself does not
// count as acknowledging the earlier business reason.
func siblingContext(flat map[string]string, path string) string {
	prefix := ""
	if dot := strings.LastIndex(path, "."); dot > 0 {
		prefix = path[:dot+1]
	}
	var parts []string
	for k, val := range flat {
		if k == path {
			continue
		}
		if prefix != "" && !strings.HasPrefix(k, prefix) {
			continue
		}
		parts = append(parts, k)
		if val != "" && len(val) <= 80 && !Credential(k, val) {
			parts = append(parts, val)
		}
	}
	return strings.Join(parts, " ")
}

func excludeSet(rest string) map[string]bool {
	m := map[string]bool{}
	add := func(w string) {
		w = strings.ToLower(w)
		if w == "" {
			return
		}
		m[w] = true
		if len([]rune(w)) > 4 && strings.HasSuffix(w, "s") {
			m[strings.TrimSuffix(w, "s")] = true
		}
	}
	for _, w := range identWordRE.FindAllString(rest, -1) {
		add(w)
		if strings.Contains(w, "_") {
			for _, part := range strings.Split(w, "_") {
				add(part)
			}
		}
	}
	return m
}

func reasonWords(text string, exclude map[string]bool) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range identWordRE.FindAllString(strings.ToLower(text), -1) {
		if raw == "" || exclude[raw] || nonReasonWords[raw] || commonWords[raw] {
			continue
		}
		// Keep compound snake_case identifiers intact (e.g. apply_patch) so they
		// never split into multiple pseudo-reason words.
		if strings.Contains(raw, "_") {
			continue
		}
		if len([]rune(raw)) < 4 || digitsOnlyRE.MatchString(raw) || seen[raw] {
			continue
		}
		seen[raw] = true
		out = append(out, raw)
	}
	return out
}

// namesTheReason says whether the person's own requests in this session
// genuinely acknowledge the earlier rationale: at least two telling rationale
// words, or all of them when the rationale has only one. Shared task, tool,
// file, or sibling object vocabulary does not count.
func namesTheReason(why, prompts, rest string) bool {
	rationale := rationaleText(why)
	exclude := excludeSet(rest)
	telling := reasonWords(rationale, exclude)
	if len(telling) == 0 {
		return false
	}
	inPrompt := map[string]bool{}
	for _, w := range reasonWords(prompts, exclude) {
		inPrompt[w] = true
	}
	matched := 0
	for _, w := range telling {
		if inPrompt[w] {
			matched++
		}
	}
	return matched >= 2 || matched == len(telling)
}

// askedBeforeUndo says whether this session was asked about a value before an
// edit to it, so that the line after the edit does not say it again.
func (s session) askedBeforeUndo(file, path string) bool {
	for _, en := range s.entries() {
		if en.What == "history" && en.File == "ask-undo:"+file+"\x00"+path {
			return true
		}
	}
	return false
}

// A pendingWrite is a file as a tool call about to run would leave it.
type pendingWrite struct {
	path    string
	after   []byte
	deleted bool
}

// pendingWrites are the files an edit, write or shell command is about to
// write, with their contents, as far as they can be read from the call alone.
func (s session) pendingWrites(e event) []pendingWrite {
	var in struct {
		File       string `json:"file_path"`
		Content    string `json:"content"`
		Old        string `json:"old_string"`
		New        string `json:"new_string"`
		ReplaceAll bool   `json:"replace_all"`
		Edits      []edit `json:"edits"`
		Command    string `json:"command"`
	}
	_ = json.Unmarshal(e.Input, &in)
	cwd := e.Cwd
	if cwd == "" {
		cwd = s.project
	}
	if e.Tool == "Bash" {
		if writesNoFiles(in.Command) {
			return nil
		}
		return shellWrites(in.Command, cwd)
	}
	if e.Tool == "apply_patch" {
		return patchWrites(in.Command, cwd, s.project)
	}
	if in.File == "" {
		return nil
	}
	path := in.File
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	// A file that is not configuration by its name is not read.
	if Kind(relPath(s.project, path), nil) == "" {
		return nil
	}
	switch e.Tool {
	case "Write":
		return []pendingWrite{{path: path, after: []byte(in.Content)}}
	case "Edit":
		in.Edits = []edit{{in.Old, in.New, in.ReplaceAll}}
		fallthrough
	case "MultiEdit":
		current, err := os.ReadFile(path)
		if err != nil || len(current) > maxFile {
			return nil
		}
		text := string(current)
		for _, ed := range in.Edits {
			if ed.Old == "" || !strings.Contains(text, ed.Old) {
				return nil
			}
			if ed.ReplaceAll {
				text = strings.ReplaceAll(text, ed.Old, ed.New)
			} else {
				text = strings.Replace(text, ed.Old, ed.New, 1)
			}
		}
		return []pendingWrite{{path: path, after: []byte(text)}}
	}
	return nil
}

// shellWrites are the files a shell line writes in the forms that can be read
// without running it: a here-document, echo or printf sent to a file, and a
// plain sed -i substitution. A line that writes a file some other way is
// recorded after it has run, as every shell change is.
func shellWrites(line, cwd string) []pendingWrite {
	text, bodies := heredocBodies(line)
	var out []pendingWrite
	used := 0
	for _, part := range commandsOf(text) {
		docs := heredocStart.FindAllStringSubmatch(part, -1)
		var body *string
		if len(docs) > 0 && used < len(bodies) {
			b := bodies[used]
			used += len(docs)
			// An unquoted delimiter has the shell expand the text; what it
			// would write is then not known.
			if docs[0][2] == "" && strings.ContainsAny(b, "$`") {
				continue
			}
			body = &b
		}
		words, target, appends := redirectOf(shellWords(part))
		if len(words) == 0 {
			continue
		}
		if filepath.Base(words[0]) == "cd" && len(words) >= 2 && !strings.HasPrefix(words[1], "-") {
			nextDir := words[1]
			if !filepath.IsAbs(nextDir) && cwd != "" {
				nextDir = filepath.Join(cwd, nextDir)
			}
			cwd = filepath.Clean(nextDir)
			continue
		}
		if filepath.Base(words[0]) == "sed" {
			out = append(out, sedWrites(words[1:], cwd)...)
			continue
		}
		if filepath.Base(words[0]) == "git" {
			out = append(out, gitRestoreWrites(words[1:], cwd)...)
			continue
		}
		if target == "" {
			continue
		}
		content, ok := writtenText(words, body)
		if !ok {
			continue
		}
		path := target
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		if appends {
			if current, err := os.ReadFile(path); err == nil && len(current) <= maxFile {
				content = string(current) + content
			}
		}
		out = append(out, pendingWrite{path: path, after: []byte(content)})
	}
	return out
}

// heredocBodies is a shell line without the text of its heredocs, and those
// texts, in the order their markers come, with the tabs <<- strips taken off.
func heredocBodies(line string) (string, []string) {
	var out, bodies []string
	var pending []struct {
		word string
		tabs bool
	}
	var body []string
	for _, l := range strings.Split(line, "\n") {
		if len(pending) > 0 {
			end := l
			if pending[0].tabs {
				end = strings.TrimLeft(end, "\t")
			}
			if end == pending[0].word {
				pending = pending[1:]
				bodies = append(bodies, strings.Join(body, "\n")+"\n")
				body = nil
				continue
			}
			body = append(body, end)
			continue
		}
		out = append(out, l)
		for _, m := range heredocStart.FindAllStringSubmatch(l, -1) {
			pending = append(pending, struct {
				word string
				tabs bool
			}{m[3], m[1] == "-"})
		}
	}
	return strings.Join(out, "\n"), bodies
}

// redirectOf takes a command's redirection and heredoc markers out of its
// words, and says which file its output goes to, and whether it is appended.
func redirectOf(words []string) (rest []string, target string, appends bool) {
	for i := 0; i < len(words); i++ {
		w := words[i]
		switch {
		case w == ">" || w == ">>":
			if i+1 < len(words) {
				target, appends = words[i+1], w == ">>"
				i++
			}
		case w == "<<" || w == "<<-":
			i++
		case strings.HasPrefix(w, "<<"), strings.HasPrefix(w, "2>"), strings.HasPrefix(w, "&>"), strings.HasPrefix(w, ">&"):
		case strings.HasPrefix(w, ">>"):
			target, appends = w[2:], true
		case strings.HasPrefix(w, ">"):
			target, appends = w[1:], false
		default:
			rest = append(rest, w)
		}
	}
	return rest, target, appends
}

// writtenText is what a command sends to its file: a here-document through
// cat, or echo's or printf's text, when the shell would not change it.
func writtenText(words []string, body *string) (string, bool) {
	name := filepath.Base(words[0])
	switch {
	case body != nil:
		if name != "cat" || len(words) > 1 {
			return "", false
		}
		return *body, true
	case name == "echo":
		var parts []string
		for _, w := range words[1:] {
			if strings.HasPrefix(w, "-") || strings.ContainsAny(w, "$`") {
				return "", false
			}
			parts = append(parts, w)
		}
		return strings.Join(parts, " ") + "\n", true
	case name == "printf":
		if len(words) != 2 || strings.ContainsAny(words[1], "$`%") {
			return "", false
		}
		r := strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\\`, `\`)
		return r.Replace(words[1]), true
	}
	return "", false
}

// sedMeta are the characters that a basic sed pattern takes as they are and a
// Go pattern does not; a pattern with one is left alone, as a pattern that
// Go cannot compile is.
var sedMeta = regexp.MustCompile(`(^|[^\\])[+?(){}|]`)

// sedWrites are the files a sed -i with one plain substitution would change,
// each as it would be afterwards. Anything else sed can do is left alone.
func sedWrites(args []string, cwd string) []pendingWrite {
	edit, files, ok := sedEdit(args)
	if !ok {
		return nil
	}
	var out []pendingWrite
	for _, f := range files {
		path := f
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		current, err := os.ReadFile(path)
		if err != nil || len(current) > maxFile {
			continue
		}
		if after := edit(current); string(after) != string(current) {
			out = append(out, pendingWrite{path: path, after: after})
		}
	}
	return out
}

// sedEdit is what a sed -i with one plain substitution does to a file, and the
// files it is given. It is not ok when sed is asked for anything else.
func sedEdit(args []string) (edit func([]byte) []byte, files []string, ok bool) {
	var exprs []string
	inPlace, extended := false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-i":
			inPlace = true
			// macOS sed takes the backup suffix as a word of its own.
			if i+1 < len(args) && args[i+1] == "" {
				i++
			}
		case strings.HasPrefix(a, "-i"):
			inPlace = true
		case a == "-e":
			if i+1 < len(args) {
				exprs = append(exprs, args[i+1])
				i++
			}
		case a == "-E" || a == "-r":
			extended = true
		case strings.HasPrefix(a, "-"):
			return nil, nil, false
		case len(exprs) == 0:
			exprs = append(exprs, a)
		default:
			files = append(files, a)
		}
	}
	if !inPlace || len(exprs) != 1 || len(files) == 0 {
		return nil, nil, false
	}
	expr := exprs[0]
	if len(expr) < 4 || expr[0] != 's' {
		return nil, nil, false
	}
	parts := splitSed(expr[2:], expr[1])
	if len(parts) != 3 || (parts[2] != "" && parts[2] != "g") || strings.ContainsAny(parts[1], `\&`) {
		return nil, nil, false
	}
	if !extended && sedMeta.MatchString(parts[0]) {
		return nil, nil, false
	}
	re, err := regexp.Compile(parts[0])
	if err != nil {
		return nil, nil, false
	}
	return func(current []byte) []byte {
		lines := strings.Split(string(current), "\n")
		for i, l := range lines {
			if parts[2] == "g" {
				lines[i] = re.ReplaceAllLiteralString(l, parts[1])
			} else if loc := re.FindStringIndex(l); loc != nil {
				lines[i] = l[:loc[0]] + parts[1] + l[loc[1]:]
			}
		}
		return []byte(strings.Join(lines, "\n"))
	}, files, true
}

// splitSed splits a substitution's pattern, replacement and flags at the
// delimiter, which a backslash escapes.
func splitSed(s string, delim byte) []string {
	var parts []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && i+1 < len(s) && s[i+1] == delim:
			cur.WriteByte(delim)
			i++
		case s[i] == '\\' && i+1 < len(s):
			cur.WriteByte(s[i])
			cur.WriteByte(s[i+1])
			i++
		case s[i] == delim:
			parts = append(parts, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(s[i])
		}
	}
	return append(parts, cur.String())
}

// gitRestoreWrites predicts the resulting file contents for destructive Git
// working-tree resets (`git checkout -- <file>`, `git checkout <file>`,
// `git checkout .`, `git restore <file|dot>`, `git reset --hard`, and
// `git stash` / `git stash push`) so both field locks and silent-undo holds
// fire before Git clobbers intentional uncommitted configuration edits.
func gitRestoreWrites(args []string, cwd string) []pendingWrite {
	// Skip global git flags like -C DIR.
	dir := cwd
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "-C" && i+1 < len(args) {
			d := args[i+1]
			if !filepath.IsAbs(d) && dir != "" {
				d = filepath.Join(dir, d)
			}
			dir = filepath.Clean(d)
			i += 2
			continue
		}
		if strings.HasPrefix(a, "-") {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return nil
	}
	root := gitRoot(dir)
	if root == "" {
		return nil
	}
	sub := args[i]
	rest := args[i+1:]
	allDirty := false
	var files []string
	switch sub {
	case "checkout":
		seenDashDash := false
		for _, a := range rest {
			if a == "--" {
				seenDashDash = true
				continue
			}
			if seenDashDash {
				if a == "." {
					allDirty = true
				} else {
					files = append(files, a)
				}
				continue
			}
			if a == "-b" || a == "-B" || a == "--orphan" {
				return nil
			}
			if a == "-f" || a == "--force" {
				allDirty = true
				continue
			}
			if strings.HasPrefix(a, "-") {
				continue
			}
			if a == "." {
				allDirty = true
				continue
			}
			// Handle `git checkout <file>` (without `--`) when the arg resolves to an existing file.
			p := a
			if !filepath.IsAbs(p) && dir != "" {
				p = filepath.Join(dir, p)
			}
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				files = append(files, a)
			}
		}
	case "switch":
		for _, a := range rest {
			if a == "--discard-changes" || a == "-f" || a == "--force" {
				allDirty = true
				break
			}
		}
	case "restore":
		for j := 0; j < len(rest); j++ {
			a := rest[j]
			if a == "--" {
				for _, f := range rest[j+1:] {
					if f == "." {
						allDirty = true
					} else {
						files = append(files, f)
					}
				}
				break
			}
			if a == "-s" || a == "--source" {
				j++
				continue
			}
			if strings.HasPrefix(a, "-") {
				continue
			}
			if a == "." {
				allDirty = true
			} else {
				files = append(files, a)
			}
		}
	case "reset":
		for _, a := range rest {
			if a == "--hard" {
				allDirty = true
				break
			}
		}
	case "stash":
		if len(rest) == 0 {
			allDirty = true
		} else {
			first := rest[0]
			if first == "push" || first == "save" || strings.HasPrefix(first, "-") {
				allDirty = true
			}
		}
	default:
		return nil
	}

	if allDirty {
		if st, err := exec.Command("git", "-C", root, "status", "--porcelain", "-uno").Output(); err == nil {
			for _, line := range strings.Split(string(st), "\n") {
				if len(line) < 4 {
					continue
				}
				rel := strings.TrimSpace(line[3:])
				if _, after, ok := strings.Cut(rel, " -> "); ok {
					rel = after
				}
				rel = strings.Trim(rel, `"`)
				if rel != "" && (Kind(rel, nil) != "" || isJSON(strings.ToLower(rel))) {
					files = append(files, filepath.Join(root, rel))
				}
			}
		}
	}
	if len(files) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []pendingWrite
	for _, f := range files {
		p := f
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		p = filepath.Clean(p)
		if seen[p] {
			continue
		}
		seen[p] = true
		rel := relPath(root, p)
		if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			continue
		}
		headRaw, err := exec.Command("git", "-C", root, "show", "HEAD:"+filepath.ToSlash(rel)).Output()
		if err != nil || len(headRaw) > maxFile {
			continue
		}
		out = append(out, pendingWrite{path: p, after: headRaw})
	}
	return out
}

// isExplicitRollbackPrompt returns true ONLY when the person's latest prompt
// unambiguously asks to roll back, revert, undo, or restore configuration
// settings (rejecting rollback negations like "do not revert", UI features like
// "Undo button", and unrelated code reverts like "undo the change to login route",
// while allowing "Roll back config, don't touch my code").
func isExplicitRollbackPrompt(prompt string) bool {
	low := strings.ToLower(strings.TrimSpace(prompt))
	if low == "" {
		return false
	}
	for _, neg := range []string{
		"do not revert",
		"don't revert",
		"dont revert",
		"never revert",
		"do not undo",
		"don't undo",
		"dont undo",
		"never undo",
		"do not roll back",
		"don't roll back",
		"never roll back",
		"do not restore",
		"don't restore",
		"without reverting",
		"undo button",
		"revert button",
		"restore button",
		"undo feature",
		"undo stack",
	} {
		if strings.Contains(low, neg) {
			return false
		}
	}
	hasVerb := false
	for _, verb := range []string{
		"roll back",
		"rollback",
		"revert",
		"undo",
		"restore",
		"put back",
		"change back",
	} {
		if strings.Contains(low, verb) {
			hasVerb = true
			break
		}
	}
	if !hasVerb {
		return false
	}
	for _, noun := range []string{
		"config",
		"setting",
		".env",
		"json",
		"yaml",
		"toml",
		"previous value",
		"prior value",
	} {
		if strings.Contains(low, noun) {
			return true
		}
	}
	return false
}

// mentionsSettingInBash reports whether an opaque shell command (such as an
// inline python3/perl/jq/node script) appears to target a specific reasoned
// key or its current value, avoiding false holds on unrelated shell redirects
// (e.g. `./scale.sh 1 > k8s/api.yaml`) or edits to sibling keys in the same file.
func mentionsSettingInBash(bashCmd, keyToken, val string) bool {
	if keyToken != "" && strings.Contains(bashCmd, keyToken) {
		return true
	}
	if val == "" {
		return false
	}
	if len(val) == 1 {
		for _, pat := range []string{`"` + val + `"`, `'` + val + `'`, `=` + val, `: ` + val, `/` + val + `/`} {
			if strings.Contains(bashCmd, pat) {
				return true
			}
		}
		return false
	}
	for i := 0; i < len(bashCmd); {
		idx := strings.Index(bashCmd[i:], val)
		if idx < 0 {
			return false
		}
		start := i + idx
		end := start + len(val)
		leftOK := start == 0 || !isIdentByte(bashCmd[start-1])
		rightOK := end == len(bashCmd) || !isIdentByte(bashCmd[end])
		if leftOK && rightOK {
			return true
		}
		i = start + 1
	}
	return false
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}
