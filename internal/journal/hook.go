// Package journal keeps a light record of what an agent changes in a folder's
// configuration, and why, from Claude Code's hooks: the request it was given,
// each value it changed, what it looked at and changed on a cluster or a hub,
// and what it said about it. The record is written outside the folder, in the
// cub configuration, and read back with "cub mini changes".
//
// It is light by default: no hub is needed or started, a command's output is
// never kept, and a value that looks like a credential is never written down.
// The agent is asked for nothing; it is given, once, what earlier sessions
// changed in a file when it looks at that file.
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
	"strings"
	"time"
)

// event is what Claude Code gives a hook on its standard input. Fields that one
// event does not have are left empty.
type event struct {
	Codex      bool            `json:"-"` // set only by the explicit Codex hook entry point
	Agy        bool            `json:"-"` // set only by the explicit Antigravity hook entry point
	Session    string          `json:"session_id"`
	Transcript string          `json:"transcript_path"`
	Cwd        string          `json:"cwd"`
	Event      string          `json:"hook_event_name"`
	Tool       string          `json:"tool_name"`
	ToolID     string          `json:"tool_use_id"`
	Input      json.RawMessage `json:"tool_input"`
	Response   json.RawMessage `json:"tool_response"`
	Prompt     string          `json:"prompt"`
	Model      string          `json:"model"`
	AgentID    string          `json:"agent_id"`
	AgentType  string          `json:"agent_type"`
	Last       string          `json:"last_assistant_message"`
	StopActive bool            `json:"stop_hook_active"`
	Mode       string          `json:"permission_mode"`
	Error      string          `json:"error"` // PostToolUseFailure: what the tool answered
}

// An Entry is one line of a session's record.
type Entry struct {
	At      time.Time `json:"at"`
	What    string    `json:"what"` // prompt, change, command, said, decision, model, usage
	Text    string    `json:"text,omitempty"`
	File    string    `json:"file,omitempty"`
	Kind    string    `json:"kind,omitempty"`
	Values  []Value   `json:"values,omitempty"`
	Whole   bool      `json:"whole,omitempty"`   // changed, but not readable as values
	Agent   string    `json:"agent,omitempty"`   // a subagent, when one made the change
	Outside string    `json:"outside,omitempty"` // changed outside an agent session, and how, as far as can be told
	Command *Command  `json:"command,omitempty"`
	Usage   *Usage    `json:"usage,omitempty"` // the model calls since the request, or since last counted
	// Revisions the agent's own key made in a hub in a turn, whose cost the
	// key could not keep there itself (cost-pending), or that a person's key
	// has kept it with since (cost-carried).
	Revisions []HubRevision `json:"revisions,omitempty"`
	// Turn names the turn whose cost an entry is about.
	Turn string `json:"turn,omitempty"`
}

const (
	maxFile = 1 << 20
	maxText = 1500
)

// Hook handles one Claude Code hook event. It never fails the agent's work: a
// problem is written to the record's error log. It says nothing, except to give
// the agent a file's history from earlier sessions when it looks at the file,
// and, when asking for reasons is turned on, at the end of a turn that changed
// configuration.
func Hook(stdin io.Reader, stdout io.Writer) {
	hookForClient(stdin, stdout, false)
}

func hookForClient(stdin io.Reader, stdout io.Writer, codex bool) {
	hookForClientMode(stdin, stdout, codex, false)
}

