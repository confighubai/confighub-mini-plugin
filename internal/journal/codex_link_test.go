package journal

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStableBinaryTargetAndSymlinkInstall(t *testing.T) {
	// 1. Ephemeral /tmp binary must fall back to copying (not a symlink into /tmp).
	tmpDir := t.TempDir()
	tmpSrc := filepath.Join(tmpDir, "confighub")
	if err := os.WriteFile(tmpSrc, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	tmpDst := filepath.Join(tmpDir, "claude", "confighub", "bin", "confighub")
	if err := copyProgram(tmpSrc, tmpDst); err != nil {
		t.Fatalf("copyProgram(tmp): %v", err)
	}
	fi, err := os.Lstat(tmpDst)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("ephemeral /tmp source should copy, not symlink: %v", fi.Mode())
	}

	// 2. Homebrew Cellar target must keep the stable bin symlink path.
	brewRoot := filepath.Join(tmpDir, "opt", "homebrew")
	cellarBin := filepath.Join(brewRoot, "Cellar", "confighub-plugin", "0.99.101", "bin", "confighub")
	brewBin := filepath.Join(brewRoot, "bin", "confighub")
	if err := os.MkdirAll(filepath.Dir(cellarBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(brewBin), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(cellarBin, []byte("bin"), 0o755)
	_ = os.Symlink(cellarBin, brewBin)
	if got := stableBinaryTarget(brewBin); got != brewBin {
		t.Fatalf("stableBinaryTarget(homebrew) = %q, want stable %q (never Cellar)", got, brewBin)
	}

	// 3. ~/.local/bin/cub -> ~/.local/bin/confighub must resolve to sibling confighub
	// so progressive replacement of cub never breaks AI client hooks.
	localBin := filepath.Join(tmpDir, "local", "bin")
	_ = os.MkdirAll(localBin, 0o755)
	realConfighub := filepath.Join(localBin, "confighub")
	cubShim := filepath.Join(localBin, "cub")
	_ = os.WriteFile(realConfighub, []byte("bin"), 0o755)
	_ = os.Symlink(realConfighub, cubShim)
	wantReal, _ := filepath.EvalSymlinks(realConfighub)
	if got := stableBinaryTarget(cubShim); got != wantReal {
		t.Fatalf("stableBinaryTarget(cubShim) = %q, want %q", got, wantReal)
	}

	// 4. Non-ephemeral source creates a symlink (even when replacing a legacy copy).
	if isEphemeralBinary("/opt/homebrew/bin/confighub") {
		t.Fatalf("/opt/homebrew/bin/confighub should not be classified ephemeral")
	}
	if isEphemeralBinary("/Users/alice/.local/bin/confighub") {
		t.Fatalf("/Users/alice/.local/bin/confighub should not be classified ephemeral")
	}
	if !isEphemeralBinary("/tmp/confighub") || !isEphemeralBinary("/var/folders/xx/go-build/confighub.test") {
		t.Fatalf("expected /tmp and .test binaries to be classified ephemeral")
	}
}
