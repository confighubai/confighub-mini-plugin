package journal

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSpaceConnectionsDurableAndIsolated(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	repo := filepath.Join(t.TempDir(), "my-shop")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}

	restoreA, err := WithSpace("shop-a")
	if err != nil {
		t.Fatal(err)
	}
	got, err := AddSpaceConnections(repo, []string{"vercel", "cf", "stripe"})
	if err != nil {
		t.Fatalf("AddSpaceConnections: %v", err)
	}
	wantA := []string{"cloudflare", "stripe", "vercel"}
	if !reflect.DeepEqual(got, wantA) {
		t.Fatalf("AddSpaceConnections = %v, want %v", got, wantA)
	}
	if listed := ListSpaceConnections(repo); !reflect.DeepEqual(listed, wantA) {
		t.Fatalf("ListSpaceConnections(shop-a) = %v, want %v", listed, wantA)
	}
	restoreA()

	// Different Space starts empty.
	restoreB, err := WithSpace("shop-b")
	if err != nil {
		t.Fatal(err)
	}
	if listed := ListSpaceConnections(repo); len(listed) != 0 {
		t.Fatalf("ListSpaceConnections(shop-b) = %v, want empty", listed)
	}
	if _, err := AddSpaceConnections(repo, []string{"nope-stack"}); err == nil {
		t.Fatalf("expected error for unsupported stack")
	}
	restoreB()

	// Clear shop-a removes connections cleanly.
	restoreA2, _ := WithSpace("shop-a")
	defer restoreA2()
	if err := ClearSpaceConnections(repo); err != nil {
		t.Fatalf("ClearSpaceConnections: %v", err)
	}
	if listed := ListSpaceConnections(repo); len(listed) != 0 {
		t.Fatalf("expected empty after clear, got %v", listed)
	}
}

func TestDetectRepoStacksReadOnly(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "vercel.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "wrangler.jsonc"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	envContent := strings.Join([]string{
		"# sample",
		"STRIPE_API_KEY=placeholder",
		"OPENAI_API_KEY=placeholder",
		"NEXT_PUBLIC_SUPABASE_URL=https://example.supabase.co",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".env.example"), []byte(envContent), 0o644); err != nil {
		t.Fatal(err)
	}

	got := DetectRepoStacks(repo)
	want := []string{"cloudflare", "openai", "stripe", "supabase", "vercel"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DetectRepoStacks = %v, want %v", got, want)
	}
}

func TestDefaultSpaceNamePriority(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "My Shop App")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	// 3. Fallback to sanitized folder name
	if got := DefaultSpaceName(repo, nil); got != "my-shop-app" {
		t.Fatalf("folder fallback = %q, want %q", got, "my-shop-app")
	}
	// 2. .confighub-app takes precedence over folder name
	if err := os.WriteFile(filepath.Join(repo, ".confighub-app"), []byte("checkout-staging\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DefaultSpaceName(repo, nil); got != "checkout-staging" {
		t.Fatalf(".confighub-app = %q, want %q", got, "checkout-staging")
	}
	// 1. CONFIGHUB_SPACE takes precedence over .confighub-app
	if got := DefaultSpaceName(repo, []string{"CONFIGHUB_SPACE=team-prod-preview"}); got != "team-prod-preview" {
		t.Fatalf("CONFIGHUB_SPACE = %q, want %q", got, "team-prod-preview")
	}
}
