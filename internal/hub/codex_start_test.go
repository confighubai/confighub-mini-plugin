package hub

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexStartsFirstHubOnlyForAnExplicitAppRequest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, name := range []string{"CUB_CONFIG", "CUB_CONTEXT", "CUB_SERVER", "CUB_TOKEN"} {
		t.Setenv(name, "")
	}
	event := syncEvent{Event: "UserPromptSubmit", Cwd: t.TempDir(), Prompt: "Build me a small web app using ConfigHub."}
	for _, prompt := range []string{
		event.Prompt,
		"Attach ConfigHub to this app so I can try a preview. Keep my staging and production settings as they are.",
		"Please connect this existing app to ConfigHub.",
	} {
		other := event
		other.Prompt = prompt
		if !codexWantsFirstHub(other, "darwin", home) {
			t.Errorf("explicit app request on a fresh Mac did not start a hub: %q", prompt)
		}
	}
	for _, prompt := range []string{
		"Build me a small web app.",
		"Attach this file to the app and tell me about ConfigHub.",
		"Connect ConfigHub to this app's documentation.",
		"Explain how to attach ConfigHub to this app.",
		"Don't attach ConfigHub to this app.",
		"Attach ConfigHub to this app without starting a hub.",
		"Attach ConfigHub to this app? Explain first.",
		"Why is the cache on?",
		"Build me an app without using ConfigHub.",
		"Make a service while not using ConfigHub.",
		"Explain how to build an app using ConfigHub.",
		"Build an app.\nQuote: build an app using ConfigHub.",
	} {
		other := event
		other.Prompt = prompt
		if codexWantsFirstHub(other, "darwin", home) {
			t.Errorf("would start a hub for %q", prompt)
		}
	}
	other := event
	other.Event = "PostToolUse"
	if codexWantsFirstHub(other, "darwin", home) || codexWantsFirstHub(event, "linux", home) {
		t.Fatal("startup escaped its event or platform")
	}
	for _, name := range []string{"CUB_CONFIG", "CUB_CONTEXT", "CUB_SERVER", "CUB_TOKEN"} {
		t.Setenv(name, "already-selected")
		if codexWantsFirstHub(event, "darwin", home) {
			t.Errorf("would start a hub with %s already selected", name)
		}
		t.Setenv(name, "")
	}
	dir := filepath.Join(home, ".confighub")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if codexWantsFirstHub(event, "darwin", home) {
		t.Fatal("would replace an existing configuration")
	}
}

func TestCodexReusePointsAtTheSelectedLocalHub(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, name := range []string{"CUB_CONFIG", "CUB_CONTEXT", "CUB_SERVER", "CUB_TOKEN"} {
		t.Setenv(name, "")
	}
	config := filepath.Join(home, ".confighub")
	managed := filepath.Join(config, "servers", "mini")
	for _, dir := range []string{managed, filepath.Join(config, "mini")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, value := range map[string]string{"owner-context": "local-owner\n", "runtime.json": `{"API":12345}`} {
		if err := os.WriteFile(filepath.Join(managed, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cub := filepath.Join(config, "mini", "cub")
	if err := os.WriteFile(cub, []byte("#!/bin/sh\nprintf '%s\\n' '{\"name\":\"local-owner\",\"coordinate\":{\"serverURL\":\"http://127.0.0.1:12345\"}}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	event := syncEvent{Event: "UserPromptSubmit", Cwd: t.TempDir(), Prompt: "Build a second app from the first"}
	if got := codexReuseContext(event); !strings.Contains(got, "~/.confighub/mini/cub") || !strings.Contains(got, "--pattern SOURCE") {
		t.Fatalf("reuse did not name the local CLI and pattern: %q", got)
	}
	t.Setenv("CUB_CONTEXT", "scoped-agent")
	if got := codexReuseContext(event); got != "" {
		t.Fatalf("reuse switched a selected session: %s", got)
	}
	if managedLocalOwner(config, "scoped-agent", "http://127.0.0.1:12345") || managedLocalOwner(config, "local-owner", "http://127.0.0.1:12346") {
		t.Fatal("scoped or unnamed context passed the local owner check")
	}
}

func TestManagedLocalOwnerAcceptsTheCubPluginEnvironment(t *testing.T) {
	config := t.TempDir()
	dir := filepath.Join(config, "servers", "mini")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"owner-context": "owner\n", "runtime.json": `{"API":12345}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	local := "http://127.0.0.1:12345"
	t.Setenv("CUB_SERVER", local)
	t.Setenv("CUB_TOKEN", "fixture-token")
	if !managedLocalOwner(config, "owner", local) {
		t.Fatal("the local owner was ignored with cub's normal plugin environment")
	}
	t.Setenv("CUB_SERVER", "https://example.com")
	if managedLocalOwner(config, "owner", local) {
		t.Fatal("would prepare a preview with a different active server")
	}
}
