package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The agent changes configuration with shell commands, not its edit tool: a
// sed -i on a file, and a new file written by the shell. Both are recorded.
func TestShellChanges(t *testing.T) {
	cfg, repo := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	t.Setenv("KUBECONFIG", "/nonexistent")
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@x"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	git("init", "-q")
	k8s := filepath.Join(repo, "k8s", "api.yaml")
	_ = os.MkdirAll(filepath.Dir(k8s), 0o755)
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0o644)
	git("add", "-A")
	git("commit", "-qm", "init")
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "sh1", repo
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	_ = os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("secrets.env\nnode_modules/\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "secrets.env"), []byte("LOG_LEVEL=warn\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(repo, "node_modules", "x"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, "node_modules", "x", "package.json"), []byte(`{"v": 1}`), 0o644)
	sed := "sed -i '' 's/replicas: 2/replicas: 3/' k8s/api.yaml && printf 'CACHE=on\\n' > .env"
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "three replicas, and the cache on"})
	send(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": sed}})
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 3\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, ".env"), []byte("CACHE=on\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main // changed\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "secrets.env"), []byte("LOG_LEVEL=debug\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "node_modules", "x", "package.json"), []byte(`{"v": 2}`), 0o644)
	_ = os.MkdirAll(filepath.Join(repo, RepoDir), 0o755)
	_ = os.WriteFile(filepath.Join(repo, RepoDir, "x.json"), []byte(`{"a": 1}`), 0o644)
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": sed}, "tool_response": map[string]any{"stdout": ""}})

	var out bytes.Buffer
	_ = Changes([]string{"--dir", repo}, &out)
	got := out.String()
	for _, want := range []string{"Deployment/api/spec.replicas                 2 → 3", ".env (Settings file)", "CACHE                                        (none) → on", "secrets.env (Settings file)", "LOG_LEVEL                                    warn → debug"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"main.go", RepoDir, "node_modules"} {
		if strings.Contains(got, not) {
			t.Errorf("records %s:\n%s", not, got)
		}
	}
}

// An earlier session turned the cache on and committed nothing. A later one
// turns it off again, once with sed and once by writing the whole file after
// reading it: each is a change from on, the file as it was, not from off, as
// Git's latest commit has it.
func TestChangesOverUncommittedWork(t *testing.T) {
	for _, how := range []string{"sed", "write"} {
		t.Run(how, func(t *testing.T) {
			cfg, repo := t.TempDir(), t.TempDir()
			t.Setenv("CUB_CONFIG", cfg)
			t.Setenv("CLAUDE_PROJECT_DIR", repo)
			git := func(args ...string) {
				if out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@x"}, args...)...).CombinedOutput(); err != nil {
					t.Fatalf("%v %s", err, out)
				}
			}
			env := filepath.Join(repo, ".env")
			_ = os.WriteFile(env, []byte("CACHE=off\nLOG_LEVEL=warn\n"), 0o644)
			git("init", "-q")
			git("add", "-A")
			git("commit", "-qm", "start")
			send := func(session string, ev map[string]any) {
				ev["session_id"], ev["cwd"] = session, repo
				b, _ := json.Marshal(ev)
				Hook(bytes.NewReader(b), io.Discard)
			}
			send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "cache on for the sale"})
			_ = os.WriteFile(env, []byte("CACHE=on\nLOG_LEVEL=warn\n"), 0o644)
			send("first", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": env, "old_string": "CACHE=off", "new_string": "CACHE=on"}})

			send("second", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "cache off and debug logging"})
			if how == "sed" {
				cmd := "sed -i '' -e 's/CACHE=on/CACHE=off/' -e 's/warn/debug/' .env"
				send("second", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}})
				_ = os.WriteFile(env, []byte("CACHE=off\nLOG_LEVEL=debug\n"), 0o644)
				send("second", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}, "tool_response": map[string]any{"stdout": ""}})
			} else {
				send("second", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": env}})
				_ = os.WriteFile(env, []byte("CACHE=off\nLOG_LEVEL=debug\n"), 0o644)
				send("second", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": env}, "tool_response": map[string]any{"type": "update"}})
			}
			var out bytes.Buffer
			_ = Changes([]string{"--dir", repo, "--why", "CACHE"}, &out)
			got := out.String()
			if !strings.Contains(got, "off → on") || !strings.Contains(got, "on → off") {
				t.Errorf("both changes to the cache are not recorded:\n%s", got)
			}
		})
	}
}