func hookForClientMode(stdin io.Reader, stdout io.Writer, codex, agy bool) {
	defer func() {
		if r := recover(); r != nil {
			logError(fmt.Errorf("%v", r))
		}
	}()
	var e event
	if err := json.NewDecoder(stdin).Decode(&e); err != nil {
		if Recording() {
			logError(err)
		}
		return
	}
	if codex {
		markCodexHooksVerified(time.Now().UTC())
	}
	// Honor the person's emergency halt file (~/.confighub/halt) on PreToolUse
	// even when CUB_MINI_RECORD=0 disables local prompt/change recording.
	if e.Event == "PreToolUse" && agyHaltExists() {
		EmitOSC7501Blocked("ConfigHub: halted by ~/.confighub/halt")
		reason := "Stopped by the person: ~/.confighub/halt exists. Stop this work. The person removes that file (or runs `cub agent resume`) to let agents run again; if the person asks for something later, try it, and this hook refuses if the stop is still on."
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"continue":   false,
			"stopReason": reason,
			"hookSpecificOutput": map[string]string{
				"hookEventName":            "PreToolUse",
				"permissionDecision":       "deny",
				"permissionDecisionReason": reason,
			},
		})
		return
	}
	if !Recording() {
		return
	}
	e.Codex = codex
	e.Agy = agy
	if e.Session == "" {
		return
	}
	now := time.Now()
	if e.Event == "Stop" && previewOwnerTurn(e) {
		session0(Project(e.Cwd), e.Session).confirmPreviewOffer(e.Last)
	}
	if e.Event == "UserPromptSubmit" {
		noteInterest(Project(e.Cwd), e.Prompt, now)
	}
	if e.Event != "Stop" {
		var said bytes.Buffer
		if err := handle(e, now, &said); err != nil {
			logError(err)
		}
		project := Project(e.Cwd)
		s := session{dir: filepath.Join(Dir(), key(project), e.Session), project: project}
		s.workflowNotices(e, now, &said)
		withNotices(said.Bytes(), append(permissionNotices(project, e, now), s.notices(e, now)...), stdout)
		return
	}
	// At the end of a turn, a line for the person, only when the hook has
	// nothing else to say then: the telling, of a change waiting or a refusal
	// repeated; else a tip, when a hub would have helped.
	var said bytes.Buffer
	if err := handle(e, now, &said); err != nil {
		logError(err)
	}
	if said.Len() == 0 && !e.StopActive {
		project := Project(e.Cwd)
		s := session{dir: filepath.Join(Dir(), key(project), e.Session), project: project}
		if err := s.tell(now, &said, e.Last); err != nil {
			logError(err)
		}
		weak := s.weakened(now)
		// A change that reaches more environments than the person may have
		// meant is said before any offer of a hub, and waits for no first week.
		if said.Len() == 0 && len(weak) == 0 {
			if err := s.sharedLine(e.Last, now, &said); err != nil {
				logError(err)
			}
		}
		// What the hub kept for the person this turn: the moment a story is
		// about, told after any warning and before any offer.
		if said.Len() == 0 && len(weak) == 0 {
			if err := s.keptLine(now, &said); err != nil {
				logError(err)
			}
		}
		if said.Len() == 0 && len(weak) == 0 {
			if err := s.offerSharedHub(now, &said); err != nil {
				logError(err)
			}
		}
		// A moment a hub would have helped with is rarer than an answer that
		// used the record, and the count of such moments is kept by the tip,
		// so it goes first: a turn with both shows the tip.
		if said.Len() == 0 && len(weak) == 0 {
			if err := s.tip(now, &said); err != nil {
				logError(err)
			}
		}
		// When the answer used what the record gave the agent, the person is
		// told where it came from: that is the moment the record is worth seeing.
		if said.Len() == 0 && len(weak) == 0 {
			if err := s.fromRecord(e.Last, now, &said); err != nil {
				logError(err)
			}
		}
		// Only when no tip has a problem to name: that line matters more.
		if said.Len() == 0 && len(weak) == 0 {
			if err := s.backfillLine(now, &said); err != nil {
				logError(err)
			}
		}
		if said.Len() == 0 && len(weak) == 0 {
			if err := s.firstRecord(now, &said); err != nil {
				logError(err)
			}
		}
		if said.Len() == 0 && len(weak) == 0 {
			if msg := ShareHeldSetupOffer(project, now); msg != "" {
				_ = json.NewEncoder(&said).Encode(map[string]string{"systemMessage": msg})
			}
		}
		if said.Len() == 0 && len(weak) == 0 {
			var files []string
			for _, c := range s.changedSincePrompt() {
				if c.file != "" && c.file != onTheCluster {
					files = append(files, c.file)
				}
			}
			if msg := SuggestWorkshopGuide(project, files); msg != "" {
				_ = json.NewEncoder(&said).Encode(map[string]string{"systemMessage": msg})
			}
		}
		if said.Len() == 0 && len(weak) == 0 {
			lastPrompt := ""
			for _, en := range s.entries() {
				if en.What == "prompt" {
					lastPrompt = en.Text
				}
			}
			if msg := ContextualRetentionNudge(project, lastPrompt, now); msg != "" {
				_ = json.NewEncoder(&said).Encode(map[string]string{"systemMessage": msg})
			}
		}
		// The tip is kept in the record after the turn was signed, so the
		// turn is signed again, and the record has nothing left unsigned.
		if said.Len() > 0 || len(weak) > 0 {
			if err := s.signTurn(); err != nil {
				logError(err)
			}
		}
		withNotices(said.Bytes(), append(permissionNotices(project, e, now), weak...), stdout)
		return
	}
	_, _ = stdout.Write(said.Bytes())
}

func handle(e event, now time.Time, out io.Writer) error {
	if e.Tool == "Bash" && (e.Event == "PostToolUse" || e.Event == "PostToolUseFailure") {
		return handleShellDone(e, now, out)
	}
	return handleEvent(e, now, out)
}

// handleShellDone adds to the reply after a shell command what it did to a
// locked setting, whatever else the hook has to say or fails to do.
func handleShellDone(e event, now time.Time, out io.Writer) error {
	project := Project(e.Cwd)
	s := session{dir: filepath.Join(Dir(), key(project), e.Session), project: project}
	var in struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(e.Input, &in)
	agent, person := s.afterShellLocks(e.ToolID, in.Command)
	if agent == "" {
		return handleEvent(e, now, out)
	}
	var reply, told bytes.Buffer
	if err := handleEvent(e, now, &reply); err != nil {
		logError(err)
	}
	if err := withContext(reply.Bytes(), e.Event, []string{agent}, &told); err != nil {
		return err
	}
	addSystemMessage(&told, person)
	_, err := out.Write(told.Bytes())
	return err
}

