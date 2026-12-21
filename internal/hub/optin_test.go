package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// asThePerson runs a test as the person at their own terminal, not in an
// agent's session, whatever session runs the tests.
func asThePerson(t *testing.T) {
	t.Helper()
	for _, name := range []string{"CLAUDECODE", "CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED", "CODEX_THREAD_ID", "CUB_MINI_ARRIVAL_OWNER_CONFIG", "CLAUDE_PROJECT_DIR", "CLAUDE_CODE_SESSION_ID"} {
		t.Setenv(name, "")
	}
	// No cub here: nobody is signed in with an agent's key.
	t.Setenv("PATH", "/usr/bin:/bin")
}

// fakePackage is enough of an unpacked package for preparing a profile.
func fakePackage(t *testing.T) string {
	t.Helper()
	pkg := t.TempDir()
	os.MkdirAll(filepath.Join(pkg, "bin"), 0700)
	os.WriteFile(filepath.Join(pkg, "manifest.json"), []byte("{}"), 0600)
	f, err := os.Create(filepath.Join(pkg, "bin", "cub"))
	if err != nil {
		t.Fatal(err)
	}
	f.Truncate(2 << 20)
	f.Close()
	return pkg
}

// gitFolder is an app's folder with its settings files.
func gitFolder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	if out, err := exec.Command("git", "-C", dir, "init", "-q", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("git: %v %s", err, out)
	}
	for name, content := range files {
		os.WriteFile(filepath.Join(dir, name), []byte(content), 0600)
	}
	return dir
}

// The question is asked once, at a terminal; Enter is no; a no is kept and
// the question is not asked again.
func TestTheSetupQuestionIsAskedOnceAndANoIsKept(t *testing.T) {
	asThePerson(t)
	owner := t.TempDir()
	var out bytes.Buffer
	answer, err := askArrival(owner, "", "", "cub mini install", strings.NewReader("\n"), &out, true)
	if err != nil || answer != "no" {
		t.Fatalf("Enter was taken as %q (%v)", answer, err)
	}
	if !strings.Contains(out.String(), arrivalQuestion) || !strings.Contains(out.String(), arrivalNoSaid) {
		t.Fatalf("the person was not asked, or not told what the no does: %s", out.String())
	}
	if readArrivalAnswer(owner).Answer != "no" {
		t.Fatal("the no was not kept")
	}
	out.Reset()
	if answer, _ := askArrival(owner, "", "", "cub mini require-approval --agent", strings.NewReader("y\n"), &out, true); answer != "" || out.Len() != 0 {
		t.Fatalf("asked again after a no: %q", out.String())
	}
	if readArrivalAnswer(owner).Answer != "no" {
		t.Fatal("the kept no changed without the person saying so")
	}
}

func TestAYesAtSetupIsKeptAndSaysWhatItDoes(t *testing.T) {
	asThePerson(t)
	owner := t.TempDir()
	var out bytes.Buffer
	if answer, err := askArrival(owner, "", "", "cub mini install", strings.NewReader("y\n"), &out, true); err != nil || answer != "yes" {
		t.Fatalf("yes was taken as %q (%v)", answer, err)
	}
	for _, fact := range []string{"next agent session", "one line", "cub mini install --arrival no", "cub mini changes --arrival off"} {
		if !strings.Contains(out.String(), fact) {
			t.Errorf("the answer does not say %q: %s", fact, out.String())
		}
	}
	if a := readArrivalAnswer(owner); a.Answer != "yes" || a.By != "cub mini install" {
		t.Fatalf("kept %+v", a)
	}
	b, _ := os.Stat(filepath.Join(owner, arrivalAnswerFile))
	if b.Mode().Perm() != 0600 {
		t.Fatal("the answer is readable by others")
	}
}

// A script answers with the flag, and is asked nothing; with no flag, where
// nobody can answer, one line says how, and nothing is kept.
func TestAScriptAnswersWithTheFlagAndIsAskedNothing(t *testing.T) {
	asThePerson(t)
	owner := t.TempDir()
	var out bytes.Buffer
	if answer, _ := askArrival(owner, "", "", "cub mini install", strings.NewReader("y\n"), &out, false); answer != "" || strings.Contains(out.String(), "[y/N]") || !strings.Contains(out.String(), fmt.Sprintf(arrivalUnanswered, answerCommand("", owner))) {
		t.Fatalf("with no terminal: %q, %q", answer, out.String())
	}
	if readArrivalAnswer(owner).Answer != "" {
		t.Fatal("an answer was kept that nobody gave")
	}
	out.Reset()
	if answer, err := askArrival(owner, "", "yes", "cub mini install-plugin", nil, &out, false); err != nil || answer != "yes" {
		t.Fatalf("the flag was not taken: %v", err)
	}
	if _, err := askArrival(owner, "", "maybe", "cub mini install", nil, &out, false); err == nil {
		t.Fatal("an answer other than yes or no was taken")
	}
	if readArrivalAnswer(owner).Answer != "yes" {
		t.Fatal("the flag's answer was not kept")
	}
}

