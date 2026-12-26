package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/agentauth"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestShareEnvAndEnvJoinEndToEndMemoryOnly(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	srv := newMockAuthDiffHandler(t)
	defer srv.close()

	aliceDir := t.TempDir()
	envContent := "EDGE_CACHE_SECONDS=30\nSTRIPE_MODE=test\nSTRIPE_TEST_KEY=sk_" + "test_fict_sealed_for_bob\nSTRIPE_PROD_KEY=sk_" + "live_MustNeverShare123456\n"
	if err := os.WriteFile(filepath.Join(aliceDir, ".env"), []byte(envContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Live keys must be structurally refused in --mode test.
	var refuseOut bytes.Buffer
	err := ShareEnv([]string{"shop", "--dir", aliceDir, "--server", srv.url, "--include-test-key", "STRIPE_PROD_KEY"}, &refuseOut)
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("expected live key refusal, got err=%v out=%s", err, refuseOut.String())
	}

	// 2. Alice shares staging + E2E-sealed STRIPE_TEST_KEY and waits to approve Bob.
	var aliceBuf bytes.Buffer
	var aliceErr error
	var wg sync.WaitGroup
	// First capture the invite URL via a synchronized writer so Bob can join as soon as it prints.
	urlCh := make(chan string, 1)
	urlRE := regexp.MustCompile(`http://[^\s]+/env/CH-[A-Z0-9-]+`)
	pr, pw := io.Pipe()
	wg.Add(1)
	go func() {
		defer wg.Done()
		aliceErr = ShareEnv([]string{
			"shop", "--dir", aliceDir, "--server", srv.url,
			"--include-test-key", "STRIPE_TEST_KEY",
			"--approve-wait", "--yes", "--timeout", "10",
		}, pw)
		pw.Close()
	}()
	go func() {
		buf := make([]byte, 4096)
		sent := false
		for {
			n, rerr := pr.Read(buf)
			if n > 0 {
				aliceBuf.Write(buf[:n])
				if !sent {
					if m := urlRE.FindString(aliceBuf.String()); m != "" {
						sent = true
						urlCh <- m
					}
				}
			}
			if rerr != nil {
				break
			}
		}
		if !sent {
			close(urlCh)
		}
	}()

	inviteURL := <-urlCh
	if inviteURL == "" {
		wg.Wait()
		t.Fatalf("Alice did not emit invite URL (err=%v):\n%s", aliceErr, aliceBuf.String())
	}

	// 3. Bob runs `confighub env join <inviteURL> -- sh -c ...` in an empty folder.
	bobDir := t.TempDir()
	origWD, _ := os.Getwd()
	_ = os.Chdir(bobDir)
	defer os.Chdir(origWD)

	var bobOut bytes.Buffer
	if err := EnvJoin([]string{
		inviteURL, "--as", "bob@laptop", "--timeout", "10",
		"--", "sh", "-c", `printf "CACHE=%s MODE=%s KEY=%s\n" "$EDGE_CACHE_SECONDS" "$STRIPE_MODE" "$STRIPE_TEST_KEY"`,
	}, &bobOut); err != nil {
		wg.Wait()
		t.Fatalf("EnvJoin failed: %v (aliceErr=%v)\n%s", err, aliceErr, bobOut.String())
	}
	wg.Wait()
	if aliceErr != nil {
		t.Fatalf("ShareEnv failed: %v", aliceErr)
	}

	got := strings.TrimSpace(bobOut.String())
	want := "CACHE=30 MODE=test KEY=sk_" + "test_fict_sealed_for_bob"
	if got != want {
		t.Fatalf("Bob process env = %q, want %q", got, want)
	}
	// Verify zero .env files were written to Bob's folder.
	if entries, _ := os.ReadDir(bobDir); len(entries) != 0 {
		t.Fatalf("EnvJoin wrote files to Bob's disk: %v", entries)
	}
}