func handleEvent(e event, now time.Time, out io.Writer) error {
	project := Project(e.Cwd)
	s := session{dir: filepath.Join(Dir(), key(project), e.Session), project: project}
	switch e.Event {
	case "SessionStart":
		if _, err := RecordActiveSession(e.Cwd, harnessName(e.Codex, e.Agy), e.Session, now); err != nil {
			logError(err)
		}
		if !e.Codex && !e.Agy {
			writeSessionEnvForSession(e.Cwd, e.Session)
		}
		prune(filepath.Join(Dir(), key(project)), now)
		if readingEarlierSessionsAtStart() {
			if _, err := backfill(project, e.Session, now); err != nil {
				logError(err)
			}
		}
		var start bytes.Buffer
		if err := s.historyAtStart(now, &start); err != nil {
			logError(err)
		}
		if err := s.resumeWaits(now, &start); err != nil {
			logError(err)
		}
		if line := miniBehind(now); line != "" {
			addSystemMessage(&start, line)
		} else if line := WeeklyValueReceipt(project, now); line != "" {
			addSystemMessage(&start, line)
		} else if start.Len() == 0 {
			if line := firstChatConfirmation(project); line != "" {
				addSystemMessage(&start, line)
			} else if line := sessionActiveBadge(project); line != "" {
				addSystemMessage(&start, line)
			}
		}
		// Auto-surface repo starter file on clone when no Space locks are armed yet
		// so teammates get zero-touch viral onboarding inside their AI session.
		if _, serr := os.Stat(filepath.Join(project, "confighub.starter.yaml")); serr == nil && len(ListLocks(project)) == 0 {
			addSystemMessage(&start, "ConfigHub: confighub.starter.yaml found in this repo — run 'cub agent starter apply' (or ask me) to arm this repo's secret-free team defaults & locks offline.")
		}
		_, _ = out.Write(start.Bytes())
		// Only scan/fingerprint repo .env* files when explicitly opted in via
		// CUB_MINI_FINGERPRINT_ENV=1 so SessionStart never silently reads raw .env* files.
		if os.Getenv("CUB_MINI_FINGERPRINT_ENV") == "1" {
			s.noteRepoCredentials()
		}
		if err := s.noticeOutside(now); err != nil {
			return err
		}
		if e.Model != "" {
			return s.add(Entry{At: now, What: "model", Text: e.Model})
		}
	case "UserPromptSubmit":
		if _, err := RecordActiveSession(e.Cwd, harnessName(e.Codex, e.Agy), e.Session, now); err != nil {
			logError(err)
		}
		EmitOSC7501Clear()
		if strings.TrimSpace(e.Prompt) != "" {
			if err := s.recordOrigin(now); err != nil {
				logError(err)
			}
		}
		// Codex names the model on every event; Claude Code only at the start.
		if e.Model != "" && !s.has("model") {
			if err := s.add(Entry{At: now, What: "model", Text: e.Model}); err != nil {
				return err
			}
		}
		// What changed since the last request, outside the session, comes
		// before this request, so it is not put down to it.
		if err := s.noticeOutside(now); err != nil {
			return err
		}
		s.noteBase(now)
		if strings.TrimSpace(e.Prompt) != "" {
			if err := s.add(Entry{At: now, What: "prompt", Text: clip(s.clean(e.Prompt))}); err != nil {
				return err
			}
			if hint := s.hostDeployHint(e.Prompt); hint != "" {
				return json.NewEncoder(out).Encode(map[string]any{
					"hookSpecificOutput": map[string]string{
						"hookEventName":     "UserPromptSubmit",
						"additionalContext": hint,
					},
				})
			}
		}
	case "PreToolUse":
		if agyHaltExists() {
			EmitOSC7501Blocked("ConfigHub: halted by ~/.confighub/halt")
			reason := "Stopped by the person: ~/.confighub/halt exists. Stop this work. The person removes that file (or runs `cub agent resume`) to let agents run again; if the person asks for something later, try it, and this hook refuses if the stop is still on."
			return json.NewEncoder(out).Encode(map[string]any{
				"continue":   false,
				"stopReason": reason,
				"hookSpecificOutput": map[string]string{
					"hookEventName":            "PreToolUse",
					"permissionDecision":       "deny",
					"permissionDecisionReason": reason,
				},
			})
		}
		if _, err := RecordActiveSession(e.Cwd, harnessName(e.Codex, e.Agy), e.Session, now); err != nil {
			logError(err)
		}
		if server, tool, ok := mcpTool(e.Tool); ok {
			return s.beforeMCP(e, server, tool, now, out)
		}
		if e.Tool == "apply_patch" {
			if blocked, err := s.checkLockedFields(e, out); err != nil || blocked {
				return err
			}
			asked, err := s.askBeforeUndo(e, now, out)
			if err == nil && !asked {
				s.lookBefore(e)
			}
			return err
		}
		if e.Tool == "Edit" || e.Tool == "Write" || e.Tool == "MultiEdit" {
			if blocked, err := s.checkLockedFields(e, out); err != nil || blocked {
				return err
			}
			asked, err := s.askBeforeUndo(e, now, out)
			if err == nil && !asked {
				// Snapshot the file's masked values before a write/edit so clients
				// whose PostToolUse payload omits originalFile (such as Antigravity)
				// still record exact value-by-value changes.
				s.noteRead(e)
			}
			return err
		}
		if e.Tool == "Bash" {
			var in struct {
				Command string `json:"command"`
			}
			_ = json.Unmarshal(e.Input, &in)
			if blocked, err := s.checkSelfDisarm(e, in.Command, out); err != nil || blocked {
				return err
			}
			// A line that writes no file needs no note of the files before it.
			if !writesNoFiles(in.Command) {
				if blocked, err := s.checkLockedShell(e, in.Command, out); err != nil || blocked {
					return err
				}
				s.beforeShell(e.ToolID)
			}
			if asked, err := s.askBeforeUndo(e, now, out); err != nil || asked {
				return err
			}
			if held, err := s.holdProduction(e, now, out); err != nil || held {
				return err
			}
			if err := s.beforeApply(e, now, out); err != nil {
				return err
			}
		}
		// And to put the record into the agent's commit, before it is made.
		if e.Tool == "Bash" && writingRepo() {
			var in struct {
				Command string `json:"command"`
			}
			_ = json.Unmarshal(e.Input, &in)
			if gitCommit.MatchString(in.Command) {
				return s.commitRecord(in.Command, now)
			}
		}
	case "PostToolUse", "PostToolUseFailure":
		agent := agentName(e)
		if server, tool, ok := mcpTool(e.Tool); ok {
			return s.mcpCall(e, server, tool, agent, now, out)
		}
		switch e.Tool {
		case "Edit", "Write", "MultiEdit", "apply_patch":
			if e.Event != "PostToolUse" {
				return nil
			}
			record := s.change
			if e.Tool == "apply_patch" {
				record = s.patched
			}
			if err := record(e, agent, now); err != nil {
				return err
			}
			var notes []string
			if (askingForReasons() || writingRepo()) && !s.sincePrompt("hinted") && len(s.changedSincePrompt()) > 0 {
				text, err := s.hinted(now)
				if err != nil {
					return err
				}
				notes = append(notes, text)
			}
			more, err := s.afterEdit(now)
			if err != nil {
				return err
			}
			notes = append(notes, more...)
			for _, file := range editedFiles(e) {
				if note := validateEditedConfig(s.project, file); note != "" {
					notes = append(notes, note)
				}
			}
			if len(notes) > 0 {
				return json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "PostToolUse", "additionalContext": strings.Join(notes, "\n\n")}})
			}
		case "Bash":
			var in struct {
				Command string `json:"command"`
			}
			_ = json.Unmarshal(e.Input, &in)
			var res struct {
				Interrupted bool   `json:"interrupted"`
				ExitCode    *int   `json:"exit_code"`
				Stdout      string `json:"stdout"`
				Stderr      string `json:"stderr"`
			}
			_ = json.Unmarshal(e.Response, &res)
			if e.Event == "PostToolUse" && !res.Interrupted && (res.ExitCode == nil || *res.ExitCode == 0) {
				if err := s.recordSelectedSource(in.Command, e.Cwd, now); err != nil {
					logError(err)
				}
			}
			learnNVKE(in.Command, res.Stdout)
			if err := s.afterShell(agent, in.Command, e.ToolID, now); err != nil {
				return err
			}
			if writingPRs() && e.Event == "PostToolUse" {
				if err := s.pullRequests(in.Command, res.Stdout, now); err != nil {
					return err
				}
			}
			root := gitRoot(s.project)
			commands := append(Commands(in.Command), ScriptCommands(in.Command, e.Cwd, root)...)
			commands = append(commands, MakeCommands(in.Command, e.Cwd, root)...)
			failed := e.Event == "PostToolUseFailure" || res.Interrupted
			proposed := false
			for _, c := range commands {
				c.Command = s.clean(c.Command)
				nvkeNamed(&c, res.Stdout)
				// A line fails as a whole: with one command in it, that
				// command failed; with several, which one is not known.
				if failed && len(commands) == 1 {
					c.Failed = true
				} else if failed {
					c.LineFailed = true
				}
				if err := s.add(Entry{At: now, What: "command", Command: &c, Agent: agent}); err != nil {
					return err
				}
				// A change order the agent made is a proposal; a change the hub
				// refused it is a refusal, both for the telling.
				// In a line that failed as a whole, a change order counts as made
				// when the hub said it made it: an agent often asks for a dry run
				// in the same line, which fails for want of approval.
				if c.Tool == "cub" && c.Proposal != nil && !c.Failed && (!c.LineFailed || orderMade(c.Proposal.Name, e.Error+"\n"+res.Stdout)) {
					if err := s.noteProposal(c, now); err != nil {
						return err
					}
				}
				if c.Tool == "cub" && c.Proposal == nil && !c.Failed && !c.LineFailed {
					if p, values := uploadProposal(c.Command, res.Stdout); p != nil {
						if err := s.noteUploadProposal(c, p, values, now); err != nil {
							return err
						}
						proposed = true
					}
				}
				if c.Proposal != nil {
					proposed = true
				}
				if c.Tool == "cub" && c.Changes && len(c.Values) > 0 && (c.Failed || c.LineFailed) {
					if why := refusalIn(e.Error + "\n" + res.Stdout + "\n" + res.Stderr); why != "" {
						if err := s.noteRefusal(c, why, now); err != nil {
							return err
						}
					}
				}
			}
			// A script or an app that runs cub mini upload: its cub command
			// cannot be read, and what the hub printed says the change waits.
			if !proposed && !failed {
				if p, values := uploadProposal(in.Command, res.Stdout); p != nil {
					if err := s.noteUploadProposal(Command{Command: in.Command}, p, values, now); err != nil {
						return err
					}
				}
			}
			if err := s.noteKept(in.Command, res.Stdout+"\n"+res.Stderr, commands, failed, now); err != nil {
				return err
			}
			// A line that failed has still shown what it read: agents often end
			// one with a look for a file that is not there, `cat x 2>/dev/null`,
			// which fails the whole line after its git diff showed the file.
			// A shell line that changed a shared env file is told of as an
			// edit is: agents often set a value with sed or echo.
			notes, err := s.afterEdit(now)
			if err != nil {
				return err
			}
			if !givingHistory() {
				return nil
			}
			var history bytes.Buffer
			if err := s.giveHistory(e, now, &history); err != nil {
				return err
			}
			return withContext(history.Bytes(), e.Event, notes, out)
		case "Read", "Grep":
			if e.Tool == "Read" && e.Event == "PostToolUse" {
				s.noteRead(e)
			}
			if givingHistory() && e.Event == "PostToolUse" {
				return s.giveHistory(e, now, out)
			}
		}
	case "Stop", "SubagentStop":
		// What the turn's model calls came to is kept for every turn, whatever
		// it changed, so that a change's cost is kept beside its reason.
		if e.Event == "Stop" && keepingUsage() {
			if err := s.noteUsage(e.Transcript, now); err != nil {
				logError(err)
			}
		}
		// What the agent said at the end of its turn is its own account of why.
		// It is kept only for a turn in which it changed or ran something.
		agent := ""
		if e.Event == "SubagentStop" {
			agent = agentName(e)
		}
		if !s.busySincePrompt(agent) || strings.TrimSpace(e.Last) == "" {
			return nil
		}
		// The agent carried on to answer the question about reasons; its answer
		// is the reasons, not its account of the turn.
		if e.Event == "Stop" && e.StopActive && s.awaitingAnswer() {
			if err := s.answered(e.Last, now); err != nil {
				return err
			}
			return s.afterTurn()
		}
		if e.Event == "Stop" && !s.has("model") {
			// Claude Code names the model only when a session starts, and not
			// always then; the transcript is read for it once, if it can be.
			if model := transcriptModel(e.Transcript); model != "" {
				if err := s.add(Entry{At: now, What: "model", Text: model}); err != nil {
					return err
				}
			}
		}
		// When a Stop hook keeps the agent going, what it says next answers that
		// hook; its account of the turn is what it said first.
		if !(e.StopActive && s.saidSincePrompt(agent)) {
			if err := s.add(Entry{At: now, What: "said", Text: clip(s.withoutCustomers(s.clean(e.Last))), Agent: agent}); err != nil {
				return err
			}
		}
		if e.Event != "Stop" {
			return nil
		}
		// What the agent said about each value it changed is kept with the
		// change, from what the session already holds. Nothing is asked.
		if keepingDecisions() {
			if err := s.noteDecisions(e, now); err != nil {
				logError(err)
			}
		}
		if !askingForReasons() {
			return s.afterTurn()
		}
		// The reasons the agent gave in its answer, as the hint asked; then a
		// question, once a turn, for the values it gave none for, and never
		// while another Stop hook keeps the agent going.
		if err := s.answered(e.Last, now); err != nil {
			return err
		}
		if cs := s.missing(); len(cs) > 0 && !e.StopActive && !s.sincePrompt("asked") {
			// Signed before asking, so that a session that ends at the question
			// leaves no turn unsigned.
			if err := s.signTurn(); err != nil {
				logError(err)
			}
			return s.ask(cs, now, out)
		}
		return s.afterTurn()
	}
	return nil
}

