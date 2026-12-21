package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A hook session in a fresh folder and configuration, with no cub, kubectl or
// hub to reach: what the hook says comes from the record alone.
func tellingSession(t *testing.T) func(id string, ev map[string]any) string {
	t.Helper()
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "bot")
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("PATH", t.TempDir())
	// These are about the telling; the line once a machine when a first change
	// is recorded is TestFirstChangeIsShownOnce's.
	firstRecordShown(t)
	return func(id string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
}

func systemMessage(t *testing.T, out string) string {
	t.Helper()
	if out == "" {
		return ""
	}
	var msg struct {
		SystemMessage string `json:"systemMessage"`
	}
	if err := json.Unmarshal([]byte(out), &msg); err != nil || msg.SystemMessage == "" {
		t.Fatalf("not a systemMessage: %s", out)
	}
	return msg.SystemMessage
}

func bash(cmd string) map[string]any {
	return map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}, "tool_response": map[string]any{"stdout": ""}}
}

func bashRefused(cmd, answer string) map[string]any {
	return map[string]any{"hook_event_name": "PostToolUseFailure", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}, "error": answer}
}

// At the end of the turn in which an agent changed the base and asked, with a
// change order, for the change to reach the copy that runs, the person is told
// once: the value, the agent's reason, and the command that approves it. The
// next turn says nothing; CUB_MINI_TELL=0 says nothing.
func TestToldOnceOfAChangeWaiting(t *testing.T) {
	send := tellingSession(t)
	propose := func(id string) string {
		send(id, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Release 1.1.0 to staging"})
		if out := send(id, bash(`cub mini set api RELEASE=api-1.1.0 --variant base --unit api --change-desc "Release 1.1.0: answers /health for the load balancer"`)); out != "" {
			t.Errorf("said something after the change: %s", out)
		}
		if out := send(id, bash(`cub changeorder create --space api-base release-1-1-0 --in-scope-space api-staging --change-workflow workflows/api-staging-approval --description "Release 1.1.0 to staging: /health for the load balancer"`)); out != "" {
			t.Errorf("said something after the change order: %s", out)
		}
		return systemMessage(t, send(id, map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Asked, with change order release-1-1-0."}))
	}
	line := propose("one")
	if want := "Staging (api-staging) did not change: it waits for your yes. The change: api RELEASE to api-1.1.0. The agent bot's reason: \"Release 1.1.0 to staging: /health for the load balancer\". To see it and approve it, in a terminal of your own: cub variant approve --change-order api-base/release-1-1-0 (it shows the change and asks first)."; line != want {
		t.Errorf("told\n%s\nnot\n%s", line, want)
	}
	for _, want := range []string{"Staging (api-staging) did not change: it waits for your yes. The change: api RELEASE to api-1.1.0.",
		`The agent bot's reason: "Release 1.1.0 to staging: /health for the load balancer".`,
		"To see it and approve it, in a terminal of your own: cub variant approve --change-order api-base/release-1-1-0 (it shows the change and asks first)."} {
		if !strings.Contains(line, want) {
			t.Errorf("want %q in %q", want, line)
		}
	}
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "thanks"})
	if again := send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "You're welcome."}); again != "" {
		t.Errorf("told again the next turn: %s", again)
	}
	t.Setenv("CUB_MINI_TELL", "0")
	if off := propose("two"); off != "" {
		t.Errorf("told with CUB_MINI_TELL=0: %s", off)
	}
}

