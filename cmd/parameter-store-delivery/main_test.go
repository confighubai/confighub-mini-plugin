package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportRefusesAnotherProjectWithoutLeavingHalfAnImport(t *testing.T) {
	dir := t.TempDir()
	link := []byte(`{"parameter":"SSM_MAX_RETRIES","path":"/confighub-test/billing","region":"eu-north-1"}`)
	production := filepath.Join(dir, ".env.production")
	if err := os.WriteFile(production, []byte("SSM_MAX_RETRIES=9\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := importFiles(dir, "SSM_MAX_RETRIES", "5", "5", link); err == nil {
		t.Fatal("overwrote an existing production import")
	}
	if _, err := os.Stat(filepath.Join(dir, ".env.staging")); !os.IsNotExist(err) {
		t.Fatal("left half of the failed import")
	}
	if err := os.Remove(production); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := importFiles(dir, "SSM_MAX_RETRIES", "5", "5", link); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(production); err != nil || string(got) != "SSM_MAX_RETRIES=5\n" {
		t.Fatalf("production import is wrong: %q, %v", got, err)
	}
	err := run([]string{"--profile", "demo", "--region", "eu-north-1", "--path", "/confighub-test/other",
		"--key", "SSM_MAX_RETRIES", "--dir", dir, "--space", "billing-live", "--order", "billing-live/connect",
		"--context", "reader", "--revision", "2", "apply"})
	if err == nil || !strings.Contains(err.Error(), "import link does not match") {
		t.Fatalf("unexpected result for a different AWS path: %v", err)
	}
}
