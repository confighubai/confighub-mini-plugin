package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type projectPreferences struct {
	NoHubSuggestions bool `json:"no_hub_suggestions"`
}

func preferencesPath(project string) string {
	// Preferences are editable user choices, separate from the signed record
	// which a restricted agent cannot write. This lets an agent save an explicit
	// differently worded preference without opening the journal to its writes.
	return filepath.Join(filepath.Dir(Dir()), "project-preferences", key(project)+".json")
}

func hubSuggestionsOff(project string) bool {
	b, _ := os.ReadFile(preferencesPath(project))
	var p projectPreferences
	_ = json.Unmarshal(b, &p)
	return p.NoHubSuggestions
}

func setHubSuggestions(project string, off bool) (string, error) {
	b, _ := json.Marshal(projectPreferences{NoHubSuggestions: off})
	path := preferencesPath(project)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return "", err
	}
	CountFlow("P17")
	if off {
		return "ConfigHub: hub suggestions are off for this project. Recording and explicitly requested actions continue.", nil
	}
	return "ConfigHub: relevant hub suggestions are enabled again for this project.", nil
}

// Only direct, whole instructions change this preference. A quoted example,
// a generic "no", code, and a request not to install yet are not preferences.
var declineHub = regexp.MustCompile(`^(?:please )?(?:don't|do not|stop) (?:suggest|suggesting|offer|offering|recommend|recommending)(?: (?:me|us|to add|to install|using|installing|connecting|a|any|another))* (?:confighub(?: hubs?)?|hubs?)(?: (?:here|in this project|for this project|again|anymore))*[.!]?$`)
var resumeHub = regexp.MustCompile(`^(?:please )?(?:suggest|offer|recommend) (?:confighub(?: hubs?)?|a confighub hub)(?: (?:here|in this project|for this project))? again[.!]?$`)

func hubPreferencePrompt(prompt string) string {
	// Keep the whole instruction, not an extracted quotation or a clause
	// inside a longer task. These ordinary introductory clauses are explicit
	// project preferences, including when the person doesn't name the product.
	if len(prompt) > 400 || strings.ContainsAny(prompt, "\n\r`\"") {
		return ""
	}
	prompt = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(prompt, "’", "'")))
	prompt = strings.ReplaceAll(prompt, ",", "")
	for _, prefixes := range [][]string{{"for this project ", "in this project "}, {"keep recording changes but ", "keep recording but ", "keep recording here but "}} {
		for _, prefix := range prefixes {
			if strings.HasPrefix(prompt, prefix) {
				prompt = strings.TrimPrefix(prompt, prefix)
				break
			}
		}
	}
	return prompt
}

// Match a dotenv filename in prose or a path, but not a code reference like process.env.
var (
	dotenvInRequest   = regexp.MustCompile("(?:^|[[:space:]/`'\"(])\\.env\\b")
	dotenvPathMention = regexp.MustCompile(`(?:^|[\s` + "`" + `'"(])([A-Za-z0-9_./-]*\.env(?:\.[A-Za-z0-9_.-]+)?)`)
	dotenvEditVerb    = regexp.MustCompile(`(?i)\b(set|update|change|edit|modify|bump|raise|lower|increase|decrease|enable|disable|toggle|remove|delete|unset|switch|flip|replace|override|turn\s+on|turn\s+off)\b`)
	newAppBuildPrompt = regexp.MustCompile(`(?i)\b(build|create|scaffold|start|make|write|generate|init(?:ialize)?)\s+(?:a\s+|an\s+|the\s+|new\s+|small\s+|simple\s+|tiny\s+|minimal\s+)*(?:\w+\s+){0,3}(?:app|application|server|service|project|site|api|cli|tool|script|website)\b`)
)

func asksDotenvEdit(project, prompt string) bool {
	if !dotenvInRequest.MatchString(prompt) || !dotenvEditVerb.MatchString(prompt) || newAppBuildPrompt.MatchString(prompt) {
		return false
	}
	return hasExistingDotenv(project, prompt)
}

func hasExistingDotenv(project, prompt string) bool {
	if project == "" {
		return false
	}
	for _, m := range dotenvPathMention.FindAllStringSubmatch(prompt, -1) {
		rel := strings.TrimRight(m[1], ".,;:!?)`'\"")
		if rel == "" || filepath.IsAbs(rel) {
			continue
		}
		if st, err := os.Stat(filepath.Join(project, filepath.FromSlash(rel))); err == nil && !st.IsDir() {
			return true
		}
	}
	entries, err := os.ReadDir(project)
	if err != nil {
		return false
	}
	for _, en := range entries {
		if en.IsDir() {
			continue
		}
		name := en.Name()
		if name == ".env" || strings.HasPrefix(name, ".env.") {
			return true
		}
	}
	return false
}