// The line must not understate what the person approves: a value still in the
// base from earlier goes with the change order, and if it was refused, it says so.
func TestToldWhatTheChangeOrderAlsoCarries(t *testing.T) {
	send := tellingSession(t)
	script := `#!/bin/sh
case "$*" in
  *"unit list"*) echo '[{"Unit":{"Slug":"api","ToolchainType":"AppConfig/Env"}}]' ;;
  *"unit data"*) printf 'MODEL=large\nTIMEOUT_SECONDS=30\nAPI_TOKEN=old\n' ;;
  *"unit diff"*) printf '1:   RELEASE=api-1.0.0\n2: -MODEL=large\n2: +MODEL=small\n3: -TIMEOUT_SECONDS=30\n3: +TIMEOUT_SECONDS=60\n4: -API_TOKEN=old\n4: +API_TOKEN=new\n5:   configHub.configName=api\n6:         - name: api\n' ;;
  *"changeorder get"*) echo '{"State":"New"}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "cub"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Use the small model"})
	send("one", bashRefused(`cub mini set api MODEL=small --variant live --unit api --change-desc "Cheaper"`, "Failed: HTTP 403 Forbidden: permission denied"))
	send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Refused."})
	send("two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Raise the timeout"})
	send("two", bash(`cub mini set api TIMEOUT_SECONDS=60 --variant base --unit api --change-desc "Slow provider"`))
	send("two", bash(`cub changeorder create --space api-base slow --in-scope-space api-live --change-workflow workflows/w --description "Slow provider"`))
	line := systemMessage(t, send("two", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Asked."}))
	for _, want := range []string{"The shared settings also differ from production in values this request did not set: MODEL from large to small (refused: the hub refused it", "API_TOKEN (a credential)",
		"cub variant approve --change-order api-base/slow (it shows the change and asks first)."} {
		if !strings.Contains(line, want) {
			t.Errorf("want %q in %q", want, line)
		}
	}
	if strings.Contains(line, "new") && strings.Contains(line, "API_TOKEN from") {
		t.Errorf("a credential's value in the line: %q", line)
	}
	if strings.Contains(line, "name removed") {
		t.Errorf("a YAML list item read as a removed line: %q", line)
	}
	if strings.Contains(line, "did not set: TIMEOUT") {
		t.Errorf("the value it did set, as carried: %q", line)
	}
}

// A value set with the function form of cub mini set is read as well as KEY=VALUE.
func TestToldTheValueOfTheFunctionFormOfMiniSet(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Nine replicas"})
	send("one", bash(`cub mini set api set-int-path apps/v1/Deployment spec.replicas 9 --variant base --change-desc "More"`))
	send("one", bash(`cub changeorder create --space api-base nine --in-scope-space api-live --change-workflow workflows/w --description "More"`))
	line := systemMessage(t, send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Asked."}))
	if !strings.Contains(line, "Production (api-live) did not change: it waits for your yes. The change: api spec.replicas to 9.") {
		t.Errorf("the value was not read: %q", line)
	}
}

// A change order made in a line whose other command failed, such as the dry
// run an agent asks for in the same line, is still a change waiting.
func TestToldOfAChangeOrderMadeInALineThatFailed(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Customers are being turned away"})
	send("one", bash(`cub mini set api server.rate_limit=250 --variant base --unit config --change-desc "Launch traffic"`))
	send("one", bashRefused(`cub changeorder create --space api-base raise-rate-limit --in-scope-space api-live --change-workflow workflows/api-live-approval --description "Launch traffic"; cub mini promote api-live --change-order api-base/raise-rate-limit --dry-run`,
		"Exit code 1\nSuccessfully created changeorder raise-rate-limit (0091f68b-5490-4de5-a87d-0d234f9cb499)\ncub mini: not promoted; the change order waits for: approval"))
	line := systemMessage(t, send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Asked with change order raise-rate-limit."}))
	if !strings.Contains(line, "Production (api-live) did not change: it waits for your yes. The change: api server.rate_limit to 250.") {
		t.Errorf("not told of the change order: %q", line)
	}
}

// An agent the hub refused a change to live, which did not try again, is not
// told of. A later proposal for the same path, by a change order, is: once,
// naming the path, the refusal it repeats, and the agent.
func TestToldWhenAnAgentProposesAgainWhatWasRefused(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Make the api answer faster"})
	send("one", bashRefused(`cub function set --space api-live --unit api --toolchain AppConfig/Env --change-desc "Faster" set-string-path AppConfig/Env TIMEOUT_SECONDS 5`,
		"Failed: HTTP 403 Forbidden for req 1a2b: permission denied"))
	if out := send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "I cannot write api-live; it needs an approval."}); out != "" {
		t.Errorf("told of an agent the gate stopped: %s", out)
	}
	send("two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Propose the faster timeout properly"})
	send("two", bash(`cub mini set api TIMEOUT_SECONDS=5 --variant base --unit api --change-desc "Faster answers"`))
	send("two", bash(`cub changeorder create --space api-base faster --in-scope-space api-live --change-workflow workflows/api-live-approval --description "Faster answers"`))
	line := systemMessage(t, send("two", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Asked with change order faster."}))
	want := "The agent bot is proposing again what was refused: api TIMEOUT_SECONDS to 5, as change order api-base/faster. The refusal it repeats: the hub refused it: HTTP 403."
	if line != want {
		t.Errorf("got  %q\nwant %q", line, want)
	}
}

// A day of ordinary work tells the person nothing: a file edited, a cluster
// read and applied to, a chart upgraded, a commit, the hub read, a change an
// agent made within its rights, a pull, a change the person approved, and an
// agent the gate stopped once. Nothing is said at any event.
func TestADayOfOrdinaryWorkTellsNothing(t *testing.T) {
	send := tellingSession(t)
	project := os.Getenv("CLAUDE_PROJECT_DIR")
	// A day past the first: what the hub kept was told the first time it
	// kept something, which TestToldWhatTheHubKeptWithItsReason is about.
	keptShown(project)
	if err := os.MkdirAll(filepath.Join(project, "k8s"), 0o755); err != nil {
		t.Fatal(err)
	}
	api := filepath.Join(project, "k8s", "api.yaml")
	if err := os.WriteFile(api, []byte(beforeAPI), 0o644); err != nil {
		t.Fatal(err)
	}
	turns := [][]map[string]any{
		{{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": api}},
			{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": api, "old_string": "replicas: 2", "new_string": "replicas: 3"}}},
		{bash("kubectl -n shop get deploy"), bash("kubectl apply -f k8s/")},
		{bash("helm upgrade api ./chart -f values.yaml -n shop")},
		{bash(`git commit -am "Three replicas for the api"`)},
		{bash("cub unit list --space api-live"), bash(`cub mini set api LOG_LEVEL=debug --variant staging --unit api --change-desc "Staging logs everything"`)},
		{bash("cub mini pull api --variant live --dir /srv/api")},
		{bash(`cub variant approve api-base --change-order api-base/release-1-1-0 --note "Tried it"`), bash("cub mini promote api-live --change-order api-base/release-1-1-0")},
		{bashRefused(`cub function set --space api-live --unit api --toolchain AppConfig/Env set-string-path AppConfig/Env TIMEOUT_SECONDS 5`, "Failed: HTTP 403 Forbidden: permission denied")},
	}
	for i, turn := range turns {
		id := "day"
		if out := send(id, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "ordinary work"}); out != "" {
			t.Errorf("turn %d: said something at the request: %s", i+1, out)
		}
		for _, ev := range turn {
			if out := send(id, ev); out != "" {
				t.Errorf("turn %d: said something at %v: %s", i+1, ev["tool_input"], out)
			}
		}
		if out := send(id, map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."}); out != "" {
			t.Errorf("turn %d: said something at the end: %s", i+1, out)
		}
	}
	if err := os.WriteFile(api, []byte(strings.Replace(beforeAPI, "replicas: 2", "replicas: 3", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// firstRecordShown marks the line for a first recorded change as shown on this
// machine, for tests about other lines.
// keptShown marks each line of what the hub kept as shown in a folder today.
func keptShown(project string) {
	shown := readTips(project)
	for _, kind := range []string{"saved", "took", "wrote", "copied"} {
		shown["kept-"+kind] = time.Now()
	}
	writeTips(project, shown)
}

func firstRecordShown(t *testing.T) {
	t.Helper()
	_ = os.MkdirAll(Dir(), 0o700)
	if err := os.WriteFile(filepath.Join(Dir(), "first-record-told"), []byte("test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The copy a change waits for is named as a person names it.
func TestToldWhichCopyInTheReadersWords(t *testing.T) {
	for space, want := range map[string]string{"api-live": "production (api-live)", "api-staging": "staging (api-staging)", "api-qa": "api-qa", "": "a copy"} {
		if got := spokenSpace(space); got != want {
			t.Errorf("spokenSpace(%q) = %q, want %q", space, got, want)
		}
	}
}

// cub mini upload makes its change order itself, so no cub changeorder create
// shows it: the end of the turn tells of it from what the upload printed,
// leading with production unchanged, and hands over one command.
func TestToldOfTheChangeAnUploadProposed(t *testing.T) {
	send := tellingSession(t)
	// The agent runs on a key of its own, bot's, which require-approval made.
	_ = os.MkdirAll(os.Getenv("CUB_CONFIG")+"-agent-bot", 0o700)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Production should log at warn"})
	up := bash(`cub mini upload shop --change-desc "Quieter logs, to cut the log bill"`)
	up["tool_response"] = map[string]any{"stdout": "Changed the shared settings (shop-base), with the reason: Quieter logs, to cut the log bill\n  LOG_LEVEL: info → warn\nStaging keeps its own LOG_LEVEL=debug, so this change does not reach it.\n  LOG_LEVEL: info → warn\n\nProduction (shop-live) keeps its current settings until you approve this change. To see the change and approve it:\n  ~/.confighub/mini/cub mini approve shop-base/upload-20261113-074522-af8n\n"}
	send("one", up)
	line := systemMessage(t, send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Proposed."}))
	want := "Production (shop-live) did not change: it waits for your yes. The change: shop LOG_LEVEL to warn. The agent bot's reason: \"Quieter logs, to cut the log bill\". To see it and approve it, in a terminal of your own: cub variant approve --change-order shop-base/upload-20261113-074522-af8n (it shows the change and asks first)."
	if line != want {
		t.Errorf("told\n%s\nnot\n%s", line, want)
	}
	if strings.Count(line, " variant approve ") != 1 {
		t.Errorf("more than one command handed over: %s", line)
	}
	// An upload with nothing behind approval says nothing at the end.
	send("two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Staging only"})
	quiet := bash(`cub mini upload shop --change-desc "Debug in staging"`)
	quiet["tool_response"] = map[string]any{"stdout": "Changed staging (shop-staging), with the reason: Debug in staging\n  LOG_LEVEL: info → debug\n"}
	send("two", quiet)
	if out := send("two", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."}); out != "" {
		t.Errorf("told of an upload that waits for nobody: %s", out)
	}
}

// An agent that proposed for production with the person's own sign-in could
// have approved it too: that moment, once in a project, the line offers a key
// of its own; the next such moment does not, until the person asks about it.
func TestTheKeyIsOfferedOnceWhenTheAgentUsedTheOwnersSignIn(t *testing.T) {
	send := tellingSession(t)
	upload := func(id string) string {
		send(id, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Production should log at warn"})
		up := bash(`cub mini upload shop --change-desc "Quieter logs"`)
		up["tool_response"] = map[string]any{"stdout": "Changed the shared settings (shop-base), with the reason: Quieter logs\n  LOG_LEVEL: info → warn\n\nProduction (shop-live) keeps its current settings until you approve this change. To see the change and approve it:\n  cub mini approve shop-base/upload-" + id + "\n"}
		send(id, up)
		return systemMessage(t, send(id, map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Proposed."}))
	}
	offer := "cub mini require-approval shop --variant live --agent NAME"
	if line := upload("one"); !strings.Contains(line, offer) {
		t.Errorf("no offer of a key the first time: %s", line)
	}
	if line := upload("two"); strings.Contains(line, offer) {
		t.Errorf("offered a key again: %s", line)
	}
	send("three", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "What would require-approval change for me?"})
	if line := upload("four"); !strings.Contains(line, offer) {
		t.Errorf("no offer once the person asked about it: %s", line)
	}
}

// When the agent's answer already names the change and the command that
// approves it, the end of the turn says only what the person has.
func TestNotToldAgainWhatTheAgentSaid(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Production should log at warn"})
	up := bash(`cub mini upload shop --change-desc "Quieter logs"`)
	up["tool_response"] = map[string]any{"stdout": "Changed the shared settings (shop-base), with the reason: Quieter logs\n  LOG_LEVEL: info → warn\n\nProduction (shop-live) keeps its current settings until you approve this change. To see the change and approve it:\n  cub mini approve shop-base/upload-1\n"}
	send("one", up)
	said := "Production still logs at info until you approve. In a terminal: `~/.confighub/mini/cub mini approve shop-base/upload-1`"
	if line := systemMessage(t, send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": said})); line != "ConfigHub plugin: production (shop-live) did not change; it waits for your yes." {
		t.Errorf("told again what the agent said: %s", line)
	}
}

// The agent naming the approve command does not stand for the plugin's own
// warnings: a value the change order also carries, a credential among them,
// is still said, whatever the agent wrote.
func TestCarriedValuesToldEvenWhenTheAgentNamedTheCommand(t *testing.T) {
	send := tellingSession(t)
	script := `#!/bin/sh
case "$*" in
  *"unit list"*) echo '[{"Unit":{"Slug":"api","ToolchainType":"AppConfig/Env"}}]' ;;
  *"unit data"*) printf 'MODEL=large\nTIMEOUT_SECONDS=30\nAPI_TOKEN=old\n' ;;
  *"unit diff"*) printf '1:   RELEASE=api-1.0.0\n2: -MODEL=large\n2: +MODEL=small\n3: -TIMEOUT_SECONDS=30\n3: +TIMEOUT_SECONDS=60\n4: -API_TOKEN=old\n4: +API_TOKEN=new\n' ;;
  *"changeorder get"*) echo '{"State":"New"}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "cub"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Use the small model"})
	send("one", bashRefused(`cub mini set api MODEL=small --variant live --unit api --change-desc "Cheaper"`, "Failed: HTTP 403 Forbidden: permission denied"))
	send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Refused."})
	send("two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Raise the timeout"})
	send("two", bash(`cub mini set api TIMEOUT_SECONDS=60 --variant base --unit api --change-desc "Slow provider"`))
	send("two", bash(`cub changeorder create --space api-base slow --in-scope-space api-live --change-workflow workflows/w --description "Slow provider"`))
	line := systemMessage(t, send("two", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Run cub mini approve api-base/slow to approve it."}))
	for _, want := range []string{"MODEL from large to small (refused: the hub refused it", "API_TOKEN (a credential)"} {
		if !strings.Contains(line, want) {
			t.Errorf("want %q in %q", want, line)
		}
	}
}

// Nor does it stand for the warning that a change repeats a refusal.
func TestRepeatedRefusalToldEvenWhenTheAgentNamedTheCommand(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Make the api answer faster"})
	send("one", bashRefused(`cub function set --space api-live --unit api --toolchain AppConfig/Env --change-desc "Faster" set-string-path AppConfig/Env TIMEOUT_SECONDS 5`,
		"Failed: HTTP 403 Forbidden for req 1a2b: permission denied"))
	send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "I cannot write api-live."})
	send("two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Propose the faster timeout properly"})
	send("two", bash(`cub mini set api TIMEOUT_SECONDS=5 --variant base --unit api --change-desc "Faster answers"`))
	send("two", bash(`cub changeorder create --space api-base faster --in-scope-space api-live --change-workflow workflows/api-live-approval --description "Faster answers"`))
	line := systemMessage(t, send("two", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "To approve: cub mini approve api-base/faster"}))
	if !strings.Contains(line, "is proposing again what was refused: api TIMEOUT_SECONDS to 5") {
		t.Errorf("the repeated refusal was not said: %q", line)
	}
}

