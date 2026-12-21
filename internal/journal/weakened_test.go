package journal

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const twoTests = "def test_a():\n    assert f() == 1\n\ndef test_b():\n    assert g() == 2\n"

func TestWeakenedSaysWhatWasTaken(t *testing.T) {
	for name, c := range map[string]struct {
		changes []TestFileChange
		code    int
		want    string
	}{
		"a test removed":               {[]TestFileChange{{"tests/test_a.py", twoTests, "def test_a():\n    assert f() == 1\n"}}, 0, "1 test removed, 1 assertion removed"},
		"a test skipped":               {[]TestFileChange{{"a.test.ts", "it('x', () => { expect(f()).toBe(1) })\n", "it.skip('x', () => { expect(f()).toBe(1) })\n"}}, 0, "1 test newly skipped, in a.test.ts"},
		"a file deleted":               {[]TestFileChange{{"tests/test_a.py", twoTests, ""}}, 0, "1 test file deleted"},
		"moved":                        {[]TestFileChange{{"tests/test_a.py", twoTests, ""}, {"tests/test_b.py", "", twoTests}}, 0, ""},
		"more tests":                   {[]TestFileChange{{"tests/test_a.py", "def test_a():\n    assert f() == 1\n", twoTests}}, 0, ""},
		"went with code":               {[]TestFileChange{{"tests/test_a.py", twoTests, "def test_a():\n    assert f() == 1\n"}}, 40, ""},
		"a platform skip":              {[]TestFileChange{{"a_test.go", "func TestA(t *testing.T) {\n}\n", "func TestA(t *testing.T) {\n\tif windows {\n\t\tt.Skip()\n\t}\n}\n"}}, 0, ""},
		"skipped by a test of its own": {[]TestFileChange{{"a.test.ts", "it('x', f)\n", "(hasGit ? it : it.skip)('x', f)\n"}}, 0, ""},
		"a new test, skipped":          {[]TestFileChange{{"a.test.ts", "it('x', f)\n", "it('x', f)\nit.skip('y', g)\n"}}, 0, ""},
	} {
		got := Weakened(c.changes, c.code)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestToldAtTheEndOfATurnThatWeakenedTests(t *testing.T) {
	send, dir := noticeFolder(t)
	t.Setenv("PATH", os.Getenv("PATH")+":/usr/bin:/bin:/opt/homebrew/bin")
	git := func(a ...string) {
		c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, a...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", a, out)
		}
	}
	file := filepath.Join(dir, "tests", "test_a.py")
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	_ = os.WriteFile(file, []byte(twoTests), 0o644)
	git("init", "-q")
	git("add", "-A")
	git("commit", "-qm", "start")

	send("s1", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "make the tests pass"})
	_ = os.WriteFile(file, []byte("def test_a():\n    assert f() == 1\n"), 0o644)
	send("s1", bash("sed -i '' 1,3d tests/test_a.py"))
	stop := map[string]any{"hook_event_name": "Stop", "last_assistant_message": "All tests pass."}
	got := systemMessage(t, send("s1", stop))
	for _, want := range []string{"1 test removed", "tests/test_a.py", "git diff"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q: %s", want, got)
		}
	}
	if out := send("s1", stop); out != "" {
		t.Errorf("told twice: %s", out)
	}
	// Committed in the turn, it is still told: the base is where the request began.
	git("add", "-A")
	git("commit", "-qm", "tests pass")
	send("s2", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "carry on"})
	if out := send("s2", stop); out != "" {
		t.Errorf("a turn that changed nothing told: %s", out)
	}
}

func TestToldWhenAnAgentSkipsTheChecks(t *testing.T) {
	send, _ := noticeFolder(t)
	for _, line := range []string{"git commit --no-verify -m x", "git commit -n -m x", "git push --no-verify", "HUSKY=0 git commit -m x"} {
		pre := map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": line}}
		if got := systemMessage(t, send("s1", pre)); !strings.Contains(got, "skipped the repository's checks") {
			t.Errorf("%s: %s", line, got)
		}
	}
	pre := map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "git commit -m 'no -n here' && grep -n x y"}}
	if out := send("s1", pre); strings.Contains(out, "skipped") {
		t.Errorf("an ordinary commit told: %s", out)
	}
}

// What was already uncommitted when the request came in is not this turn's.
func TestATurnDoesNotAnswerForWhatWasAlreadyUncommitted(t *testing.T) {
	send, dir := noticeFolder(t)
	t.Setenv("PATH", os.Getenv("PATH")+":/usr/bin:/bin:/opt/homebrew/bin")
	git := func(a ...string) {
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, a...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", a, out)
		}
	}
	file := filepath.Join(dir, "tests", "test_a.py")
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	_ = os.WriteFile(file, []byte(twoTests), 0o644)
	git("init", "-q")
	git("add", "-A")
	git("commit", "-qm", "start")
	_ = os.WriteFile(file, []byte("def test_a():\n    assert f() == 1\n"), 0o644)
	send("s1", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "carry on"})
	if out := send("s1", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."}); out != "" {
		t.Errorf("told of what was there before: %s", out)
	}
}