func (s session) workflowNotices(e event, now time.Time, said *bytes.Buffer) {
	if e.Event == "UserPromptSubmit" {
		if givingHistory() {
			if asksForChangeRecap(e.Prompt) {
				addWorkflowContext(said, e.Event, s.changeRecap())
			} else if asksWhySetting(e.Prompt) {
				if text := s.settingRecall(e.Prompt); text != "" {
					addWorkflowContext(said, e.Event, text)
				}
			}
		}
		if !e.Codex && !e.Agy && asksDotenvEdit(s.project, e.Prompt) {
			addWorkflowContext(said, e.Event, "For a requested edit to one existing dotenv setting, use Claude's file tools: locate the key with Grep if needed, Read the relevant line, then Edit that assignment in place. Preserve the rest of the working file. A shell command or a Git check is unnecessary for this edit. Respect file access restrictions and any approval the client requires.")
		}
		s.offerKeptPreview(e, now, said)
	}
	if e.Event == "UserPromptSubmit" && strings.Contains(strings.ToLower(e.Prompt), "preview") && AdoptedName(s.project) != "" {
		addWorkflowContext(said, e.Event, "In the app's scoped session, when asked to show, open or start a saved preview of an env-file Node app, run cub mini preview. For a new preview of historical production settings, use cub mini preview --from-live WHEN (for example Friday). Fetch the address it prints and leave it running. A location or status question is read-only: use cub mini preview --status in the scoped session, or the installed ConfigHub plugin program with mini preview --status in ordinary Codex. Verify the HTTP response before giving the address.")
	}
	if e.Codex && e.Event == "SessionStart" {
		guide := filepath.Join(workflowPath(CodexHome()), "SKILL.md")
		if config, _ := RegisteredAgentSession(s.project); config != "" {
			program := filepath.Join(CodexHome(), "confighub", "bin", "confighub")
			if runnable(program) {
				addWorkflowContext(said, e.Event, "If asked to find a kept preview in this app, run "+shellQuote(program)+" mini preview --status and fetch the returned local address. If local network access is denied, request permission to fetch that exact loopback address and verify the page before reporting it. Leave the running process alone.")
			}
		}
		if _, err := os.Stat(guide); err == nil {
			addWorkflowContext(said, e.Event, "ConfigHub local recording is active; it does not need a hub. For requests about an attached app's settings, isolation, reuse or continuation, the app workflow is at "+guide+". That workflow directory is specifically readable, even in a restricted session whose private Codex home is otherwise denied. Read it when relevant. Before meaningful ConfigHub actions, give a brief ConfigHub: line in your visible commentary; routine inspection stays quiet. Do not install a hub for an ordinary coding request.")
		}
	}
	if e.Event == "UserPromptSubmit" {
		prompt := hubPreferencePrompt(e.Prompt)
		off, on := declineHub.MatchString(prompt), resumeHub.MatchString(prompt)
		if off || on {
			line, err := setHubSuggestions(s.project, off)
			if err != nil {
				logError(err)
				return
			}
			addSystemMessage(said, line)
			addWorkflowContext(said, e.Event, line+" Briefly acknowledge this preference once in visible commentary. Do not repeat the acknowledgement in later sessions.")
		}
	}
	if (e.Event == "SessionStart" || e.Event == "UserPromptSubmit") && hubSuggestionsOff(s.project) {
		addWorkflowContext(said, e.Event, "ConfigHub project preference: do not suggest installing or connecting a hub here. Continue the person's work and local recording. An explicit request to use ConfigHub is still actionable; it does not enable future unsolicited hub suggestions.")
	}
	if e.Event != "PreToolUse" || e.Tool != "Bash" {
		return
	}
	var existing struct {
		Specific struct {
			Decision string `json:"permissionDecision"`
		} `json:"hookSpecificOutput"`
	}
	_ = json.Unmarshal(said.Bytes(), &existing)
	if existing.Specific.Decision == "deny" {
		return
	}
	var input struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(e.Input, &input) != nil {
		return
	}
	seen := map[string]bool{}
	for _, entry := range s.sinceLastPrompt() {
		if entry.What == "activity" {
			seen[entry.Text] = true
		}
	}
	for _, part := range commandsOf(withoutHeredocs(input.Command)) {
		line := configHubActivity(unwrap(shellWords(strings.TrimSpace(part))))
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		if err := s.add(Entry{At: now, What: "activity", Text: line}); err != nil {
			logError(err)
		}
		if !lastAssistantAttributed(e.Transcript) {
			addSystemMessage(said, line)
		}
		CountFlow("P17")
		sendNotice(line)
		addWorkflowContext(said, e.Event, "ConfigHub activity: "+line+" If you have not already attributed this batch with a brief ConfigHub: line in visible commentary, mention it in your next update. Do not repeat an attribution already given. This is intent, not evidence that the command succeeded.")
	}
}

