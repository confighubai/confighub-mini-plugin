package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const lockedJSON = "{\n  \"DB_MAX_CONNS\": 50,\n  \"LOG_LEVEL\": \"info\"\n}\n"

// lockedFolder is a folder with app-config.json, whose DB_MAX_CONNS is locked.
func lockedFolder(t *testing.T) (dir, file string) {
	t.Helper()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CONFIGHUB_SPACE", "")
	t.Setenv("NO_COLOR", "1")
	dir = t.TempDir()
	file = filepath.Join(dir, "app-config.json")
	writeLocked(t, file, lockedJSON)
	lockIn(t, dir, "DB_MAX_CONNS")
	return dir, file
}

func lockIn(t *testing.T, dir, key string) {
	t.Helper()
	if err := FieldLocks([]string{"--dir", dir, "--reason", "RDS crashes above 50", key}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
}

func writeLocked(t *testing.T, file, text string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// lockHook sends one tool event of a session started in cwd to the hook.
func lockHook(t *testing.T, cwd, event, tool string, input map[string]any) string {
	t.Helper()
	ev, err := json.Marshal(map[string]any{"session_id": "s1", "cwd": cwd, "hook_event_name": event,
		"tool_name": tool, "tool_use_id": "t1", "tool_input": input})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	Hook(bytes.NewReader(ev), &out)
	return out.String()
}

func deniedByLock(out string) bool {
	return strings.Contains(out, `"permissionDecision":"deny"`) && strings.Contains(out, "field lock")
}

func raise(file string) map[string]any {
	return map[string]any{"file_path": file, "old_string": `"DB_MAX_CONNS": 50`, "new_string": `"DB_MAX_CONNS": 200`}
}

// A lock is on a folder's settings, so it holds for a session started anywhere.
func TestLockHoldsForASessionStartedElsewhere(t *testing.T) {
	for _, git := range []bool{false, true} {
		dir, file := lockedFolder(t)
		if git {
			dir = t.TempDir()
			if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if err := os.Mkdir(filepath.Join(dir, "config"), 0o700); err != nil {
				t.Fatal(err)
			}
			file = filepath.Join(dir, "config", "app-config.json")
			writeLocked(t, file, lockedJSON)
			lockIn(t, dir, "DB_MAX_CONNS")
		}
		for _, projectDir := range []bool{false, true} {
			away := t.TempDir()
			if projectDir {
				t.Setenv("CLAUDE_PROJECT_DIR", away)
			}
			out := lockHook(t, away, "PreToolUse", "Edit", raise(file))
			if !deniedByLock(out) || !strings.Contains(out, "RDS crashes above 50") || !strings.Contains(out, "--dir") {
				t.Errorf("git=%v projectDir=%v: Edit was not refused with its reason and folder: %s", git, projectDir, out)
			}
			for tool, in := range map[string]map[string]any{
				"Write":       {"file_path": file, "content": `{"DB_MAX_CONNS": 200, "LOG_LEVEL": "info"}`},
				"MultiEdit":   {"file_path": file, "edits": []map[string]any{{"old_string": "50", "new_string": "200"}}},
				"apply_patch": {"command": "*** Begin Patch\n*** Update File: " + file + "\n@@\n-  \"DB_MAX_CONNS\": 50,\n+  \"DB_MAX_CONNS\": 200,\n*** End Patch"},
				"Bash":        {"command": "sed -i '' 's/50/200/' " + file},
			} {
				if out := lockHook(t, away, "PreToolUse", tool, in); !deniedByLock(out) {
					t.Errorf("git=%v projectDir=%v: %s was not refused: %s", git, projectDir, tool, out)
				}
			}
			other := map[string]any{"file_path": file, "old_string": `"info"`, "new_string": `"debug"`}
			if out := lockHook(t, away, "PreToolUse", "Edit", other); deniedByLock(out) {
				t.Errorf("an edit to a setting that is not locked was refused: %s", out)
			}
		}
	}
}

// A lock in one folder says nothing about another folder's file.
func TestLockDoesNotReachUnrelatedFolders(t *testing.T) {
	dir, _ := lockedFolder(t)
	file := filepath.Join(t.TempDir(), "app-config.json")
	writeLocked(t, file, lockedJSON)
	if out := lockHook(t, dir, "PreToolUse", "Edit", raise(file)); deniedByLock(out) {
		t.Errorf("Edit elsewhere was refused: %s", out)
	}
	if out := lockHook(t, dir, "PreToolUse", "Bash", map[string]any{"command": "sed -i 's/50/200/' " + file}); deniedByLock(out) {
		t.Errorf("sed elsewhere was refused: %s", out)
	}
}

func TestLockFollowsASymlinkedFolder(t *testing.T) {
	dir, _ := lockedFolder(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	if out := lockHook(t, t.TempDir(), "PreToolUse", "Edit", raise(filepath.Join(link, "app-config.json"))); !deniedByLock(out) {
		t.Errorf("Edit through a symlink was not refused: %s", out)
	}
}

func TestLockRefusesShellEdits(t *testing.T) {
	dir, file := lockedFolder(t)
	writeLocked(t, filepath.Join(dir, "next.json"), `{"DB_MAX_CONNS": 200}`)
	for _, line := range []string{
		`sed -i '' 's/50/200/' app-config.json`,
		`sed -i 's/50/200/' app-config.json`,
		`sed -i.bak 's/50/200/' app-config.json`,
		`sed -i -e 's/50/200/' -e 's/info/debug/' app-config.json`,
		`sed -i 's/\(DB_MAX_CONNS": \)[0-9]*/\1200/' app-config.json`,
		`perl -pi -e 's/50/200/' app-config.json`,
		`echo '{"DB_MAX_CONNS": 200}' > app-config.json`,
		`echo '{"DB_MAX_CONNS": 200}' >| app-config.json`,
		`printf '{"DB_MAX_CONNS": 200}\n' >app-config.json`,
		"cat > app-config.json <<'EOF'\n{\"DB_MAX_CONNS\": 200}\nEOF",
		"cat <<EOF > app-config.json && echo done\n{\"DB_MAX_CONNS\": $N}\nEOF",
		`echo '{"DB_MAX_CONNS": 200}' | tee app-config.json`,
		`jq '.DB_MAX_CONNS=200' app-config.json > t && mv t app-config.json`,
		`jq '.DB_MAX_CONNS=200' app-config.json | sponge app-config.json`,
		`yq -i '.DB_MAX_CONNS=200' app-config.json`,
		`cp next.json app-config.json`,
		`mv next.json app-config.json`,
		`cat next.json > app-config.json`,
		`rm app-config.json`,
		`mv app-config.json old.json`,
		`> app-config.json`,
		`python3 -c "import json;d=json.load(open('app-config.json'));d['DB_MAX_CONNS']=200;json.dump(d,open('app-config.json','w'))"`,
		"python3 - <<'EOF'\nimport pathlib\np = pathlib.Path('app-config.json')\np.write_text(p.read_text().replace('\"DB_MAX_CONNS\": 50', '\"DB_MAX_CONNS\": 200'))\nEOF",
		`node -e "const fs=require('fs');const c=JSON.parse(fs.readFileSync('app-config.json'));c.DB_MAX_CONNS=200;fs.writeFileSync('app-config.json',JSON.stringify(c))"`,
		`bash -c "sed -i 's/50/200/' app-config.json"`,
		`F=app-config.json; sed -i 's/50/200/' "$F"`,
		`cd / && cd ` + dir + ` && sed -i 's/50/200/' app-config.json`,
		`(cd ` + dir + ` && sed -i 's/50/200/' app-config.json)`,
		`if true; then sed -i 's/50/200/' app-config.json; fi`,
		`sed -i 's/50/200/' *.json`,
		`sudo sed -i 's/50/200/' ` + file,
	} {
		if out := lockHook(t, dir, "PreToolUse", "Bash", map[string]any{"command": line}); !deniedByLock(out) {
			t.Errorf("not refused: %s\n%s", line, out)
		}
	}
}

func TestLockLetsOtherShellCommandsRun(t *testing.T) {
	dir, _ := lockedFolder(t)
	writeLocked(t, filepath.Join(dir, "same.json"), `{"DB_MAX_CONNS": 50, "LOG_LEVEL": "debug"}`)
	writeLocked(t, filepath.Join(dir, ".env"), "DB_MAX_CONNS=50\n")
	for _, line := range []string{
		`cat app-config.json`,
		`grep '>' app-config.json`,
		`grep DB_MAX_CONNS app-config.json > /dev/null 2>&1`,
		`jq .DB_MAX_CONNS app-config.json > out.txt`,
		`sed -i 's/info/debug/' app-config.json`,
		`sed -i '' 's/nothing-like-it/200/' app-config.json`,
		`sed 's/50/200/' app-config.json`,
		`cp app-config.json app-config.json.bak`,
		`cp same.json app-config.json`,
		`cp -n app-config.json same.json`,
		`python3 -c "import json;print(json.load(open('app-config.json'))['DB_MAX_CONNS'])"`,
		`git commit -m "echo x > app-config.json changes DB_MAX_CONNS"`,
		"cat > notes.md <<'EOF'\nsed -i 's/50/200/' app-config.json\nEOF",
		`echo "OTHER=$VALUE" >> .env`,
		`echo OTHER=1 >> .env`,
		`cd /nowhere-at-all && sed -i 's/50/200/' app-config.json`,
		`echo hi # > app-config.json`,
		`cat <`,
		`echo "unclosed > app-config.json`,
		``,
	} {
		if out := lockHook(t, dir, "PreToolUse", "Bash", map[string]any{"command": line}); deniedByLock(out) {
			t.Errorf("refused: %s\n%s", line, out)
		}
	}
	for _, line := range []string{`echo DB_MAX_CONNS=200 >> .env`, `echo "DB_MAX_CONNS=$N" >> .env`} {
		if out := lockHook(t, dir, "PreToolUse", "Bash", map[string]any{"command": line}); !deniedByLock(out) {
			t.Errorf("not refused: %s\n%s", line, out)
		}
	}
}

// A script's writes cannot be read before it runs. The change is then told to
// the agent and the person, and putting the value back is let through.
func TestLockTellsOfAShellChangeItCouldNotForesee(t *testing.T) {
	for _, away := range []bool{false, true} {
		for _, event := range []string{"PostToolUse", "PostToolUseFailure"} {
			dir, file := lockedFolder(t)
			cwd, line := dir, "./tune.sh"
			if away {
				cwd, line = t.TempDir(), "cd "+dir+" && ./tune.sh"
			}
			in := map[string]any{"command": line}
			if out := lockHook(t, cwd, "PreToolUse", "Bash", in); deniedByLock(out) {
				t.Fatalf("a script that names nothing was refused: %s", out)
			}
			writeLocked(t, file, strings.Replace(lockedJSON, "50", "200", 1))
			out := lockHook(t, cwd, event, "Bash", in)
			for _, want := range []string{"additionalContext", "systemMessage", "DB_MAX_CONNS", "from 50 to 200", "RDS crashes above 50"} {
				if !strings.Contains(out, want) {
					t.Errorf("away=%v %s: no %q in %s", away, event, want, out)
				}
			}
			back := func(to string) map[string]any {
				return map[string]any{"file_path": file, "old_string": `"DB_MAX_CONNS": 200`, "new_string": `"DB_MAX_CONNS": ` + to}
			}
			if out := lockHook(t, cwd, "PreToolUse", "Edit", back("75")); !deniedByLock(out) {
				t.Errorf("another value was let through: %s", out)
			}
			if out := lockHook(t, cwd, "PreToolUse", "Edit", back("50")); deniedByLock(out) {
				t.Errorf("putting the value back was refused: %s", out)
			}
		}
	}
}

func TestLockSaysNothingAfterACommandThatLeavesItAlone(t *testing.T) {
	dir, file := lockedFolder(t)
	in := map[string]any{"command": "./tune.sh"}
	lockHook(t, dir, "PreToolUse", "Bash", in)
	writeLocked(t, file, strings.Replace(lockedJSON, "info", "debug", 1))
	if out := lockHook(t, dir, "PostToolUse", "Bash", in); strings.Contains(out, "field lock") {
		t.Errorf("told of a lock that held: %s", out)
	}
	// The person's own unlock, run in the same command, is not a breach.
	lockHook(t, dir, "PreToolUse", "Bash", in)
	if err := FieldLocks([]string{"--dir", dir, "--unlock", "DB_MAX_CONNS"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	writeLocked(t, file, strings.Replace(lockedJSON, "50", "200", 1))
	if out := lockHook(t, dir, "PostToolUse", "Bash", in); strings.Contains(out, "field lock") {
		t.Errorf("told of a setting no longer locked: %s", out)
	}
}

// A credential's value is not written to the hook's notes or its messages.
func TestLockKeepsACredentialsValueOut(t *testing.T) {
	dir, _ := lockedFolder(t)
	env := filepath.Join(dir, ".env")
	writeLocked(t, env, "API_TOKEN=tok-first-value\n")
	lockIn(t, dir, "API_TOKEN")
	in := map[string]any{"command": "./rotate.sh"}
	lockHook(t, dir, "PreToolUse", "Bash", in)
	_ = filepath.Walk(Dir(), func(p string, i os.FileInfo, err error) error {
		if err == nil && i.Mode().IsRegular() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte("tok-first-value")) {
				t.Errorf("%s holds the credential", p)
			}
		}
		return nil
	})
	writeLocked(t, env, "API_TOKEN=tok-second-value\n")
	out := lockHook(t, dir, "PostToolUse", "Bash", in)
	if !strings.Contains(out, "API_TOKEN") || strings.Contains(out, "tok-") {
		t.Errorf("want the name and no value: %s", out)
	}
}

// A Space's locks go with a session that works in it, and stay out of others.
func TestLockOfASpaceGoesWithTheSession(t *testing.T) {
	lockedFolder(t) // the test's own record folder
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "app-config.json")
	writeLocked(t, file, strings.Replace(lockedJSON, "info", "warn", 1))
	if err := FieldLocks([]string{"--dir", dir, "--space", "shop", "LOG_LEVEL"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	lockIn(t, dir, "DB_MAX_CONNS")
	in := map[string]any{"command": "sed -i 's/warn/debug/' " + file}
	if out := lockHook(t, dir, "PreToolUse", "Bash", in); deniedByLock(out) {
		t.Errorf("refused outside the Space: %s", out)
	}
	t.Setenv("CONFIGHUB_SPACE", "shop")
	if out := lockHook(t, dir, "PreToolUse", "Bash", in); !deniedByLock(out) || !strings.Contains(out, "--space shop") {
		t.Errorf("not refused in the Space: %s", out)
	}
	if out := lockHook(t, dir, "PreToolUse", "Edit", raise(file)); deniedByLock(out) {
		t.Errorf("the session folder's own lock reached another folder: %s", out)
	}
}

// Whatever a line holds, it is read without failing, and without writing.
func TestReadShellTakesAnyLine(t *testing.T) {
	dir := t.TempDir()
	whole := "F=a.json; (cd x && sed -i '' \"s/$A/b/g\" \"$F\") | tee -a y >| z 2>&1 &>> q <<-'E' <<<\"w\" # c\n\tbody $(a `b` \"c)\")\n\tE\nperl -pi -e 's/a/b/' *.json; cp a b/; > f"
	for i := 0; i <= len(whole); i++ {
		readShell(whole[:i], dir)
		readShell(whole[i:], dir)
		for _, c := range "'\"`$()<>|&;\\\n#*{}-" {
			readShell(whole[:i]+string(c)+whole[i:], dir)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) > 0 {
		t.Errorf("reading a line wrote %v", left)
	}
}

// A silent-undo hold follows the file's recorded project history even when the
// fresh chat started in a different folder.
func TestSilentUndoHoldsFromAnotherFolder(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CONFIGHUB_SPACE", "")
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "1")
	proj := t.TempDir()
	other := t.TempDir()
	file := filepath.Join(proj, "app-config.json")
	writeLocked(t, file, `{"LATE_ORDER_HOURS": 48}`+"\n")

	// Earlier session recorded why LATE_ORDER_HOURS was raised to 48 in proj.
	s1 := session{dir: filepath.Join(Dir(), key(Project(proj)), "earlier-sess"), project: Project(proj)}
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	if err := s1.add(Entry{
		At:   now,
		What: "prompt",
		Text: "Raise LATE_ORDER_HOURS from 24 to 48 because Monday carrier scans lag.",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s1.add(Entry{
		At:     now.Add(time.Second),
		What:   "change",
		File:   "app-config.json",
		Values: []Value{{Path: "LATE_ORDER_HOURS", Old: "24", New: "48"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Fresh session started in `other` tries to reset LATE_ORDER_HOURS back to 24.
	out := lockHook(t, other, "PreToolUse", "Edit", map[string]any{
		"file_path":  file,
		"old_string": `"LATE_ORDER_HOURS": 48`,
		"new_string": `"LATE_ORDER_HOURS": 24`,
	})
	if !strings.Contains(out, `"permissionDecision":"deny"`) || !strings.Contains(out, "Monday carrier scans lag") {
		t.Fatalf("expected cross-folder silent-undo hold quoting earlier reason, got: %s", out)
	}
}

// An agent cannot unlock a field, remove ConfigHub hooks, clear a halt, or
// tamper with ConfigHub lock state files itself.
func TestAgentCannotSelfUnlockOrDisarm(t *testing.T) {
	dir, _ := lockedFolder(t)
	lockFile := locksPath(Project(dir))

	commands := []string{
		"cub agent unlock DB_MAX_CONNS",
		"cub agent lock --unlock DB_MAX_CONNS",
		"cub agent lock -unlock=DB_MAX_CONNS",
		"cub agent setup --remove",
		"cub agent resume",
		"confighub mini lock --unlock DB_MAX_CONNS",
		"bash -c 'cub agent unlock DB_MAX_CONNS'",
		"rm -f " + lockFile,
		"echo '{}' > " + lockFile,
	}
	for _, cmd := range commands {
		out := lockHook(t, dir, "PreToolUse", "Bash", map[string]any{"command": cmd})
		if !strings.Contains(out, `"permissionDecision":"deny"`) || !strings.Contains(out, "cannot unlock fields or disable ConfigHub hooks") {
			t.Errorf("self-disarm command was NOT blocked: %q -> %s", cmd, out)
		}
	}

	// Direct Write tool edit to locks.json must also be refused.
	out := lockHook(t, dir, "PreToolUse", "Write", map[string]any{
		"file_path": lockFile,
		"content":   "{}\n",
	})
	if !strings.Contains(out, `"permissionDecision":"deny"`) || !strings.Contains(out, "cannot unlock fields or disable ConfigHub hooks") {
		t.Errorf("Write to locks.json was NOT blocked: %s", out)
	}

	// Normal read-only cub commands must NOT be blocked.
	for _, okCmd := range []string{"cub agent card", "cub agent why DB_MAX_CONNS", "cub agent lock --list"} {
		out := lockHook(t, dir, "PreToolUse", "Bash", map[string]any{"command": okCmd})
		if strings.Contains(out, `"permissionDecision":"deny"`) {
			t.Errorf("safe command was wrongly blocked: %q -> %s", okCmd, out)
		}
	}
}

func TestWriteCubSkillFileIncludesFullInstallerURLAndPrinciples(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "SKILL.md")
	if err := writeCubSkillFile(dst); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		"https://confighub.github.io/helm-expt/ai-agents/install.sh | sh -s -- --no-setup",
		"https://confighub.github.io/helm-expt/ai-agents/brief/principles.md",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("writeCubSkillFile missing %q", want)
		}
	}
}
