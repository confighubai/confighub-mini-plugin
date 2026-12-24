package hub

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentHaltAndResumeLifecycle(t *testing.T) {
	haltPath := filepath.Join(t.TempDir(), "halt")
	t.Setenv("CUB_MINI_HALT_FILE", haltPath)

	// --help prints canonical usage without creating the halt file
	if err := haltAgents(func() string { return "" }, []string{"--help"}); err != nil {
		t.Fatalf("halt --help returned error: %v", err)
	}
	if _, err := os.Stat(haltPath); !os.IsNotExist(err) {
		t.Fatalf("halt --help should not create halt file")
	}

	// Unknown flag returns canonical `cub agent halt` usage
	if err := haltAgents(func() string { return "" }, []string{"--bogus"}); err == nil || !strings.Contains(err.Error(), "cub agent halt") {
		t.Fatalf("expected canonical cub agent halt usage error, got: %v", err)
	}

	// Halt creates the halt marker
	if err := haltAgents(func() string { return "" }, nil); err != nil {
		t.Fatalf("haltAgents failed: %v", err)
	}
	if _, err := os.Stat(haltPath); err != nil {
		t.Fatalf("expected halt file to exist after halt: %v", err)
	}

	// resume --help does not clear the halt file
	if err := resumeAgents([]string{"--help"}); err != nil {
		t.Fatalf("resume --help failed: %v", err)
	}
	if _, err := os.Stat(haltPath); err != nil {
		t.Fatalf("resume --help should not remove halt file: %v", err)
	}

	// Resume clears the halt marker
	if err := resumeAgents(nil); err != nil {
		t.Fatalf("resumeAgents failed: %v", err)
	}
	if _, err := os.Stat(haltPath); !os.IsNotExist(err) {
		t.Fatalf("expected halt file removed after resume")
	}

	// Second resume is idempotent
	if err := resumeAgents(nil); err != nil {
		t.Fatalf("idempotent resumeAgents failed: %v", err)
	}
}