var activityPrefix = regexp.MustCompile(`(?m)^(?:\*\*)?ConfigHub:(?:\*\*)?\s`)

// Consult only recent visible assistant text, not quoted user/tool content.
// A missing or unfamiliar transcript means the hook supplies its own notice.
// No transcript text is retained by this check.
func lastAssistantAttributed(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false
	}
	const tail = 128 * 1024
	if st.Size() > tail {
		if _, err := f.Seek(-tail, io.SeekEnd); err != nil {
			return false
		}
	}
	type message struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	attributed := false
	sc := bufio.NewScanner(io.LimitReader(f, tail))
	sc.Buffer(make([]byte, 4096), tail)
	for sc.Scan() {
		var row struct {
			Type    string  `json:"type"`
			Message message `json:"message"`
			Payload message `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &row) != nil {
			continue
		}
		m := row.Message
		if row.Type == "response_item" {
			m = row.Payload
		}
		if m.Role == "" && (row.Type == "assistant" || row.Type == "user") {
			m.Role = row.Type
		}
		if m.Role != "assistant" && m.Role != "user" {
			continue
		}
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		var texts []string
		if json.Unmarshal(m.Content, &blocks) == nil {
			for _, b := range blocks {
				if b.Type == "text" || b.Type == "input_text" || b.Type == "output_text" {
					texts = append(texts, b.Text)
				}
			}
		} else {
			var text string
			if json.Unmarshal(m.Content, &text) == nil {
				texts = append(texts, text)
			}
		}
		if len(texts) == 0 {
			continue
		}
		attributed = m.Role == "assistant" && activityPrefix.MatchString(strings.Join(texts, "\n"))
	}
	return attributed && sc.Err() == nil
}

func addWorkflowContext(said *bytes.Buffer, event, text string) {
	reply := map[string]any{}
	if said.Len() > 0 && json.Unmarshal(said.Bytes(), &reply) != nil {
		return
	}
	specific, _ := reply["hookSpecificOutput"].(map[string]any)
	if specific == nil {
		specific = map[string]any{}
	}
	if old, _ := specific["additionalContext"].(string); old != "" {
		text = old + "\n\n" + text
	}
	specific["hookEventName"], specific["additionalContext"] = event, text
	reply["hookSpecificOutput"] = specific
	said.Reset()
	_ = json.NewEncoder(said).Encode(reply)
}

// Notices describe intent before execution, never success. Only fixed text is
// shown: command arguments may contain credentials. Inspection stays quiet.
func configHubActivity(w []string) string {
	if len(w) < 2 {
		return ""
	}
	name := filepath.Base(w[0])
	if name != "cub" && name != "confighub" && name != "confighub-mini-app" && name != "cub-mini" && name != "confighub-mini" {
		return ""
	}
	w = w[1:]
	for len(w) > 0 && strings.HasPrefix(w[0], "-") {
		a := w[0]
		w = w[1:]
		if a == "--context" || a == "--space" || a == "--config" {
			if len(w) == 0 {
				return ""
			}
			w = w[1:]
		}
	}
	if len(w) == 0 {
		return ""
	}
	if w[0] == "mini" {
		w = w[1:]
	} else if name != "cub-mini" && name != "confighub-mini" {
		return ""
	}
	if len(w) == 0 {
		return ""
	}
	for _, arg := range w[1:] {
		if arg == "--help" || arg == "-h" || arg == "--dry-run" {
			return ""
		}
	}
	var action string
	switch w[0] {
	case "get", "install":
		action = "starting or updating the local hub setup"
	case "adopt":
		action = "attaching app configuration to the selected hub"
	case "set", "upload", "upgrade", "promote":
		action = "requesting a configuration change; approval and deployment are separate"
	case "try":
		action = "working with an isolated configuration copy"
	case "require-approval":
		action = "setting up the approval boundary and a separately scoped agent"
	case "copy":
		action = "copying or exporting configuration; credentials must stay private"
	case "connect", "offer":
		action = "connecting or proposing work to the selected hub"
	case "pull", "copies":
		if w[0] == "copies" {
			writes := false
			for _, arg := range w[1:] {
				if arg == "--to" || arg == "--from" || strings.HasPrefix(arg, "--to=") || strings.HasPrefix(arg, "--from=") {
					writes = true
				}
			}
			if !writes {
				return ""
			}
		}
		action = "writing configuration files; running the service is a separate step"
	case "pull-key":
		action = "preparing scoped configuration access"
	case "secret":
		if len(w) < 2 || w[1] == "list" {
			return ""
		}
		action = "requesting a secret operation; secret values stay out of this notice"
	case "need", "provide":
		action = "changing the app's service settings or bindings"
	case "stop", "uninstall":
		action = "stopping or removing the selected local hub"
	default:
		return ""
	}
	return "ConfigHub: " + action + "."
}
