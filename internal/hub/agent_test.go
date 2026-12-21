package hub

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// agentSettings writes Claude Code settings as claudeSettings makes them for an
// agent, in a folder of their own.
func agentSettings(t *testing.T) string {
	t.Helper()
	agent := filepath.Join(t.TempDir(), "claude-settings.json")
	b, _ := json.Marshal(map[string]any{
		"env":         map[string]string{"CUB_CONFIG": "/agent/cfg", "CUB_CONTEXT": "bot"},
		"sandbox":     map[string]any{"enabled": true},
		"permissions": map[string]any{"deny": []string{"Read(//person/cfg/**)"}},
	})
	if err := os.WriteFile(agent, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return agent
}

// appRepo makes a Git repository holding a project, project/, with the app
// notes adopted into its own folder, project/notes/, as cub mini adopt leaves
// it. It returns the project and the app's folder.
func appRepo(t *testing.T) (string, string) {
	t.Helper()
	project := filepath.Join(t.TempDir(), "project")
	app := filepath.Join(project, "notes")
	if err := os.MkdirAll(filepath.Join(app, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", project, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(app, ".confighub-app"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return project, app
}

var notesArgs = []string{"notes", "--variant", "live"}

// Run inside the app's folder, or a folder in it, require-approval --agent
// writes the agent's settings into the app's folder, beside what the file
// already had, says which file it wrote, and Git leaves the file out.
func TestAgentSettingsGoIntoTheAppFolder(t *testing.T) {
	project, app := appRepo(t)
	agent := agentSettings(t)
	own := filepath.Join(app, ".claude", "settings.local.json")
	_ = os.MkdirAll(filepath.Dir(own), 0o755)
	_ = os.WriteFile(own, []byte(`{"env":{"FOO":"bar"},"permissions":{"allow":["Bash(make:*)"],"deny":["Read(./secrets/**)"]},"model":"opus"}`), 0o600)

	for _, from := range []string{app, filepath.Join(app, "src")} {
		t.Chdir(from)
		folder, err := findAppFolder(notesArgs, "")
		if err != nil || folder.dir != app {
			t.Fatalf("from %s: folder %+v, %v", from, folder, err)
		}
	}
	folder, _ := findAppFolder(notesArgs, "")
	said, err := sessionsIn(agent, folder.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Wrote the agent's settings into " + own + ", keeping what the file held", "started from now on in " + app + " runs as the agent", "cub variant approve --change-order"} {
		if !strings.Contains(said, want) {
			t.Errorf("said %q, without %q", said, want)
		}
	}
	var doc map[string]any
	b, _ := os.ReadFile(own)
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	env := doc["env"].(map[string]any)
	if env["CUB_CONTEXT"] != "bot" || env["CUB_CONFIG"] != "/agent/cfg" || env["FOO"] != "bar" {
		t.Errorf("env = %v", env)
	}
	perms := doc["permissions"].(map[string]any)
	if !strings.Contains(string(b), claudePathRule("Edit", own, false)) {
		t.Error("the agent can rewrite its own native profile")
	}
	if deny := perms["deny"].([]any); len(deny) != 3 || perms["allow"] == nil {
		t.Errorf("permissions = %v", perms)
	}
	if doc["sandbox"] == nil || doc["model"] != "opus" {
		t.Errorf("sandbox %v, model %v", doc["sandbox"], doc["model"])
	}
	if exists(filepath.Join(project, ".claude")) || exists(filepath.Join(app, "src", ".claude")) {
		t.Error("settings written outside the app's folder")
	}
	ex, _ := os.ReadFile(filepath.Join(project, ".git", "info", "exclude"))
	if !strings.Contains(string(ex), ".claude/settings.local.json") {
		t.Errorf("Git is not told to leave it out:\n%s", ex)
	}
	// Run again, nothing is doubled.
	if _, err := sessionsIn(agent, folder.dir); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(own)
	_ = json.Unmarshal(b, &doc)
	if n := len(doc["permissions"].(map[string]any)["deny"].([]any)); n != 3 {
		t.Errorf("deny doubled: %d", n)
	}
	ex, _ = os.ReadFile(filepath.Join(project, ".git", "info", "exclude"))
	if strings.Count(string(ex), ".claude/settings.local.json") != 1 {
		t.Errorf("exclude doubled:\n%s", ex)
	}
	// The file is noted beside the agent's settings, once, so that an update
	// of confighub mini can let these sessions read the new package.
	noted, _ := os.ReadFile(filepath.Join(filepath.Dir(agent), sessionsFile))
	if lines := strings.Split(strings.TrimSpace(string(noted)), "\n"); len(lines) != 1 || lines[0] != own {
		t.Errorf("noted %q", noted)
	}
}

// A new file says so.
func TestAgentSettingsNewFile(t *testing.T) {
	_, app := appRepo(t)
	said, err := sessionsIn(agentSettings(t), app)
	if err != nil || !strings.Contains(said, "settings.local.json, a new file") {
		t.Errorf("said %q, %v", said, err)
	}
}

// Run from the folder above the app's, where adopt is run, it takes the one
// folder below whose note names the app, and writes nothing in the folder it
// runs in. Agents ran it from there after adopt, and the next session in the
// app's folder could not reach the hub as the agent.
func TestAgentSettingsFromTheFolderAboveTheApp(t *testing.T) {
	project, app := appRepo(t)
	t.Chdir(project)
	folder, err := findAppFolder(notesArgs, "")
	if err != nil {
		t.Fatal(err)
	}
	if folder.dir != app {
		t.Fatalf("run from the folder above the app's, the folder found is %+v, not %s", folder, app)
	}
	if exists(filepath.Join(project, ".claude")) {
		t.Error("settings written in the parent folder")
	}
}

// Above two of the app's folders, such as two clones, it takes neither,
// writes nothing, and names both, with the command that names one.
func TestAgentSettingsNotFromAboveTwoAppFolders(t *testing.T) {
	project, app := appRepo(t)
	other := filepath.Join(project, "notes-copy")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, ".confighub-app"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	folder, err := findAppFolder(notesArgs, "")
	if err != nil {
		t.Fatal(err)
	}
	if folder.dir != "" {
		t.Fatalf("one of two app folders taken: %+v", folder)
	}
	said := folder.noFolder(agentCommand(notesArgs, "bot"))
	for _, want := range []string{"No folder's Claude Code settings were changed", project + " is not the folder of notes",
		app, other, "cub mini require-approval notes --variant live --agent bot --dir DIR"} {
		if !strings.Contains(said, want) {
			t.Errorf("said %q, without %q", said, want)
		}
	}

	// An unrelated folder, with no app below it: nothing found, and how to
	// name the folder.
	t.Chdir(t.TempDir())
	folder, _ = findAppFolder(notesArgs, "")
	if said := folder.noFolder(agentCommand(notesArgs, "bot")); folder.dir != "" || !strings.Contains(said, "--agent bot --dir DIR") {
		t.Errorf("%+v said %q", folder, said)
	}
}

// The folder of another app is not this app's.
func TestAgentSettingsNotInAnotherApp(t *testing.T) {
	_, app := appRepo(t)
	t.Chdir(app)
	folder, err := findAppFolder([]string{"billing", "--variant", "live"}, "")
	if err != nil || folder.dir != "" || !strings.Contains(folder.why, "the folder of the app notes, not billing") {
		t.Errorf("%+v %v", folder, err)
	}
}

// --dir names the app's folder from anywhere; a --dir that is not an app the
// hub holds, or holds another app, stops the command before anything changes.
func TestAgentSettingsDir(t *testing.T) {
	project, app := appRepo(t)
	t.Chdir(t.TempDir())
	if folder, err := findAppFolder(notesArgs, app); err != nil || folder.dir != app {
		t.Errorf("--dir app: %+v %v", folder, err)
	}
	if _, err := findAppFolder(notesArgs, project); err == nil || !strings.Contains(err.Error(), "is not an app the hub holds") || !strings.Contains(err.Error(), "Nothing was changed") {
		t.Errorf("--dir project: %v", err)
	}
	if _, err := findAppFolder([]string{"billing", "--variant", "live"}, app); err == nil || !strings.Contains(err.Error(), "the folder of the app notes, not billing") {
		t.Errorf("--dir another app: %v", err)
	}
	if _, err := findAppFolder(notesArgs, filepath.Join(project, "nowhere")); err == nil {
		t.Error("--dir a folder that is not there")
	}
}

// The command to give again keeps every argument, quoted where a shell needs it.
func TestAgentCommand(t *testing.T) {
	got := agentCommand([]string{"notes", "--variant", "live", "--from", "Jane Doe", "--after-check"}, "bot")
	if want := "cub mini require-approval notes --variant live --from 'Jane Doe' --after-check --agent bot"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestProfileRefreshFixesAbsoluteRulesAndKeepsExpertSettings(t *testing.T) {
	root := t.TempDir()
	own, person, pkg := filepath.Join(root, "agent"), filepath.Join(root, "owner [private]"), filepath.Join(root, "package")
	if err := os.MkdirAll(own, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(own, "claude-settings.json")
	old := map[string]any{"model": "opus", "env": map[string]any{"FOO": "bar", "CUB_MINI_FILE_SYNC": "0"}, "permissions": map[string]any{"allow": []string{"Bash(make:*)"}, "deny": []string{"Read(" + person + "/**)"}}, "sandbox": map[string]any{"enabled": true, "allowUnsandboxedCommands": true, "filesystem": map[string]any{"denyRead": []string{"/custom-private"}}, "network": map[string]any{"allowedDomains": []string{"example.test"}}}}
	data, _ := json.Marshal(old)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := claudeSettings(own, person, "bot", "http://127.0.0.1:1", pkg); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	env := doc["env"].(map[string]any)
	if doc["model"] != "opus" || env["FOO"] != "bar" || env["CUB_MINI_FILE_SYNC"] != "0" || env["CUB_CONTEXT"] != "bot" {
		t.Fatal("profile refresh lost expert settings or the assigned identity")
	}
	perms := doc["permissions"].(map[string]any)
	if !contains(stringsOfSetting(perms["deny"]), claudePathRule("Read", person, true)) || !contains(stringsOfSetting(perms["allow"]), "Bash(make:*)") {
		t.Fatal("native absolute read rule missing or expert rule lost")
	}
	sandbox := doc["sandbox"].(map[string]any)
	fs := sandbox["filesystem"].(map[string]any)
	network := sandbox["network"].(map[string]any)
	if sandbox["allowUnsandboxedCommands"] != false || network["allowLocalBinding"] != true || !contains(stringsOfSetting(network["allowedDomains"]), "example.test") || !contains(stringsOfSetting(fs["denyRead"]), "/custom-private") || !contains(stringsOfSetting(fs["denyRead"]), person) {
		t.Fatal("profile refresh lost custom boundaries or allowed an unsandboxed owner-key read")
	}
	if got := claudePathRule("Read", person, true); !strings.HasPrefix(got, "Read(//") || !strings.Contains(got, `\[private\]`) {
		t.Fatalf("native path is not literal and absolute: %s", got)
	}
}

func TestClaudeSettingsPreAllowsScopedProposeCubOnly(t *testing.T) {
	root := t.TempDir()
	own, person, pkg := filepath.Join(root, "agent"), filepath.Join(root, "owner"), filepath.Join(root, "package")
	if err := os.MkdirAll(own, 0o700); err != nil {
		t.Fatal(err)
	}
	path, _, err := claudeSettings(own, person, "bot", "http://127.0.0.1:1", pkg)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	perms := doc["permissions"].(map[string]any)
	allow := stringsOfSetting(perms["allow"])
	for _, want := range []string{
		"Bash(cub draft:*)",
		"Bash(cub unit update:*)",
		"Bash(cub variant promote:*)",
		"Bash(cub agent status:*)",
		"Bash(cub mini set:*)",
	} {
		if !contains(allow, want) {
			t.Errorf("expected scoped propose rule %q in permissions.allow: %v", want, allow)
		}
	}
	for _, forbidden := range []string{"approve", "revoke", "destroy", "delete", "deliver", "fly", "vercel", "kubectl", "git push"} {
		for _, rule := range allow {
			if strings.Contains(strings.ToLower(rule), forbidden) {
				t.Errorf("forbidden keyword %q appeared in permissions.allow rule %q", forbidden, rule)
			}
		}
	}
}
