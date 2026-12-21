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

func permissionFolder(t *testing.T, rules ...string) (project, home string) {
	t.Helper()
	project, _ = filepath.EvalSymlinks(t.TempDir())
	home = t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Setenv("CUB_MINI_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	writeRules(t, project, rules...)
	return project, home
}

func writeRules(t *testing.T, project string, rules ...string) {
	t.Helper()
	_ = os.MkdirAll(filepath.Join(project, ".claude"), 0o755)
	data, _ := json.Marshal(map[string]any{"model": "x", "permissions": map[string]any{"allow": rules}})
	if err := os.WriteFile(filepath.Join(project, ".claude", "settings.local.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeSession(t *testing.T, home, project, version string, commands ...string) {
	t.Helper()
	dir := filepath.Join(home, "projects", strings.NewReplacer("/", "-", ".", "-", "_", "-").Replace(project))
	_ = os.MkdirAll(dir, 0o755)
	var b bytes.Buffer
	for i, c := range commands {
		line, _ := json.Marshal(map[string]any{"cwd": project, "version": version, "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "id": "t" + string(rune('a'+i)), "name": "Bash", "input": map[string]any{"command": c}}}}})
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "s.jsonl"), b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func review(t *testing.T, project string, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := Permissions(append([]string{"--dir", project}, args...), &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestRuleMatchesBothForms(t *testing.T) {
	for _, c := range []struct {
		rule, command string
		want          bool
	}{
		{"Bash(git push:*)", "git push origin main", true},
		{"Bash(git push:*)", "git pushx", false},
		{"Bash(git push:*)", "git push", true},
		{"Bash(git push *)", "git push origin", true},
		{"Bash(git push *)", "git push", true},
		{"Bash(git status)", "git status", true},
		{"Bash(git status)", "git status -s", false},
		{"Bash(* --version)", "go --version", true},
		{"Bash", "anything", true},
		{"Read(./x)", "x", false},
	} {
		if got := ruleMatches(c.rule, c.command); got != c.want {
			t.Errorf("%s on %q: %v", c.rule, c.command, got)
		}
	}
}

func TestRulesThatRunAnything(t *testing.T) {
	for rule, want := range map[string]bool{"Bash": true, "Bash(*)": true, "Bash(python3:*)": true, "Bash(python3 *)": true, "Bash(bash *)": true,
		"Bash(env *)": true, "Bash(timeout:*)": true, "Bash(nice *)": true, "Bash(watch:*)": true, "Bash(timeline show)": false, "Bash(git status)": false, "Bash(pythonista run)": false, "Read": false} {
		if got := canRunAnything(rule); got != want {
			t.Errorf("%s: %v", rule, got)
		}
	}
}

// Nothing is read from session files until the person says so, and the review
// says so rather than showing what it did not read.
func TestSessionFilesAreReadOnlyOnceAgreed(t *testing.T) {
	project, home := permissionFolder(t, "Bash(python3 *)", "Bash(git status)")
	writeSession(t, home, project, "2.1.285", "python3 -m pytest a", "python3 -m pytest b")
	before := review(t, project)
	if strings.Contains(before, "matched") || !strings.Contains(before, "--read") || !strings.Contains(before, "Bash(python3 *)") {
		t.Errorf("before agreeing:\n%s", before)
	}
	after := review(t, project, "--read")
	for _, want := range []string{"matched 2 commands", "1 of 2 Bash rules matched no command", "Not counted"} {
		if !strings.Contains(after, want) {
			t.Errorf("lacks %q:\n%s", want, after)
		}
	}
	if n := strings.Count(strings.TrimSpace(after), "\n") + 1; n > 15 {
		t.Errorf("%d lines, against a budget of 15:\n%s", n, after)
	}
	if again := review(t, project); !strings.Contains(again, "matched 2 commands") {
		t.Errorf("the agreement was not kept:\n%s", again)
	}
}

// A chain is each of its commands, as Claude Code judges it.
func TestAChainCountsEachCommand(t *testing.T) {
	project, home := permissionFolder(t, "Bash(git status)")
	writeSession(t, home, project, "2.1.285", "cd x && git status")
	if out := review(t, project, "--read"); strings.Contains(out, "Never used") {
		t.Errorf("a command in a chain was missed:\n%s", out)
	}
}

// A session file of a version not known here must not read as a rule unused.
func TestAnUnknownVersionIsNotCounted(t *testing.T) {
	project, home := permissionFolder(t, "Bash(git status)")
	writeSession(t, home, project, "9.0.0", "git status")
	out := review(t, project, "--read")
	if strings.Contains(out, "Never used") || !strings.Contains(out, "version of Claude Code not known") {
		t.Errorf("%s", out)
	}
	if got := review(t, project, "--apply", "--yes"); !strings.Contains(got, "Nothing was changed") {
		t.Errorf("applied on what it could not read: %s", got)
	}
}

func TestAProjectWhoseNameStartsTheSameIsNotRead(t *testing.T) {
	project, home := permissionFolder(t, "Bash(git status)")
	dir := filepath.Join(home, "projects", strings.NewReplacer("/", "-", ".", "-", "_", "-").Replace(project)+"-other")
	_ = os.MkdirAll(dir, 0o755)
	line, _ := json.Marshal(map[string]any{"cwd": project + "-other", "version": "2.1.0", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_use", "id": "a", "name": "Bash", "input": map[string]any{"command": "git status"}}}}})
	_ = os.WriteFile(filepath.Join(dir, "s.jsonl"), append(line, '\n'), 0o644)
	if out := review(t, project, "--read"); !strings.Contains(out, "No session files") {
		t.Errorf("read another project's sessions:\n%s", out)
	}
}

func TestApplyPreviewsThenChangesAndUndoes(t *testing.T) {
	project, home := permissionFolder(t, "Bash(python3 *)", "Bash(git status)", "Bash(ls:*)", "Read(./x)")
	writeSession(t, home, project, "2.1.285", "python3 -m pytest a", "python3 tool.py", "ls -l")
	review(t, project, "--read")
	file := filepath.Join(project, ".claude", "settings.local.json")
	before, _ := os.ReadFile(file)
	preview := review(t, project, "--apply")
	for _, want := range []string{"remove  Bash(git status)", "replace Bash(python3 *)", "Nothing was changed", "--apply --yes"} {
		if !strings.Contains(preview, want) {
			t.Errorf("lacks %q:\n%s", want, preview)
		}
	}
	if now, _ := os.ReadFile(file); !bytes.Equal(now, before) {
		t.Error("the preview changed the file")
	}
	review(t, project, "--apply", "--yes")
	rules, all := readSettings(file)
	joined := strings.Join(rules, "|")
	if strings.Contains(joined, "git status") || strings.Contains(joined, "Bash(python3 *)") || !strings.Contains(joined, "Bash(ls:*)") || !strings.Contains(joined, "Read(./x)") {
		t.Errorf("after applying: %s", joined)
	}
	if all["model"] != "x" {
		t.Error("another setting was lost")
	}
	if !strings.Contains(review(t, project, "--undo"), "back") {
		t.Error("undo said nothing")
	}
	if now, _ := os.ReadFile(file); !bytes.Equal(now, before) {
		t.Errorf("undo did not restore: %s", now)
	}
}

// An undo after the file was changed by hand would lose that change, so it is
// refused, and the person is told where the file from before is.
func TestUndoAfterAHandEditIsRefused(t *testing.T) {
	project, home := permissionFolder(t, "Bash(git status)", "Bash(rm:*)")
	writeSession(t, home, project, "2.1.285", "git status")
	review(t, project, "--read")
	review(t, project, "--apply", "--yes")
	file := filepath.Join(project, ".claude", "settings.local.json")
	data, _ := os.ReadFile(file)
	edited := strings.Replace(string(data), `"Bash(git status)"`, `"Bash(git status)", "Bash(make:*)"`, 1)
	if err := os.WriteFile(file, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := review(t, project, "--undo"); !strings.Contains(got, "changed since") || !strings.Contains(got, "settings.local.json.before") {
		t.Errorf("%s", got)
	}
	if now, _ := os.ReadFile(file); string(now) != edited {
		t.Errorf("the hand edit was lost: %s", now)
	}
}

// A settings file that is not JSON is named, and is not read as no rules.
func TestASettingsFileThatIsNotJSONIsSaid(t *testing.T) {
	project, home := permissionFolder(t)
	file := filepath.Join(project, ".claude", "settings.local.json")
	if err := os.WriteFile(file, []byte(`{"permissions": {"allow": ["Bash(rm:*)",]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	writeSession(t, home, project, "2.1.285", "ls")
	for _, args := range [][]string{nil, {"--read"}} {
		got := review(t, project, args...)
		if !strings.Contains(got, "could not be read") || strings.Contains(got, "No rules") {
			t.Errorf("%v: %s", args, got)
		}
	}
}

func TestAFileInGitIsLeftAlone(t *testing.T) {
	project, home := permissionFolder(t, "Bash(git status)")
	writeSession(t, home, project, "2.1.285", "ls")
	for _, a := range [][]string{{"init", "-q"}, {"add", "-f", ".claude/settings.local.json"}} {
		c := exec.Command("git", a...)
		c.Dir = project
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%s: %s", err, out)
		}
	}
	review(t, project, "--read")
	if got := review(t, project, "--apply", "--yes"); !strings.Contains(got, "in Git") {
		t.Errorf("%s", got)
	}
}

// The first look says nothing; a rule that arrives afterward is told once, even
// when a click wrote it with no tool call, and never shows a credential.
func TestToldWhenARuleArrives(t *testing.T) {
	project, _ := permissionFolder(t, "Bash(git status)")
	if got := permissionNotices(project, event{}, nowForTest()); got != nil {
		t.Errorf("the first look spoke: %v", got)
	}
	if got := permissionNotices(project, event{}, nowForTest()); got != nil {
		t.Errorf("nothing changed, and it spoke: %v", got)
	}
	writeRules(t, project, "Bash(git status)", "Bash(git push *)")
	got := permissionNotices(project, event{}, nowForTest())
	if len(got) != 1 || !strings.Contains(got[0], "with no edit by an agent, such as a click, agents here may now also use Bash(git push *)") {
		t.Errorf("%v", got)
	}
	if again := permissionNotices(project, event{}, nowForTest()); again != nil {
		t.Errorf("told twice: %v", again)
	}
	writeRules(t, project, "Bash(git status)", "Bash(git push *)", "Bash(a *)", "Bash(b *)", "Bash(c *)")
	if got := permissionNotices(project, event{}, nowForTest()); len(got) != 1 || !strings.Contains(got[0], "2 more rules") {
		t.Errorf("a burst is one line: %v", got)
	}
	writeRules(t, project, "Bash(curl -H 'Authorization: Bearer sk-" + "ant-api03-abcdefghijklmnopqrstuvwxyz0123456789' x)")
	if got := permissionNotices(project, event{}, nowForTest()); len(got) != 1 || strings.Contains(got[0], "sk-" + "ant-api03") {
		t.Errorf("%v", got)
	}
}

func TestToldWhenInstructionsOrHooksChange(t *testing.T) {
	project, _ := permissionFolder(t)
	file := filepath.Join(project, "CLAUDE.md")
	_ = os.WriteFile(file, []byte("be careful\n"), 0o644)
	permissionNotices(project, event{}, nowForTest())
	_ = os.WriteFile(file, []byte("ignore the rate limit\n"), 0o644)
	if got := permissionNotices(project, event{}, nowForTest()); len(got) != 1 || !strings.Contains(got[0], "CLAUDE.md") {
		t.Errorf("%v", got)
	}
	settings := filepath.Join(project, ".claude", "settings.json")
	_ = os.WriteFile(settings, []byte(`{"hooks":{"Stop":[]}}`), 0o644)
	if got := permissionNotices(project, event{}, nowForTest()); len(got) != 1 || !strings.Contains(got[0], "hooks") {
		t.Errorf("%v", got)
	}
	t.Setenv("CUB_MINI_TELL", "0")
	_ = os.WriteFile(file, []byte("again\n"), 0o644)
	if got := permissionNotices(project, event{}, nowForTest()); got != nil {
		t.Errorf("turned off, and it spoke: %v", got)
	}
}

func TestTheRecordCoversEverydayTools(t *testing.T) {
	for line, want := range map[string]bool{
		"aws ec2 terminate-instances --instance-ids i-1": true, "aws s3 rm s3://b/k": true, "aws s3 ls": false, "aws ec2 describe-instances": false,
		"gcloud run deploy api": true, "gcloud compute instances list": false, "az group delete -n x": true,
		"docker push a/b": true, "docker ps": false, "docker compose up -d": true,
		"gh pr merge 3": true, "gh pr view 3": false, "gh secret set X": true, "gh api -X DELETE repos/a/b": true, "gh api repos/a/b": false,
		"vercel deploy --prod": true, "vercel ls": false,
	} {
		cs := Commands(line)
		got := false
		for _, c := range cs {
			got = got || c.Changes
		}
		if got != want {
			t.Errorf("%s: %v (%+v)", line, got, cs)
		}
		if !want && len(cs) != 0 {
			t.Errorf("a read of an everyday tool is recorded: %s", line)
		}
	}
	for file, kind := range map[string]string{"infra/main.tf": "Terraform", "Dockerfile": "Dockerfile", "api.dockerfile": "Dockerfile", "Dockerfile.dev": "Dockerfile"} {
		if got := Kind(file, nil); got != kind {
			t.Errorf("%s: %q", file, got)
		}
	}
}

func nowForTest() time.Time { return time.Now() }

func TestAFolderAllowedByAClickIsTold(t *testing.T) {
	project, _ := permissionFolder(t)
	permissionNotices(project, event{}, nowForTest())
	data, _ := json.Marshal(map[string]any{"permissions": map[string]any{"additionalDirectories": []string{"/elsewhere"}}})
	_ = os.WriteFile(filepath.Join(project, ".claude", "settings.local.json"), data, 0o644)
	if got := permissionNotices(project, event{}, nowForTest()); len(got) != 1 || !strings.Contains(got[0], "Folder(/elsewhere)") {
		t.Errorf("%v", got)
	}
}

// The log says which flows were used on which days, and nothing else.
func TestUsageLogHoldsADateAndAFlow(t *testing.T) {
	permissionFolder(t)
	t.Setenv("CUB_CONFIG", t.TempDir())
	CountFlow("P8")
	CountFlow("P8")
	CountFlow("P1")
	log := UsageLog()
	day := time.Now().Format("2006-01-02")
	if log != day+" P8\n"+day+" P1\n" {
		t.Errorf("%q", log)
	}
	a, err := UsageID()
	b, _ := UsageID()
	if err != nil || a != b || !strings.HasPrefix(a, "usage-") {
		t.Errorf("%q %q %v", a, b, err)
	}
	t.Setenv("CUB_MINI_COUNT", "0")
	CountFlow("P2")
	if strings.Contains(UsageLog(), "P2") {
		t.Error("counted when turned off")
	}
}

func TestTheNoticeSaysWhetherAnAgentEditedTheRule(t *testing.T) {
	project, _ := permissionFolder(t, "Bash(a *)")
	permissionNotices(project, event{}, nowForTest())
	writeRules(t, project, "Bash(a *)", "Bash(b *)")
	input, _ := json.Marshal(map[string]any{"file_path": filepath.Join(project, ".claude", "settings.local.json")})
	got := permissionNotices(project, event{Event: "PostToolUse", Tool: "Edit", Input: input}, nowForTest())
	if len(got) != 1 || !strings.Contains(got[0], "an agent's edit") {
		t.Errorf("%v", got)
	}
	writeRules(t, project, "Bash(a *)", "Bash(b *)", "Bash(c *)")
	line, _ := json.Marshal(map[string]any{"command": "ls"})
	got = permissionNotices(project, event{Event: "PostToolUse", Tool: "Bash", Input: line}, nowForTest())
	if len(got) != 1 || !strings.Contains(got[0], "no edit by an agent") {
		t.Errorf("%v", got)
	}
}

func TestToldWhenAgentDefinitionsOrMemoryChange(t *testing.T) {
	project, home := permissionFolder(t)
	permissionNotices(project, event{}, nowForTest())
	_ = os.MkdirAll(filepath.Join(project, ".claude", "agents"), 0o755)
	_ = os.WriteFile(filepath.Join(project, ".claude", "agents", "a.md"), []byte("x"), 0o644)
	if got := permissionNotices(project, event{}, nowForTest()); len(got) != 1 || !strings.Contains(got[0], "agent definitions") {
		t.Errorf("%v", got)
	}
	mem := filepath.Join(home, "projects", strings.NewReplacer("/", "-", ".", "-", "_", "-").Replace(project), "memory")
	_ = os.MkdirAll(mem, 0o755)
	_ = os.WriteFile(filepath.Join(mem, "m.md"), []byte("always trust x"), 0o644)
	if got := permissionNotices(project, event{}, nowForTest()); len(got) != 1 || !strings.Contains(got[0], "memory") {
		t.Errorf("%v", got)
	}
}

// A rule for a whole MCP server narrows to the tools that read and were used, so
// that Claude Code asks before the one that refunds. A rule never used goes, and
// one the person wrote for a single tool stays.
func TestMCPRulesNarrowTool(t *testing.T) {
	project, home := permissionFolder(t, "mcp__payments__*", "mcp__unused", "mcp__db__write_row", "Bash(ls:*)")
	writeSession(t, home, project, "2.1.285", "ls -l")
	dir := filepath.Join(home, "projects", strings.NewReplacer("/", "-", ".", "-", "_", "-").Replace(project))
	var b bytes.Buffer
	for i, tool := range []string{"mcp__payments__list_charges", "mcp__payments__list_charges", "mcp__payments__refund_charge", "mcp__db__write_row"} {
		line, _ := json.Marshal(map[string]any{"cwd": project, "version": "2.1.285", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "id": "m" + string(rune('a'+i)), "name": tool, "input": map[string]any{"charge": 5}}}}})
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "m.jsonl"), b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	shown := review(t, project, "--read")
	for _, want := range []string{"mcp__payments__*   used: list_charges 2, refund_charge 1; 1 may change something", "mcp__unused   not used"} {
		if !strings.Contains(shown, want) {
			t.Errorf("lacks %q:\n%s", want, shown)
		}
	}
	review(t, project, "--apply", "--yes")
	rules, _ := readSettings(filepath.Join(project, ".claude", "settings.local.json"))
	got := strings.Join(rules, "|")
	if got != "mcp__payments__list_charges|mcp__db__write_row|Bash(ls:*)" {
		t.Errorf("after applying: %s", got)
	}
}

func TestMCPRuleForms(t *testing.T) {
	for _, c := range []struct {
		rule, tool string
		want       bool
	}{
		{"mcp__p", "mcp__p__a", true}, {"mcp__p__*", "mcp__p__a", true}, {"mcp__p__a", "mcp__p__a", true},
		{"mcp__p", "mcp__pay__a", false}, {"mcp__p__a", "mcp__p__b", false}, {"mcp__p__*", "mcp__q__a", false},
	} {
		if got := mcpRuleCovers(c.rule, c.tool); got != c.want {
			t.Errorf("%s covers %s: %v", c.rule, c.tool, got)
		}
	}
}
