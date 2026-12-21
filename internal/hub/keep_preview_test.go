package hub

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func TestKeepPreviewSavesSettingBeforeScoping(t *testing.T) {
	var calls [][]string
	run := func(args ...string) error { calls = append(calls, args); return nil }
	err := wireKeptPreview(run, "/apps/board", "board", []string{"GREETING=Evening collection"}, "Try evening hours", false, false)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"mini", "adopt", "/apps/board", "--name", "board", "--note-outside", "--existing-baseline", "--own-values"},
		{"mini", "try", "board", "preview"},
		{"mini", "set", "board", "GREETING=Evening collection", "--variant", "try-preview", "--change-desc", "Try evening hours"},
		{"mini", "require-approval", "board", "--variant", "live", "--agent", "board-agent", "--try", "preview", "--dir", "/apps/board"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("got %v", calls)
	}
}

func TestKeepPreviewStopsBeforeScopingIfSettingFails(t *testing.T) {
	want := errors.New("hub refused setting")
	var calls []string
	err := wireKeptPreview(func(args ...string) error {
		calls = append(calls, args[1])
		if args[1] == "set" {
			return want
		}
		return nil
	}, "/apps/board", "board", []string{"GREETING=Evening"}, "Try another heading", true, true)
	if !errors.Is(err, want) || !reflect.DeepEqual(calls, []string{"set"}) {
		t.Fatalf("calls %v, error %v", calls, err)
	}
}

func TestKeepPreviewRejectsCredentialsAndMissingReasonBeforeSetup(t *testing.T) {
	for _, args := range [][]string{
		{"--set", "AWS_SECRET_ACCESS_KEY=example", "--change-desc", "Try it"},
		{"--set", "BANNER=a\nb", "--change-desc", "Try it"},
		{"--set", "BANNER=x"},
		{"--change-desc", "Test"},
	} {
		if err := keepLocalPreview(args, io.Discard); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestKeepPreviewLeavesColdHubFolderEmptyForInstaller(t *testing.T) {
	project, cfg := jobFolder(t, "owner@local.test")
	installPackage(t, cfg)
	for file, content := range map[string]string{"package.json": `{"scripts":{"start":"node server.js"}}`, "server.js": ""} {
		if err := os.WriteFile(filepath.Join(project, file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := handAppJob
	t.Cleanup(func() { handAppJob = old })
	called := false
	handAppJob = func(program, profile string, req appJobRequest) (appJobAnswer, error) {
		called = true
		if req.Preview == nil || req.Preview.Reason != "Read a shorter log" || !reflect.DeepEqual(req.Preview.Settings, []string{"LOG_LEVEL=warn"}) || req.Dir != project {
			t.Fatalf("wrong package request: %+v", req)
		}
		if entries, err := os.ReadDir(filepath.Join(cfg, "servers", "mini")); err == nil && len(entries) > 0 {
			t.Errorf("installer found files before it started: %v", entries)
		}
		return appJobAnswer{}, errors.New("stop at installer")
	}
	err := keepLocalPreview([]string{"--set", "LOG_LEVEL=warn", "--change-desc", "Read a shorter log"}, io.Discard)
	if !called || err == nil {
		t.Fatalf("installer called=%v; error=%v", called, err)
	}
}

func TestKeepPreviewStartsUnderPreparedProfile(t *testing.T) {
	dir := t.TempDir()
	tool := filepath.Join(dir, "codex")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nprintf '%s\\n' \"$CUB_CONTEXT\" \"$CUB_CONFIG\" \"$CODEX_HOME\" \"$CUB_TOKEN\" \"$@\""), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_TOKEN", "fixture")
	t.Setenv("PATH", dir)
	var out strings.Builder
	if err := startKeptWithCodex("/installed/bin/cub", "/app", "/profile", "board-agent", &out); err != nil {
		t.Fatal(err)
	}
	want := "board-agent\n/profile\n/profile/codex\n\nsandbox\n-C\n/app\n-P\nconfighub-agent\n--\n/installed/bin/cub\nmini\npreview\n"
	if out.String() != want {
		t.Fatalf("unexpected one-shot preview command: %q", out.String())
	}
}

func TestKeepPreviewShowRefusesAnOwnerShell(t *testing.T) {
	base := realPath(t.TempDir())
	app, owner := filepath.Join(base, "board"), filepath.Join(base, "person")
	role := "board-agent"
	scoped := owner + "-agent-" + role
	settings := filepath.Join(app, ".claude", "settings.local.json")
	note := journal.OutsideNoteIn(scoped, app)
	for _, dir := range []string{filepath.Dir(settings), owner, filepath.Dir(note)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	settings = filepath.Join(realPath(filepath.Dir(settings)), "settings.local.json")
	data, err := json.Marshal(map[string]any{"env": map[string]string{"CUB_CONFIG": scoped, "CUB_CONTEXT": role}})
	if err != nil {
		t.Fatal(err)
	}
	for path, contents := range map[string]string{settings: string(data), filepath.Join(scoped, "sessions-in"): settings + "\n", note: "board\n", filepath.Join(owner, "config.yaml"): "fixture"} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(app)
	t.Setenv("CUB_CONFIG", owner)
	if err := keepLocalPreview([]string{"--show"}, io.Discard); err == nil || !strings.Contains(err.Error(), "restricted permissions") {
		t.Fatalf("owner shell: %v", err)
	}
	t.Setenv("CUB_CONFIG", filepath.Join(base, "another"))
	if err := keepLocalPreview([]string{"--show"}, io.Discard); err == nil || !strings.Contains(err.Error(), "no registered preview") {
		t.Fatalf("unrelated profile: %v", err)
	}
}

func TestScopedProfileCannotStartAHubThroughThePreviewJob(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "/nonexistent-empty-path")
	t.Setenv("CUB_CONFIG", filepath.Join(dir, "owner-agent-demo"))
	old := appJobSteps.hub
	t.Cleanup(func() { appJobSteps.hub = old })
	called := false
	appJobSteps.hub = func(string, string) (string, bool, bool, error) {
		called = true
		return "", false, false, errors.New("unexpected start")
	}
	_, err := runAppJob(dir, appJobRequest{Job: "hub", Dir: dir, Preview: &requestedPreview{App: "demo"}})
	if err == nil || !strings.Contains(err.Error(), "the local owner must set up this preview") || called {
		t.Fatalf("hub start=%v, error=%v", called, err)
	}
}
