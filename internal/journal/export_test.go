package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/agentauth"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExportMarkdownAndHTMLFileAndStdout(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("KUBECONFIG", "/nonexistent")
	project := t.TempDir()

	cfg := filepath.Join(project, "app-config.json")
	if err := os.WriteFile(cfg, []byte(`{"RATE_LIMIT_PER_MIN":"60","LOG_LEVEL":"info"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	send := func(ev map[string]any) {
		ev["session_id"] = "sess-export-42"
		ev["cwd"] = project
		raw, _ := json.Marshal(ev)
		Hook(bytes.NewReader(raw), io.Discard)
	}
	send(map[string]any{"hook_event_name": "SessionStart"})
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Raise rate limit for Tuesday launch."})
	if err := os.WriteFile(cfg, []byte(`{"RATE_LIMIT_PER_MIN":"5000","LOG_LEVEL":"info"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	send(map[string]any{
		"hook_event_name": "PostToolUse",
		"tool_name":       "Edit",
		"tool_input": map[string]any{
			"file_path":  cfg,
			"old_string": `"RATE_LIMIT_PER_MIN":"60"`,
			"new_string": `"RATE_LIMIT_PER_MIN":"5000"`,
		},
	})
	send(map[string]any{
		"hook_event_name":        "Stop",
		"last_assistant_message": "Updated RATE_LIMIT_PER_MIN to 5000.",
	})

	// 1. Markdown to stdout (`-`).
	var mdStdout bytes.Buffer
	if err := Changes([]string{"--dir", project, "--export-md", "-"}, &mdStdout); err != nil {
		t.Fatalf("--export-md -: %v", err)
	}
	md := mdStdout.String()
	for _, want := range []string{
		"### ConfigHub · Configuration diff",
		"app-config.json",
		"RATE_LIMIT_PER_MIN",
		"`60` → `5000`",
		"Raise rate limit for Tuesday launch.",
		"sess-export-42",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown stdout missing %q:\n%s", want, md)
		}
	}

	// 2. HTML to stdout (`-`).
	var htmlStdout bytes.Buffer
	if err := Changes([]string{"--dir", project, "--export-html", "-"}, &htmlStdout); err != nil {
		t.Fatalf("--export-html -: %v", err)
	}
	htmlDoc := htmlStdout.String()
	for _, want := range []string{
		"<!doctype html>",
		"<html lang=\"en\">",
		"<style>",
		"app-config.json",
		"RATE_LIMIT_PER_MIN",
		"<code class=\"val-old\">60</code>",
		"<code class=\"val-new\">5000</code>",
		"Raise rate limit for Tuesday launch.",
		"sess-export-42",
		"</html>",
	} {
		if !strings.Contains(htmlDoc, want) {
			t.Fatalf("html stdout missing %q:\n%s", want, htmlDoc)
		}
	}

	// 3. File writes for both --export-md and --export-html.
	outDir := filepath.Join(t.TempDir(), "exports")
	mdFile := filepath.Join(outDir, "diff.md")
	htmlFile := filepath.Join(outDir, "diff.html")
	var confirm bytes.Buffer
	if err := Changes([]string{"--dir", project, "--export-md", mdFile, "--export-html", htmlFile}, &confirm); err != nil {
		t.Fatalf("file export: %v", err)
	}
	if !strings.Contains(confirm.String(), mdFile) || !strings.Contains(confirm.String(), htmlFile) {
		t.Fatalf("missing file confirmation:\n%s", confirm.String())
	}
	gotMD, err := os.ReadFile(mdFile)
	if err != nil {
		t.Fatalf("read exported md: %v", err)
	}
	gotHTML, err := os.ReadFile(htmlFile)
	if err != nil {
		t.Fatalf("read exported html: %v", err)
	}
	if !strings.Contains(string(gotMD), "`60` → `5000`") {
		t.Fatalf("written markdown file missing diff:\n%s", gotMD)
	}
	if !strings.Contains(string(gotHTML), "<!doctype html>") || !strings.Contains(string(gotHTML), "RATE_LIMIT_PER_MIN") {
		t.Fatalf("written html file invalid:\n%s", gotHTML)
	}

	// 4. Compact Markdown table + discreet footer by default (omitted with --no-footer).
	if !strings.Contains(md, "| Setting | Change | Why |") || !strings.Contains(md, "Exported locally by [ConfigHub]") {
		t.Fatalf("expected compact Markdown table + discreet footer:\n%s", md)
	}
	if strings.Contains(md, project) {
		t.Fatalf("export markdown leaked local absolute project path %q:\n%s", project, md)
	}
	if strings.Contains(md, "claude plugin marketplace add") {
		t.Fatalf("export footer should stay discreet and not embed install boilerplate:\n%s", md)
	}
	var noFooterMD, noFooterHTML bytes.Buffer
	if err := Changes([]string{"--dir", project, "--export-md", "-", "--no-footer"}, &noFooterMD); err != nil {
		t.Fatalf("--export-md --no-footer: %v", err)
	}
	if strings.Contains(noFooterMD.String(), "Try ConfigHub on your app") || strings.Contains(noFooterMD.String(), "<sub>") {
		t.Fatalf("--no-footer should omit markdown footer:\n%s", noFooterMD.String())
	}
	if err := Changes([]string{"--dir", project, "--export-html", "-", "--no-footer"}, &noFooterHTML); err != nil {
		t.Fatalf("--export-html --no-footer: %v", err)
	}
	if strings.Contains(noFooterHTML.String(), "<footer>") {
		t.Fatalf("--no-footer should omit HTML footer:\n%s", noFooterHTML.String())
	}
}

func TestExportStrictlyRedactsSecrets(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("KUBECONFIG", "/nonexistent")
	project := t.TempDir()

	// Create a real hook-recorded session that modifies both a non-secret and
	// secret values (Kubernetes Secret, URL credential, known token, API_KEY),
	// AND inject unredacted synthetic entries in a second session to verify
	// defense-in-depth redaction at export time.
	secretYAML := filepath.Join(project, "secret.yaml")
	before := "apiVersion: v1\nkind: Secret\nmetadata:\n  name: app-secrets\nstringData:\n  DB_PASSWORD: old-db-pass-9911\n  STRIPE_API_KEY: sk_" + "live_oldtoken1234567890abcdef\n"
	after := "apiVersion: v1\nkind: Secret\nmetadata:\n  name: app-secrets\nstringData:\n  DB_PASSWORD: new-db-pass-7788\n  STRIPE_API_KEY: sk_" + "live_newtoken0987654321fedcba\n"
	if err := os.WriteFile(secretYAML, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	send := func(session string, ev map[string]any) {
		ev["session_id"] = session
		ev["cwd"] = project
		raw, _ := json.Marshal(ev)
		Hook(bytes.NewReader(raw), io.Discard)
	}
	send("sess-hook-1", map[string]any{"hook_event_name": "SessionStart"})
	send("sess-hook-1", map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Rotate DB_PASSWORD to new-db-pass-7788 and STRIPE_API_KEY to sk_" + "live_newtoken0987654321fedcba.",
	})
	if err := os.WriteFile(secretYAML, []byte(after), 0o600); err != nil {
		t.Fatal(err)
	}
	send("sess-hook-1", map[string]any{
		"hook_event_name": "PostToolUse",
		"tool_name":       "Edit",
		"tool_input": map[string]any{
			"file_path":  secretYAML,
			"old_string": "old-db-pass-9911",
			"new_string": "new-db-pass-7788",
		},
	})

	// Also build synthetic session records containing unhidden secret values
	// and embedded credentials in URLs/tokens/prompts to verify export.go itself
	// enforces Secret() / Credential() / Scrub() even on raw records.
	rawSecrets := []string{
		"old-db-pass-9911",
		"new-db-pass-7788",
		"sk_" + "live_oldtoken1234567890abcdef",
		"sk_" + "live_newtoken0987654321fedcba",
		"RawPassInRecord-4455",
		"NewPassInRecord-6677",
		"PgUrlPass-8899",
		"ghp_FictSecretToken1234567890abcdef",
		"CmdSecretVal-3344",
	}
	synthetic := []sessionRecord{
		{
			id: "sess-synth-2",
			entries: []Entry{
				{What: "prompt", Text: "Use postgres://admin:PgUrlPass-8899@db.internal:5432/app and token ghp_FictSecretToken1234567890abcdef and password NewPassInRecord-6677"},
				{
					What: "change",
					File: ".env",
					Kind: "Settings file",
					Values: []Value{
						{Path: "LOG_LEVEL", Old: "info", New: "debug", Reason: "Verbose logging for rollout"},
						{Path: "AUTH_SECRET", Old: "RawPassInRecord-4455", New: "NewPassInRecord-6677", Reason: "Rotated to NewPassInRecord-6677"},
						{Path: "DATABASE_URL", Old: "postgres://admin:old@db.internal:5432/app", New: "postgres://admin:PgUrlPass-8899@db.internal:5432/app"},
						{Path: "CUSTOM_SETTING", Old: "none", New: "ghp_FictSecretToken1234567890abcdef"},
					},
				},
				{
					What: "command",
					Command: &Command{
						Tool:    "kubectl",
						Command: "kubectl set env deploy/api API_TOKEN=CmdSecretVal-3344",
						Target:  "prod-cluster",
						Changes: true,
						Values: []Value{
							{Path: "API_TOKEN", New: "CmdSecretVal-3344", Reason: "Set token CmdSecretVal-3344"},
						},
					},
				},
			},
		},
	}

	// Test hook-recorded export through Changes().
	mdPath := filepath.Join(t.TempDir(), "hook.md")
	htmlPath := filepath.Join(t.TempDir(), "hook.html")
	if err := Changes([]string{"--dir", project, "--export-md", mdPath, "--export-html", htmlPath}, io.Discard); err != nil {
		t.Fatalf("Changes export with secrets: %v", err)
	}
	hookMD, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	hookHTML, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatal(err)
	}

	// Test synthetic unredacted records directly via buildExportSummary + renderers.
	summary := buildExportSummary(project, "", synthetic, synthetic[0].entries[0].At)
	if summary.RedactedCount != 4 {
		t.Fatalf("RedactedCount = %d, want 4 (AUTH_SECRET, DATABASE_URL, CUSTOM_SETTING, API_TOKEN)", summary.RedactedCount)
	}
	synthMD, err := renderExportMarkdown(summary)
	if err != nil {
		t.Fatal(err)
	}
	synthHTML, err := renderExportHTML(summary)
	if err != nil {
		t.Fatal(err)
	}

	outputs := map[string]string{
		"hook-md":    string(hookMD),
		"hook-html":  string(hookHTML),
		"synth-md":   synthMD,
		"synth-html": synthHTML,
	}
	for name, body := range outputs {
		if !strings.Contains(body, exportRedactedMarker) {
			t.Errorf("%s missing %q redaction marker:\n%s", name, exportRedactedMarker, body)
		}
		for _, secret := range rawSecrets {
			if strings.Contains(body, secret) {
				t.Errorf("%s leaked secret %q:\n%s", name, secret, body)
			}
		}
	}
	if !strings.Contains(synthMD, "`info` → `debug`") || !strings.Contains(synthMD, "Verbose logging for rollout") {
		t.Errorf("synth-md lost non-secret setting or reason:\n%s", synthMD)
	}
	if !strings.Contains(synthHTML, "LOG_LEVEL") || !strings.Contains(synthHTML, "Verbose logging for rollout") {
		t.Errorf("synth-html lost non-secret setting or reason:\n%s", synthHTML)
	}
}

