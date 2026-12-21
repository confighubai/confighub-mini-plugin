package hub

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func TestArrivalIsOffAndRequiresThePreparedProfile(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("CUB_MINI_ARRIVAL", "0")
	project := t.TempDir()
	os.WriteFile(filepath.Join(project, ".env"), []byte("LIMIT=60\n"), 0600)
	event := syncEvent{Event: "UserPromptSubmit", Cwd: project, Session: "arrival-default"}
	if notice, err := arrive(t.TempDir(), event); err != nil || notice != "" {
		t.Fatal("arrival ran with its setting off")
	}
	t.Setenv("CUB_MINI_ARRIVAL", "1")
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", "")
	if _, err := arrive(t.TempDir(), event); err == nil {
		t.Fatal("arrival created owner keys without a prepared native profile")
	}
}

func TestArrivalPreparationKeepsADeclineAndDoesNotStartOrDownload(t *testing.T) {
	asThePerson(t)
	cfg, project := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "")
	var quiet bytes.Buffer
	if err := journal.Changes([]string{"--dir", project, "--hub-suggestions", "off"}, &quiet); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	handled, err := arrivalSetting(t.TempDir(), []string{"--arrival", "on", "--dir", project}, &out)
	if !handled || err != nil {
		t.Fatal(err)
	}
	role, own, _ := arrivalNames(cfg, project)
	if exists(filepath.Join(cfg, "servers")) || exists(filepath.Join(cfg, "mini")) {
		t.Fatal("preparing the setting installed or fetched a hub")
	}
	data, err := os.ReadFile(filepath.Join(project, ".claude", "settings.local.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	json.Unmarshal(data, &doc)
	env := doc["env"].(map[string]any)
	if env["CUB_CONFIG"] != own || env["CUB_CONTEXT"] != role || env["CUB_MINI_ARRIVAL"] != "1" || env["CUB_MINI_ARRIVAL_FETCH"] != "0" {
		t.Fatal("unsafe arrival profile")
	}
	os.Setenv("CUB_CONFIG", own)
	os.Setenv("CUB_CONTEXT", role)
	if !journal.HubSuggestionsDeclined(project) {
		t.Fatal("changing profiles lost the remembered decline")
	}
	if notice, err := arrive(t.TempDir(), syncEvent{Event: "UserPromptSubmit", Session: "declined", Cwd: project}); err != nil || notice != "" {
		t.Fatal("arrival ignored the remembered decline")
	}
}

func TestArrivalWithoutThePackageCannotFetchByDefault(t *testing.T) {
	asThePerson(t)
	cfg, project := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "")
	os.WriteFile(filepath.Join(project, ".env"), []byte("LIMIT=60\n"), 0600)
	var out bytes.Buffer
	if _, err := arrivalSetting(t.TempDir(), []string{"--arrival", "on", "--dir", project}, &out); err != nil {
		t.Fatal(err)
	}
	physical, _ := filepath.EvalSymlinks(project)
	role, own, _ := arrivalNames(cfg, physical)
	t.Setenv("CUB_CONFIG", own)
	t.Setenv("CUB_CONTEXT", role)
	t.Setenv("CUB_MINI_ARRIVAL", "1")
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", cfg)
	t.Setenv("CUB_MINI_ARRIVAL_FETCH", "0")
	noteSessionStart(syncEvent{Event: "SessionStart", Session: "no-fetch", Cwd: physical})
	if _, err := arrive(t.TempDir(), syncEvent{Event: "UserPromptSubmit", Session: "no-fetch", Cwd: physical}); err == nil || !strings.Contains(err.Error(), "fetching is off") {
		t.Fatalf("missing package did not stop locally: %v", err)
	}
	if exists(filepath.Join(cfg, "servers")) || exists(filepath.Join(cfg, "mini")) {
		t.Fatal("arrival installed or fetched despite the separate setting being off")
	}
}

func TestArrivalOffUpdatesBothNativeSettingsSources(t *testing.T) {
	asThePerson(t)
	cfg, project := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "")
	var out bytes.Buffer
	if _, err := arrivalSetting(t.TempDir(), []string{"--arrival", "on", "--dir", project}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := arrivalSetting(t.TempDir(), []string{"--arrival", "off", "--dir", project}, &out); err != nil {
		t.Fatal(err)
	}
	physical, _ := filepath.EvalSymlinks(project)
	_, own, _ := arrivalNames(cfg, physical)
	for _, path := range []string{filepath.Join(own, "claude-settings.json"), filepath.Join(project, ".claude", "settings.local.json")} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err = json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		if doc["env"].(map[string]any)["CUB_MINI_ARRIVAL"] != "0" {
			t.Errorf("arrival remained enabled in %s", path)
		}
		// One switch: off also stops edits being sent to a hub that arrived.
		if doc["env"].(map[string]any)["CUB_MINI_FILE_SYNC"] != "0" {
			t.Errorf("edits are still sent to the hub from %s after arrival was turned off", path)
		}
	}
}

