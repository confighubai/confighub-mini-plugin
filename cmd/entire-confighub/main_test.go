package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Each session why names is matched to the Entire checkpoint of the newest
// commit that carried its record.
func TestCheckpoints(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	git("init", "-q", "-b", "main")
	rec := filepath.Join(dir, ".cub-mini", "changes")
	os.MkdirAll(rec, 0o755)
	os.WriteFile(filepath.Join(rec, "bf549f38-0dcf.record"), []byte("{}"), 0o644)
	git("add", "-A")
	git("commit", "-qm", "Scale api to 4\n\nReasons:\nk8s/api.yaml replicas: sale\n\nEntire-Checkpoint: 01OLD")
	os.WriteFile(filepath.Join(rec, "bf549f38-0dcf.record"), []byte("{\"x\":1}"), 0o644)
	git("commit", "-qam", "More\n\nEntire-Checkpoint: 01NEW")
	os.WriteFile(filepath.Join(rec, "fbc7b62d-d588.record"), []byte("{}"), 0o644)
	git("add", "-A")
	git("commit", "-qm", "Trim, with no Entire")
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	os.Chdir(dir)
	var out bytes.Buffer
	checkpoints("26 October 19:07  2 → 4  session bf549f38\n26 October 19:08  4 → 1  session fbc7b62d\n", &out)
	got := out.String()
	if !strings.Contains(got, "session bf549f38   entire checkpoint explain 01NEW") {
		t.Errorf("checkpoint for bf549f38:\n%s", got)
	}
	if strings.Contains(got, "fbc7b62d") {
		t.Errorf("a session with no checkpoint was named:\n%s", got)
	}
}
