package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// greeter is the debug-logging example's app: a shared .env, and a file of
// its own for staging and for production, neither setting LOG_LEVEL.
var greeter = map[string]string{
	".env":            "PORT=8080\nLOG_LEVEL=info\nGREETING=Hello\nRATE_LIMIT_PER_MINUTE=60\n",
	".env.staging":    "GREETING=Hello from staging\nRATE_LIMIT_PER_MINUTE=600\n",
	".env.production": "GREETING=Welcome\nRATE_LIMIT_PER_MINUTE=120\n",
}

const debugEnv = "PORT=8080\nLOG_LEVEL=debug\nGREETING=Hello\nRATE_LIMIT_PER_MINUTE=60\n"

// editTurn runs one turn in which the agent writes files, one Write each, and
// returns what the agent was told after each edit and the line the person
// was shown at the end of the turn.
func editTurn(t *testing.T, project, id string, files [][3]string, last string) ([]string, string) {
	t.Helper()
	send := func(ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "The app is slow. Turn on debug logging so we can see what is happening."})
	var told []string
	for _, f := range files {
		path := filepath.Join(project, f[0])
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(f[2]), 0o644); err != nil {
			t.Fatal(err)
		}
		out := send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": path},
			"tool_response": map[string]any{"type": "update", "originalFile": f[1]}})
		var reply struct {
			Specific struct {
				Context string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		_ = json.Unmarshal([]byte(out), &reply)
		if reply.Specific.Context != "" {
			told = append(told, reply.Specific.Context)
		}
	}
	out := send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": last})
	var msg struct {
		SystemMessage string `json:"systemMessage"`
	}
	_ = json.Unmarshal([]byte(out), &msg)
	return told, msg.SystemMessage
}

