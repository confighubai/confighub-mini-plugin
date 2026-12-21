package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSharedHubOfferAtFirstCollaborationRequest(t *testing.T) {
	project, cfg := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_MINI_TIPS", "1")
	t.Setenv("PATH", cfg+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CUB_SERVER", "")
	if err := os.WriteFile(filepath.Join(cfg, "cub"), []byte("#!/bin/sh\n[ \"$*\" = 'context get -o json' ] || exit 1\nprintf '%s\\n' \"{\\\"coordinate\\\":{\\\"serverURL\\\":\\\"$OFFER_TEST_SERVER\\\"}}\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	send := func(id, prompt string) string {
		hookContext(t, project, id, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": prompt})
		b, err := json.Marshal(event{Event: "Stop", Cwd: project, Session: id, Last: "Here are the options."})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	request := "Can a teammate approve this production change?"
	t.Setenv("OFFER_TEST_SERVER", "http://127.0.0.1:29999")
	if got := send("unadopted", request); strings.Contains(got, "hub they can reach") {
		t.Fatalf("unadopted project got an offer: %s", got)
	}
	if err := os.WriteFile(filepath.Join(project, AdoptedFile), []byte("shop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OFFER_TEST_SERVER", "https://shared.example.invalid")
	if got := send("already-shared", request); strings.Contains(got, "hub they can reach") {
		t.Fatalf("shared hub got an offer: %s", got)
	}
	t.Setenv("OFFER_TEST_SERVER", "http://127.0.0.1:29999")
	for _, prompt := range []string{"Change staging to 30 seconds", "We don't need a teammate to approve this", "Can a teammate review the README?"} {
		if got := send("unrelated", prompt); strings.Contains(got, "hub they can reach") {
			t.Fatalf("unrelated request %q got an offer: %s", prompt, got)
		}
	}
	if got := send("owner", request); !strings.Contains(got, "hub they can reach") {
		t.Fatalf("collaboration request got no offer: %s", got)
	}
	for _, prompt := range []string{"Can CI read the app's settings?", "Can another machine pull production settings?"} {
		if got := send("again", prompt); strings.Contains(got, "hub they can reach") {
			t.Fatalf("project got another offer: %s", got)
		}
		if err := os.Remove(tipsPath(project)); err != nil {
			t.Fatal(err)
		}
		if got := send("fresh", prompt); !strings.Contains(got, "hub they can reach") {
			t.Fatalf("collaboration request %q got no offer: %s", prompt, got)
		}
	}
	if err := os.Remove(tipsPath(project)); err != nil {
		t.Fatal(err)
	}
	if _, err := setHubSuggestions(project, true); err != nil {
		t.Fatal(err)
	}
	if got := send("off", request); strings.Contains(got, "hub they can reach") {
		t.Fatalf("opted-out project got an offer: %s", got)
	}
}