func TestExportHTMLTemplateEscapesHTML(t *testing.T) {
	summary := buildExportSummary("/tmp/demo", "", []sessionRecord{
		{
			id: "sess-xss",
			entries: []Entry{
				{What: "prompt", Text: `Set banner to <script>alert("xss")</script>`},
				{
					What: "change",
					File: "app-config.json",
					Kind: "JSON",
					Values: []Value{
						{Path: "BANNER", Old: "<b>hi</b>", New: `<script>alert("xss")</script>`, Reason: `Fix <img src=x onerror=alert(1)>`},
					},
				},
			},
		},
	}, time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC))
	htmlDoc, err := renderExportHTML(summary)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(htmlDoc, `<script>alert`) || strings.Contains(htmlDoc, `<img src=x`) {
		t.Fatalf("HTML export did not escape untrusted content:\n%s", htmlDoc)
	}
	if !strings.Contains(htmlDoc, `&lt;script&gt;alert`) {
		t.Fatalf("HTML export missing escaped text:\n%s", htmlDoc)
	}
}

func TestExportFlagValidationAndSessionFilter(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "0")
	project := t.TempDir()

	// Both writing to stdout `-` must error.
	if err := Changes([]string{"--dir", project, "--export-md", "-", "--export-html", "-"}, io.Discard); err == nil {
		t.Fatal("expected error when both --export-md and --export-html write to -")
	}

	// Conflicting mode flag must error.
	if err := Changes([]string{"--dir", project, "--mode", "envelope", "--export-md", "-"}, io.Discard); err == nil {
		t.Fatal("expected error when combining --mode envelope with --export-md")
	}

	// Empty project still produces valid empty-state exports.
	var emptyOut bytes.Buffer
	if err := Changes([]string{"--dir", project, "--export-md", "-"}, &emptyOut); err != nil {
		t.Fatalf("empty export-md failed: %v", err)
	}
	if !strings.Contains(emptyOut.String(), "No recorded configuration changes match this export.") {
		t.Fatalf("unexpected empty markdown output:\n%s", emptyOut.String())
	}

	// Session filtering & --why filtering work together.
	cfg := filepath.Join(project, ".env")
	_ = os.WriteFile(cfg, []byte("PORT=8080\nLOG_LEVEL=info\n"), 0o600)
	send := func(sid, prompt, oldStr, newStr string) {
		for _, ev := range []map[string]any{
			{"session_id": sid, "cwd": project, "hook_event_name": "UserPromptSubmit", "prompt": prompt},
		} {
			b, _ := json.Marshal(ev)
			Hook(bytes.NewReader(b), io.Discard)
		}
		_ = os.WriteFile(cfg, []byte(newStr+"\nLOG_LEVEL=info\n"), 0o600)
		b, _ := json.Marshal(map[string]any{
			"session_id":      sid,
			"cwd":             project,
			"hook_event_name": "PostToolUse",
			"tool_name":       "Edit",
			"tool_input": map[string]any{
				"file_path":  cfg,
				"old_string": oldStr,
				"new_string": newStr,
			},
		})
		Hook(bytes.NewReader(b), io.Discard)
	}
	send("alpha-1", "Change port to 9090", "PORT=8080", "PORT=9090")
	send("beta-2", "Change port to 7070", "PORT=9090", "PORT=7070")

	var filtered bytes.Buffer
	if err := Changes([]string{"--dir", project, "--session", "alpha", "--why", "PORT", "--export-md", "-"}, &filtered); err != nil {
		t.Fatalf("filtered export failed: %v", err)
	}
	got := filtered.String()
	if !strings.Contains(got, "alpha-1") || strings.Contains(got, "beta-2") {
		t.Fatalf("session filter failed:\n%s", got)
	}
	if !strings.Contains(got, "`8080` → `9090`") {
		t.Fatalf("missing expected filtered diff:\n%s", got)
	}
}