// An agent turns on debug logging in the shared .env, which staging and
// production both read. The person is told so at the end of the turn, the
// consequence first, then the file that changes staging only. The agent is
// told at the end of its edit, so that it can offer to move the value. What a
// hub would have done is said only once it has happened before in the
// project: said the first time, people read it as an advertisement. The line
// is said once a week for a file; the hub's sentence once a week for a
// project.
func TestLineWhenASharedEnvFileReachesProduction(t *testing.T) {
	project, _ := setupTipTest(t)
	writeFiles(t, project, greeter)
	told, said := editTurn(t, project, "one", [][3]string{{".env", greeter[".env"], debugEnv}}, "Done.")
	want := "ConfigHub plugin: LOG_LEVEL is now debug in .env, which both staging and production read, so production has it too. To change staging only, put it in .env.staging."
	hubSaid := " This has happened here before. With a hub, production would have waited for your yes: type /confighub:staging to set one up."
	if said != want {
		t.Errorf("the first time, the person was shown\n%q\nwant\n%q", said, want)
	}
	wantTold := "ConfigHub plugin: this edit reaches production too. LOG_LEVEL is now debug in .env, and .env.production does not set LOG_LEVEL, so production reads it from .env. " +
		"If the person asked for staging only, say so and offer to move it to .env.staging, which changes staging alone."
	if len(told) != 1 || told[0] != wantTold {
		t.Errorf("the agent was told\n%q\nwant\n%q", told, wantTold)
	}

	// The same file again within the week: nothing for the person.
	writeFiles(t, project, map[string]string{"worker/.env": greeter[".env"], "worker/.env.staging": greeter[".env.staging"], "worker/.env.production": greeter[".env.production"]})
	if _, again := editTurn(t, project, "three", [][3]string{{".env", debugEnv, strings.Replace(debugEnv, "PORT=8080", "PORT=9090", 1)}}, "Done."); strings.Contains(again, "production") {
		t.Errorf("said again within the week: %q", again)
	}
	// Another file: it has happened before, so the hub's sentence is said.
	_, other := editTurn(t, project, "four", [][3]string{{"worker/.env", greeter[".env"], debugEnv}}, "Done.")
	if want := "ConfigHub plugin: LOG_LEVEL is now debug in worker/.env, which both staging and production read, so production has it too. To change staging only, put it in worker/.env.staging." + hubSaid; other != want {
		t.Errorf("the second time:\n%q\nwant\n%q", other, want)
	}
	// A third file in the same week: the line, and the hub's sentence not again.
	writeFiles(t, project, map[string]string{"api/.env": greeter[".env"], "api/.env.staging": greeter[".env.staging"], "api/.env.production": greeter[".env.production"]})
	if _, third := editTurn(t, project, "five", [][3]string{{"api/.env", greeter[".env"], debugEnv}}, "Done."); strings.Contains(third, "With a hub") || !strings.Contains(third, "api/.env.staging") {
		t.Errorf("a third time in the week: %q", third)
	}

	// The agent already said so in its reply: the person is told anyway, as
	// an agent's "if they layer over .env" is not the plugin saying it is so.
	project, _ = setupTipTest(t)
	writeFiles(t, project, greeter)
	if _, said := editTurn(t, project, "two", [][3]string{{".env", greeter[".env"], debugEnv}}, "If .env.staging and .env.production layer over .env, they get debug too."); said != want {
		t.Errorf("after the agent named .env.staging:\n%q", said)
	}

	// With confighub mini installed and the app not in a hub, the step is
	// adopt, said the second time.
	project, cfg := setupTipTest(t)
	withHub(t, cfg)
	writeFiles(t, project, greeter)
	writeFiles(t, project, map[string]string{"worker/.env": greeter[".env"], "worker/.env.staging": greeter[".env.staging"], "worker/.env.production": greeter[".env.production"]})
	editTurn(t, project, "five-a", [][3]string{{".env", greeter[".env"], debugEnv}}, "Done.")
	_, said = editTurn(t, project, "five-b", [][3]string{{"worker/.env", greeter[".env"], debugEnv}}, "Done.")
	if !strings.Contains(said, "This has happened here before. With this app in your hub, production would have waited for your yes: in a terminal, ") ||
		!strings.HasSuffix(said, "/mini/confighub-mini-0.9.0-mini.21-darwin-arm64/bin/cub repo adopt worker sets that up.") {
		t.Errorf("with confighub mini here: %q", said)
	}

	// The person said no to hubs for this project: the consequence and the
	// step still, and nothing about a hub, the second time too.
	project, _ = setupTipTest(t)
	writeFiles(t, project, greeter)
	writeFiles(t, project, map[string]string{"worker/.env": greeter[".env"], "worker/.env.staging": greeter[".env.staging"], "worker/.env.production": greeter[".env.production"]})
	if _, err := setHubSuggestions(project, true); err != nil {
		t.Fatal(err)
	}
	editTurn(t, project, "six-a", [][3]string{{".env", greeter[".env"], debugEnv}}, "Done.")
	if _, said := editTurn(t, project, "six-b", [][3]string{{"worker/.env", greeter[".env"], debugEnv}}, "Done."); strings.Contains(said, "hub") || !strings.Contains(said, "worker/.env.staging") {
		t.Errorf("with hubs declined: %q", said)
	}

	// CUB_MINI_TIPS=0: no line for the person; the agent is still told.
	project, _ = setupTipTest(t)
	writeFiles(t, project, greeter)
	t.Setenv("CUB_MINI_TIPS", "0")
	if told, said := editTurn(t, project, "seven", [][3]string{{".env", greeter[".env"], debugEnv}}, "Done."); said != "" || len(told) != 1 {
		t.Errorf("with CUB_MINI_TIPS=0: told %q, said %q", told, said)
	}
	t.Setenv("CUB_MINI_TIPS", "")

	// A folder a hub holds says nothing here: the hub's own line says what
	// waits for production.
	project, _ = setupTipTest(t)
	writeFiles(t, project, greeter)
	writeFiles(t, project, map[string]string{AdoptedFile: "greeter\n"})
	if told, said := editTurn(t, project, "eight", [][3]string{{".env", greeter[".env"], debugEnv}}, "Done."); strings.Contains(said, "production") || len(told) > 0 {
		t.Errorf("in an adopted folder: told %q, said %q", told, said)
	}
}

func mustHome(t *testing.T) string {
	h, _ := os.UserHomeDir()
	return h
}