// A git checkout the agent runs puts a value back, but git did it, not the
// agent: the change is recorded as made by git, and nobody is told that an
// agent undid an earlier change.
func TestAGitCheckoutIsNotTheAgentsUndo(t *testing.T) {
	for _, want := range []string{"checkout", "stash", "switch", "reset", "pull"} {
		if got := movesTree("git -C . " + want + " -- k8s/api.yaml"); got != want {
			t.Errorf("movesTree(git %s) = %q", want, got)
		}
	}
	for _, line := range []string{"git stash create", "git stash list", "git log -p", "git diff", "sed -i '' s/a/b/ .env"} {
		if got := movesTree(line); got != "" {
			t.Errorf("movesTree(%q) = %q, want none", line, got)
		}
	}
	proj := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_TIPS", "")
	k8s := filepath.Join(proj, "k8s", "api.yaml")
	_ = os.MkdirAll(filepath.Dir(k8s), 0o755)
	write := func(replicas string) {
		if err := os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: "+replicas+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("2")
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=p", "-c", "user.email=p@example.com", "commit", "-qm", "first"}} {
		if out, err := exec.Command("git", append([]string{"-C", proj}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	send := func(id string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Friday's flash sale will quadruple traffic: give the api 4 replicas."})
	write("4")
	send("one", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 2", "new_string": "replicas: 4"}})
	send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done: 4 replicas for the sale."})

	cmd := "git checkout -- k8s/api.yaml"
	send("two", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Put the working tree back to the last commit."})
	send("two", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}})
	write("2")
	got := send("two", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}, "tool_response": map[string]any{"stdout": ""}})
	if strings.Contains(got, "puts back") {
		t.Errorf("told that an agent put back an earlier change, for a git checkout: %s", got)
	}
	data, _ := os.ReadFile(filepath.Join(Dir(), key(proj), "two", "entries.jsonl"))
	if !strings.Contains(string(data), "by git checkout, run by the agent") {
		t.Errorf("the change is not recorded as git's:\n%s", data)
	}
	if end := send("two", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Restored k8s/api.yaml from the last commit."}); strings.Contains(end, "puts back") || strings.Contains(end, "knowing why") {
		t.Errorf("a line about the agent's change, for a git checkout: %s", end)
	}
}

// The first-use guide stages .env without committing. A real Codex session
// picked Python to edit it, so the journal must get its baseline from the
// working tree, including when that file is untracked or ignored.
func TestCodexShellEnvBaseline(t *testing.T) {
	for _, setup := range []string{"staged", "untracked", "ignored", "restored"} {
		t.Run(setup, func(t *testing.T) {
			repo, cfg := t.TempDir(), t.TempDir()
			t.Setenv("CUB_CONFIG", cfg)
			t.Setenv("CLAUDE_PROJECT_DIR", "")
			t.Setenv("KUBECONFIG", "/nonexistent")
			const oldSecret = "topaz-old-synthetic-9876"
			const newSecret = "topaz-new-synthetic-5432"
			env := filepath.Join(repo, ".env")
			write := func(path, data string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			git := func(args ...string) {
				t.Helper()
				if out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=test", "-c", "user.email=t@example.org"}, args...)...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %s (%v)", args, out, err)
				}
			}
			command := "python3 edit-settings.py"
			send := func(eventName, prompt string) {
				t.Helper()
				b, err := json.Marshal(map[string]any{"session_id": "cache-trial", "cwd": repo, "hook_event_name": eventName, "prompt": prompt, "tool_name": "Bash", "tool_input": map[string]string{"command": command}})
				if err != nil {
					t.Fatal(err)
				}
				CodexHook(bytes.NewReader(b), io.Discard)
			}
			checkPrivate := func() {
				t.Helper()
				err := filepath.WalkDir(cfg, func(path string, info os.DirEntry, err error) error {
					if err != nil || info.IsDir() {
						return err
					}
					b, err := os.ReadFile(path)
					if bytes.Contains(b, []byte(oldSecret)) || bytes.Contains(b, []byte(newSecret)) {
						t.Errorf("a private value was stored in %s", filepath.Base(path))
					}
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			git("init", "-q")
			before := "CACHE=off\nLABEL=original\nAPI_TOKEN=" + oldSecret + "\n"
			write(env, before)
			switch setup {
			case "staged":
				git("add", ".env")
			case "ignored":
				write(filepath.Join(repo, ".gitignore"), ".env\n")
			case "restored":
				git("add", ".env")
				git("commit", "-qm", "baseline")
				send("UserPromptSubmit", "Change the label.")
				send("PreToolUse", "")
				write(env, strings.Replace(before, "original", "mine", 1))
				send("PostToolUse", "")
				git("restore", ".env")
			}
			const reason = "Turn the cache on for next week's sale."
			send("UserPromptSubmit", reason)
			send("PreToolUse", "")
			checkPrivate()
			write(env, "CACHE=on\nLABEL=original\nAPI_TOKEN="+newSecret+"\n")
			send("PostToolUse", "")
			checkPrivate()
			var why bytes.Buffer
			if err := Changes([]string{"--dir", repo, "--why", "CACHE"}, &why); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(why.String(), "off → on") || !strings.Contains(why.String(), reason) {
				t.Errorf("missing the value or its reason:\n%s", &why)
			}
			var token bytes.Buffer
			if err := Changes([]string{"--dir", repo, "--why", "API_TOKEN"}, &token); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(token.String(), "changed; it looks like a credential") {
				t.Errorf("missing masked credential change:\n%s", &token)
			}
			var labels bytes.Buffer
			if err := Changes([]string{"--dir", repo, "--why", "LABEL"}, &labels); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(labels.String(), reason) {
				t.Errorf("an earlier change was credited to the cache request:\n%s", &labels)
			}
		})
	}
}

func TestShellDoesNotFollowConfigLinksOutsideRepo(t *testing.T) {
	repo, outside := t.TempDir(), t.TempDir()
	dir := filepath.Join(repo, "app")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{dir, outside} {
		if err := os.WriteFile(filepath.Join(folder, ".env"), []byte("CACHE=off\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "app/.env"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s (%v)", args, out, err)
		}
	}
	if err := os.Rename(dir, filepath.Join(repo, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, found := configFiles(root)["app/.env"]; found {
		t.Fatal("shell hook selected a file outside the repository")
	}
}