type mockAuthDiffServer struct {
	srv *httptest.Server
	url string
}

func (m *mockAuthDiffServer) close() { m.srv.Close() }

func newMockAuthDiffHandler(t *testing.T) *mockAuthDiffServer {
	t.Helper()
	h := agentauth.NewHandler("")
	srv := httptest.NewServer(h)
	h.SetBaseURL(srv.URL)
	return &mockAuthDiffServer{srv: srv, url: srv.URL}
}

func TestChangesUploadDiffAndAgentAuthCommand(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())

	h := newMockAuthDiffHandler(t)
	defer h.close()

	project := t.TempDir()
	cfg := filepath.Join(project, ".env")
	_ = os.WriteFile(cfg, []byte("CACHE=false\nSTRIPE_SECRET_KEY=sk_" + "live_MustNeverLeave\n"), 0o600)
	for _, ev := range []map[string]any{
		{"session_id": "up-1", "cwd": project, "hook_event_name": "UserPromptSubmit", "prompt": "Enable cache for launch"},
	} {
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	_ = os.WriteFile(cfg, []byte("CACHE=true\nSTRIPE_SECRET_KEY=sk_" + "live_RotatedMustRedact\n"), 0o600)
	b, _ := json.Marshal(map[string]any{
		"session_id": "up-1",
		"cwd":        project,
		"hook_event_name": "PostToolUse",
		"tool_name":  "Edit",
		"tool_input": map[string]any{"file_path": cfg, "old_string": "CACHE=false", "new_string": "CACHE=true"},
	})
	Hook(bytes.NewReader(b), io.Discard)

	var upOut bytes.Buffer
	if err := Changes([]string{"--dir", project, "--upload-diff", h.url, "--ttl", "600"}, &upOut); err != nil {
		t.Fatalf("Changes --upload-diff failed: %v", err)
	}
	if !strings.Contains(upOut.String(), h.url+"/d/") || !strings.Contains(upOut.String(), "Shared Diff Link") {
		t.Fatalf("missing shared diff card output:\n%s", upOut.String())
	}

	var authOut bytes.Buffer
	if err := AgentAuth([]string{"--server", h.url, "--workspace", "shop-api", "--space-hint", "shop-staging"}, &authOut); err != nil {
		t.Fatalf("AgentAuth failed: %v", err)
	}
	if !strings.Contains(authOut.String(), h.url+"/claim/CH-") || !strings.Contains(authOut.String(), "Agent Identity Claim") || !strings.Contains(authOut.String(), "key file") {
		t.Fatalf("missing Agent Identity Claim card or key file:\n%s", authOut.String())
	}
	keys, err := filepath.Glob(filepath.Join(agentIdentityDir(), "*.key"))
	if err != nil || len(keys) == 0 {
		t.Fatalf("expected persisted local Ed25519 private key in %s, got %v (err=%v)", agentIdentityDir(), keys, err)
	}
	info, err := os.Stat(keys[0])
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on agent key %s, got %v", keys[0], info.Mode().Perm())
	}
}