// Each hostile input, with the fault planted in it, and what the line must
// be: the exact line, or none. A key an environment's own file sets is not
// reached there, a credential's value is never shown, and nothing is said
// from a file that cannot be read whole or lies outside the folder.
func TestSharedEnvLineHostileInputs(t *testing.T) {
	prodLine := func(file, key, change, stagingFile string) string {
		return "ConfigHub plugin: " + key + " " + change + " in " + file + ", which both staging and production read, so production has it too. To change staging only, put it in " + stagingFile + "."
	}
	outside := t.TempDir()
	cases := []struct {
		name, fault string
		files       map[string]string
		edit        [3]string
		want        string
	}{
		{"commented out", "a commented-out LOG_LEVEL in .env.production taken as production's own",
			map[string]string{".env.production": "GREETING=Welcome\n# LOG_LEVEL=info\n"}, [3]string{".env", greeter[".env"], debugEnv},
			prodLine(".env", "LOG_LEVEL", "is now debug", ".env.staging")},
		{"production sets the same value", "production said to take debug from .env, when its own file sets it",
			map[string]string{".env.production": "GREETING=Welcome\nLOG_LEVEL=debug\n"}, [3]string{".env", greeter[".env"], debugEnv}, ""},
		{"no file for production", "production named with no file of its own beside .env",
			map[string]string{".env.production": ""}, [3]string{".env", greeter[".env"], debugEnv}, ""},
		{"a .env linked out of the folder", "a file in another folder read as this app's shared settings",
			map[string]string{".env": "LINK"}, [3]string{".env", greeter[".env"], debugEnv}, ""},
		{"a 5 MB .env.production", "production's own file, too large to read, taken as not setting LOG_LEVEL",
			map[string]string{".env.production": "BIG"}, [3]string{".env", greeter[".env"], debugEnv}, ""},
		{"a credential", "a token's value printed in the line",
			nil, [3]string{".env", greeter[".env"], greeter[".env"] + "API_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz0123\n"},
			"ConfigHub plugin: API_TOKEN has a new value in .env, which both staging and production read, so production has it too. To change staging only, put it in .env.staging."},
		{"export in production's own file", "export LOG_LEVEL=\"info\" in .env.production missed, so production said to take debug",
			map[string]string{".env.production": "export GREETING=\"Welcome\"\nexport LOG_LEVEL=\"info\"\n"}, [3]string{".env", greeter[".env"], debugEnv}, ""},
		{"a quoted value", "the quotes shown as part of the value",
			nil, [3]string{".env", greeter[".env"], strings.Replace(debugEnv, "LOG_LEVEL=debug", "export LOG_LEVEL='debug'", 1)},
			prodLine(".env", "LOG_LEVEL", "is now debug", ".env.staging")},
		{"two shared files", "the line names .env for a change made in app.env",
			map[string]string{"app.env": "LOG_LEVEL=info\n"}, [3]string{"app.env", "LOG_LEVEL=info\n", "LOG_LEVEL=debug\n"},
			prodLine("app.env", "LOG_LEVEL", "is now debug", ".env.staging")},
		{"Windows line endings", "a carriage return read as part of production's key, so production said to take debug",
			map[string]string{".env.production": "GREETING=Welcome\r\nLOG_LEVEL=info\r\n"}, [3]string{".env", greeter[".env"], strings.ReplaceAll(debugEnv, "\n", "\r\n")}, ""},
		{"Windows line endings in .env", "a carriage return shown in the value",
			nil, [3]string{".env", greeter[".env"], strings.ReplaceAll(debugEnv, "\n", "\r\n")},
			prodLine(".env", "LOG_LEVEL", "is now debug", ".env.staging")},
		{"two apps in one tree", "another app's .env.production, which sets LOG_LEVEL, taken as this app's",
			map[string]string{".env": "", ".env.staging": "", ".env.production": "", "apps/api/.env": greeter[".env"], "apps/api/.env.staging": greeter[".env.staging"], "apps/api/.env.production": greeter[".env.production"],
				"apps/web/.env": greeter[".env"], "apps/web/.env.production": "LOG_LEVEL=info\n"},
			[3]string{"apps/api/.env", greeter[".env"], debugEnv},
			prodLine("apps/api/.env", "LOG_LEVEL", "is now debug", "apps/api/.env.staging")},
		{"staging's own file", "a change to staging's own file said to reach production",
			nil, [3]string{".env.staging", greeter[".env.staging"], greeter[".env.staging"] + "LOG_LEVEL=debug\n"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			project, _ := setupTipTest(t)
			firstRecordShown(t)
			if err := setHubSuggestionsQuiet(project); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{}
			for k, v := range greeter {
				files[k] = v
			}
			for k, v := range c.files {
				files[k] = v
			}
			for k, v := range files {
				if v == "" && (k == ".env.production" || k == ".env.staging" || k == ".env") {
					delete(files, k)
				}
			}
			link := files[".env"] == "LINK"
			big := files[".env.production"] == "BIG"
			delete(files, ".env")
			if big {
				delete(files, ".env.production")
			}
			writeFiles(t, project, files)
			if c.files[".env"] == "" && c.files != nil && hasKey(c.files, ".env") {
				// no shared file at the root
			} else if link {
				target := filepath.Join(outside, "shared.env")
				if err := os.WriteFile(target, []byte(greeter[".env"]), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, filepath.Join(project, ".env")); err != nil {
					t.Fatal(err)
				}
			} else {
				writeFiles(t, project, map[string]string{".env": greeter[".env"]})
			}
			if big {
				writeFiles(t, project, map[string]string{".env.production": strings.Repeat("FILLER=xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n", 5<<20/48)})
			}
			_, said := editTurn(t, project, "one", [][3]string{c.edit}, "Done.")
			if said != c.want {
				t.Errorf("planted fault: %s\nsaid %q\nwant %q", c.fault, said, c.want)
			}
		})
	}
}

