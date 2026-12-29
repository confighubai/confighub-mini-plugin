package hub

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPluginCheckoutRefreshesAnOlderExpandedProgram(t *testing.T) {
	if _, err := exec.LookPath("gzip"); err != nil {
		t.Skip("gzip is not installed")
	}
	dir := t.TempDir()
	launcher := filepath.Join(dir, "confighub")
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "confighub", "bin", "confighub"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, b, 0o755); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "confighub-"+runtime.GOOS+"-"+runtime.GOARCH)
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho old-program\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(program, old, old); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(program + ".gz")
	if err != nil {
		t.Fatal(err)
	}
	z := gzip.NewWriter(f)
	if _, err := z.Write([]byte("#!/bin/sh\necho new-program\n")); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	// Fail closed when SHA256SUMS is missing.
	if out, err := exec.Command("sh", launcher, "mini", "hook").CombinedOutput(); err == nil || !strings.Contains(string(out), "refusing to unpack without") {
		t.Fatalf("expected fail-closed refusal without SHA256SUMS, got err=%v out=%s", err, out)
	}
	gzBytes, err := os.ReadFile(program + ".gz")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(gzBytes)
	sumsLine := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), filepath.Base(program)+".gz")
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sumsLine), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		out, err := exec.Command("sh", launcher, "mini", "hook").CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "new-program" {
			t.Fatalf("ran a stale program after a checkout update: %v %s", err, out)
		}
	}
	run()
	st, err := os.Stat(program)
	if err != nil {
		t.Fatal(err)
	}
	run()
	again, err := os.Stat(program)
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(again.ModTime()) {
		t.Fatal("unpacked the unchanged program again on the next hook")
	}
}

func TestPluginLauncherTeamModeExpansion(t *testing.T) {
	dir := t.TempDir()
	launcher := filepath.Join(dir, "confighub")
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "confighub", "bin", "confighub"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, b, 0o755); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "confighub-"+runtime.GOOS+"-"+runtime.GOARCH)
	script := "#!/bin/sh\nprintf '%s|%s|%s|%s\\n' \"$CUB_MINI_EARLIER_SESSIONS\" \"$CUB_MINI_COUNT\" \"$CUB_MINI_HOLD_PRODUCTION\" \"$CUB_MINI_AUTO_ALLOW_BASH\"\n"
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", launcher, "mini", "hook")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "CUB_MINI_MODE=team"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("launcher failed: %v %s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "0|0|strict|0" {
		t.Fatalf("expected team mode defaults 0|0|strict|0, got %q", got)
	}
}

func gzipBytes(t *testing.T, raw []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	if _, err := z.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestPluginLauncherFetchesVerifiedSinglePlatformBinaryAndCaches(t *testing.T) {
	if _, err := exec.LookPath("gzip"); err != nil {
		t.Skip("gzip is not installed")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		if _, err2 := exec.LookPath("wget"); err2 != nil {
			t.Skip("neither curl nor wget is installed")
		}
	}

	gzName := fmt.Sprintf("confighub-%s-%s.gz", runtime.GOOS, runtime.GOARCH)
	v1Gz, v1Sum := gzipBytes(t, []byte("#!/bin/sh\necho fetched-v1\n"))
	v2Gz, v2Sum := gzipBytes(t, []byte("#!/bin/sh\necho fetched-v2\n"))

	var hits atomic.Int32
	var serveTampered atomic.Bool
	var serveV2 atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/v0.99.112/" + gzName:
			if serveTampered.Load() {
				_, _ = w.Write([]byte("not-a-valid-gzip-tampered"))
				return
			}
			if serveV2.Load() {
				_, _ = w.Write(v2Gz)
				return
			}
			_, _ = w.Write(v1Gz)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pluginRoot := t.TempDir()
	binDir := filepath.Join(pluginRoot, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "confighub", "bin", "confighub"))
	if err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(binDir, "confighub")
	if err := os.WriteFile(launcher, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginRoot, "plugin.json"), []byte("{\n  \"name\": \"cub\",\n  \"version\": \"0.99.112\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "SHA256SUMS"), []byte(fmt.Sprintf("%s  %s\n", v1Sum, gzName)), 0o644); err != nil {
		t.Fatal(err)
	}

	run := func() (string, error) {
		cmd := exec.Command("sh", launcher, "--version")
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + t.TempDir(),
			"CONFIGHUB_RELEASE_BASE=" + srv.URL,
		}
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}

	// 1. Tampered download MUST fail closed on SHA-256 mismatch.
	serveTampered.Store(true)
	if out, err := run(); err == nil || !strings.Contains(out, "SHA-256 mismatch") {
		t.Fatalf("expected SHA-256 mismatch refusal on tampered download, got err=%v out=%q", err, out)
	}
	serveTampered.Store(false)

	// 2. Valid first run downloads once, verifies, unpacks, and prints clean stdout.
	hits.Store(0)
	out, err := run()
	if err != nil || out != "fetched-v1" {
		t.Fatalf("first fetch failed: err=%v out=%q", err, out)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected 1 download hit on first run, got %d", got)
	}

	// 3. Second run uses unpacked binary with ZERO network hits.
	out, err = run()
	if err != nil || out != "fetched-v1" {
		t.Fatalf("cached run failed: err=%v out=%q", err, out)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected 0 extra downloads on cached run, got total hits=%d", got)
	}

	// 4. Updating SHA256SUMS automatically refreshes to v2.
	serveV2.Store(true)
	if err := os.WriteFile(filepath.Join(binDir, "SHA256SUMS"), []byte(fmt.Sprintf("%s  %s\n", v2Sum, gzName)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = run()
	if err != nil || out != "fetched-v2" {
		t.Fatalf("refresh run failed: err=%v out=%q", err, out)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("expected 2 total download hits after SHA256SUMS refresh, got %d", got)
	}
}
