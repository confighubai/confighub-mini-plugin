package journal

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatusCardPluginOnlyAndConnected(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("NO_COLOR", "1")
	project := t.TempDir()

	// Without Claude Code wired, footer shows CLI commands instead of /cub:* slash commands.
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	var pluginOut bytes.Buffer
	if err := StatusCard([]string{"--dir", project}, &pluginOut); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"╭─", "Zero Hub · offline", "memory", "waiting", "cub agent push", "╰─"} {
		if !strings.Contains(pluginOut.String(), want) {
			t.Fatalf("Zero Hub status card missing %q:\n%s", want, pluginOut.String())
		}
	}
	if strings.Contains(pluginOut.String(), "/cub:staging") {
		t.Fatalf("non-Claude status card should not advertise /cub:staging:\n%s", pluginOut.String())
	}

	if err := FieldLocks([]string{"RATE_LIMIT", "--reason", "Launch surge", "--dir", project, "--card=false"}, &pluginOut); err != nil {
		t.Fatal(err)
	}
	pluginOut.Reset()
	if err := StatusCard([]string{"--dir", project}, &pluginOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pluginOut.String(), "RATE_LIMIT (Launch surge)") || !strings.Contains(pluginOut.String(), "active local lock") {
		t.Fatalf("plugin-only status card omitted active local lock:\n%s", pluginOut.String())
	}

	if err := os.WriteFile(filepath.Join(project, ".confighub-app"), []byte("shop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var hubOut bytes.Buffer
	if err := StatusCard([]string{"--dir", project}, &hubOut); err != nil {
		t.Fatal(err)
	}
	got := hubOut.String()
	flatGot := strings.Join(strings.Fields(strings.NewReplacer("│", " ", "├", " ", "└", " ", "─", " ").Replace(got)), " ")
	for _, want := range []string{"╭─", "ConfigHub · shop (app marker only · hub unverified)", "RATE_LIMIT (Launch surge)", "no hub connection is verified locally", "cub variant approve --change-order", "╰─"} {
		if !strings.Contains(got, want) && !strings.Contains(flatGot, want) {
			t.Fatalf("unverified-marker status card missing %q:\n%s", want, got)
		}
	}
	for _, forbidden := range []string{"connected to hub", "staging      ✓ ready", "production   ✓ gated", "cub mini approve", "cub inbox"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("unverified-marker status card must not claim %q:\n%s", forbidden, got)
		}
	}
}

func TestStatusCardGuideDetectsRepoCapabilities(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("NO_COLOR", "1")
	project := t.TempDir()

	if err := os.WriteFile(filepath.Join(project, ".env"), []byte("CACHE=on\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "vercel.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".confighub-bundle.yaml"), []byte("app: demo\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := StatusCard([]string{"--dir", project, "--guide"}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	flatGot := strings.Join(strings.Fields(strings.NewReplacer("│", " ", "├", " ", "└", " ", "─", " ").Replace(got)), " ")
	for _, want := range []string{
		"What you can do in",
		"app config (.env / JSON)",
		"Vercel",
		"OCI Config Bundle",
		"1. Rehearse & Memory",
		"2. Variants & Sandboxes",
		"3. Blueprints & Handoffs",
		"--export-md diff.md",
		"cub agent starter --save",
		"cub agent share --approve-wait",
		"4. K8s & OCI bundles",
		"brief/principles.html",
	} {
		if !strings.Contains(got, want) && !strings.Contains(flatGot, want) {
			t.Fatalf("--guide card missing %q:\n%s", want, got)
		}
	}
}

func TestStatusCardSurfacesDoctrineBoundaries(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("NO_COLOR", "1")
	t.Setenv("CODER_WORKSPACE_NAME", "agent-2")
	project := t.TempDir()

	if err := os.WriteFile(filepath.Join(project, ".env"), []byte("APP_MODE=staging\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AddSpaceConnections(project, []string{"vercel", "stripe"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := StatusCard([]string{"--dir", project}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"appconfigs", ".env", "services", "stripe, vercel", "sandbox", "coder:agent-2", "variants", "promote to staging/prod"} {
		if !strings.Contains(got, want) {
			t.Fatalf("doctrine status card missing %q:\n%s", want, got)
		}
	}
}
