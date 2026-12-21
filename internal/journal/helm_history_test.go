package journal

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// A value set with helm upgrade --set is given to the next agent when it reads
// the release back with helm get values, helm status or helm history, with the
// request it was set for.
func TestHelmReleaseHistory(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	send := func(id string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send("sale", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Friday's flash sale: scale the shop release to 4 replicas."})
	send("sale", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "helm upgrade shop charts/shop -n shop --set replicaCount=4"}})
	for _, look := range []string{"helm get values shop -n shop", "helm status shop -n shop", "helm history shop"} {
		given := send("next-"+strings.Fields(look)[1], map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": look}})
		if !strings.Contains(given, "Release/shop") || !strings.Contains(given, "replicaCount=4") || !strings.Contains(given, "flash sale") {
			t.Errorf("%s: the next agent is not given the release's history: %s", look, given)
		}
	}
	// Another release is not this one's history.
	if given := send("other", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "helm get values billing"}}); given != "" {
		t.Errorf("another release was given this one's history: %s", given)
	}
}

func TestHelmRelease(t *testing.T) {
	for _, c := range []struct{ cmd, want string }{
		{"helm get values shop -n shop", "shop"},
		{"helm get all shop", "shop"},
		{"helm status shop --namespace shop", "shop"},
		{"helm history shop", "shop"},
		{"helm get values", ""},
		{"helm list -A", ""},
	} {
		if got := helmRelease(c.cmd, "get", "status", "history"); got != c.want {
			t.Errorf("helmRelease(%q) = %q, want %q", c.cmd, got, c.want)
		}
	}
	if got := helmRelease("helm upgrade shop charts/shop --set a=1", "install", "upgrade"); got != "shop" {
		t.Errorf("upgrade: %q", got)
	}
}