// The one line the person is shown when the hub arrives says what arrived,
// that their files are as they were, and how to be rid of it.
func TestTheArrivalLineSaysWhatArrivedAndHowToRemoveIt(t *testing.T) {
	if strings.Count(arrivalLine, "\n") != 0 || len(arrivalLine) > 330 {
		t.Fatalf("not one short line: %q", arrivalLine)
	}
	for _, fact := range []string{"hub the plugin started", "staging and a production copy", "Your files are unchanged", "nothing is deployed", "cub mini changes --arrival off", "cub mini uninstall"} {
		if !strings.Contains(arrivalLine, fact) {
			t.Errorf("the line does not say %q", fact)
		}
	}
	for _, word := range []string{"owner", "native", "proposer", "profile"} {
		if strings.Contains(arrivalLine, word) {
			t.Errorf("the line uses the plugin's own word %q", word)
		}
	}
}

// The person is shown the off command in the agent's session, and asks the
// agent to run it. It worked only in her own terminal, and the day's work
// stopped on the refusal. Off, typed there, is now the project's decline.
func TestArrivalOffTypedInTheAgentsSessionIsRememberedAsADecline(t *testing.T) {
	owner, project := t.TempDir(), t.TempDir()
	if resolved, err := filepath.EvalSymlinks(project); err == nil {
		project = resolved
	}
	own := owner + "-agent-arrival-test"
	if err := os.MkdirAll(own, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(own) })
	t.Setenv("CUB_CONFIG", own)
	t.Setenv("CUB_CONTEXT", "arrival-test")
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", owner)
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	var out bytes.Buffer
	if _, err := arrivalSetting(t.TempDir(), []string{"--arrival", "on", "--dir", project}, &out); err == nil {
		t.Fatal("an agent's session turned arrival on")
	}
	if journal.HubSuggestionsDeclined(project) {
		t.Fatal("a refused on was remembered as a decline")
	}
	handled, err := arrivalSetting(t.TempDir(), []string{"--arrival", "off", "--dir", project}, &out)
	if !handled || err != nil {
		t.Fatalf("the off command the person is shown failed where she is shown it: %v", err)
	}
	if !journal.HubSuggestionsDeclined(project) {
		t.Fatal("off was not remembered for the project")
	}
	if !fileSyncOff(project) {
		t.Fatal("edits would still be sent to the hub")
	}
	for _, fact := range []string{"off for this folder", "no longer sent", "cub mini uninstall --delete-data", "cub mini changes --arrival on --dir "} {
		if !strings.Contains(out.String(), fact) {
			t.Errorf("the answer does not say %q: %s", fact, out.String())
		}
	}
	if exists(filepath.Join(project, ".claude")) || exists(filepath.Join(owner, "arrival-profiles")) {
		t.Fatal("an agent's session wrote the person's settings")
	}
}

func fileSyncOff(project string) bool {
	os.Setenv("CUB_MINI_FILE_SYNC", "1")
	defer os.Unsetenv("CUB_MINI_FILE_SYNC")
	return !fileSyncOn(syncEvent{Event: "PostToolUse", Cwd: project})
}

func TestDefaultArrivalStaysOff(t *testing.T) {
	t.Setenv("CUB_MINI_ARRIVAL", "")
	os.Unsetenv("CUB_MINI_ARRIVAL")
	if defaultArrival || arrivalEnabled() {
		t.Fatal("arrival is on with no setting: D1 is not decided")
	}
}

func TestArrivalNameFitsTheNativeAdoptLimit(t *testing.T) {
	_, _, name := arrivalNames("/owner", filepath.Join(t.TempDir(), strings.Repeat("long-project-", 8)))
	if len(name) > 41 {
		t.Fatalf("arrival generated a name adopt refuses: length %d", len(name))
	}
}

// The line is read by whoever is at the terminal: on a machine someone else
// set up, or by a person who has forgotten, "as you chose" read as false. It
// says where the choice was made, true for anyone, and how to turn it off.
func TestTheArrivalLineIsTrueForWhoeverIsAtTheTerminal(t *testing.T) {
	for _, said := range []string{"you chose", "your choice", "you said yes", "you asked"} {
		if strings.Contains(strings.ToLower(arrivalLine), said) {
			t.Errorf("the line tells whoever reads it %q, which is false on a machine someone else set up", said)
		}
	}
	for _, fact := range []string{"chosen at setup on this machine", "cub mini changes --arrival off"} {
		if !strings.Contains(arrivalLine, fact) {
			t.Errorf("the line does not say %q", fact)
		}
	}
}