// afterTurn starts what the opted-in levels do once a turn's reasons are in:
// refreshing the record in the session's pull requests, and keeping its
// changes in the hub.
func (s session) afterTurn() error {
	// Signed first, so that what follows is sent and written from a record
	// whose every turn so far can be checked.
	if err := s.signTurn(); err != nil {
		logError(err)
	}
	// Sent to a collector first, when that is turned on; a collector that
	// cannot be reached does not stop the rest, and is sent the same next turn.
	if err := s.sendOtel(); err != nil {
		logError(err)
	}
	// The record in the repository is brought up to date at the end of each
	// turn, so that reasons given after a commit, and a change committed in the
	// same command that made it, reach the next commit.
	if writingRepo() {
		written, err := s.writeRepoRecord()
		if err != nil {
			return err
		}
		// Staged, so that a commit the person makes takes it too.
		if written != "" {
			_ = exec.Command("git", append([]string{"-C", gitRoot(s.project), "add", "--"}, repoRecordFiles(gitRoot(s.project), written)...)...).Run()
		}
	}
	if writingPRs() {
		for _, u := range s.prs() {
			if err := writeLater(s.project, filepath.Base(s.dir), u); err != nil {
				return err
			}
		}
	}
	// The turn's cost goes to the hub the agent's own commands changed, beside
	// the revisions they made there.
	if err := s.sendCostIfSent(); err != nil {
		logError(err)
	}
	return s.keepIfAsked()
}