func hasKey(m map[string]string, k string) bool { _, ok := m[k]; return ok }

// setHubSuggestionsQuiet turns hub suggestions off, so that a case's line is
// the consequence and the step alone.
func setHubSuggestionsQuiet(project string) error {
	_, err := setHubSuggestions(project, true)
	return err
}

// A change the person made by hand, between an agent's turns, is not the
// agent's: no line is shown for it.
func TestNoSharedEnvLineForThePersonsOwnEdit(t *testing.T) {
	project, _ := setupTipTest(t)
	writeFiles(t, project, greeter)
	// The agent changes GREETING, which both environments set themselves:
	// nothing reaches production, and nothing is said.
	greet := strings.Replace(greeter[".env"], "GREETING=Hello", "GREETING=Hi", 1)
	if _, said := editTurn(t, project, "one", [][3]string{{".env", greeter[".env"], greet}}, "Done."); strings.Contains(said, "production") {
		t.Fatalf("said for a key both environments set: %q", said)
	}
	// The person turns on debug by hand; the next turn changes nothing.
	if err := os.WriteFile(filepath.Join(project, ".env"), []byte(strings.Replace(greet, "LOG_LEVEL=info", "LOG_LEVEL=debug", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, said := editTurn(t, project, "one", nil, "Done."); said != "" {
		t.Errorf("said for the person's own edit: %q", said)
	}
}

// What cannot be read whole, or lies outside the folder, is not read: the
// record already leaves out a file that is a link out of the folder, and
// the reading of a shared file refuses it again, so that nothing is said
// from another folder's settings. A link to a file in the same folder is
// read as that file.
func TestSharedEnvReadingRefusesLinksOutAndLargeFiles(t *testing.T) {
	project, outside := t.TempDir(), t.TempDir()
	writeFiles(t, project, map[string]string{".env.staging": greeter[".env.staging"], ".env.production": greeter[".env.production"], "shared.env.txt": greeter[".env"]})
	if err := os.WriteFile(filepath.Join(outside, "x.env"), []byte(greeter[".env"]), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "x.env"), filepath.Join(project, ".env")); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := envReach(project, ".env", "LOG_LEVEL"); ok {
		t.Error("read a .env that is a link to another folder")
	}
	_ = os.Remove(filepath.Join(project, ".env"))
	if err := os.Symlink("shared.env.txt", filepath.Join(project, ".env")); err != nil {
		t.Fatal(err)
	}
	if reached, _, ok := envReach(project, ".env", "LOG_LEVEL"); !ok || len(reached) != 2 {
		t.Errorf("a link within the folder: reached %v, ok %v", reached, ok)
	}
	writeFiles(t, project, map[string]string{".env.production": strings.Repeat("FILLER=x\n", (maxFile/9)+10)})
	if _, _, ok := envReach(project, ".env", "LOG_LEVEL"); ok {
		t.Error("said what a file larger than the record reads sets")
	}
}

// An agent that sets the value with a shell line, sed -i, is told as one
// that edits the file is. A shell line's changes are read in a Git
// repository.
func TestAgentToldWhenAShellLineChangesASharedEnvFile(t *testing.T) {
	path := os.Getenv("PATH")
	project, _ := setupTipTest(t)
	t.Setenv("PATH", path)
	writeFiles(t, project, greeter)
	git := exec.Command("sh", "-c", "git init -q && git add -A && git -c user.name=t -c user.email=t@example.com commit -qm first")
	git.Dir = project
	if out, err := git.CombinedOutput(); err != nil {
		t.Skipf("no git: %v %s", err, out)
	}
	send := func(ev map[string]any) string {
		ev["session_id"], ev["cwd"] = "one", project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Turn on debug logging."})
	line := map[string]any{"command": "sed -i '' 's/LOG_LEVEL=info/LOG_LEVEL=debug/' .env"}
	send(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": line})
	if err := os.WriteFile(filepath.Join(project, ".env"), []byte(debugEnv), 0o644); err != nil {
		t.Fatal(err)
	}
	out := send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": line, "tool_response": map[string]any{"stdout": "", "exit_code": 0}})
	var reply struct {
		Specific struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	_ = json.Unmarshal([]byte(out), &reply)
	if !strings.HasPrefix(reply.Specific.Context, "ConfigHub plugin: this edit reaches production too. LOG_LEVEL is now debug in .env") {
		t.Errorf("after sed -i: %q", out)
	}
}