func TestShareEnvTier3BrokeredProxyTokenEndToEnd(t *testing.T) {
	const realUpstreamKey = "sk-test-alice-never-sent-to-bob-999"

	var upstreamAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied-ok"))
	}))
	defer upstream.Close()

	h := agentauth.NewHandler("")
	srv := httptest.NewServer(h)
	defer srv.Close()
	h.SetBaseURL(srv.URL)

	aliceDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(aliceDir, ".env.staging"), []byte("OPENAI_API_KEY="+realUpstreamKey+"\n"), 0o600)

	var shareOut, ownerOut syncBuf
	shareErrCh := make(chan error, 1)
	go func() {
		shareErrCh <- ShareEnvStreams([]string{
			"shop", "--dir", aliceDir, "--variant", "staging", "--mode", "test",
			"--for", "bob",
			"--proxy", "custom=OPENAI_API_KEY:OPENAI_BASE_URL:" + upstream.URL,
			"--max-requests", "5",
			"--server", srv.URL, "--approve-wait", "--yes", "--timeout", "10",
		}, &shareOut, &ownerOut)
	}()

	var inviteURL string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, field := range strings.Fields(shareOut.String()) {
			if strings.HasPrefix(field, srv.URL+"/env/CH-") {
				inviteURL = field
				break
			}
		}
		if inviteURL != "" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if inviteURL == "" {
		t.Fatalf("invite URL not printed; shareOut:\n%s", shareOut.String())
	}

	// Bob joins and sees ONLY ch_proxy_... + relay URL — NEVER Alice's real key.
	var joinOut bytes.Buffer
	err := EnvJoin([]string{
		inviteURL, "--as", "bob", "--timeout", "10", "--",
		"sh", "-c", `printf 'URL=%s TOKEN=%s' "$OPENAI_BASE_URL" "$OPENAI_API_KEY"`,
	}, &joinOut)
	if err != nil {
		t.Fatalf("EnvJoin failed: %v\noutput: %s", err, joinOut.String())
	}
	if err := <-shareErrCh; err != nil {
		t.Fatalf("ShareEnv failed: %v", err)
	}

	got := strings.TrimSpace(joinOut.String())
	if strings.Contains(got, realUpstreamKey) {
		t.Fatalf("Bob received Alice's real upstream key: %q", got)
	}
	if !strings.Contains(got, srv.URL+"/v1/proxy/pg_") || !strings.Contains(got, "TOKEN=ch_proxy_") {
		t.Fatalf("expected brokered proxy URL + ch_proxy_ token, got %q", got)
	}

	// Prove Bob's injected env can actually call upstream through the broker.
	parts := strings.Fields(got)
	proxyURL := strings.TrimPrefix(parts[0], "URL=")
	proxyTok := strings.TrimPrefix(parts[1], "TOKEN=")
	req, _ := http.NewRequest(http.MethodPost, proxyURL+"/v1/chat/completions", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+proxyTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("proxy call failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || upstreamAuth != "Bearer "+realUpstreamKey {
		t.Fatalf("proxy did not forward with swapped upstream secret: status=%d auth=%q", resp.StatusCode, upstreamAuth)
	}

	// Verify stdout contains ONLY the recipient-safe card and stderr holds owner controls.
	recipientCard := shareOut.String()
	ownerBlock := ownerOut.String()
	for _, forbidden := range []string{"X-Owner-Token", "/revoke", "Owner controls"} {
		if strings.Contains(recipientCard, forbidden) {
			t.Fatalf("recipient stdout leaked %q:\n%s", forbidden, recipientCard)
		}
	}
	flatCard := strings.Join(strings.Fields(strings.NewReplacer("│", " ", "├", " ", "└", " ", "─", " ").Replace(recipientCard)), " ")
	if !strings.Contains(flatCard, "install.sh | sh -s -- --no-setup && export PATH=\"$HOME/.local/bin:$PATH\" && cub agent join") ||
		!strings.Contains(flatCard, "--as bob -- npm run dev") {
		t.Fatalf("recipient invite card missing PATH-safe --no-setup 1st-run command with --as bob:\n%s", recipientCard)
	}
	if strings.Contains(recipientCard, "claude plugin install") {
		t.Fatalf("recipient invite card should not tell fresh recipient to run claude plugin install && confighub:\n%s", recipientCard)
	}
	if !strings.Contains(ownerBlock, "Owner controls (keep private") || !strings.Contains(ownerBlock, "X-Owner-Token") || !strings.Contains(ownerBlock, "/revoke") {
		t.Fatalf("owner stderr missing revocation controls:\n%s", ownerBlock)
	}
}

