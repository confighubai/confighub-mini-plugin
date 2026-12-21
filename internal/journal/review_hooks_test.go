package journal

import (
	"strings"
	"testing"
)

// The hooks another tool writes into an agent's settings are one line for each
// program they run, not one for each command, matcher, timeout and type.
func TestCollapseHooks(t *testing.T) {
	wrap := func(sub string) string {
		return `sh -c 'if ! command -v entire >/dev/null 2>&1; then exit 0; fi; exec entire hooks claude-code ` + sub + `'`
	}
	after := map[string]string{
		"model":                                  "opus",
		"hooks.PostToolUse[0].matcher":           "Agent",
		"hooks.PostToolUse[0].hooks[0].command":  wrap("post-task"),
		"hooks.PostToolUse[0].hooks[0].timeout":  "120",
		"hooks.PostToolUse[0].hooks[0].type":     "command",
		"hooks.PostToolUse[1].matcher":           "Skill",
		"hooks.PostToolUse[1].hooks[0].command":  wrap("post-task"),
		"hooks.Stop[0].hooks[0].command":         wrap("stop"),
		"hooks.SessionStart[0].hooks[0].command": `"${CLAUDE_PLUGIN_ROOT}/bin/confighub" mini hook || true`,
	}
	before := map[string]string{"model": "sonnet"}
	var values []reviewedValue
	for _, v := range Compare(before, after) {
		values = append(values, reviewedValue{Value: v})
	}
	got := collapseHooks(values, before, after)
	lines := map[string]string{}
	for _, v := range got {
		lines[v.Path] = v.Old + " → " + v.New
	}
	if len(got) != 3 {
		t.Fatalf("want model and two programs, got %v", lines)
	}
	if lines["model"] != "sonnet → opus" {
		t.Errorf("other values kept: %v", lines)
	}
	if l := lines["hooks running entire"]; l != " → 3 hooks on PostToolUse (Agent, Skill), Stop" {
		t.Errorf("entire: %q", l)
	}
	if l := lines["hooks running confighub"]; !strings.HasSuffix(l, "1 hook on SessionStart") {
		t.Errorf("confighub: %q", l)
	}
	for _, v := range got {
		if strings.HasPrefix(v.Path, "hooks running") && v.why != nil {
			t.Errorf("a hook nobody recorded was given a reason")
		}
	}
}
