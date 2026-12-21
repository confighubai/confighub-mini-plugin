package journal

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// Permission rules build up from clicks nobody reviews. The review says, for one
// folder, what the settings files allow, which of it Claude Code's session files
// show being used, and a narrower set. It reads session files only once the
// person has said so, calls no model, and sends nothing anywhere.

// The settings files a project's rules come from, the person's own last.
func settingsFiles(project string) []string {
	return []string{filepath.Join(project, ".claude", "settings.local.json"), filepath.Join(project, ".claude", "settings.json"),
		filepath.Join(claudeHome(), "settings.json")}
}

func claudeHome() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

type permRule struct {
	Text string
	File string // the settings file it is in
}

// readSettings gives a settings file's allow rules, and the file as it was read.
func readSettings(file string) ([]string, map[string]any) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, nil
	}
	var all map[string]any
	if json.Unmarshal(data, &all) != nil {
		return nil, nil
	}
	perms, _ := all["permissions"].(map[string]any)
	list, _ := perms["allow"].([]any)
	var rules []string
	for _, r := range list {
		if s, ok := r.(string); ok {
			rules = append(rules, s)
		}
	}
	// A folder allowed by a click is a permission like any other, shown as one.
	dirs, _ := perms["additionalDirectories"].([]any)
	for _, d := range dirs {
		if s, ok := d.(string); ok {
			rules = append(rules, "Folder("+s+")")
		}
	}
	return rules, all
}

// unreadableSettings lists the settings files that are there but are not JSON,
// whose rules the review cannot show; Claude Code may still read some of them.
func unreadableSettings(project string) []string {
	var out []string
	for _, f := range settingsFiles(project) {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var all map[string]any
		if json.Unmarshal(data, &all) != nil {
			out = append(out, f)
		}
	}
	return out
}

// printUnreadable says which settings files could not be read, and says it
// first, so that no rules is never read as nothing allowed.
func printUnreadable(project string, w io.Writer) bool {
	bad := unreadableSettings(project)
	for _, f := range bad {
		fmt.Fprintf(w, "\n  %s could not be read: it is not JSON, so its rules are not shown here. Fix the file, then run this again.\n", f)
	}
	return len(bad) > 0
}

func projectRules(project string) []permRule {
	var out []permRule
	for _, f := range settingsFiles(project) {
		rules, _ := readSettings(f)
		for _, r := range rules {
			out = append(out, permRule{Text: r, File: f})
		}
	}
	return out
}

var (
	bashRule = regexp.MustCompile(`^Bash\((.*)\)$`)
	// What can run any program or any code, whatever follows it.
	runsAnything = regexp.MustCompile(`^(\*|(?:bash|sh|zsh|fish|dash|python|python[0-9.]+|node|deno|bun|ruby|perl|php|lua|env|sudo|eval|exec|xargs|npx|uvx|pipx|nohup|time|command|timeout|nice|watch|stdbuf|caffeinate|doas|bunx)(?:[: ].*)?)$`)
	// Flags that hand an interpreter code in the line itself, which no narrower
	// rule on the first words can tell from anything else.
	inlineCode = regexp.MustCompile(`\s(-c|-e|-p|--eval|--command)(\s|$)`)
)

func isBashRule(rule string) bool { return rule == "Bash" || bashRule.MatchString(rule) }

// canRunAnything says whether a rule amounts to running anything.
func canRunAnything(rule string) bool {
	if rule == "Bash" {
		return true
	}
	m := bashRule.FindStringSubmatch(rule)
	return m != nil && runsAnything.MatchString(m[1])
}

