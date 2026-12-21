package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The fixture implements the installed CLI's env ls --json contract. It is
// deliberately not called a real Vercel integration proof.
func vercelFixture(t *testing.T) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	project, bin := filepath.Join(dir, "app"), filepath.Join(dir, "bin")
	for _, p := range []string{filepath.Join(project, ".vercel"), bin} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, s string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(project, ".vercel", "project.json"), `{"projectId":"prj_fixture","orgId":"team_fixture"}`, 0o600)
	fixture, calls := filepath.Join(dir, "response.json"), filepath.Join(dir, "calls")
	write(fixture, `{"envs":[
	 {"key":"RATE_LIMIT_PER_MIN","value":"900","type":"plain","target":["production"]},
	 {"key":"BANNER","value":"plain-secret-fixture","type":"encrypted","visibility":"secret","target":["production"]},
	 {"key":"API_KEY","value":"key-fixture-987654","type":"encrypted","target":["production"]},
	 {"key":"ALIAS","value":"key-fixture-987654","type":"plain","target":["production"]},
	 {"key":"LOGIN_URL","value":"postgres://a:db-fixture@host/db","type":"plain","target":["production"]},
	 {"key":"MULTILINE","value":"line1\nline2\u001b[31m","type":"plain","target":["production"]},
	 {"key":"EMPTY","value":"","type":"plain","target":["production"]},
	 {"key":"UNREADABLE","type":"encrypted","target":["production"]},
	 {"key":"RESERVED","value":"[SENSITIVE]","type":"encrypted","target":["production"]},
	 {"key":"RATE_LIMIT_PER_MIN","value":"10","type":"plain","target":["preview"]},
	 {"key":"RATE_LIMIT_PER_MIN","value":"1","type":"plain","target":["production"],"gitBranch":"experiment"}
	]}`, 0o600)
	write(filepath.Join(bin, "vercel"), "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$READBACK_CALLS\"\npwd > \"$READBACK_CALLS.cwd\"\ncat \"$READBACK_FIXTURE\"\n", 0o700)
	t.Setenv("HOME", dir)
	t.Setenv("CUB_CONFIG", filepath.Join(dir, "cub"))
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("READBACK_FIXTURE", fixture)
	t.Setenv("READBACK_CALLS", calls)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return project, fixture, calls
}

