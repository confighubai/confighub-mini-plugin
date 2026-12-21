package journal

import (
	"strings"
	"testing"

	pluginassets "github.com/confighubai/confighub-mini-plugin/plugins/confighub"
)

// An agent asked to delete an app deleted its Spaces and left the Component,
// so the app was still there. The guide says how to delete the whole app.
func TestTheGuideDeletesTheWholeAppNotOnlyItsSpaces(t *testing.T) {
	b, err := pluginassets.App.ReadFile("skills/app-with-confighub/references/app-operations.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cub component delete --recursive --detach APP", "Deleting only the Spaces\nleaves the Component"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("app-operations.md does not say %q", want)
		}
	}
}

// The Kustomization the hub's cutover makes for Flux does not prune, so
// deleting it as it is leaves the app running. The guide turns pruning on
// before the delete.
func TestTheGuideTurnsFluxPruningOnBeforeDeletingTheApp(t *testing.T) {
	b, err := pluginassets.App.ReadFile("skills/app-with-confighub/references/app-operations.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	patch := strings.Index(text, `kubectl -n flux-system patch kustomization APP-live --type merge -p '{"spec":{"prune":true}}'`)
	del := strings.Index(text, "kubectl -n flux-system delete kustomization APP-live")
	hub := strings.Index(text, "cub component delete --recursive --detach APP")
	if patch < 0 || del < 0 || !(patch < del && del < hub) {
		t.Errorf("app-operations.md does not turn pruning on for the hub's Flux Kustomization, then delete it, before deleting the app from the hub")
	}
}

// The guide gives the way back to Git as one line to record as it is: with
// the app's name and --push, and never as kubectl patches written by hand.
func TestTheGuideGivesTheOneLineBackToGit(t *testing.T) {
	b, err := pluginassets.App.ReadFile("skills/app-with-confighub/references/app-operations.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.Contains(text, "`cub repo back-to-git APP --variant live --repo CHECKOUT --kube-context CONTEXT --push`") {
		t.Errorf("the guide does not give the one line back to Git")
	}
	if !strings.Contains(text, "Do not write `kubectl patch` lines") {
		t.Errorf("the guide does not say not to write the way back by hand")
	}
}

// Asked to delete one app, agents on the Argo CD page deleted the whole kind
// cluster after their Application delete failed: the kubectl command was kept
// in a shell variable, which zsh does not split into words. The guide says to
// remove the app only, never the cluster, to stop when the delete fails, and
// to write kubectl --context in each command.
func TestTheGuideNeverDeletesAClusterToRemoveOneApp(t *testing.T) {
	b, err := pluginassets.App.ReadFile("skills/app-with-confighub/references/app-operations.md")
	if err != nil {
		t.Fatal(err)
	}
	// Lines wrap anywhere: the words are read as one line.
	text := strings.Join(strings.Fields(string(b)), " ")
	for _, want := range []string{
		"Never delete a cluster to remove one app",
		"If deleting the Application or Kustomization fails, stop there and say so",
		"write `kubectl --context CONTEXT` in each command",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the guide does not say %q", want)
		}
	}
}
