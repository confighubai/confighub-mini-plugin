package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// agyPayload mirrors the camelCase protojson hook stdin contract documented by
// Google Antigravity (agy-customizations/docs/hooks.md).
type agyPayload struct {
	ConversationID     string   `json:"conversationId"`
	WorkspacePaths     []string `json:"workspacePaths"`
	TranscriptPath     string   `json:"transcriptPath"`
	ModelName          string   `json:"modelName"`
	LastUserInput      string   `json:"lastUserInput"`
	HookEventName      string   `json:"hookEventName"`
	Cwd                string   `json:"cwd"`
	Error              string   `json:"error"`
	ContinuationActive bool     `json:"continuationActive"`
	ToolCall           *struct {
		ID   string         `json:"id"`
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	} `json:"toolCall"`
}

// AntigravityHook translates a Google Antigravity lifecycle hook event on stdin
// into ConfigHub's journal hook engine and writes Antigravity's JSON output
// contract on stdout. It fails open so an agent session is never broken.
func AntigravityHook(in io.Reader, out io.Writer) {
	raw, err := io.ReadAll(in)
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		writeAgyDefault(out, "")
		return
	}
	var p agyPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		logError(err)
		writeAgyDefault(out, "")
		return
	}
	if p.HookEventName == "PreToolUse" && agyHaltExists() {
		EmitOSC7501Blocked("ConfigHub: halted by ~/.confighub/halt")
		_ = json.NewEncoder(out).Encode(map[string]any{
			"decision": "deny",
			"reason":   "Stopped by the person: ~/.confighub/halt exists. Stop this work. The person removes that file to let agents run again; if the person asks for something later, try it, and this hook refuses if the stop is still on.",
		})
		return
	}
	ev, ok := translateAgyEvent(p)
	if !ok {
		writeAgyDefault(out, p.HookEventName)
		return
	}
	// Antigravity fires PreInvocation before every LLM call inside a single user
	// turn with the same lastUserInput. Deduplicate repeat mid-turn invocations so
	// we record each user prompt once and never repeat PreInvocation injections.
	if p.HookEventName == "PreInvocation" && agyPromptAlreadyRecorded(ev.Cwd, ev.Session, ev.Prompt) {
		writeAgyDefault(out, p.HookEventName)
		return
	}
	evBytes, err := json.Marshal(ev)
	if err != nil {
		logError(err)
		writeAgyDefault(out, p.HookEventName)
		return
	}
	var response bytes.Buffer
	hookForClientMode(bytes.NewReader(evBytes), &response, false, true)
	writeAgyResponse(out, p.HookEventName, response.Bytes())
}

func translateAgyEvent(p agyPayload) (event, bool) {
	cwd := strings.TrimSpace(p.Cwd)
	if cwd == "" && len(p.WorkspacePaths) > 0 {
		cwd = strings.TrimSpace(p.WorkspacePaths[0])
	}
	if p.ConversationID == "" || cwd == "" {
		return event{}, false
	}
	ev := event{
		Session:    p.ConversationID,
		Transcript: p.TranscriptPath,
		Cwd:        cwd,
		Model:      p.ModelName,
		Prompt:     p.LastUserInput,
		StopActive: p.ContinuationActive,
		Error:      p.Error,
	}
	switch p.HookEventName {
	case "SessionStart":
		ev.Event = "SessionStart"
	case "PreInvocation":
		ev.Event = "UserPromptSubmit"
	case "PreToolUse":
		ev.Event = "PreToolUse"
	case "PostToolUse":
		if p.Error != "" {
			ev.Event = "PostToolUseFailure"
		} else {
			ev.Event = "PostToolUse"
		}
	case "Stop":
		ev.Event = "Stop"
	default:
		return event{}, false
	}

	if p.ToolCall != nil {
		ev.ToolID = p.ToolCall.ID
		ev.Tool, ev.Input = translateAgyTool(p.ToolCall.Name, p.ToolCall.Args)
	}
	return ev, true
}