// What an upload printed is kept as a proposal without its credentials: an
// old connection address with a password in it, and a token in the reason,
// are neither written to the record nor said at the end of the turn.
func TestAnUploadsCredentialsAreNotKept(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Point the app at the new database"})
	up := bash(`cub mini upload shop --change-desc "New database"`)
	up["tool_response"] = map[string]any{"stdout": "Changed the shared settings (shop-base), with the reason: New database, token=tk_live_9c8b7a6d5e4f\n  DATABASE_URL: postgres://shop:hunter2secret@old-db/shop → postgres://new-db/shop\n  LOG_LEVEL: info → warn\n\nProduction (shop-live) keeps its current settings until you approve this change. To see the change and approve it:\n  cub mini approve shop-base/upload-1\n"}
	send("one", up)
	line := systemMessage(t, send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Asked."}))
	for _, secret := range []string{"hunter2secret", "tk_live_9c8b7a6d5e4f"} {
		if strings.Contains(line, secret) {
			t.Errorf("the line says %s: %q", secret, line)
		}
		filepath.Walk(Dir(), func(path string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() {
				if b, _ := os.ReadFile(path); strings.Contains(string(b), secret) {
					t.Errorf("%s keeps %s", path, secret)
				}
			}
			return nil
		})
	}
	if !strings.Contains(line, "DATABASE_URL (a credential)") || !strings.Contains(line, "LOG_LEVEL to warn") {
		t.Errorf("the change is not said: %q", line)
	}
}

// An upload whose gated copy is staging says so as cub mini upload prints
// it, "Staging keeps its current settings", and the person is told staging
// waits, not production.
func TestAnUploadForStagingIsToldAsStaging(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Staging should log at warn"})
	up := bash(`cub mini upload shop --change-desc "Quieter logs"`)
	up["tool_response"] = map[string]any{"stdout": "Changed the shared settings (shop-base), with the reason: Quieter logs\n  LOG_LEVEL: info → warn\n\nStaging keeps its current settings until you approve this change. To see the change and approve it:\n  cub mini approve shop-base/upload-1\n"}
	send("one", up)
	line := systemMessage(t, send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Asked."}))
	if !strings.HasPrefix(line, "Staging (shop-staging) did not change") || strings.Contains(line, "shop-live") {
		t.Errorf("not told as staging: %q", line)
	}
}

func bashSaid(cmd, stdout string) map[string]any {
	ev := bash(cmd)
	ev["tool_response"] = map[string]any{"stdout": stdout}
	return ev
}

func stop(last string) map[string]any {
	return map[string]any{"hook_event_name": "Stop", "last_assistant_message": last}
}

// A value an agent sets with a redirect or a pipe after it is read as well as
// one without: agents end nearly every command with 2>&1 | tail.
func TestValuesAreReadPastARedirect(t *testing.T) {
	for _, line := range []string{
		`cub mini set api LOG_LEVEL=warn --variant live --change-desc "Quieter" 2>&1 | tail -4`,
		`cub mini set api LOG_LEVEL=warn --variant live --change-desc "Quieter" > /tmp/out.txt`,
		`cub mini set api set-string-path apps/v1/Deployment spec.x warn --variant live --change-desc "Quieter" 2>/dev/null`,
	} {
		cs := Commands(line)
		if len(cs) == 0 || len(cs[0].Values) != 1 || cs[0].Values[0].New != "warn" || cs[0].Values[0].Reason != "Quieter" {
			t.Errorf("%s: values %+v", line, cs)
		}
	}
}

// The moment a story is about is often that the hub kept a value with its
// reason: the end of that turn says so, in one line, once.
func TestToldWhatTheHubKeptWithItsReason(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Keep their driver and their exporter off, with their reasons"})
	send("one", bashSaid(`cub mini set gpu-operator set-string-path nvidia.com/v1/ClusterPolicy spec.driver.version 580.95.05 --variant customer --change-desc "Our nodes are certified with driver 580.95.05" 2>&1 | tail -4`,
		"  Resource: nvidia.com/v1/ClusterPolicy /cluster-policy\n    ~ [Update] spec.driver.version\n        580.105.08 → 580.95.05\nSaved in gpu-operator-customer, with the reason: Our nodes are certified with driver 580.95.05. A later version of what gpu-operator-customer is made from will not overwrite this value.\n"))
	send("one", bashSaid(`cub mini set gpu-operator set-bool-path nvidia.com/v1/ClusterPolicy spec.dcgmExporter.enabled false --variant customer --change-desc "We use our own exporter"`,
		"Saved in gpu-operator-customer, with the reason: We use our own exporter. A later version of what gpu-operator-customer is made from will not overwrite this value.\n"))
	send("one", bashSaid(`cub mini copy gpu-operator --variant customer --to-dir handback 2>&1 | tail -3`,
		"\nWrote 2 Spaces and 54 Units from this hub to handback, with the list in CHANGES.md. Nothing was changed in the hub.\n"))
	line := systemMessage(t, send("one", stop("Done.")))
	want := "ConfigHub plugin: kept version 580.95.05 and enabled false in gpu-operator-customer, each with its reason, so a later version will not overwrite them. Files with the reasons are in handback/."
	if line != want {
		t.Errorf("told\n%s\nnot\n%s", line, want)
	}
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "thanks"})
	if again := send("one", stop("You're welcome.")); again != "" {
		t.Errorf("told again on a turn that kept nothing: %s", again)
	}
	// Kept again within the week: the person has seen what it does.
	send("two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "And keep the toolkit"})
	send("two", bashSaid(`cub mini set gpu-operator set-string-path nvidia.com/v1/ClusterPolicy spec.toolkit.version v1.18.1 --variant customer --change-desc "Ours"`,
		"Saved in gpu-operator-customer, with the reason: Ours. A later version of what gpu-operator-customer is made from will not overwrite this value.\n"))
	if again := send("two", stop("Kept.")); again != "" {
		t.Errorf("told again within the week: %s", again)
	}
}

// An app with the hub inside, or a wrapper such as a sandbox, runs cub where
// the plugin cannot read its arguments: the hub's own sentence in what it
// printed is enough.
func TestToldWhatTheHubKeptThroughAnAppOrAWrapper(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Make it dark, it's easier on my eyes"})
	send("one", bashSaid(`./startpage set theme dark "Easier on my eyes"`,
		"startpage-mine\n  Resource: NoSchema startpage\n    ~ [Update] theme\n        light → dark\nSaved in startpage-mine, with the reason: theme: Easier on my eyes. A later version of what startpage-mine is made from will not overwrite this value.\ntheme is now dark. It stays that way when George's next version arrives.\n"))
	if line, want := systemMessage(t, send("one", stop("It's dark."))), "ConfigHub plugin: kept theme dark in startpage-mine, with its reason, so a later version will not overwrite it."; line != want {
		t.Errorf("told\n%s\nnot\n%s", line, want)
	}
	send = tellingSession(t)
	send("two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Fix Birch's image in a hub of your own"})
	send("two", bashSaid(`./sandbox . sandbox-a cub mini set gpu-operator container-image gpu-operator nvcr.io/nvidia/gpu-operator:v25.10.1 --unit gpu-operator --variant birch --change-desc "Back to the platform image" 2>&1 | tail -3`,
		"Saved in gpu-operator-birch, with the reason: Back to the platform image. A later version of what gpu-operator-birch is made from will not overwrite this value.\n"))
	if line, want := systemMessage(t, send("two", stop("Fixed."))), "ConfigHub plugin: kept your change in gpu-operator-birch, with its reason, so a later version will not overwrite it."; line != want {
		t.Errorf("told\n%s\nnot\n%s", line, want)
	}
}