func TestShareEnvForRecipientRejectsWrongRequester(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("USER", "reviewer") // Different from --for reviewer@team to prove exact printed command works!
	srv := newMockAuthDiffHandler(t)
	defer srv.close()

	aliceDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(aliceDir, ".env"), []byte("MODE=staging\nSTRIPE_TEST_KEY=sk_" + "test_only_for_reviewer\n"), 0o600)

	// 1. Without --yes and with nil confirmIn, --approve-wait must refuse silent auto-approval.
	var noTTYOut, noTTYErr syncBuf
	noTTYDone := make(chan error, 1)
	go func() {
		noTTYDone <- ShareEnvIO([]string{
			"shop", "--dir", aliceDir, "--server", srv.url,
			"--for", "reviewer@team",
			"--include-test-key", "STRIPE_TEST_KEY",
			"--approve-wait", "--timeout", "5",
		}, nil, &noTTYOut, &noTTYErr)
	}()
	var noTTYURL string
	urlRE := regexp.MustCompile(`http://[^\s]+/env/CH-[A-Z0-9-]+`)
	for dl := time.Now().Add(3 * time.Second); time.Now().Before(dl); time.Sleep(20 * time.Millisecond) {
		if m := urlRE.FindString(noTTYOut.String()); m != "" {
			noTTYURL = m
			break
		}
	}
	if noTTYURL == "" {
		t.Fatalf("invite URL not printed:\n%s", noTTYOut.String())
	}
	var unusedJoin bytes.Buffer
	_ = EnvJoin([]string{noTTYURL, "--as", "reviewer@team", "--timeout", "1", "--", "sh", "-c", "echo should-not-run"}, &unusedJoin)
	if err := <-noTTYDone; err == nil || !strings.Contains(err.Error(), "requires interactive confirmation") {
		t.Fatalf("expected interactive confirmation error when confirmIn is nil and --yes omitted, got err=%v", err)
	}

	// 2. Full interactive flow: exact printed `run` command + owner denies 1st requester ("n\n"), approves 2nd ("y\n").
	var shareOut, ownerOut syncBuf
	shareErrCh := make(chan error, 1)
	confirmIn := strings.NewReader("n\ny\n")
	go func() {
		shareErrCh <- ShareEnvIO([]string{
			"shop", "--dir", aliceDir, "--server", srv.url,
			"--for", "reviewer@team",
			"--include-test-key", "STRIPE_TEST_KEY",
			"--approve-wait", "--timeout", "10",
		}, confirmIn, &shareOut, &ownerOut)
	}()

	var printedJoinArgs []string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, line := range strings.Split(shareOut.String(), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "cub agent join ") {
				cmdPart := strings.TrimPrefix(trimmed, "cub agent join ")
				if dash := strings.Index(cmdPart, " -- "); dash >= 0 {
					printedJoinArgs = strings.Fields(cmdPart[:dash])
					break
				}
			}
		}
		if len(printedJoinArgs) > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(printedJoinArgs) == 0 {
		t.Fatalf("failed to parse exact generated join command from stdout:\n%s", shareOut.String())
	}
	// Verify the exact printed command carries --as reviewer@team!
	if !strings.Contains(strings.Join(printedJoinArgs, " "), "--as reviewer@team") {
		t.Fatalf("generated join command omitted --as reviewer@team: %v\nfull card:\n%s", printedJoinArgs, shareOut.String())
	}

	// Wrong requester ("mallory") must be skipped automatically.
	var malloryOut bytes.Buffer
	if err := EnvJoin([]string{printedJoinArgs[0], "--as", "mallory", "--timeout", "1", "--", "sh", "-c", `echo "LEAK=$STRIPE_TEST_KEY"`}, &malloryOut); err == nil {
		t.Fatalf("expected mallory to be skipped, got output: %s", malloryOut.String())
	}

	// Spoofed label using exact printed args, but owner answers "n\n" at fingerprint prompt -> denied!
	var deniedOut bytes.Buffer
	deniedArgs := append(append([]string{}, printedJoinArgs...), "--timeout", "3", "--", "sh", "-c", `echo "LEAK=$STRIPE_TEST_KEY"`)
	// A timeout also produces an error, but leaves the request pending at the relay.
	if err := EnvJoin(deniedArgs, &deniedOut); err == nil || !strings.Contains(err.Error(), "was declined") || deniedOut.Len() != 0 {
		t.Fatalf("expected an explicit decline without running the recipient command, err=%v output bytes=%d", err, deniedOut.Len())
	}

	// Real recipient runs the EXACT printed join command (while local $USER is "reviewer") and owner confirms "y\n"!
	var okOut bytes.Buffer
	okArgs := append(append([]string{}, printedJoinArgs...), "--timeout", "10", "--", "sh", "-c", `printf "%s" "$STRIPE_TEST_KEY"`)
	if err := EnvJoin(okArgs, &okOut); err != nil {
		t.Fatalf("exact printed join command failed: %v\nowner stderr:\n%s", err, ownerOut.String())
	}
	if err := <-shareErrCh; err != nil {
		t.Fatalf("ShareEnvIO failed: %v", err)
	}
	if strings.TrimSpace(okOut.String()) != "sk_" + "test_only_for_reviewer" {
		t.Fatalf("recipient got %q, want sk_" + "test_only_for_reviewer", okOut.String())
	}
	ownerText := ownerOut.String()
	for _, want := range []string{`Skipped join request`, `"mallory"`, `Approve join request`, `key fingerprint:`, `Denied join request`, `Approved reviewer@team`} {
		if !strings.Contains(ownerText, want) {
			t.Fatalf("owner stderr missing %q:\n%s", want, ownerText)
		}
	}
}