func translateAgyTool(name string, args map[string]any) (string, json.RawMessage) {
	strArg := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := args[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	var mapped map[string]any
	tool := name
	switch name {
	case "read_file", "view_file":
		tool = "Read"
		mapped = map[string]any{"file_path": strArg("Path", "AbsolutePath", "TargetFile", "file_path")}
	case "write_file", "write_to_file":
		tool = "Write"
		mapped = map[string]any{
			"file_path": strArg("Path", "TargetFile", "file_path"),
			"content":   strArg("Content", "CodeContent", "content"),
		}
	case "edit_file", "replace_file_content", "multi_replace_file_content":
		filePath := strArg("Path", "TargetFile", "file_path")
		if edits := agyMultiEdits(args); len(edits) > 0 {
			tool = "MultiEdit"
			mapped = map[string]any{
				"file_path": filePath,
				"edits":     edits,
			}
		} else {
			tool = "Edit"
			mapped = map[string]any{
				"file_path":  filePath,
				"old_string": strArg("Target", "TargetContent", "old_string"),
				"new_string": strArg("Replacement", "ReplacementContent", "new_string"),
			}
		}
	case "run_command":
		tool = "Bash"
		mapped = map[string]any{"command": strArg("CommandLine", "command")}
	case "grep_search":
		tool = "Grep"
		mapped = map[string]any{
			"pattern": strArg("Query", "pattern"),
			"path":    strArg("SearchPath", "path"),
		}
	default:
		mapped = args
	}
	b, _ := json.Marshal(mapped)
	return tool, b
}

func agyMultiEdits(args map[string]any) []map[string]any {
	var raw []any
	if v, ok := args["Edits"].([]any); ok {
		raw = v
	} else if v, ok := args["ReplacementChunks"].([]any); ok {
		raw = v
	}
	if len(raw) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		oldStr, _ := m["Target"].(string)
		if oldStr == "" {
			oldStr, _ = m["TargetContent"].(string)
		}
		newStr, _ := m["Replacement"].(string)
		if _, has := m["Replacement"]; !has {
			newStr, _ = m["ReplacementContent"].(string)
		}
		if oldStr == "" {
			continue
		}
		out = append(out, map[string]any{
			"old_string": oldStr,
			"new_string": newStr,
		})
	}
	return out
}

func writeAgyDefault(out io.Writer, hookEvent string) {
	if hookEvent == "PreToolUse" {
		_, _ = out.Write([]byte(`{"decision":"allow"}` + "\n"))
		return
	}
	_, _ = out.Write([]byte("{}\n"))
}

func agyHaltExists() bool {
	path := strings.TrimSpace(os.Getenv("CUB_MINI_HALT_FILE"))
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return false
		}
		path = filepath.Join(home, ".confighub", "halt")
	}
	_, err := os.Stat(path)
	return err == nil
}

func agyPromptAlreadyRecorded(cwd, sessionID, prompt string) bool {
	if strings.TrimSpace(prompt) == "" {
		return true
	}
	s := session0(Project(cwd), sessionID)
	want := clip(s.clean(prompt))
	entries := s.entries()
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].What == "prompt" {
			return entries[i].Text == want
		}
	}
	return false
}

func writeAgyResponse(out io.Writer, hookEvent string, raw []byte) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		writeAgyDefault(out, hookEvent)
		return
	}
	var reply struct {
		SystemMessage      string `json:"systemMessage"`
		Decision           string `json:"decision"`
		Reason             string `json:"reason"`
		HookSpecificOutput struct {
			HookEventName            string `json:"hookEventName"`
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
			AdditionalContext        string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		writeAgyDefault(out, hookEvent)
		return
	}

	switch hookEvent {
	case "PreToolUse":
		dec := reply.HookSpecificOutput.PermissionDecision
		reason := reply.HookSpecificOutput.PermissionDecisionReason
		if dec == "" {
			dec = "allow"
		}
		resp := map[string]any{"decision": dec}
		if reason != "" {
			resp["reason"] = reason
		}
		_ = json.NewEncoder(out).Encode(resp)
	case "SessionStart", "PreInvocation":
		var parts []string
		if s := strings.TrimSpace(reply.HookSpecificOutput.AdditionalContext); s != "" {
			parts = append(parts, s)
		}
		if s := strings.TrimSpace(reply.SystemMessage); s != "" {
			parts = append(parts, s)
		}
		if len(parts) == 0 {
			_, _ = out.Write([]byte("{}\n"))
			return
		}
		_ = json.NewEncoder(out).Encode(map[string]any{
			"injectSteps": []map[string]any{
				{"systemMessage": map[string]string{"systemMessage": strings.Join(parts, "\n\n")}},
			},
		})
	default:
		// PostToolUse / Stop: never overwrite tool results or block loop exit.
		_, _ = out.Write([]byte("{}\n"))
	}
}