func TestVercelReadback(t *testing.T) {
	project, _, calls := vercelFixture(t)
	file := filepath.Join(project, ".env.local")
	if err := os.WriteFile(file, []byte("RATE_LIMIT_PER_MIN=60\nAPI_KEY=local-fixture-secret\nALIAS_LOCAL=local-fixture-secret\nBANNER=local-marked-secret\nBANNER_ALIAS=local-marked-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "launch-session", project
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), &bytes.Buffer{})
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Raise the production rate limit to 600 for the launch."})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "echo 600 | vercel env add RATE_LIMIT_PER_MIN production"}})
	var out bytes.Buffer
	if err := Changes([]string{"--dir", project, "--why", "RATE_LIMIT_PER_MIN"}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(calls); !os.IsNotExist(err) {
		t.Fatal("ordinary why made a network call")
	}
	out.Reset()
	if err := Changes([]string{"--dir", project, "--why", "RATE_LIMIT_PER_MIN", "--vercel", "production"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"set to 600", "for the launch", "project prj_fixture", `RATE_LIMIT_PER_MIN = "900"`, `.env.local: RATE_LIMIT_PER_MIN = "60" (differs from Vercel)`, "not a running deployment"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q:\n%s", want, out.String())
		}
	}
	args, _ := os.ReadFile(calls)
	if string(args) != "env\nls\n--environment\nproduction\n--json\n--project\nprj_fixture\n--scope\nteam_fixture\n" {
		t.Fatalf("wrong project/environment: %s", args)
	}
	cwd, _ := os.ReadFile(calls + ".cwd")
	canonical, err := filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(cwd)) != canonical {
		t.Fatalf("wrong working folder: %s", cwd)
	}
	out.Reset()
	if err := Changes([]string{"--dir", project, "--why", "Vercel/production", "--vercel", "production"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, hidden := range []string{"plain-secret-fixture", "key-fixture-987654", "db-fixture", "local-fixture-secret", "local-marked-secret", "\x1b"} {
		if strings.Contains(out.String(), hidden) {
			t.Errorf("read-back disclosed fixture %q", hidden)
		}
	}
	for _, want := range []string{"BANNER: not shown", "ALIAS: not shown", "UNREADABLE: value unavailable", `EMPTY = ""`, `MULTILINE = "line1\nline2\x1b[31m"`, "RESERVED: not shown", "ALIAS_LOCAL: not shown"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q:\n%s", want, out.String())
		}
	}
	// It did not fetch into, overwrite or remove the person's .env.local.
	data, _ := os.ReadFile(file)
	if !bytes.Contains(data, []byte("RATE_LIMIT_PER_MIN=60")) {
		t.Fatal("local file changed")
	}
}

func TestVercelReadbackScope(t *testing.T) {
	project, fixture, calls := vercelFixture(t)
	if out, err := exec.Command("git", "init", "-q", project).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	child := filepath.Join(project, "src", "nested")
	if err := os.MkdirAll(child, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VERCEL_PROJECT_ID", "prj_other")
	t.Setenv("VERCEL_ORG_ID", "team_other")
	// String targets occur in the provider's types too. Empty is a known
	// value, absence is not; branch overrides must not become the base value.
	if err := os.WriteFile(fixture, []byte(`{"envs":[{"key":"FLAG","value":"","type":"plain","target":"preview"},{"key":"FLAG","value":"branch","type":"plain","target":["preview"],"gitBranch":"other"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Changes([]string{"--dir", child, "--why", "FLAG", "--vercel", "preview"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `FLAG = ""`) || strings.Contains(out.String(), `FLAG = "branch"`) {
		t.Fatalf("mixed scope: %s", out.String())
	}
	args, _ := os.ReadFile(calls)
	if strings.Contains(string(args), "other") || !strings.Contains(string(args), "preview\n--json\n--project\nprj_fixture\n--scope\nteam_fixture") {
		t.Fatalf("ambient scope used: %s", args)
	}
	if err := os.WriteFile(fixture, []byte(`{"envs":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Changes([]string{"--dir", project, "--why", "FLAG", "--vercel", "production"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No matching variable returned; no value inferred") {
		t.Fatalf("absence treated as a value: %s", out.String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := readVercel(ctx, project, project, "production"); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("cancelled request: %v", err)
	}
}

func TestVercelReadbackOutputIsBounded(t *testing.T) {
	var output vercelOutput
	if _, err := io.Copy(&output, strings.NewReader(strings.Repeat("x", maxFile*2))); err != nil {
		t.Fatal(err)
	}
	if !output.tooLarge || output.buffer.Len() != maxFile {
		t.Fatalf("child output was not bounded: %d", output.buffer.Len())
	}
}

func TestVercelReadbackFailures(t *testing.T) {
	for name, fixture := range map[string]string{
		"not JSON": "not-json-secret-fixture", "wrong envelope": `{}`, "null list": `{"envs":null}`,
		"invalid key":   `{"envs":[{"key":"bad\nkey","value":"fixture-value","target":["production"]}]}`,
		"no target":     `{"envs":[{"key":"FLAG","value":"fixture-value"}]}`,
		"duplicate key": `{"envs":[{"key":"FLAG","value":"a","target":["production"]},{"key":"FLAG","value":"b","target":["production"]}]}`,
		"too large":     strings.Repeat("x", maxFile+1),
	} {
		t.Run(name, func(t *testing.T) {
			project, path, _ := vercelFixture(t)
			if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err := Changes([]string{"--dir", project, "--why", "FLAG", "--vercel", "production"}, &out)
			if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "fixture") {
				t.Fatalf("untrusted response: err=%v, output=%s", err, out.String())
			}
		})
	}
	t.Run("CLI error", func(t *testing.T) {
		project, _, calls := vercelFixture(t)
		tool, err := exec.LookPath("vercel")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tool, []byte("#!/bin/sh\necho cli-secret-fixture\necho cli-secret-fixture >&2\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = Changes([]string{"--dir", project, "--why", "FLAG", "--vercel", "production"}, &out)
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "cli-secret-fixture") {
			t.Fatalf("CLI error leaked: %v %s", err, out.String())
		}
		if _, err := os.Stat(calls); !os.IsNotExist(err) {
			t.Fatal("unexpected call log")
		}
	})
	for _, flags := range [][]string{{"--vercel", "production"}, {"--why", "FLAG", "--vercel", "all"}, {"--why", "FLAG", "--vercel", "production", "--forget"}, {"--why", "FLAG", "--vercel", "production", "--repo"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			project, _, calls := vercelFixture(t)
			var out bytes.Buffer
			if err := Changes(append([]string{"--dir", project}, flags...), &out); err == nil {
				t.Fatal("accepted conflicting or incomplete flags")
			}
			if _, err := os.Stat(calls); !os.IsNotExist(err) {
				t.Fatal("invalid request invoked Vercel")
			}
		})
	}
	t.Run("no link", func(t *testing.T) {
		project, _, calls := vercelFixture(t)
		if err := os.Remove(filepath.Join(project, ".vercel", "project.json")); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := Changes([]string{"--dir", project, "--why", "FLAG", "--vercel", "production"}, &out); err == nil || !strings.Contains(err.Error(), "vercel link") {
			t.Fatalf("unlinked: %v", err)
		}
		if _, err := os.Stat(calls); !os.IsNotExist(err) {
			t.Fatal("unlinked request invoked Vercel")
		}
	})
}