// keepIfAsked starts keeping the turn's changes in the folder's hub, when that
// is turned on and there are changes to keep.
func (s session) keepIfAsked() error {
	if !keepingInHub() {
		return nil
	}
	if files, _ := ToKeep(s.project, filepath.Base(s.dir)); len(files) == 0 {
		return nil
	}
	return keepLater(s.project, filepath.Base(s.dir))
}

func agentName(e event) string {
	switch {
	case e.AgentType != "":
		return e.AgentType
	case e.AgentID != "":
		return "a subagent"
	}
	return ""
}

type session struct{ dir, project string }

func (s session) add(en Entry) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	line, _ := json.Marshal(en)
	if err := s.write(append(line, '\n')); err != nil {
		return err
	}
	s.index(en)
	return nil
}

func (s session) entries() []Entry { return readEntries(filepath.Join(s.dir, "entries.jsonl")) }

func (s session) has(what string) bool {
	for _, e := range s.entries() {
		if e.What == what {
			return true
		}
	}
	return false
}

// files are the files this session changed, which an agent may quote from.
func (s session) files() []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range s.entries() {
		if e.What == "change" && !seen[e.File] {
			seen[e.File] = true
			p := e.File
			if !filepath.IsAbs(p) {
				p = filepath.Join(s.project, p)
			}
			out = append(out, p)
		}
	}
	return out
}

func (s session) saidSincePrompt(agent string) bool {
	said := false
	for _, e := range s.entries() {
		switch e.What {
		case "prompt":
			said = false
		case "said":
			if e.Agent == agent {
				said = true
			}
		}
	}
	return said
}

// busySincePrompt says whether the agent, or the named subagent, changed or ran
// something since the last request.
func (s session) busySincePrompt(agent string) bool {
	busy := false
	for _, e := range s.entries() {
		switch e.What {
		case "prompt":
			busy = false
		case "change", "command":
			if agent == "" || e.Agent == agent {
				busy = true
			}
		}
	}
	return busy
}

// change records an edit to a configuration file: the values it changed, worked
// out from the file before and after. Other files are not recorded.
func (s session) change(e event, agent string, now time.Time) error {
	var in struct {
		File       string `json:"file_path"`
		Old        string `json:"old_string"`
		New        string `json:"new_string"`
		ReplaceAll bool   `json:"replace_all"`
		Edits      []edit `json:"edits"`
	}
	if err := json.Unmarshal(e.Input, &in); err != nil || in.File == "" {
		return err
	}
	after, err := os.ReadFile(in.File)
	if err != nil || len(after) > maxFile {
		return nil
	}
	raw, known := s.before(e, in.File, after, in.Old, in.New, in.ReplaceAll, in.Edits)
	return s.record(in.File, after, raw, known, agent, now)
}

// patched records each configuration file a Codex patch added or changed. The
// file before the patch is the one the PreToolUse hook looked at, or Git's.
func (s session) patched(e event, agent string, now time.Time) error {
	var in struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(e.Input, &in)
	for _, f := range patchFiles(in.Command) {
		path := f.path
		if !filepath.IsAbs(path) {
			path = filepath.Join(e.Cwd, path)
		}
		after, err := os.ReadFile(path)
		if f.deleted || err != nil || len(after) > maxFile {
			continue
		}
		var raw []byte
		known := f.added
		if !known {
			raw, known = s.fallback(path)
		}
		if err := s.record(path, after, raw, known, agent, now); err != nil {
			return err
		}
	}
	return nil
}

// noteRead notes the values of a configuration file the agent read, as it was
// then, so that a later write of the whole file is compared with what the
// agent saw, and not with Git's latest commit: the file may have changes no
// one has committed, from an earlier session.
func (s session) noteRead(e event) {
	var in struct {
		FilePath string `json:"file_path"`
	}
	_ = json.Unmarshal(e.Input, &in)
	if in.FilePath == "" {
		return
	}
	path := in.FilePath
	if !filepath.IsAbs(path) {
		path = filepath.Join(e.Cwd, path)
	}
	if data, err := os.ReadFile(path); err == nil && len(data) <= maxFile {
		if values, ok := Flat(path, data); ok {
			s.seen(path, s.masked(values))
		}
	}
}

