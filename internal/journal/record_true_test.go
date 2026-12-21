package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Text a heredoc writes runs nothing, whatever commands it mentions: a
// runbook or a README is not a cluster change.
func TestHeredocTextIsNotRun(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "Makefile"), []byte("deploy:\n\tkubectl apply -f k8s/\n"), 0o644)
	line := "cat > RUNBOOK.md <<'EOF'\nIf checkout is down: kubectl -n shop scale deploy/checkout --replicas=2\nThen make deploy.\nEOF\ncat <<-END >> README.md\n\tRun make deploy to ship.\n\tEND\ngit status"
	if got := Commands(line); len(got) != 0 {
		t.Errorf("commands from heredoc text: %+v", got)
	}
	if got := MakeCommands(line, root, root); len(got) != 0 {
		t.Errorf("make from heredoc text: %+v", got)
	}
	// After the heredoc ends, commands are read again.
	if got := Commands("cat > notes <<EOF\nkubectl delete ns shop\nEOF\nkubectl -n shop get pods"); len(got) != 1 || got[0].Command != "kubectl -n shop get pods" {
		t.Errorf("after the heredoc: %+v", got)
	}
}

// make and a script count only when they are the command, not when named.
func TestOnlyRunMakeAndScriptsCount(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "Makefile"), []byte("deploy:\n\tkubectl apply -f k8s/\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(root, "scripts"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "scripts", "hotfix.sh"), []byte("#!/bin/sh\nkubectl -n shop scale deploy/api --replicas=5\n"), 0o755)
	for line, want := range map[string]int{
		`echo "run make deploy when ready"`:       0,
		`git commit -m "make deploy works again"`: 0,
		"make deploy":             1,
		"make -C . deploy DRY=1":  1,
		"cat ./scripts/hotfix.sh": 0,
		"./scripts/hotfix.sh":     1,
		"bash scripts/hotfix.sh":  1,
	} {
		got := len(MakeCommands(line, root, root)) + len(ScriptCommands(line, root, root))
		if got != want {
			t.Errorf("%s: %d commands, want %d", line, got, want)
		}
	}
}

func TestSetResourcesValues(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	cs := Commands("kubectl -n shop set resources deploy/api -c api --limits=memory=512Mi,cpu=500m --requests=memory=256Mi")
	var got []string
	for _, v := range cs[0].Values {
		got = append(got, v.Path+"="+v.New)
	}
	want := "Deployment/api/spec.template.spec.containers[api].resources.limits.memory=512Mi"
	if !strings.Contains(strings.Join(got, " "), want) || len(got) != 3 {
		t.Errorf("got %v", got)
	}
}

// A failed line with several commands marks none of them as failed, since
// which failed is not known; a failed command's values are not shown as set;
// why does not list a command that set another value of the same object; and
// a long request is shown whole.
func TestFailuresAndWhyAreTrue(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "f1", proj
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	long := "It is three in the morning and checkout is down; " + strings.Repeat("we tried several things and none worked; ", 8) + "so scale it to 4, but only until morning traffic settles."
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": long})
	send(map[string]any{"hook_event_name": "PostToolUseFailure", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl -n shop scale deploy/checkout --replicas=4; kubectl -n shop rollout status deploy/nope"}})
	send(map[string]any{"hook_event_name": "PostToolUseFailure", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl -n shop scale deploy/checkout --current-replicas=9 --replicas=7"}})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl -n shop set env deploy/checkout CACHE_MB=32"}})
	var out bytes.Buffer
	_ = Changes([]string{"--dir", proj}, &out)
	got := out.String()
	if !strings.Contains(got, "--replicas=4 (namespace shop), in a line that failed") || strings.Contains(got, "--replicas=4 (namespace shop), failed") {
		t.Errorf("the line's failure:\n%s", got)
	}
	if strings.Contains(got, "set to 7") {
		t.Errorf("a failed command's value is shown as set:\n%s", got)
	}
	out.Reset()
	_ = Changes([]string{"--dir", proj, "--why", "replicas"}, &out)
	why := out.String()
	if !strings.Contains(why, "until morning traffic settles") {
		t.Errorf("the request is cut:\n%s", why)
	}
	if strings.Contains(why, "set env") || strings.Contains(why, "set to 7") {
		t.Errorf("why lists what did not set the value:\n%s", why)
	}
}