// ruleMatcher returns a test for one simple command, in either form Claude Code
// accepts: Bash(git push:*) and Bash(git push *).
func ruleMatcher(rule string) func(string) bool {
	if rule == "Bash" {
		return func(string) bool { return true }
	}
	m := bashRule.FindStringSubmatch(rule)
	if m == nil {
		return func(string) bool { return false }
	}
	p := m[1]
	if prefix, ok := strings.CutSuffix(p, ":*"); ok {
		return func(c string) bool { return c == prefix || strings.HasPrefix(c, prefix+" ") }
	}
	if !strings.Contains(p, "*") {
		return func(c string) bool { return c == p }
	}
	// A trailing " *" also covers the command with nothing after it.
	prefix, trailing := strings.CutSuffix(p, " *")
	if trailing && !strings.Contains(prefix, "*") {
		return func(c string) bool { return c == prefix || strings.HasPrefix(c, prefix+" ") }
	}
	parts := strings.Split(p, "*")
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	re, err := regexp.Compile(`(?s)^` + strings.Join(parts, ".*") + `$`)
	if err != nil {
		return func(string) bool { return false }
	}
	return func(c string) bool { return re.MatchString(c) || (trailing && c == prefix) }
}

func ruleMatches(rule, command string) bool { return ruleMatcher(rule)(command) }

// What session files say about a project.
type sessionUse struct {
	files    int
	commands []string // each simple command, as run
	tools    []string // each MCP tool call
	oldest   time.Time
	unknown  int // session files of a version we do not know how to read
}

// Session files are internal to Claude Code and change between versions. A
// file from a major version not known here is left out and counted, so that a
// renamed field cannot read as a rule nobody used.
var knownSessionVersions = regexp.MustCompile(`^2\.`)

// sessionFilesOf lists Claude Code's session files for this project and its
// worktrees, and nothing else: a folder's name alone cannot tell a worktree
// from a project whose name starts the same.
func sessionFilesOf(project string) []string {
	base := filepath.Join(claudeHome(), "projects")
	name := regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(project, "-")
	dirs, _ := filepath.Glob(filepath.Join(base, name+"*"))
	var out []string
	for _, d := range dirs {
		exact := filepath.Base(d) == name
		for _, pattern := range []string{"*.jsonl", "*/subagents/*.jsonl"} {
			files, _ := filepath.Glob(filepath.Join(d, pattern))
			for _, f := range files {
				if exact || sessionFileIn(f, project) {
					out = append(out, f)
				}
			}
		}
	}
	return out
}

func sessionFileIn(file, project string) bool {
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<16)
	for i := 0; i < 50; i++ {
		line, err := r.ReadBytes('\n')
		var head struct {
			Cwd string `json:"cwd"`
		}
		if json.Unmarshal(line, &head) == nil && head.Cwd != "" {
			return head.Cwd == project || strings.HasPrefix(head.Cwd, project+string(filepath.Separator)) || sameRepository(head.Cwd, project)
		}
		if err != nil {
			return false
		}
	}
	return false
}

