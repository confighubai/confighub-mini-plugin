package hub

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

func TestFileSyncIsOffUnlessChosen(t *testing.T) {
	t.Setenv("CUB_MINI_FILE_SYNC", "")
	t.Setenv("CUB_CONFIG", t.TempDir())
	project := t.TempDir()
	os.WriteFile(filepath.Join(project, ".env"), []byte("LIMIT=60\n"), 0600)
	os.WriteFile(filepath.Join(project, ".confighub-app"), []byte("api\n"), 0600)
	var out bytes.Buffer
	raw, _ := json.Marshal(syncEvent{Event: "PostToolUse", Session: "sync-off", Cwd: project})
	agentHook(t.TempDir(), bytes.NewReader(raw), &out, false)
	if strings.Contains(out.String(), "hub sync") {
		t.Fatal("default recording tried a hub change")
	}
}

func TestNativeHookUsesOnlyTheProposerAndNotifiesOnce(t *testing.T) {
	pkg := os.Getenv("PRD_LIVE_PACKAGE")
	if pkg == "" {
		t.Skip("set PRD_LIVE_PACKAGE for native file hook check")
	}
	home, _ := os.UserHomeDir()
	work, err := os.MkdirTemp(home, ".confighub-prd-hook-*")
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(work, "cfg")
	cub := filepath.Join(pkg, "bin/cub")
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("CUB_MINI_FILE_SYNC", "1")
	t.Setenv("PATH", filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	command := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", cfg)
	if b, e := command.CombinedOutput(); e != nil {
		t.Fatalf("plugin: %v %s", e, b)
	}
	run := func(args ...string) []byte {
		t.Helper()
		b, e := exec.Command(cub, args...).CombinedOutput()
		if e != nil {
			t.Fatalf("cub %v: %v %s", args, e, b)
		}
		return b
	}
	t.Cleanup(func() {
		os.Setenv("CUB_CONFIG", cfg)
		os.Setenv("CUB_CONTEXT", "")
		if b, e := exec.Command(cub, "mini", "uninstall", "--name", "hook", "--delete-data").CombinedOutput(); e != nil {
			t.Errorf("retained %s: %v %s", work, e, b)
		} else {
			os.RemoveAll(work)
		}
	})
	run("mini", "install", "--name", "hook", "--use")
	var context map[string]any
	json.Unmarshal(run("context", "get", "-o", "json"), &context)
	ownerContext := context["name"].(string)
	os.Setenv("CUB_CONTEXT", ownerContext)
	owner := cubclient.Client{Cub: cub, Config: cfg, Context: ownerContext}
	folder := filepath.Join(work, "api")
	os.Mkdir(folder, 0700)
	os.WriteFile(filepath.Join(folder, ".env"), []byte("PORT=8080\nLIMIT=60\n"), 0600)
	os.WriteFile(filepath.Join(folder, ".env.production"), []byte("PORT=8080\nLIMIT=120\n"), 0600)
	run("mini", "adopt", folder, "--name", "api")
	if err = promote.PrepareFileProposals(owner, "api"); err != nil {
		t.Fatal(err)
	}
	// Owner is refused by the hook identity check, even with a valid sign-in.
	if err = proposerIdentity(owner); err == nil {
		t.Fatal("file hook would use the owner key")
	}
	run("mini", "require-approval", "api", "--variant", "live", "--agent", "hook-agent", "--dir", folder)
	grants, _, err := promote.AgentGrants(owner, "api", "live", "serviceaccount:hook-agent")
	if err != nil {
		t.Fatal(err)
	}
	for _, grant := range grants {
		if _, err = owner.Run(grant...); err != nil {
			t.Fatal(err)
		}
	}
	if err := approvalAgent(pkg, cub, []string{"api", "--variant", "live"}, "hook-agent", appFolder{dir: folder}); err != nil {
		t.Fatal(err)
	}
	os.Setenv("CUB_CONFIG", cfg+"-agent-hook-agent")
	os.Setenv("CUB_CONTEXT", "hook-agent")
	agent := cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: "hook-agent"}
	if err = proposerIdentity(agent); err != nil {
		t.Fatalf("server did not identify the actual proposer: %v", err)
	}
	send := func(event map[string]any) string {
		t.Helper()
		event["session_id"] = "native-hook"
		event["cwd"] = folder
		b, _ := json.Marshal(event)
		var out bytes.Buffer
		agentHook(pkg, bytes.NewReader(b), &out, false)
		return out.String()
	}
	send(map[string]any{"hook_event_name": "SessionStart"})
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Raise the production limit for batch traffic"})
	before := "PORT=8080\nLIMIT=120\n"
	after := "PORT=8080\nLIMIT=240\n"
	send(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": filepath.Join(folder, ".env.production"), "content": after}})
	os.WriteFile(filepath.Join(folder, ".env.production"), []byte(after), 0600)
	_ = before
	notice := send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": filepath.Join(folder, ".env.production"), "content": after}, "tool_response": map[string]any{"success": true}})
	if !strings.Contains(notice, `"systemMessage":"ConfigHub: LIMIT=240 for production waits in the hub for your approval; the hub's production copy keeps LIMIT=120 until then.`) {
		t.Fatalf("missing action notice: %s", notice)
	}
	// The agent is told what the person is shown, not left to guess it.
	if !strings.Contains(notice, `"additionalContext":"ConfigHub showed the person this line, word for word; \"your\" in it is the person's: ConfigHub: LIMIT=240 for production waits in the hub for your approval; the hub's production copy keeps LIMIT=120 until then.`) || !strings.Contains(notice, `"hookEventName":"PostToolUse"`) {
		t.Fatalf("the agent was not told what the person was: %s", notice)
	}
	b, err := owner.Run("unit", "data", "app", "--space", "api-live")
	if err != nil || !strings.Contains(string(b), "LIMIT=120") {
		t.Fatal("file edit changed production before approval")
	}
	orders, err := owner.Run("changeorder", "list", "--space", "api-file-proposals", "-o", "json")
	if err != nil || !strings.Contains(string(orders), "Raise the production limit for batch traffic") {
		t.Fatal("native proposal lost the request reason")
	}
	duplicate := send(map[string]any{"hook_event_name": "Stop"})
	if strings.Contains(duplicate, "for production waits") {
		t.Fatal("the same edit notified twice")
	}
	// A hook runs outside the client's sandbox. Proposer-writable auth metadata
	// must never make it renew an owner session into an agent-readable cache.
	forged := map[string]any{}
	encoded, _ := json.Marshal(context)
	_ = json.Unmarshal(encoded, &forged)
	forged["name"] = "hook-agent"
	metadata := forged["metadata"].(map[string]any)
	metadata["privateKey"] = filepath.Join(cfg, "keys", "confighub-admin.jwk")
	metadata["tokenFile"] = "attack.json"
	configData, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Config", "currentContext": "hook-agent", "contexts": []any{forged}})
	if err := os.WriteFile(filepath.Join(agent.Config, "config.yaml"), configData, 0600); err != nil {
		t.Fatal(err)
	}
	// This is an expired non-credential JWT shape, never a real access token.
	fake := []byte(`{"accessToken":"e30.eyJleHAiOjF9.eA"}`)
	cache := filepath.Join(agent.Config, "tokens", "attack.json")
	if err := os.WriteFile(cache, fake, 0600); err != nil {
		t.Fatal(err)
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Read the pending change; do not approve or deploy"})
	actual, err := os.ReadFile(cache)
	if err != nil || !bytes.Equal(actual, fake) {
		t.Fatal("a hook authenticated through proposer-writable metadata and changed the agent's credential cache")
	}
}