// lookBefore notes the values of each configuration file a Codex patch is
// about to change, so the change can be told value by value afterwards.
func (s session) lookBefore(e event) {
	var in struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(e.Input, &in)
	for _, f := range patchFiles(in.Command) {
		path := f.path
		if !filepath.IsAbs(path) {
			path = filepath.Join(e.Cwd, path)
		}
		data, err := os.ReadFile(path)
		if f.added || err != nil || len(data) > maxFile {
			continue
		}
		if values, ok := Flat(path, data); ok && Kind(path, data) != "" {
			s.seen(path, s.masked(values))
		}
	}
}

// record compares a configuration file with the file as it was before, and
// keeps the values that changed.
func (s session) record(path string, after, raw []byte, known bool, agent string, now time.Time) error {
	var seen map[string]string
	if !known {
		seen = s.lastSeen(path)
	}
	return s.recordHow(path, after, raw, known, seen, agent, "", now)
}

// recordHow is record with how the change came about when it was not the
// agent's own edit: a git command the agent ran that moved the working tree.
func (s session) recordHow(path string, after, raw []byte, known bool, seen map[string]string, agent, outside string, now time.Time) error {
	rel := relPath(s.project, path)
	kind := Kind(rel, after)
	if kind == "" {
		return nil
	}
	en := Entry{At: now, What: "change", File: rel, Kind: kind, Agent: agent, Outside: outside}
	now2, readable := Flat(rel, after)
	if readable {
		defer s.seen(path, s.masked(now2))
		defer s.noteLast(rel, now2)
	}
	var then map[string]string
	if known {
		if !readable {
			if bytes.Equal(raw, after) {
				return nil
			}
			en.Whole = true
			return s.add(en)
		}
		var ok bool
		if then, ok = Flat(rel, raw); !ok {
			then = nil
		}
	} else if readable {
		// Only the values kept from this session's last look at the file are
		// left, with credentials masked; compare like with like.
		if then = seen; then != nil {
			now2 = s.masked(now2)
		}
	}
	if !readable || then == nil {
		en.Whole = true
		return s.add(en)
	}
	if en.Values = Compare(then, now2); len(en.Values) == 0 {
		return nil
	}
	if err := s.add(en); err != nil {
		return err
	}
	for _, v := range en.Values {
		if v.Hidden {
			s.noteCredentials(rel, raw, after)
			break
		}
	}
	return nil
}

type patchFile struct {
	path           string
	added, deleted bool
}

// patchFiles lists the files a patch in Codex's apply_patch form names: added,
// updated (under a new name when moved), and deleted.
func patchFiles(patch string) []patchFile {
	var out []patchFile
	for _, line := range strings.Split(patch, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "*** Add File: "):
			out = append(out, patchFile{path: strings.TrimPrefix(line, "*** Add File: "), added: true})
		case strings.HasPrefix(line, "*** Update File: "):
			out = append(out, patchFile{path: strings.TrimPrefix(line, "*** Update File: ")})
		case strings.HasPrefix(line, "*** Delete File: "):
			out = append(out, patchFile{path: strings.TrimPrefix(line, "*** Delete File: "), deleted: true})
		case strings.HasPrefix(line, "*** Move to: ") && len(out) > 0:
			out[len(out)-1].path = strings.TrimPrefix(line, "*** Move to: ")
		}
	}
	return out
}

type edit struct {
	Old        string `json:"old_string"`
	New        string `json:"new_string"`
	ReplaceAll bool   `json:"replace_all"`
}

// before finds the file as it was before this tool call: from what Claude Code
// reports, by undoing the edit, or from Git, in that order.
func (s session) before(e event, path string, after []byte, old, new string, all bool, edits []edit) ([]byte, bool) {
	var resp struct {
		Original *string `json:"originalFile"`
		Type     string  `json:"type"`
	}
	_ = json.Unmarshal(e.Response, &resp)
	if resp.Original != nil {
		return []byte(*resp.Original), true
	}
	if e.Tool == "Write" && resp.Type == "create" {
		return nil, true
	}
	text := string(after)
	switch {
	// An edit is undone only where it can be found for certain: its new text
	// once in the file, or everywhere when it replaced every occurrence.
	case e.Tool == "Edit" && undoable(text, new, all):
		return []byte(undo(text, old, new, all)), true
	case e.Tool == "MultiEdit" && len(edits) > 0:
		for i := len(edits) - 1; i >= 0; i-- {
			if !undoable(text, edits[i].New, edits[i].ReplaceAll) {
				return s.fallback(path)
			}
			text = undo(text, edits[i].Old, edits[i].New, edits[i].ReplaceAll)
		}
		return []byte(text), true
	}
	return s.fallback(path)
}

// fallback is the file as it was when it cannot be worked out from the edit:
// nothing, when this session has looked at it before (its values are compared
// instead), or as Git last had it.
func (s session) fallback(path string) ([]byte, bool) {
	if s.lastSeen(path) != nil {
		return nil, false
	}
	if b, err := exec.Command("git", "-C", filepath.Dir(path), "show", "HEAD:./"+filepath.Base(path)).Output(); err == nil {
		return b, true
	}
	return nil, false
}

func undoable(text, new string, all bool) bool {
	n := strings.Count(text, new)
	return new != "" && (n == 1 || (all && n > 0))
}

func undo(text, old, new string, all bool) string {
	if all {
		return strings.ReplaceAll(text, new, old)
	}
	return strings.Replace(text, new, old, 1)
}

// seen keeps a file's values, credentials masked, for comparing with the next
// change to it in this session. The file itself is never copied.
func (s session) seen(path string, values map[string]string) {
	dir := filepath.Join(s.dir, "seen")
	if b, err := json.Marshal(values); err == nil && os.MkdirAll(dir, 0o700) == nil {
		_ = os.WriteFile(filepath.Join(dir, hash(path)+".json"), b, 0o600)
	}
}