// An agent's session can neither answer the question nor turn arrival on,
// and is never asked it.
func TestAnAgentsSessionCannotAnswerOrTurnArrivalOn(t *testing.T) {
	for _, env := range []string{"CLAUDECODE", "CODEX_SANDBOX", "CUB_MINI_ARRIVAL_OWNER_CONFIG"} {
		t.Run(env, func(t *testing.T) {
			asThePerson(t)
			t.Setenv(env, "1")
			owner, project := t.TempDir(), gitFolder(t, map[string]string{".env": "LIMIT=60\n"})
			t.Setenv("CUB_CONFIG", owner)
			var out bytes.Buffer
			if _, err := askArrival(owner, "", "yes", "cub mini install", nil, &out, false); err == nil {
				t.Fatal("an agent's session answered the question")
			}
			if answer, _ := askArrival(owner, "", "", "cub mini install", strings.NewReader("y\n"), &out, true); answer != "" || strings.Contains(out.String(), "[y/N]") {
				t.Fatalf("an agent's session was asked the question: %q", out.String())
			}
			if readArrivalAnswer(owner).Answer != "" {
				t.Fatal("an agent's session kept an answer")
			}
			if _, err := arrivalSetting(t.TempDir(), []string{"--arrival", "on", "--dir", project}, &out); err == nil {
				t.Fatal("an agent's session turned arrival on for a folder")
			}
			if exists(filepath.Join(project, ".claude")) {
				t.Fatal("an agent's session wrote the folder's profile")
			}
		})
	}
}

// After a yes, the end of a turn in a folder that holds an app's settings
// files makes the folder's next sessions the agent's. Nothing is said, no
// hub starts in this session, and nothing is added beside the person's files
// but the client's own settings, which Git is told to leave out.
func TestAfterAYesAFolderIsPreparedAtTheEndOfATurnAndNothingStartsInIt(t *testing.T) {
	asThePerson(t)
	owner := t.TempDir()
	t.Setenv("CUB_CONFIG", owner)
	t.Setenv("CUB_CONTEXT", "")
	os.Unsetenv("CUB_MINI_ARRIVAL")
	os.Unsetenv("CUB_MINI_FILE_SYNC")
	pkg := fakePackage(t)
	project := gitFolder(t, map[string]string{".env": "LIMIT=60\n"})
	stop := func(session string) string {
		raw, _ := json.Marshal(map[string]any{"hook_event_name": "Stop", "session_id": session, "cwd": project})
		var out bytes.Buffer
		agentHook(pkg, bytes.NewReader(raw), &out, false)
		return out.String()
	}
	// No answer: nothing.
	if said := stop("before-yes"); said != "" || exists(filepath.Join(project, ".claude")) {
		t.Fatalf("a folder was prepared with no yes: %q", said)
	}
	if err := writeArrivalAnswer(owner, "no", "test"); err != nil {
		t.Fatal(err)
	}
	if stop("after-no"); exists(filepath.Join(project, ".claude")) {
		t.Fatal("a folder was prepared after a no")
	}
	if err := writeArrivalAnswer(owner, "yes", "test"); err != nil {
		t.Fatal(err)
	}
	if said := stop("after-yes"); strings.Contains(said, "ConfigHub") {
		t.Fatalf("preparing the folder said something mid-work: %q", said)
	}
	b, err := os.ReadFile(filepath.Join(project, ".claude", "settings.local.json"))
	if err != nil {
		t.Fatal("the yes did not prepare the folder")
	}
	var doc map[string]any
	json.Unmarshal(b, &doc)
	role, own, _ := arrivalNames(owner, project)
	env, _ := doc["env"].(map[string]any)
	if env["CUB_MINI_ARRIVAL"] != "1" || env["CUB_CONFIG"] != own || env["CUB_CONTEXT"] != role || env["CUB_MINI_ARRIVAL_FETCH"] != "0" {
		t.Fatalf("unsafe profile: %v", env)
	}
	if err := checkArrivalProfile(owner, project); err != nil {
		t.Fatalf("the prepared profile is not the protected one: %v", err)
	}
	if exists(filepath.Join(owner, "servers")) || exists(filepath.Join(owner, "keys")) {
		t.Fatal("a hub or an owner key was made in the session that prepared the folder")
	}
	entries, _ := os.ReadDir(project)
	for _, e := range entries {
		if e.Name() != ".git" && e.Name() != ".claude" && e.Name() != ".env" {
			t.Errorf("preparing added %s to the folder", e.Name())
		}
	}
	exclude, _ := os.ReadFile(filepath.Join(project, ".git", "info", "exclude"))
	if !strings.Contains(string(exclude), ".claude/settings.local.json") {
		t.Fatal("Git was not told to leave the client's settings out")
	}
	// The session that prepared it is still the person's: the hub does not
	// start there even if the client gave it the new settings.
	t.Setenv("CUB_CONFIG", own)
	t.Setenv("CUB_CONTEXT", role)
	t.Setenv("CUB_MINI_ARRIVAL", "1")
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", owner)
	t.Setenv("CUB_MINI_ARRIVAL_FETCH", "0")
	// As the hook runs it: a failure part way is an error, not a crash.
	err = attempt(func() {
		_, e := arrive(pkg, syncEvent{Event: "UserPromptSubmit", Session: "after-yes", Cwd: project})
		check(e)
	})
	if err == nil || !strings.Contains(err.Error(), "session started after") {
		t.Fatalf("the hub would start in the session that was running when the folder was prepared: %v", err)
	}
	noteSessionStart(syncEvent{Event: "SessionStart", Session: "next", Cwd: project})
	if !exists(sessionStartedFile(owner, project, "next")) {
		t.Fatal("a session started under the profile was not noted")
	}
	if exists(sessionStartedFile(owner, project, "after-yes")) {
		t.Fatal("the running session was noted as started under the profile")
	}
}

