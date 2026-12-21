package hub

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