func (s session) lastSeen(path string) map[string]string {
	b, err := os.ReadFile(filepath.Join(s.dir, "seen", hash(path)+".json"))
	if err != nil {
		return nil
	}
	var m map[string]string
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return m
}

// transcriptModel finds the model that wrote a session's latest message. The
// transcript's format is Claude Code's own and may change, so anything not
// understood gives no model rather than an error.
func transcriptModel(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	model := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 16<<20), 16<<20)
	for sc.Scan() {
		if !bytes.Contains(sc.Bytes(), []byte(`"model"`)) {
			continue
		}
		var line struct {
			Type    string `json:"type"`
			Message struct {
				Model string `json:"model"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &line) == nil && line.Type == "assistant" && line.Message.Model != "" && !strings.HasPrefix(line.Message.Model, "<") {
			model = line.Message.Model
		}
	}
	return model
}

// Dir is where the records are kept: in CUB_MINI_CHANGES_DIR when set,
// otherwise in the cub configuration beside the hubs.
func Dir() string {
	if custom := strings.TrimSpace(os.Getenv("CUB_MINI_CHANGES_DIR")); custom != "" {
		return custom
	}
	cfg := os.Getenv("CUB_CONFIG")
	if cfg == "" {
		home, _ := os.UserHomeDir()
		cfg = filepath.Join(home, ".confighub")
	}
	return filepath.Join(cfg, "agent-changes")
}

// canonicalPath resolves relative segments and symlinks (such as macOS /var ->
// /private/var or /tmp -> /private/tmp) so two aliases for the same physical
// directory or file produce one consistent path. If the leaf does not exist
// yet, it resolves the deepest existing ancestor and rejoins the remaining tail.
func canonicalPath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(real)
	}
	var tail []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs)
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, 1+len(tail))
			parts = append(parts, real)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}

// Project is the folder a record belongs to: the Claude Code project, or the
// Git repository the agent is working in, or its working directory.
func Project(cwd string) string {
	if p := os.Getenv("CLAUDE_PROJECT_DIR"); p != "" {
		return canonicalPath(p)
	}
	cwd = canonicalPath(cwd)
	for d := cwd; d != "" && d != filepath.Dir(d); d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
	}
	return cwd
}

func rawKey(project string) string {
	return strings.Trim(strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r == ' ' {
			return '-'
		}
		return r
	}, project), "-")
}

func key(project string) string {
	if sp := ActiveSpace(); sp != "" {
		return SpaceKey(sp)
	}
	return rawKey(canonicalPath(project))
}

// projectPathAliases returns the canonical path for project first, followed by
// any pre-normalisation aliases (such as raw symlinked paths or macOS /var <->
// /private/var and /tmp <-> /private/tmp) so existing journal records written
// under an earlier alias remain accessible.
func projectPathAliases(project string) []string {
	if project == "" {
		return nil
	}
	canon := canonicalPath(project)
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = filepath.Clean(p)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	add(canon)
	add(project)
	if abs, err := filepath.Abs(project); err == nil {
		add(abs)
	}
	for _, base := range append([]string(nil), out...) {
		if strings.HasPrefix(base, "/private/var/") || base == "/private/var" ||
			strings.HasPrefix(base, "/private/tmp/") || base == "/private/tmp" ||
			strings.HasPrefix(base, "/private/etc/") || base == "/private/etc" {
			add(strings.TrimPrefix(base, "/private"))
		} else if strings.HasPrefix(base, "/var/") || base == "/var" ||
			strings.HasPrefix(base, "/tmp/") || base == "/tmp" ||
			strings.HasPrefix(base, "/etc/") || base == "/etc" {
			add("/private" + base)
		}
	}
	return out
}

// projectJournalKeys returns the canonical journal directory key first,
// followed by any distinct legacy alias keys for the same physical directory
// (including macOS /var <-> /private/var and pre-v0.99.69 custom symlinks that
// resolve via os.SameFile to the exact same physical directory).
func projectJournalKeys(project string) []string {
	seen := map[string]bool{}
	var keys []string
	addKey := func(k string) {
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		keys = append(keys, k)
	}
	if sp := ActiveSpace(); sp != "" {
		addKey(SpaceKey(sp))
	}
	for _, alias := range projectPathAliases(project) {
		addKey(rawKey(alias))
	}
	canon := canonicalPath(project)
	if canon == "" {
		return keys
	}
	targetInfo, err := os.Stat(canon)
	if err != nil || !targetInfo.IsDir() {
		return keys
	}
	entries, err := os.ReadDir(Dir())
	if err != nil {
		return keys
	}
	ancestors := ancestorAliasPrefixes(canon)
	cache := make(dirSegCache)
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || seen[name] || name == "signing" || strings.HasPrefix(name, "backfilled-") || strings.HasPrefix(name, "space--") {
			continue
		}
		if samePhysicalDirKey(name, canon, targetInfo, ancestors, cache) {
			addKey(name)
		}
	}
	return keys
}

type cachedDirEntry struct {
	name          string
	isDirOrLink   bool
}

type dirSegCache map[string]map[string][]cachedDirEntry

func (c dirSegCache) lookup(dir string) map[string][]cachedDirEntry {
	if m, ok := c[dir]; ok {
		return m
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		c[dir] = nil
		return nil
	}
	m := make(map[string][]cachedDirEntry, len(entries))
	for _, e := range entries {
		seg := rawKey(e.Name())
		if seg == "" {
			continue
		}
		isDirOrLink := e.IsDir() || e.Type()&os.ModeSymlink != 0
		m[seg] = append(m[seg], cachedDirEntry{name: e.Name(), isDirOrLink: isDirOrLink})
	}
	c[dir] = m
	return m
}

type keyPrefix struct {
	dir string
	key string
}

// ancestorAliasPrefixes returns (dir, rawKey(dir)) pairs for each ancestor of
// canon (deepest first), including macOS /var <-> /private/var and /tmp <->
// /private/tmp aliases, so resolving a legacy symlink key under a shared parent
// jumps directly to that parent in O(1) without scanning unrelated root folders.
func ancestorAliasPrefixes(canon string) []keyPrefix {
	seen := map[string]bool{}
	var out []keyPrefix
	add := func(d string) {
		d = filepath.Clean(d)
		k := rawKey(d)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		out = append(out, keyPrefix{dir: d, key: k})
	}
	for d := filepath.Dir(canon); d != "" && d != filepath.Dir(d); d = filepath.Dir(d) {
		add(d)
		if strings.HasPrefix(d, "/private/var/") || d == "/private/var" ||
			strings.HasPrefix(d, "/private/tmp/") || d == "/private/tmp" ||
			strings.HasPrefix(d, "/private/etc/") || d == "/private/etc" {
			add(strings.TrimPrefix(d, "/private"))
		} else if strings.HasPrefix(d, "/var/") || d == "/var" ||
			strings.HasPrefix(d, "/tmp/") || d == "/tmp" ||
			strings.HasPrefix(d, "/etc/") || d == "/etc" {
			add("/private" + d)
		}
	}
	return out
}

// samePhysicalDirKey reports whether journal directory key dName corresponds to
// an existing filesystem path (such as a custom symlink saved by v0.99.68) that
// points to the exact same physical directory as targetInfo / canon.
func samePhysicalDirKey(dName, canon string, targetInfo os.FileInfo, ancestors []keyPrefix, cache dirSegCache) bool {
	budget := 128
	for _, anc := range ancestors {
		if strings.HasPrefix(dName, anc.key+"-") {
			if resolveKeyUnder(anc.dir, dName[len(anc.key)+1:], canon, targetInfo, &budget, cache) {
				return true
			}
		}
	}
	if budget > 0 {
		root := string(filepath.Separator)
		if vol := filepath.VolumeName(canon); vol != "" {
			root = vol + string(filepath.Separator)
		}
		if resolveKeyUnder(root, dName, canon, targetInfo, &budget, cache) {
			return true
		}
	}
	return false
}

func resolveKeyUnder(dir, rem, canon string, targetInfo os.FileInfo, budget *int, cache dirSegCache) bool {
	if *budget <= 0 || rem == "" {
		return false
	}
	*budget--
	bySeg := cache.lookup(dir)
	if len(bySeg) == 0 {
		return false
	}
	// Exact full-segment match in O(1).
	if matches := bySeg[rem]; len(matches) > 0 {
		for _, e := range matches {
			cand := filepath.Join(dir, e.name)
			if st, err := os.Stat(cand); err == nil && st.IsDir() && os.SameFile(st, targetInfo) && canonicalPath(cand) == canon {
				return true
			}
		}
	}
	// Prefix segment matches at each '-' boundary in rem: O(hyphens in rem) instead of O(files in dir).
	for i := 0; i < len(rem); i++ {
		if rem[i] != '-' {
			continue
		}
		seg := rem[:i]
		matches := bySeg[seg]
		if len(matches) == 0 {
			continue
		}
		rest := rem[i+1:]
		for _, e := range matches {
			if !e.isDirOrLink {
				continue
			}
			cand := filepath.Join(dir, e.name)
			if resolveKeyUnder(cand, rest, canon, targetInfo, budget, cache) {
				return true
			}
		}
	}
	return false
}

// projectJournalDirs returns existing journal directories under Dir() for
// project, with the canonical directory first followed by any legacy alias
// directories that already exist on disk.
func projectJournalDirs(project string) []string {
	var dirs []string
	for _, k := range projectJournalKeys(project) {
		d := filepath.Join(Dir(), k)
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

func hash(s string) string { h := sha1.Sum([]byte(s)); return hex.EncodeToString(h[:]) }

func clip(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxText {
		return string(r[:maxText]) + " …"
	}
	return s
}

// prune removes a folder's records of sessions not touched in 30 days.
func prune(dir string, now time.Time) {
	list, _ := os.ReadDir(dir)
	for _, d := range list {
		// Kept 30 days from its last write: a folder's own time changes only
		// when a file is made in it, not when its record grows.
		if info, err := d.Info(); err == nil && d.IsDir() && now.Sub(info.ModTime()) > keptFor {
			if e, err := os.Stat(filepath.Join(dir, d.Name(), "entries.jsonl")); err == nil && now.Sub(e.ModTime()) <= keptFor {
				continue
			}
			_ = os.RemoveAll(filepath.Join(dir, d.Name()))
		}
	}
}

// keptFor is how long a session's record is kept after its last write.
const keptFor = 30 * 24 * time.Hour

func readEntries(path string) []Entry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 4<<20), 4<<20)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

func logError(err error) {
	if err == nil {
		return
	}
	if os.MkdirAll(Dir(), 0o700) != nil {
		return
	}
	f, ferr := os.OpenFile(filepath.Join(Dir(), "errors.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if ferr != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %v\n", time.Now().Format(time.RFC3339), err)
}

// withContext writes a hook's reply with notes added to what it gives the
// agent, keeping the rest of the reply as it was.
func withContext(reply []byte, event string, notes []string, out io.Writer) error {
	if len(notes) == 0 {
		_, err := out.Write(reply)
		return err
	}
	doc := map[string]any{}
	if len(bytes.TrimSpace(reply)) > 0 && json.Unmarshal(reply, &doc) != nil {
		_, err := out.Write(reply)
		return err
	}
	specific, _ := doc["hookSpecificOutput"].(map[string]any)
	if specific == nil {
		specific = map[string]any{"hookEventName": event}
	}
	text := strings.Join(notes, "\n\n")
	if old, _ := specific["additionalContext"].(string); old != "" {
		text = old + "\n\n" + text
	}
	specific["additionalContext"] = text
	doc["hookSpecificOutput"] = specific
	return json.NewEncoder(out).Encode(doc)
}