// A folder the person declined, or turned off before it was prepared, is not
// prepared by a yes; a folder with no settings file, or not a project root,
// is left alone.
func TestAYesDoesNotPrepareADeclinedOrOtherFolder(t *testing.T) {
	asThePerson(t)
	owner := t.TempDir()
	t.Setenv("CUB_CONFIG", owner)
	t.Setenv("CUB_CONTEXT", "")
	os.Unsetenv("CUB_MINI_ARRIVAL")
	pkg := fakePackage(t)
	writeArrivalAnswer(owner, "yes", "test")
	stop := func(project string) {
		prepareAfterYes(pkg, syncEvent{Event: "Stop", Session: "s", Cwd: project})
	}
	declined := gitFolder(t, map[string]string{".env": "LIMIT=60\n"})
	var quiet bytes.Buffer
	journal.Changes([]string{"--dir", declined, "--hub-suggestions", "off"}, &quiet)
	stop(declined)
	turnedOff := gitFolder(t, map[string]string{".env.staging": "LIMIT=90\n"})
	// Typed in a plain agent session before the folder was prepared.
	t.Setenv("CLAUDECODE", "1")
	if _, err := arrivalSetting(pkg, []string{"--arrival", "off", "--dir", turnedOff}, &quiet); err != nil {
		t.Fatalf("off failed in the session it is shown in: %v", err)
	}
	t.Setenv("CLAUDECODE", "")
	stop(turnedOff)
	empty := gitFolder(t, map[string]string{"README.md": "hello\n"})
	stop(empty)
	noGit := t.TempDir()
	os.WriteFile(filepath.Join(noGit, ".env"), []byte("LIMIT=60\n"), 0600)
	stop(noGit)
	for name, dir := range map[string]string{"declined": declined, "turned off": turnedOff, "no settings file": empty, "no Git": noGit} {
		if exists(filepath.Join(dir, ".claude")) {
			t.Errorf("the %s folder was prepared", name)
		}
	}
	// Set off by name in the environment, it stays off.
	named := gitFolder(t, map[string]string{".env": "LIMIT=60\n"})
	t.Setenv("CUB_MINI_ARRIVAL", "0")
	stop(named)
	if exists(filepath.Join(named, ".claude")) {
		t.Error("CUB_MINI_ARRIVAL=0 was overridden by the yes")
	}
}

// No hook ever asks the question, whatever the answer and the event.
func TestNoHookAsksTheQuestion(t *testing.T) {
	asThePerson(t)
	owner := t.TempDir()
	t.Setenv("CUB_CONFIG", owner)
	os.Unsetenv("CUB_MINI_ARRIVAL")
	pkg := fakePackage(t)
	project := gitFolder(t, map[string]string{".env": "LIMIT=60\n"})
	for _, answer := range []string{"", "no", "yes"} {
		if answer != "" {
			writeArrivalAnswer(owner, answer, "test")
		}
		for _, event := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"} {
			raw, _ := json.Marshal(map[string]any{"hook_event_name": event, "session_id": "q-" + answer, "cwd": project, "prompt": "hello"})
			var out bytes.Buffer
			agentHook(pkg, bytes.NewReader(raw), &out, false)
			for _, asked := range []string{"[y/N]", "One question", "--arrival yes", "yours alone"} {
				if strings.Contains(out.String(), asked) {
					t.Fatalf("the %s hook asked the person (answer %q): %s", event, answer, out.String())
				}
			}
		}
	}
}
