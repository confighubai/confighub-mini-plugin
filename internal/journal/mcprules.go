package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// A rule for a whole MCP server lets every tool on it run without a question,
// the one that lists charges and the one that refunds them alike. Few connectors
// offer anything finer, so the review offers it for any of them: the tools that
// read and were used stay allowed, and anything else asks again.

// In auto mode Claude Code's own check decides, and a rule taken away did not stop
// a call. A hook's question does.
const mcpModeNote = "    These hold in the default permission mode. In auto mode, to be asked first: /confighub:checks ask"

func isMCPRule(rule string) bool { return strings.HasPrefix(rule, "mcp__") }

// mcpRuleCovers follows Claude Code's forms: mcp__server, mcp__server__* and
// mcp__server__tool.
func mcpRuleCovers(rule, tool string) bool {
	if rule == tool {
		return true
	}
	if prefix, ok := strings.CutSuffix(rule, "*"); ok {
		return strings.HasPrefix(tool, prefix)
	}
	return !strings.Contains(strings.TrimPrefix(rule, "mcp__"), "__") && strings.HasPrefix(tool, rule+"__")
}

func mcpRuleIsWide(rule string) bool {
	return strings.HasSuffix(rule, "*") || !strings.Contains(strings.TrimPrefix(rule, "mcp__"), "__")
}

// mcpToolsIn adds the MCP tools a session file's line used, each call once.
func (u *sessionUse) mcpToolsIn(line []byte, seen map[string]bool) {
	var d struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &d) != nil {
		return
	}
	var blocks []struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if json.Unmarshal(d.Message.Content, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		if b.Type == "tool_use" && isMCPRule(b.Name) && !seen[b.ID] {
			seen[b.ID] = true
			u.tools = append(u.tools, b.Name)
		}
	}
}

func matchMCPRules(uses []ruleUse, tools []string) {
	for i := range uses {
		if !isMCPRule(uses[i].rule.Text) {
			continue
		}
		for _, t := range tools {
			if mcpRuleCovers(uses[i].rule.Text, t) {
				uses[i].matched = append(uses[i].matched, t)
			}
		}
	}
}

// mcpNarrower gives the tools a wide rule should still allow, those seen used
// that read, and those it should not.
func mcpNarrower(matched []string) (keep, ask []string) {
	seen := map[string]bool{}
	for _, t := range matched {
		if seen[t] {
			continue
		}
		seen[t] = true
		if _, tool, ok := mcpTool(t); ok && !mcpChanges(tool) {
			keep = append(keep, t)
		} else {
			ask = append(ask, t)
		}
	}
	sort.Strings(keep)
	sort.Strings(ask)
	return keep, ask
}

func printMCPRules(uses []ruleUse, w io.Writer) {
	shown := 0
	for _, u := range uses {
		if !isMCPRule(u.rule.Text) {
			continue
		}
		if shown == 0 {
			fmt.Fprintln(w, "\n  MCP rules")
		}
		if shown++; shown > 5 {
			continue
		}
		if len(u.matched) == 0 {
			fmt.Fprintf(w, "    %s   not used\n", ruleText(u.rule.Text))
			continue
		}
		count := map[string]int{}
		for _, t := range u.matched {
			count[t]++
		}
		keep, ask := mcpNarrower(u.matched)
		var parts []string
		for _, t := range append(keep, ask...) {
			_, tool, _ := mcpTool(t)
			parts = append(parts, fmt.Sprintf("%s %d", tool, count[t]))
		}
		line := fmt.Sprintf("    %s   used: %s", ruleText(u.rule.Text), clipLine(strings.Join(parts, ", "), 70))
		if len(ask) > 0 && mcpRuleIsWide(u.rule.Text) {
			line += fmt.Sprintf("; %d may change something", len(ask))
		}
		fmt.Fprintln(w, line)
	}
	if shown > 5 {
		fmt.Fprintf(w, "    and %d more\n", shown-5)
	}
	if shown > 0 {
		fmt.Fprintln(w, mcpModeNote)
	}
}
