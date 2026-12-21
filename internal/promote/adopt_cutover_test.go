package promote

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// On a hub that already answers, an agent runs the starter's adopt line
// without --agent and hands the person only the approval it prints. For an
// app Argo CD deploys, that approval has to be the cutover, which approves
// the order and moves delivery to the hub: an ordinary approve leaves the
// controller deploying from Git.
func TestAgentlessGitOpsAdoptPrintsTheCutover(t *testing.T) {
	needsRenderer(t)
	starters, _ := filepath.Abs(filepath.Join("..", "..", "starters"))
	t.Setenv("CUB_MINI_STARTERS", starters)
	// The cluster answers with one Application deploying the app from Git;
	// anything else, rendering the overlays included, goes to the real tool.
	real, err := exec.LookPath("kubectl")
	if err != nil {
		t.Skip("needs kubectl to stand in for the cluster")
	}
	bin := t.TempDir()
	app := `{"items":[{"kind":"Application","metadata":{"name":"api","namespace":"argocd"},"spec":{"source":{"repoURL":"https://git.example/api.git","path":"overlays/prod"}}}]}`
	script := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in\n  *\"get applications.argoproj.io\"*) echo '%s' ;;\n  *) exec %q \"$@\" ;;\nesac\n", app, real)
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := filepath.Join(t.TempDir(), "api")
	writeInput(t, dir, kustomizeInput{Files: plainKustomizeApp()})
	copies := map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging")), "live": rendered(t, filepath.Join(dir, "overlays/prod"))}
	cub, log := hubStandIn(t, "api", copies)
	t.Setenv("CUB_MINI_TIPS", "0")
	said := capture(t, func() {
		err = Adopt(cub, []string{dir, "--name", "api", "--kube-context", "kind-fixture", "--source", "api"})
	})
	if err != nil {
		t.Fatalf("refused: %v\n%s", err, said)
	}
	if !strings.Contains(logOf(t, log), "changeorder create connect --space api-live") {
		t.Fatalf("the starter did not open the connect order:\n%s", said)
	}
	want := fmt.Sprintf("cub mini deploy-from-hub api --variant live --repo %s --kube-context %s --change-order api-live/connect --approve", shellQuote(dir), shellQuote("kind-fixture"))
	if !strings.Contains(said, want) {
		t.Errorf("adopt without --agent did not print the cutover %q:\n%s", want, said)
	}
}