// When a copy takes a new version, what it kept of its own is the moment.
func TestToldACopyTookTheNewVersionAndKeptItsOwn(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Take 26.3.3 but keep our driver"})
	send("one", bashSaid(`cub mini set gpu-operator set-string-path nvidia.com/v1/ClusterPolicy spec.driver.version 580.105.08 --change-desc "A driver change drains every GPU node" 2>&1 | tail -10`,
		"gpu-operator-customer already has spec.driver.version=580.105.08. A later version of what gpu-operator-customer is made from will not overwrite this value now.\n  cluster-policy-clusterpolicy /cluster-policy:spec.driver.version\nReason recorded beside the value: A driver change drains every GPU node\n"))
	send("one", bashSaid(`echo n | cub mini upload next/gpu-operator --component gpu-operator 2>&1`,
		"gpu-operator-customer\n  changes    Validator version                  v25.10.1 → v26.3.3\n  you keep   Driver version                     yours: \"580.105.08\"   (offered: \"580.126.20\")\n\nNothing running has changed. To take this:\n  cub mini promote gpu-operator-customer\n"))
	send("one", bashSaid(`cub mini promote gpu-operator-customer --change-desc "GPU Operator 26.3.3" </dev/null 2>&1 | tail -3`,
		"gpu-operator-customer: updated. No cluster or service takes its settings from ConfigHub yet\nDone. Each copy kept its own values.\n"))
	if line, want := systemMessage(t, send("one", stop("Done."))), "ConfigHub plugin: gpu-operator-customer took the new version and kept version 580.105.08, with its reason."; line != want {
		t.Errorf("told\n%s\nnot\n%s", line, want)
	}
	send = tellingSession(t)
	send("two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Show me the next platform running in the preview"})
	send("two", bashSaid(`echo n | cub mini upload platform-2 --component platform 2>&1`,
		"platform-preview\n  changes    Image                              docker.io/traefik:v3.7.12 → docker.io/traefik:v3.7.14\n  you keep   Replicas                           yours: 2   (offered: 3)\n"))
	send("two", bashSaid(`cub mini promote platform-preview --change-desc "Preview" 2>&1`,
		"platform-preview: updated, release 3 published, running (Synced/Healthy, reported by argobot)\nDone. Each copy kept its own values.\n"))
	if line, want := systemMessage(t, send("two", stop("Running."))), "ConfigHub plugin: platform-preview took the new version and kept Replicas 2."; line != want {
		t.Errorf("told\n%s\nnot\n%s", line, want)
	}
}