func TestStarterExportStripsSecretsAndParsesAsValidStarter(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "0")
	project := t.TempDir()

	envFile := filepath.Join(project, ".env")
	_ = os.WriteFile(envFile, []byte("EDGE_CACHE_SECONDS=60\nSTRIPE_SECRET_KEY=sk_" + "live_MustStrip123456\nDATABASE_URL=postgres://u:secretpass@db/app\n"), 0o600)

	// Record a private user prompt and edit in the local journal.
	privateNote := "PRIVATE_CLIENT_NOTE_99"
	for _, ev := range []map[string]any{
		{"session_id": "se1", "cwd": project, "hook_event_name": "SessionStart", "source": "startup"},
		{"session_id": "se1", "cwd": project, "hook_event_name": "UserPromptSubmit", "prompt": "Set EDGE_CACHE_SECONDS=30 for " + privateNote + " only"},
	} {
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	_ = os.WriteFile(envFile, []byte("EDGE_CACHE_SECONDS=30\nSTRIPE_SECRET_KEY=sk_" + "live_MustStrip123456\nDATABASE_URL=postgres://u:secretpass@db/app\n"), 0o600)
	b, _ := json.Marshal(map[string]any{
		"session_id": "se1", "cwd": project, "hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": envFile, "old_string": "EDGE_CACHE_SECONDS=60", "new_string": "EDGE_CACHE_SECONDS=30"},
	})
	Hook(bytes.NewReader(b), io.Discard)
	stopEv, _ := json.Marshal(map[string]any{
		"session_id": "se1", "cwd": project, "hook_event_name": "Stop",
		"last_assistant_message": "Updated EDGE_CACHE_SECONDS to 30 for " + privateNote,
	})
	Hook(bytes.NewReader(stopEv), io.Discard)

	// 1. Default export must strip secrets AND omit unreviewed prompt/journal text.
	outPath := filepath.Join(t.TempDir(), "shop-starter.yaml")
	var msg bytes.Buffer
	if err := StarterExport([]string{project, "--name", "shop-defaults", "--out", outPath}, &msg); err != nil {
		t.Fatalf("StarterExport default: %v", err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	yml := string(raw)
	if strings.Contains(yml, "sk_" + "live_") || strings.Contains(yml, "secretpass") || strings.Contains(yml, "STRIPE_SECRET_KEY") {
		t.Fatalf("StarterExport leaked a secret:\n%s", yml)
	}
	if strings.Contains(yml, privateNote) {
		t.Fatalf("StarterExport leaked private prompt/journal note %q:\n%s", privateNote, yml)
	}
	for _, want := range []string{
		"starter: shop-defaults",
		"version: 1",
		"owns: [EDGE_CACHE_SECONDS]",
		"key: EDGE_CACHE_SECONDS",
		`value: "30"`,
		"approval: live",
	} {
		if !strings.Contains(yml, want) {
			t.Fatalf("StarterExport missing %q:\n%s", want, yml)
		}
	}

	// 2. Deliberate shareable explanation passed via --reason KEY=TEXT survives,
	// while private prompt text and synthetic secrets remain absent.
	approvedPath := filepath.Join(t.TempDir(), "shop-approved.yaml")
	msg.Reset()
	if err := StarterExport([]string{
		project, "--name", "shop-defaults",
		"--reason", "EDGE_CACHE_SECONDS=Keep 30s price cache during holiday sale",
		"--out", approvedPath,
	}, &msg); err != nil {
		t.Fatalf("StarterExport with --reason: %v", err)
	}
	approvedRaw, err := os.ReadFile(approvedPath)
	if err != nil {
		t.Fatal(err)
	}
	approvedYML := string(approvedRaw)
	if strings.Contains(approvedYML, privateNote) || strings.Contains(approvedYML, "sk_" + "live_") {
		t.Fatalf("approved StarterExport leaked private note or secret:\n%s", approvedYML)
	}
	if !strings.Contains(approvedYML, "Keep 30s price cache during holiday sale") {
		t.Fatalf("approved StarterExport missing explicit --reason:\n%s", approvedYML)
	}

	// 3. Reject a --reason that embeds a credential.
	if err := StarterExport([]string{project, "--reason", "EDGE_CACHE_SECONDS=sk_" + "live_MustReject123456"}, &msg); err == nil {
		t.Fatalf("expected StarterExport to reject credential in --reason")
	}

	// 4. Private local journal must remain intact after export.
	var foundPrivate bool
	for _, rec := range records(Project(project), false) {
		for _, tEntry := range turns(rec.entries) {
			if strings.Contains(tEntry.asked, privateNote) {
				foundPrivate = true
			}
		}
	}
	if !foundPrivate {
		t.Fatalf("private local journal lost original prompt after StarterExport")
	}
}

func TestShareEnvAutoApproveWaitWithOsStdinTTY(t *testing.T) {
	// Regression test for real CLI path (plugin.go passes os.Stdin as confirmIn):
	// interactive TTY sessions must default approveWait ON unless --no-wait is set.
	srv := newMockAuthDiffHandler(t)
	defer srv.close()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("NEXT_PUBLIC_APP_URL=https://staging.example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	origTTY := stdinIsTTY
	stdinIsTTY = func() bool { return true }
	defer func() { stdinIsTTY = origTTY }()

	// With confirmIn == os.Stdin and TTY=true, ShareEnvIO must enter the approve-wait
	// loop (here hitting --timeout 1 cleanly because no join arrives) instead of exiting immediately.
	var out, errBuf bytes.Buffer
	err := ShareEnvIO([]string{
		"demo", "--dir", dir, "--mode", "test", "--server", srv.url, "--timeout", "1",
	}, os.Stdin, &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for join request") {
		t.Fatalf("expected auto approve-wait timeout with os.Stdin+TTY, got err=%v\nstderr=%s", err, errBuf.String())
	}

	// Passing --no-wait disables auto approve-wait even on a TTY.
	out.Reset()
	errBuf.Reset()
	if err := ShareEnvIO([]string{
		"demo", "--dir", dir, "--mode", "test", "--server", srv.url, "--no-wait",
	}, os.Stdin, &out, &errBuf); err != nil {
		t.Fatalf("--no-wait should return immediately without waiting: %v", err)
	}
}