// sameRepository says whether two folders are checkouts of one repository, as a
// worktree beside the main checkout is.
func sameRepository(a, b string) bool {
	common := func(dir string) string {
		out, err := exec.Command("git", "-C", dir, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	ca := common(a)
	return ca != "" && ca == common(b)
}

func readSessionUse(project string) sessionUse {
	var use sessionUse
	seen := map[string]bool{}
	for _, file := range sessionFilesOf(project) {
		use.files++
		if info, err := os.Stat(file); err == nil && (use.oldest.IsZero() || info.ModTime().Before(use.oldest)) {
			use.oldest = info.ModTime()
		}
		f, err := os.Open(file)
		if err != nil {
			use.unknown++
			continue
		}
		r := bufio.NewReaderSize(f, 1<<20)
		checked := false
		for {
			line, err := r.ReadBytes('\n')
			if bytes.Contains(line, []byte(`"version"`)) && !checked {
				var v struct {
					Version string `json:"version"`
				}
				if json.Unmarshal(line, &v) == nil && v.Version != "" {
					checked = true
					if !knownSessionVersions.MatchString(v.Version) {
						use.unknown++
						break
					}
				}
			}
			if bytes.Contains(line, []byte(`"mcp__`)) {
				use.mcpToolsIn(line, seen)
			}
			if bytes.Contains(line, []byte(`"Bash"`)) {
				var d struct {
					Message struct {
						Content json.RawMessage `json:"content"`
					} `json:"message"`
				}
				if json.Unmarshal(line, &d) == nil {
					var blocks []struct {
						Type  string `json:"type"`
						ID    string `json:"id"`
						Name  string `json:"name"`
						Input struct {
							Command string `json:"command"`
						} `json:"input"`
					}
					if json.Unmarshal(d.Message.Content, &blocks) == nil {
						for _, b := range blocks {
							if b.Type == "tool_use" && b.Name == "Bash" && b.Input.Command != "" && !seen[b.ID] {
								seen[b.ID] = true
								for _, part := range commandsOf(withoutHeredocs(b.Input.Command)) {
									if part = strings.TrimSpace(part); part != "" {
										use.commands = append(use.commands, part)
									}
								}
							}
						}
					}
				}
			}
			if err != nil {
				break
			}
		}
		f.Close()
	}
	return use
}

// narrower gives rules that cover what a wide rule was seen covering, by each
// command's first words, or none when no short set would.
func narrower(matched []string) ([]string, int) {
	inline := 0
	prefixes := map[string]bool{}
	for _, c := range matched {
		if inlineCode.MatchString(" " + c) {
			inline++
			continue
		}
		w := strings.Fields(c)
		n := 2
		if len(w) >= 3 && strings.HasPrefix(w[1], "-") {
			n = 3
		}
		if len(w) < n {
			n = len(w)
		}
		prefix := strings.Join(w[:n], " ")
		// A word that could be a value or a path is not part of a rule.
		if strings.ContainsAny(prefix, `='"$/\;|&<>`) && n > 1 {
			prefix = w[0]
		}
		prefixes[prefix] = true
	}
	var out []string
	for p := range prefixes {
		if canRunAnything("Bash("+p+" *)") && len(strings.Fields(p)) < 2 {
			return nil, inline
		}
		out = append(out, "Bash("+p+" *)")
	}
	if len(out) > 6 {
		return nil, inline
	}
	sort.Strings(out)
	return out, inline
}

type ruleUse struct {
	rule    permRule
	matched []string
}

func (s permState) file(project string) string {
	return filepath.Join(Dir(), key(project), "permissions.json")
}

// permState is what the review and the notice remember for a folder.
type permState struct {
	MayReadSessions bool                 `json:"mayReadSessions,omitempty"`
	Seen            bool                 `json:"seen,omitempty"`
	Rules           map[string]time.Time `json:"rules,omitempty"`  // each allow rule, and when it was first seen
	Hashes          map[string]string    `json:"hashes,omitempty"` // instructions and hooks, by what they are
}

func readPermState(project string) permState {
	var s permState
	if data, err := os.ReadFile(s.file(project)); err == nil {
		_ = json.Unmarshal(data, &s)
	}
	return s
}

func (s permState) write(project string) error {
	file := s.file(project)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(file, data, 0o600)
}

// Permissions prints the review, and applies or undoes its narrower set.
func Permissions(args []string, w io.Writer) error {
	flags := words.NewFlags("permissions")
	dir := flags.String("dir", "", "the folder (default: the Git repository or folder you are in)")
	read := flags.Bool("read", false, "read this project's Claude Code session files, on this machine, from now on")
	apply := flags.Bool("apply", false, "show what the narrower set would change in .claude/settings.local.json")
	yes := flags.Bool("yes", false, "with --apply, make the change; the old file is kept")
	undo := flags.Bool("undo", false, "put .claude/settings.local.json back as it was before the last --apply --yes")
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
	project := Project(cwd)
	state := readPermState(project)
	if *undo {
		return undoPermissions(project, w)
	}
	CountFlow("P8")
	if *read && !state.MayReadSessions {
		state.MayReadSessions = true
		if err := state.write(project); err != nil {
			return err
		}
	}
	rules := projectRules(project)
	if !state.MayReadSessions {
		printRules(rules, project, w)
		fmt.Fprintln(w, "\nTo see which of these were used, from this project's Claude Code session files, read on this machine and sent nowhere:")
		fmt.Fprintln(w, "  /confighub:permissions --read")
		return nil
	}
	use := readSessionUse(project)
	uses := matchRules(rules, use.commands)
	matchMCPRules(uses, use.tools)
	if *apply {
		return applyPermissions(project, uses, use, *yes, w)
	}
	printReview(project, uses, use, state, w)
	return nil
}

func printRules(rules []permRule, project string, w io.Writer) {
	fmt.Fprintf(w, "What your settings files allow in %s\n\n", project)
	unreadable := printUnreadable(project, w)
	if len(rules) == 0 {
		if !unreadable {
			fmt.Fprintln(w, "  No rules: Claude Code asks before each command.")
		}
		return
	}
	wide := 0
	for _, r := range rules {
		if canRunAnything(r.Text) {
			wide++
		}
	}
	fmt.Fprintf(w, "  %s, %d of which can run anything:\n", plural(len(rules), "rule"), wide)
	shown := 0
	for _, r := range rules {
		if canRunAnything(r.Text) {
			fmt.Fprintf(w, "    %s\n", ruleText(r.Text))
			shown++
		}
	}
	for _, r := range rules {
		if !canRunAnything(r.Text) && shown < 8 {
			fmt.Fprintf(w, "    %s\n", ruleText(r.Text))
			shown++
		}
	}
	if shown < len(rules) {
		fmt.Fprintf(w, "    and %d more\n", len(rules)-shown)
	}
}

func ruleText(r string) string { return clipLine(scrub(r, nil), 70) }

func matchRules(rules []permRule, commands []string) []ruleUse {
	uses := make([]ruleUse, 0, len(rules))
	for _, r := range rules {
		u := ruleUse{rule: r}
		if isBashRule(r.Text) {
			matches := ruleMatcher(r.Text)
			for _, c := range commands {
				if matches(c) {
					u.matched = append(u.matched, c)
				}
			}
		}
		uses = append(uses, u)
	}
	return uses
}

func printReview(project string, uses []ruleUse, use sessionUse, state permState, w io.Writer) {
	since := ""
	if !use.oldest.IsZero() {
		since = fmt.Sprintf(", the oldest from %s", use.oldest.Format("2 January"))
	}
	fmt.Fprintf(w, "What your settings files allow here, from %s%s\n", plural(use.files, "session file"), since)
	unreadable := printUnreadable(project, w)
	if len(uses) == 0 && !unreadable {
		fmt.Fprintln(w, "\n  No rules: Claude Code asks before each command.")
	}
	var unused, other, bash int
	var wide []ruleUse
	for _, u := range uses {
		if isMCPRule(u.rule.Text) {
			continue
		}
		if !isBashRule(u.rule.Text) {
			other++
			continue
		}
		bash++
		if canRunAnything(u.rule.Text) {
			wide = append(wide, u)
		}
		if len(u.matched) == 0 {
			unused++
		}
	}
	counted := use.unknown == 0 && use.files > 0
	if len(wide) > 0 {
		sort.SliceStable(wide, func(i, j int) bool { return len(wide[i].matched) > len(wide[j].matched) })
		fmt.Fprintf(w, "\n  %s can run anything\n", plural(len(wide), "rule"))
		for _, u := range wide[:min(len(wide), 3)] {
			fmt.Fprintf(w, "    %s   matched %s\n", ruleText(u.rule.Text), plural(len(u.matched), "command"))
		}
		if len(wide) > 3 {
			fmt.Fprintf(w, "    and %d more\n", len(wide)-3)
		}
	}
	if counted && bash > 0 {
		if unused > 0 {
			fmt.Fprintf(w, "\n  %d of %d Bash rules matched no command\n", unused, bash)
		} else {
			fmt.Fprintf(w, "\n  Every Bash rule matched a command (%d)\n", bash)
		}
	}
	if counted {
		printMCPRules(uses, w)
	}
	var added []string
	for _, u := range uses {
		if at, ok := state.Rules[u.rule.Text]; ok && state.Seen && at.After(firstSeen(state)) {
			added = append(added, fmt.Sprintf("    %s   %s", ruleText(u.rule.Text), at.Format("2 January")))
		}
	}
	if len(added) > 0 {
		fmt.Fprintln(w, "\n  New since the plugin started looking")
		for _, l := range added[:min(len(added), 3)] {
			fmt.Fprintln(w, l)
		}
	}
	fmt.Fprintln(w, "\n  Not counted: rules for one session only, launch flags, permission mode, the sandbox.")
	if other > 0 {
		fmt.Fprintf(w, "  Not judged: %s for other tools.\n", plural(other, "rule"))
	}
	if use.unknown > 0 {
		fmt.Fprintf(w, "  Not counted: %s from a version of Claude Code not known here.\n", plural(use.unknown, "session file"))
	}
	if use.files == 0 {
		fmt.Fprintln(w, "  No session files were found, so nothing above shows use yet.")
		return
	}
	if use.unknown == 0 && len(planPermissions(uses).remove)+len(planPermissions(uses).narrow) > 0 {
		fmt.Fprintln(w, "\nTo see the narrower set before changing anything: /confighub:permissions --apply")
	}
}

func firstSeen(s permState) time.Time {
	var first time.Time
	for _, at := range s.Rules {
		if first.IsZero() || at.Before(first) {
			first = at
		}
	}
	return first
}

type permPlan struct {
	remove []string
	narrow map[string][]string
}

// planPermissions works only on rules in the local settings file, which is the
// person's own and not in Git.
func planPermissions(uses []ruleUse) permPlan {
	plan := permPlan{narrow: map[string][]string{}}
	for _, u := range uses {
		if filepath.Base(u.rule.File) != "settings.local.json" {
			continue
		}
		if isMCPRule(u.rule.Text) {
			switch keep, _ := mcpNarrower(u.matched); {
			case len(u.matched) == 0 || (len(keep) == 0 && mcpRuleIsWide(u.rule.Text)):
				plan.remove = append(plan.remove, u.rule.Text)
			case mcpRuleIsWide(u.rule.Text):
				plan.narrow[u.rule.Text] = keep
			}
			continue
		}
		if !isBashRule(u.rule.Text) {
			continue
		}
		if len(u.matched) == 0 {
			plan.remove = append(plan.remove, u.rule.Text)
			continue
		}
		if canRunAnything(u.rule.Text) {
			if smaller, _ := narrower(u.matched); smaller != nil {
				plan.narrow[u.rule.Text] = smaller
			}
		}
	}
	return plan
}

func gitTracked(file string) bool {
	cmd := exec.Command("git", "-C", filepath.Dir(file), "ls-files", "--error-unmatch", filepath.Base(file))
	cmd.Stderr, cmd.Stdout = nil, nil
	return cmd.Run() == nil
}

func applyPermissions(project string, uses []ruleUse, use sessionUse, yes bool, w io.Writer) error {
	if use.files == 0 {
		fmt.Fprintln(w, "Nothing was changed: no session files were found, so there is nothing to show a rule is unused.")
		return nil
	}
	if use.unknown > 0 {
		fmt.Fprintln(w, "Nothing was changed: the session files could not all be read, so a rule that looks unused may not be.")
		return nil
	}
	file := filepath.Join(project, ".claude", "settings.local.json")
	if gitTracked(file) {
		fmt.Fprintf(w, "Nothing was changed: %s is in Git, so change it there, where it can be reviewed.\n", file)
		return nil
	}
	plan := planPermissions(uses)
	if len(plan.remove)+len(plan.narrow) == 0 {
		fmt.Fprintln(w, "Nothing to change in .claude/settings.local.json.")
		return nil
	}
	if !yes {
		fmt.Fprintln(w, "This would change .claude/settings.local.json:")
		for _, r := range plan.remove {
			fmt.Fprintf(w, "  remove  %s\n", ruleText(r))
		}
		for _, r := range narrowedRules(plan.narrow) {
			fmt.Fprintf(w, "  replace %s\n", ruleText(r))
			for _, n := range plan.narrow[r] {
				fmt.Fprintf(w, "     with %s\n", ruleText(n))
			}
		}
		for _, u := range uses {
			if isMCPRule(u.rule.Text) {
				fmt.Fprintln(w, "\nFor MCP tools, the ones that read and were used stay allowed.")
				fmt.Fprintln(w, mcpModeNote)
				break
			}
		}
		fmt.Fprintln(w, "\nClaude Code will ask again for anything these rules no longer cover. Nothing was changed.")
		fmt.Fprintln(w, "To make the change: /confighub:permissions --apply --yes")
		return nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var all map[string]any
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	perms, _ := all["permissions"].(map[string]any)
	list, _ := perms["allow"].([]any)
	gone := map[string]bool{}
	for _, r := range plan.remove {
		gone[r] = true
	}
	var next []any
	have := map[string]bool{}
	add := func(s string) {
		if !have[s] {
			have[s] = true
			next = append(next, s)
		}
	}
	for _, r := range list {
		s, ok := r.(string)
		if !ok || gone[s] {
			continue
		}
		if smaller, wide := plan.narrow[s]; wide {
			for _, n := range smaller {
				add(n)
			}
			continue
		}
		add(s)
	}
	perms["allow"] = next
	backup := backupFile(project)
	if err := os.MkdirAll(filepath.Dir(backup), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(backup, data, 0o600); err != nil {
		return err
	}
	out, _ := json.MarshalIndent(all, "", "  ")
	written := append(out, '\n')
	if err := os.WriteFile(file, written, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(writtenFile(project), written, 0o600); err != nil {
		return err
	}
	fmt.Fprintf(w, "Changed .claude/settings.local.json: %d rules removed, %d narrowed. To put it back: /confighub:permissions --undo\n", len(plan.remove), len(plan.narrow))
	return nil
}

func backupFile(project string) string {
	return filepath.Join(Dir(), key(project), "settings.local.json.before")
}

// writtenFile is the file as --apply --yes wrote it, so that --undo can tell
// whether anyone has changed it since.
func writtenFile(project string) string {
	return filepath.Join(Dir(), key(project), "settings.local.json.after")
}

func undoPermissions(project string, w io.Writer) error {
	data, err := os.ReadFile(backupFile(project))
	if err != nil {
		fmt.Fprintln(w, "There is nothing to put back.")
		return nil
	}
	file := filepath.Join(project, ".claude", "settings.local.json")
	if written, err := os.ReadFile(writtenFile(project)); err == nil {
		if now, _ := os.ReadFile(file); !bytes.Equal(now, written) {
			fmt.Fprintf(w, "Nothing was put back: %s has changed since --apply --yes, and putting it back would lose that change.\n", file)
			fmt.Fprintf(w, "The file as it was before is at %s.\n", backupFile(project))
			return nil
		}
	}
	if err := os.WriteFile(file, data, 0o644); err != nil {
		return err
	}
	if err := os.Remove(backupFile(project)); err != nil {
		return err
	}
	os.Remove(writtenFile(project))
	fmt.Fprintln(w, "Put .claude/settings.local.json back as it was.")
	return nil
}

func narrowedRules(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The notice: one line when what agents may do here changes, however it
// changed. "Don't ask again" writes a settings file with no tool call, so the
// files are compared, not the agent's edits.

// What a change to it is told as, for the files that instruct or extend agents.
const (
	agentsDir = "agents-folder"
	memoryDir = "memory-folder"
)

var watchedAgentFiles = map[string]string{
	agentsDir:                           "The agent definitions in .claude/agents changed.",
	memoryDir:                           "Claude Code's memory for this project changed.",
	"CLAUDE.md":                         "The instructions in CLAUDE.md changed.",
	"AGENTS.md":                         "The instructions in AGENTS.md changed.",
	".mcp.json":                         "The MCP servers in .mcp.json changed.",
	".claude/settings.json#hooks":       "The hooks in .claude/settings.json changed.",
	".claude/settings.local.json#hooks": "The hooks in .claude/settings.local.json changed.",
}

func agentFileHash(project, name string) string {
	if name == agentsDir || name == memoryDir {
		dir := filepath.Join(project, ".claude", "agents")
		if name == memoryDir {
			dir = filepath.Join(claudeHome(), "projects", regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(project, "-"), "memory")
		}
		files, _ := filepath.Glob(filepath.Join(dir, "*"))
		if len(files) == 0 {
			return ""
		}
		sum := sha1.New()
		for _, f := range files {
			data, _ := os.ReadFile(f)
			fmt.Fprintf(sum, "%s\x00", filepath.Base(f))
			sum.Write(data)
		}
		return hex.EncodeToString(sum.Sum(nil))
	}
	file, part, hooks := strings.Cut(name, "#")
	data, err := os.ReadFile(filepath.Join(project, file))
	if err != nil {
		return ""
	}
	if hooks {
		var all map[string]json.RawMessage
		if json.Unmarshal(data, &all) != nil || all[part] == nil {
			return ""
		}
		data = all[part]
	}
	h := sha1.Sum(data)
	return hex.EncodeToString(h[:])
}

// agentEditedSettings says whether this event is an agent changing a settings
// file, by an edit or in a shell line that names one. Anything else that changed
// a file, a click at Claude Code's prompt most of all, leaves no such event.
func agentEditedSettings(e event) bool {
	if f := editedFile(e); f != "" {
		return strings.Contains(filepath.ToSlash(f), ".claude/settings")
	}
	return e.Tool == "Bash" && bytes.Contains(e.Input, []byte(".claude/settings"))
}

// permissionNotices compares what the files say with the last look. The first
// look says nothing: it is where history starts.
func permissionNotices(project string, e event, now time.Time) []string {
	if !telling() {
		return nil
	}
	state := readPermState(project)
	rules := projectRules(project)
	var lines []string
	first := !state.Seen
	var added []string
	current := map[string]bool{}
	if state.Rules == nil {
		state.Rules = map[string]time.Time{}
	}
	changed := first
	for _, r := range rules {
		current[r.Text] = true
		if _, ok := state.Rules[r.Text]; !ok {
			state.Rules[r.Text] = now
			changed = true
			if !first {
				added = append(added, r.Text)
			}
		}
	}
	for r := range state.Rules {
		if !current[r] {
			delete(state.Rules, r)
			changed = true
		}
	}
	if len(added) > 0 {
		sort.Strings(added)
		who := "ConfigHub: an agent's edit means agents here may now also use "
		if !agentEditedSettings(e) {
			who = "ConfigHub: with no edit by an agent, such as a click, agents here may now also use "
		}
		line := who + ruleText(added[0])
		if len(added) > 1 {
			line += fmt.Sprintf(", and %s", plural(len(added)-1, "more rule"))
		}
		lines = append(lines, line+". To review: /confighub:permissions")
	}
	if state.Hashes == nil {
		state.Hashes = map[string]string{}
	}
	names := make([]string, 0, len(watchedAgentFiles))
	for name := range watchedAgentFiles {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		h := agentFileHash(project, name)
		if h != state.Hashes[name] {
			changed = true
			if !first {
				lines = append(lines, "ConfigHub: "+watchedAgentFiles[name])
			}
			state.Hashes[name] = h
		}
	}
	if changed {
		state.Seen = true
		if err := state.write(project); err != nil {
			logError(err)
		}
	}
	if len(lines) > 0 {
		CountFlow("P9")
	}
	return lines
}