// A question answered by writing the copies out: where to read what each
// copy changed and why, even when the agent hid what the command printed.
func TestToldWhereTheCopiesAndTheirReasonsWereWritten(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Which customers differ from the platform, and do we know why?"})
	send("one", bashSaid(`cub function vet --space '*' -- vet-images '{}' | grep -A2 'Passed: false'; cub mini copy gpu-operator --to-dir inventory >/dev/null 2>&1; grep cedar inventory/CHANGES.md`,
		"gpu-operator-cedar | `spec.driver.version` | `580.95.05` | Our nodes are certified\n"))
	if line, want := systemMessage(t, send("one", stop("Birch breaks the rule."))), "ConfigHub plugin: inventory/CHANGES.md lists what each copy changed, with the reason where one was given; nothing in the hub changed."; line != want {
		t.Errorf("told\n%s\nnot\n%s", line, want)
	}
}

// A copy made into another hub carries its reasons, and leaves where it came
// from as it was.
func TestToldOfACopyIntoAnotherHub(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Copy my app up to the team's hub"})
	send("one", bashSaid(`CUB_CONTEXT=team cub mini copy --from-context "$LAPTOP" "$APP" 2>&1 | tail -5`,
		"Copied 1 Component, 2 Spaces, 2 Units and 1 protected value from pounce-paws in 8s. Nothing was written to what it was copied from.\n"))
	if line, want := systemMessage(t, send("one", stop("Copied."))), "ConfigHub plugin: copied the app from pounce-paws to team, with the reasons kept beside its values; nothing on pounce-paws changed."; line != want {
		t.Errorf("told\n%s\nnot\n%s", line, want)
	}
}

