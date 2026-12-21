package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// An MCP tool can move money or change a database, with no file or shell command
// to show for it. Each call is kept as a command: the server, the tool and its
// arguments. As with a shell command, its output is never kept.

const mcpTarget = "MCP server "

var (
	nameWord = regexp.MustCompile(`[A-Z]?[a-z0-9]+|[A-Z]+`)
	// Whether a tool only reads is told from its name, the only thing a hook is
	// given. A name that does not clearly read counts as a change, query among
	// them, since SQL can write: wrongly saying a tool read is the worse mistake.
	readingVerb = map[string]bool{"list": true, "get": true, "read": true, "search": true, "find": true, "describe": true,
		"fetch": true, "show": true, "count": true, "browse": true, "view": true, "retrieve": true, "lookup": true}
	changingWord = map[string]bool{"create": true, "update": true, "delete": true, "set": true, "add": true, "remove": true}
)

// mcpTool splits Claude Code's name for an MCP tool, mcp__server__tool.
func mcpTool(name string) (server, tool string, ok bool) {
	rest, found := strings.CutPrefix(name, "mcp__")
	if !found {
		return "", "", false
	}
	i := strings.LastIndex(rest, "__")
	if i <= 0 || i+2 == len(rest) {
		return "", "", false
	}
	return rest[:i], rest[i+2:], true
}

func mcpChanges(tool string) bool {
	words := nameWord.FindAllString(tool, -1)
	if len(words) == 0 || !readingVerb[strings.ToLower(words[0])] {
		return true
	}
	for _, w := range words[1:] {
		if changingWord[strings.ToLower(w)] {
			return true
		}
	}
	return false
}

// mcpArguments writes a call's arguments as name=value, in a steady order, with
// the value of anything named as a credential left out.
func mcpArguments(input json.RawMessage) string {
	var args map[string]any
	if json.Unmarshal(input, &args) != nil {
		return ""
	}
	names := make([]string, 0, len(args))
	for n := range args {
		names = append(names, n)
	}
	sort.Strings(names)
	var parts []string
	for _, n := range names {
		value := credential
		if !Secret(n) {
			switch v := args[n].(type) {
			case string:
				value = v
				if strings.ContainsAny(v, " \t\n") {
					value = fmt.Sprintf("%q", v)
				}
			default:
				b, _ := json.Marshal(v)
				value = string(b)
			}
		}
		parts = append(parts, n+"="+clipLine(value, 120))
	}
	return strings.Join(parts, " ")
}

func (s session) mcpCall(e event, server, tool, agent string, now time.Time, out io.Writer) error {
	level := checksLevel(s.project)
	if level == checksOff {
		return nil
	}
	line, changes, failed := s.mcpLine(tool, e.Input), mcpChanges(tool), e.Event == "PostToolUseFailure" || mcpErrorResult(e.Response)
	err := s.add(Entry{At: now, What: "command", Agent: agent, Command: &Command{
		Tool:    "mcp",
		Command: line,
		Target:  mcpTarget + server,
		Changes: changes,
		Failed:  failed,
		Same:    mcpSame(server, tool, e.Input),
	}})
	if err != nil {
		return err
	}
	reply := map[string]any{}
	// At "ask" the person has just been shown the call.
	if level >= checksWarn && level < checksAsk && changes && !failed {
		CountFlow("P11")
		reply["systemMessage"] = fmt.Sprintf("ConfigHub plugin: an agent called %s, through MCP server %s.", clipLine(line, 200), server)
	}
	// What earlier sessions changed through this server, once a session: a tool
	// that lists charges does not say that one was refunded yesterday.
	if givingHistory() {
		if calls := earlierToolCalls(s.project, filepath.Base(s.dir), server, ""); len(calls) > 0 {
			told, err := s.toldOf("mcp-server:"+server, now)
			if err != nil {
				return err
			}
			if !told {
				reply["hookSpecificOutput"] = map[string]string{"hookEventName": e.Event,
					"additionalContext": fmt.Sprintf("Earlier sessions here changed things through MCP server %s, as the ConfigHub plugin's record shows:\n%s", server, describeCalls(calls))}
			}
		}
	}
	// The first call through a server this project has not used before: one
	// line for the person, as a tip is, at the default level, where nothing
	// else is said of it.
	if _, said := reply["systemMessage"]; !said && level == checksLog && tipsOn() && !failed && newServer(s.project, server) {
		does := "reads"
		if changes {
			does = "can change something"
		}
		CountFlow("P11")
		reply["systemMessage"] = fmt.Sprintf("ConfigHub plugin: %s is a new MCP server here, and %s %s, by its name. Its calls are recorded; /confighub:checks sets whether you are asked before one that changes something. CUB_MINI_TIPS=0 turns these lines off.", server, tool, does)
	}
	if len(reply) == 0 {
		return nil
	}
	return json.NewEncoder(out).Encode(reply)
}

// Some clients return the MCP CallToolResult even when the tool reports an
// error. Read only its status; never keep the returned content as a command.
func mcpErrorResult(response json.RawMessage) bool {
	var result struct {
		IsError bool `json:"isError"`
	}
	return json.Unmarshal(response, &result) == nil && result.IsError
}

func mcpServersPath(project string) string {
	return filepath.Join(Dir(), key(project), "mcp-servers.json")
}

// newServer says whether a project's sessions have not called through this
// MCP server before, and notes that they now have.
func newServer(project, server string) bool {
	seen := map[string]bool{}
	if b, err := os.ReadFile(mcpServersPath(project)); err == nil {
		_ = json.Unmarshal(b, &seen)
	}
	if seen[server] {
		return false
	}
	seen[server] = true
	if b, err := json.Marshal(seen); err == nil {
		_ = os.MkdirAll(filepath.Dir(mcpServersPath(project)), 0o700)
		_ = os.WriteFile(mcpServersPath(project), b, 0o600)
	}
	return true
}

var emailAddress = regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.-]*\w`)

// withoutCustomers keeps a tool's output out of the record by another way: an
// agent's closing message often repeats what an MCP tool answered, and an email
// address there is most likely a customer's.
func (s session) withoutCustomers(said string) string {
	for _, e := range s.entries() {
		if e.What == "command" && e.Command != nil && e.Command.Tool == "mcp" {
			return emailAddress.ReplaceAllString(said, "(email address)")
		}
	}
	return said
}
