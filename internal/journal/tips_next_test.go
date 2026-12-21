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

// tipTurn runs one turn in which the agent writes files, and returns the line
// shown to the person at its end, if any.
func tipTurn(t *testing.T, project, id string, files map[string][2]string) string {
	t.Helper()
	return tipTurnSaying(t, project, id, files, "Done.")
}

// tipTurnSaying is tipTurn with what the agent said at the end of the turn.
func tipTurnSaying(t *testing.T, project, id string, files map[string][2]string, last string) string {
	t.Helper()
	send := func(ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "make it so"})
	for name, before := range files {
		path := filepath.Join(project, name)
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(before[1]), 0o644); err != nil {
			t.Fatal(err)
		}
		send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": path},
			"tool_response": map[string]any{"type": "update", "originalFile": before[0]}})
	}
	out := send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": last})
	var msg struct {
		SystemMessage string `json:"systemMessage"`
	}
	_ = json.Unmarshal([]byte(out), &msg)
	return msg.SystemMessage
}

// withHub puts a cub where cub mini get puts one, and none on PATH.
func withHub(t *testing.T, cfg string) {
	t.Helper()
	bin := filepath.Join(cfg, "mini", "confighub-mini-0.9.0-mini.21-darwin-arm64", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "cub"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// ageTips makes the folder's first tip a week and a day old.
func ageTips(t *testing.T, project string) {
	t.Helper()
	b, _ := json.Marshal(map[string]time.Time{firstTipKey: time.Now().Add(-8 * 24 * time.Hour)})
	_ = os.MkdirAll(filepath.Dir(tipsPath(project)), 0o700)
	if err := os.WriteFile(tipsPath(project), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func setupTipTest(t *testing.T) (string, string) {
	project, cfg := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "")
	return project, cfg
}

// An agent writes an app's .env in a folder no hub holds: the person is told,
// once, what adopt would give the app, with the command; and asked to install
// confighub mini first when it is not here.
func TestTipWhenAnAppsSettingsAreWritten(t *testing.T) {
	project, cfg := setupTipTest(t)
	env := map[string][2]string{"notes/.env": {"PORT=3000\n", "PORT=3000\nLOG_LEVEL=debug\nAPP_NAME=notes\nREGION=eu\n"}}
	// In a folder's first week the offer waits: nothing has shown the person
	// what the record is for yet.
	if held := tipTurn(t, project, "zero", env); strings.Contains(held, "This app reads") {
		t.Errorf("offered in the folder's first week: %s", held)
	}
	ageTips(t, project)
	said := tipTurn(t, project, "one", env)
	for _, want := range []string{"ConfigHub plugin: This app reads PORT, LOG_LEVEL and 2 more from notes/.env.", "With confighub mini, agents propose changes to these settings", "/confighub:staging"} {
		if !strings.Contains(said, want) {
			t.Errorf("want %q in %q", want, said)
		}
	}
	if again := tipTurn(t, project, "two", env); strings.Contains(again, "This app reads") {
		t.Errorf("shown again within the week: %s", again)
	}

	project, cfg = setupTipTest(t)
	withHub(t, cfg)
	ageTips(t, project)
	said = tipTurn(t, project, "three", env)
	if strings.Contains(said, "install") {
		t.Errorf("asked to install with confighub mini here: %s", said)
	}
	if !strings.Contains(said, "/confighub:staging notes gives it") {
		t.Errorf("with confighub mini here, the line names the step and the app's folder: %s", said)
	}

	// An app a hub holds already is not offered again.
	project, _ = setupTipTest(t)
	_ = os.MkdirAll(filepath.Join(project, "notes"), 0o755)
	_ = os.WriteFile(filepath.Join(project, "notes", AdoptedFile), []byte("notes\n"), 0o644)
	if said := tipTurn(t, project, "four", env); strings.Contains(said, "adopt") {
		t.Errorf("offered adopt for an app already adopted: %s", said)
	}

	// A file that is not an app's settings says nothing.
	project, _ = setupTipTest(t)
	if said := tipTurn(t, project, "five", map[string][2]string{"README.md": {"a\n", "b\n"}}); said != "" {
		t.Errorf("a README edit was offered: %s", said)
	}
}

// An agent changes a value in a file production reads: the person is told
// that nothing asked anyone, with the step that makes the next one wait.
func TestTipWhenProductionChangesWithNobodyAsked(t *testing.T) {
	project, cfg := setupTipTest(t)
	withHub(t, cfg)
	deploy := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: %s\n"
	said := tipTurn(t, project, "one", map[string][2]string{"overlays/production/api.yaml": {strings.Replace(deploy, "%s", "2", 1), strings.Replace(deploy, "%s", "4", 1)}})
	for _, want := range []string{"is now 4: a change to what production runs, and nothing asked anyone before it.", "mini upload overlays/production --variant live, then", "mini require-approval production --variant live"} {
		if !strings.Contains(said, want) {
			t.Errorf("want %q in %q", want, said)
		}
	}
	// A file for staging is not production.
	project, cfg = setupTipTest(t)
	withHub(t, cfg)
	if said := tipTurn(t, project, "two", map[string][2]string{"overlays/staging/api.yaml": {strings.Replace(deploy, "%s", "2", 1), strings.Replace(deploy, "%s", "4", 1)}}); strings.Contains(said, "production") {
		t.Errorf("a staging change was taken for production: %s", said)
	}
}

// An agent changes the .env of an app a hub holds: the person is told the
// change is on this machine only, with the command that takes it to staging.
func TestTipWhenAnAdoptedAppsSettingsChange(t *testing.T) {
	project, cfg := setupTipTest(t)
	withHub(t, cfg)
	_ = os.MkdirAll(filepath.Join(project, "notes"), 0o755)
	_ = os.WriteFile(filepath.Join(project, "notes", AdoptedFile), []byte("notes\n"), 0o644)
	said := tipTurn(t, project, "one", map[string][2]string{"notes/.env": {"PORT=3000\nLOG_LEVEL=info\n", "PORT=3000\nLOG_LEVEL=debug\n"}})
	for _, want := range []string{"LOG_LEVEL is now debug in notes/.env, on this machine only: the hub's copies of notes do not have it.", "mini set notes LOG_LEVEL=debug --variant staging --change-desc WHY gives staging it now", "cub mini waiting shows it for your approval"} {
		if !strings.Contains(said, want) {
			t.Errorf("want %q in %q", want, said)
		}
	}
}

// A service a hub holds, in its own folder below the project, is a hub of the
// person's own: its settings changed on this machine are said at once, in the
// folder's first week too, and the line offers no install of a hub.
func TestTipForANestedAdoptedAppInTheFirstWeek(t *testing.T) {
	project, _ := setupTipTest(t)
	api := filepath.Join(project, "services", "api")
	_ = os.MkdirAll(api, 0o755)
	_ = os.WriteFile(filepath.Join(api, AdoptedFile), []byte("api\n"), 0o644)
	said := tipTurn(t, project, "one", map[string][2]string{"services/api/.env": {"PORT=4000\n", "PORT=4100\n"}})
	if want := "PORT is now 4100 in services/api/.env, on this machine only: the hub's copies of api do not have it."; !strings.Contains(said, want) {
		t.Errorf("want %q in %q", want, said)
	}
	if strings.Contains(said, "/confighub:staging") {
		t.Errorf("offered to install a hub for an app a hub holds: %s", said)
	}
}

func TestWhichPathsAreProductions(t *testing.T) {
	for path, want := range map[string]bool{
		"overlays/production/api.yaml": true, "deploy/prod.env": true, "chart/values-prod.yaml": true, "infra/prod.tfvars": true,
		"config/production.json": true, "k8s/live/api.yaml": true, "live.env": true, ".env.production": true,
		"overlays/staging/api.yaml": false, "tools/live-reload.json": false, "deploy/pre-prod/api.yaml": false, "deploy/non-prod.env": false,
		"data/products.json": false, "src/productivity.js": false, "k8s/delivery/api.yaml": false,
	} {
		if got := productionPath(path); got != want {
			t.Errorf("%s: got %v, want %v", path, got, want)
		}
	}
}

// A second app whose settings start like an app the hub holds is offered to be
// made from it; one that shares little with it is offered the plain adopt.
func TestTipWhenASecondAppStartsLikeTheFirst(t *testing.T) {
	project, cfg := setupTipTest(t)
	withHub(t, cfg)
	notes := filepath.Join(project, "services", "notes")
	_ = os.MkdirAll(notes, 0o755)
	_ = os.WriteFile(filepath.Join(notes, ".env"), []byte("PORT=3000\nLOG_LEVEL=info\nRELEASE=notes-1.0.0\nREGION=eu\n"), 0o644)
	_ = os.WriteFile(filepath.Join(notes, AdoptedFile), []byte("notes\n"), 0o644)
	ageTips(t, project)
	said := tipTurn(t, project, "one", map[string][2]string{"services/blog/.env": {"", "PORT=3001\nLOG_LEVEL=debug\nRELEASE=blog-1.0.0\n"}})
	for _, want := range []string{"from services/blog/.env, as notes does", "/confighub:start-from notes services/blog makes it from notes", "takes what notes changes next"} {
		if !strings.Contains(said, want) {
			t.Errorf("want %q in %q", want, said)
		}
	}
	if strings.Contains(said, "install") {
		t.Errorf("asked to install with confighub mini here: %s", said)
	}
	// A second offer in the project comes once the person asked about it.
	noteInterest(project, "How would the queue app go into the hub?", time.Now())
	said = tipTurn(t, project, "two", map[string][2]string{"services/queue/.env": {"", "BROKER_URL=amqp://q\nWORKERS=4\nPORT=5000\n"}})
	if strings.Contains(said, "start-from") || !strings.Contains(said, "/confighub:staging services/queue gives it") {
		t.Errorf("an app sharing one setting is offered the plain adopt: %s", said)
	}
}

// An edit to a copy's file, in a folder cub mini copies wrote, names the one
// command that takes it to that copy, and is not offered as a new app.
func TestTipWhenACopysFileIsEdited(t *testing.T) {
	project, cfg := setupTipTest(t)
	withHub(t, cfg)
	_ = os.MkdirAll(filepath.Join(project, "deploy", ".confighub-copies"), 0o755)
	_ = os.WriteFile(filepath.Join(project, "deploy", ".confighub-copies", "app"), []byte("notes\n"), 0o644)
	said := tipTurn(t, project, "one", map[string][2]string{"deploy/staging/app.env": {"LOG_LEVEL=info\nREPLICAS=2\n", "LOG_LEVEL=debug\nREPLICAS=2\n"}})
	for _, want := range []string{"LOG_LEVEL is now debug in deploy/staging/app.env", "notes's staging in the hub does not have it", "mini copies notes --from deploy --change-desc WHY makes it staging's own now"} {
		if !strings.Contains(said, want) {
			t.Errorf("want %q in %q", want, said)
		}
	}
	if strings.Contains(said, "adopt") {
		t.Errorf("a copy's file is offered as a new app: %s", said)
	}
	project, cfg = setupTipTest(t)
	withHub(t, cfg)
	_ = os.MkdirAll(filepath.Join(project, "deploy", ".confighub-copies"), 0o755)
	_ = os.WriteFile(filepath.Join(project, "deploy", ".confighub-copies", "app"), []byte("notes\n"), 0o644)
	said = tipTurn(t, project, "two", map[string][2]string{"deploy/live/app.env": {"REPLICAS=2\n", "REPLICAS=3\n"}})
	if !strings.Contains(said, "puts it on the base, waiting for your approval before live has it") {
		t.Errorf("an edit to live says it waits for an approval: %s", said)
	}
}

// File-sync already reports its actual outcome. A legacy tip must neither
// contradict that report nor ask someone to install the hub they now have.
func TestSyncedAdoptedEditDoesNotClaimLocalOnly(t *testing.T) {
	project, _ := setupTipTest(t)
	t.Setenv("CUB_MINI_FILE_SYNC", "1")
	_ = os.WriteFile(filepath.Join(project, AdoptedFile), []byte("notes\n"), 0600)
	said := tipTurn(t, project, "one", map[string][2]string{".env.production": {"PORT=3000\nLIMIT=120\n", "PORT=3000\nLIMIT=240\n"}})
	if strings.Contains(said, "on this machine only") || strings.Contains(said, "/confighub:staging") {
		t.Fatalf("contradictory tip: %s", said)
	}
}

// An offer is made once in a project, until the person shows interest: a
// second moment that would have earned one says nothing, and a prompt that
// asks about a hub lets the next one come.
func TestAnOfferIsMadeOnceUntilThePersonShowsInterest(t *testing.T) {
	project, cfg := setupTipTest(t)
	withHub(t, cfg)
	notes := filepath.Join(project, "services", "notes")
	_ = os.MkdirAll(notes, 0o755)
	_ = os.WriteFile(filepath.Join(notes, ".env"), []byte("PORT=3000\nLOG_LEVEL=info\nRELEASE=notes-1.0.0\nREGION=eu\n"), 0o644)
	_ = os.WriteFile(filepath.Join(notes, AdoptedFile), []byte("notes\n"), 0o644)
	ageTips(t, project)
	if said := tipTurn(t, project, "one", map[string][2]string{"services/blog/.env": {"", "PORT=3001\nLOG_LEVEL=debug\nRELEASE=blog-1.0.0\n"}}); !strings.Contains(said, "/confighub:start-from notes services/blog") {
		t.Fatalf("no first offer: %q", said)
	}
	if said := tipTurn(t, project, "two", map[string][2]string{"services/queue/.env": {"", "BROKER_URL=amqp://q\nWORKERS=4\nPORT=5000\n"}}); strings.Contains(said, "/confighub:st") {
		t.Errorf("a second offer before the person showed interest: %s", said)
	}
	noteInterest(project, "fix the typo in the README", time.Now())
	if said := tipTurn(t, project, "three", map[string][2]string{"services/mail/.env": {"", "SMTP=mx\nPORT=25\n"}}); strings.Contains(said, "/confighub:st") {
		t.Errorf("an unrelated prompt counted as interest: %s", said)
	}
	noteInterest(project, "Can the hub keep the mail app too?", time.Now())
	if said := tipTurn(t, project, "four", map[string][2]string{"services/cron/.env": {"", "SCHEDULE=hourly\nPORT=9000\n"}}); !strings.Contains(said, "/confighub:staging services/cron") {
		t.Errorf("no offer after the person asked about a hub: %q", said)
	}
}
