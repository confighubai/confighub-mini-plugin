package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOfferToKeepPreview(t *testing.T) {
	const request = "Try Evening collection as the heading without changing the usual board. Give me a local address I can open after this chat closes."
	for _, tc := range []struct {
		prompt string
		want   bool
	}{
		{request, true}, {"Can we keep this preview?", true}, {"Leave the preview running for tomorrow.", true},
		{"I need a preview I can reopen later.", true}, {"Fix the footer typo.", false}, {"Preview a new title but keep the main page unchanged.", false},
		{"Keep this preview, but I don’t want a hub.", false}, {"Stop the preview tomorrow.", false}, {"Don't keep a preview.", false},
		{"Explain how to keep a preview.", false}, {"Keep my preview image in the README.", false},
		{"Try a different heading without installing anything; give me a local address I can open after this chat closes.", false},
		{"Attach ConfigHub to this app so I can keep a preview.", false},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			t.Setenv("CUB_CONFIG", t.TempDir())
			t.Setenv("CUB_MINI_TIPS", "1")
			root := t.TempDir()
			for file, data := range map[string]string{"package.json": `{"scripts":{"start":"node server.js"}}`, ".env": "GREETING=Hello\n", "server.js": ""} {
				if err := os.WriteFile(filepath.Join(root, file), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			s := session{project: root, dir: t.TempDir()}
			ask := func(prompt string) string {
				var out bytes.Buffer
				s.workflowNotices(event{Event: "UserPromptSubmit", Session: "owner", Cwd: root, Prompt: prompt}, time.Now(), &out)
				return out.String()
			}
			if got := strings.Contains(ask(tc.prompt), "Offer to attach"); got != tc.want {
				t.Fatalf("offer=%v, want %v", got, tc.want)
			}
			if !tc.want {
				return
			}
			if got := ask(tc.prompt); strings.Contains(got, "Offer to attach") {
				t.Error("repeated the offer")
			}
			os.Remove(tipsPath(root))
			if _, err := setHubSuggestions(root, true); err != nil {
				t.Fatal(err)
			}
			if got := ask(tc.prompt); strings.Contains(got, "Offer to attach") {
				t.Error("ignored the user's preference")
			}
			if _, err := setHubSuggestions(root, false); err != nil {
				t.Fatal(err)
			}
			os.Remove(filepath.Join(root, "server.js"))
			if got := ask(tc.prompt); strings.Contains(got, "Offer to attach") {
				t.Error("offered an unsupported app")
			}
		})
	}
}

func TestDeclineToKeepPreviewDoesNotStartSomethingElse(t *testing.T) {
	s := session{dir: t.TempDir(), project: t.TempDir()}
	if err := os.WriteFile(filepath.Join(s.dir, "keep-preview-offered"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	var said bytes.Buffer
	s.offerKeptPreview(event{Event: "UserPromptSubmit", Session: "owner", Prompt: "No thanks. Just leave my app as it is."}, time.Now(), &said)
	if !strings.Contains(said.String(), "Leave the app and its processes as they are") {
		t.Fatal("no guidance after declining the preview offer")
	}
	said.Reset()
	s.offerKeptPreview(event{Event: "UserPromptSubmit", Session: "owner", Prompt: "No thanks."}, time.Now(), &said)
	if said.Len() != 0 {
		t.Fatal("an unrelated later reply was treated as a preview decision")
	}
}

func TestPreviewDownloadNeedsTheOfferThatThePersonJustSaw(t *testing.T) {
	const question = "May I download ConfigHub mini and attach this app so you can keep its preview?"
	for _, tc := range []struct {
		name, last, prompt string
		want               bool
	}{
		{"yes", question, "Yes.", true}, {"yes please", "I’ll leave the original app alone.\n\n" + question, "yes please!", true},
		{"decline", question, "No.", false}, {"qualification", question, "yes but don't download", false},
		{"two questions", "Should I change production?\n\n" + question, "Yes.", false},
		{"different question", "May I change that heading?", "Yes.", false},
		{"quoted", "The guide says \"" + question + "\"", "Yes.", false},
		{"not asked", "", "Yes.", false}, {"subsequent reply", question, "What does that cost?", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := session{dir: t.TempDir(), project: t.TempDir()}
			if err := os.WriteFile(filepath.Join(s.dir, "keep-preview-offered"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			s.confirmPreviewOffer(tc.last)
			if _, got := s.previewAnswer(tc.prompt); got != tc.want {
				t.Fatalf("consent = %t, want %t", got, tc.want)
			}
			if _, accepted := s.previewAnswer("Yes."); accepted {
				t.Fatal("later or repeated reply authorized a download")
			}
		})
	}
	s := session{dir: t.TempDir(), project: t.TempDir()}
	s.confirmPreviewOffer(question)
	if _, accepted := s.previewAnswer("Yes."); accepted {
		t.Fatal("a turn with no preview request authorized download")
	}
}

func TestPreviewConsentRespectsPlanMode(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "1")
	// A restricted network keeps this isolated even against a regressed hook.
	t.Setenv("CODEX_SANDBOX_NETWORK_DISABLED", "1")
	s := session{dir: t.TempDir(), project: t.TempDir()}
	if err := os.WriteFile(filepath.Join(s.dir, "keep-preview-offered"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	s.confirmPreviewOffer(previewQuestion)
	var e event
	if err := json.Unmarshal([]byte(`{"session_id":"owner","hook_event_name":"UserPromptSubmit","prompt":"Yes.","permission_mode":"plan"}`), &e); err != nil {
		t.Fatal(err)
	}
	var said bytes.Buffer
	s.offerKeptPreview(e, time.Now(), &said)
	if said.Len() > 0 {
		t.Fatalf("read-only turn initiated setup: %s", said.String())
	}
	if _, accepted := s.previewAnswer("Yes."); accepted {
		t.Fatal("left read-only consent armed for a later turn")
	}
}

func TestPreviewPermissionOnFirstCodexSetup(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "1")
	t.Setenv("CODEX_SANDBOX_NETWORK_DISABLED", "1")
	for _, tc := range []struct {
		client  string
		codex   bool
		mode    string
		explain bool
	}{
		{"Codex", true, "default", runtime.GOOS == "darwin"},
		{"Claude", false, "default", false},
		{"no prompts", true, "dontAsk", false},
		{"unrestricted", true, "bypassPermissions", false},
		{"app-scoped", true, "default", false},
	} {
		t.Run(tc.client, func(t *testing.T) {
			if tc.client == "app-scoped" {
				t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", t.TempDir())
			}
			s := session{dir: t.TempDir(), project: t.TempDir()}
			if err := os.WriteFile(filepath.Join(s.dir, "keep-preview-asked"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			var said bytes.Buffer
			s.offerKeptPreview(event{Event: "UserPromptSubmit", Session: "owner", Prompt: "Yes.", Codex: tc.codex, Mode: tc.mode}, time.Now(), &said)
			msg := said.String()
			if !strings.Contains(msg, "mini keep-preview now") || strings.Contains(msg, "require_escalated") != tc.explain {
				t.Fatalf("incorrect permission instruction for %s: %s", tc.client, msg)
			}
			if tc.explain && (!strings.Contains(msg, "first call") || !strings.Contains(msg, "once") || !strings.Contains(msg, "declines")) {
				t.Fatalf("missing single-command consent boundary: %s", msg)
			}
		})
	}
}