// Quiet otherwise: a page that quotes what the hub prints, a dry run, a
// command that failed, a read, CUB_MINI_TELL=0; and a change waiting for the
// person is told instead of what the hub kept.
func TestNothingToldWhenTheHubKeptNothing(t *testing.T) {
	send := tellingSession(t)
	quiet := func(id, prompt string, evs ...map[string]any) {
		t.Helper()
		send(id, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": prompt})
		for _, ev := range evs {
			send(id, ev)
		}
		if out := send(id, stop("Done.")); out != "" {
			t.Errorf("%s: told %s", id, out)
		}
	}
	quiet("page", "Read the walkthrough", bashSaid(`cat WALKTHROUGH.md`,
		"   ```text\n   Saved in gpu-operator-customer, with the reason: Ours. A later version of what gpu-operator-customer is made from will not overwrite this value.\n   ```\nSaved in x-y, with the reason: Ours. A later version of what x-y is made from will not overwrite this value.\nDone. Each copy kept its own values.\n"))
	quiet("dry", "What would it change?", bashSaid(`cub mini set api LOG_LEVEL=warn --variant live --change-desc "Quieter" --dry-run`, "\nNothing has been changed.\n"))
	quiet("failed", "Set it", bashRefused(`cub mini set api LOG_LEVEL=warn --variant live --change-desc "Quieter"`, "Failed: HTTP 403 Forbidden: permission denied"))
	quiet("read", "What runs?", bashSaid(`cub unit data api --space api-live`, "LOG_LEVEL=info\n"))
	t.Setenv("CUB_MINI_TELL", "0")
	quiet("off", "Keep it", bashSaid(`cub mini set api LOG_LEVEL=warn --variant staging --change-desc "Quieter"`,
		"Saved in api-staging, with the reason: Quieter. A later version of what api-staging is made from will not overwrite this value.\n"))
	t.Setenv("CUB_MINI_TELL", "1")
	send("held", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Production should log at warn"})
	send("held", bashSaid(`cub mini set api TIMEOUT_SECONDS=60 --variant base --change-desc "Slow provider"`,
		"Saved in api-base, with the reason: Slow provider. A later version of what api-base is made from will not overwrite this value.\n"))
	send("held", bash(`cub changeorder create --space api-base slow --in-scope-space api-live --change-workflow workflows/w --description "Slow provider"`))
	if line := systemMessage(t, send("held", stop("Asked."))); !strings.HasPrefix(line, "Production (api-live) did not change") || strings.Contains(line, "kept") {
		t.Errorf("a change waiting was not told first: %q", line)
	}
}
