package promote

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gatedCopy is a fake hub whose web-acme waits for an approval, with a cluster
// that pulls nothing from it until cub cluster attach has run, and no change
// order until one is made.
func gatedCopy(t *testing.T, attached bool) (cub, cubLog, kubectl string) {
	t.Helper()
	base, cubLog, kubectl, _ := setUp(t, []map[string]any{gitApp("web-from-git", webResources...)}, "", webYAML, map[string]string{
		"space get web-acme":                                             jsonString(t, map[string]any{"Space": map[string]any{"Slug": "web-acme", "ComponentID": "web-id", "Labels": map[string]any{"Variant": "acme"}}}),
		"component get web-id":                                           `{"Component":{"Slug":"web","AllowedChangeWorkflowIDs":["wf-id"]}}`,
		"changeworkflow get --space workflows wf-id":                     `{"ChangeWorkflow":{"Slug":"web-acme-approval","Stages":[{"Name":"acme","Prerequisites":["approval"]}]}}`,
		"unit list --space web-acme":                                     `[{"Unit":{"Slug":"web","HeadRevisionNum":3}}]`,
		"revision list web --space web-acme --tag tag-1":                 `[{"Revision":{"RevisionNum":3}}]`,
		"changeorder create switch-to-hub":                               `{}`,
		"variant approve web-acme --change-order web-acme/switch-to-hub": `{}`,
		"space update --patch web-acme":                                  "",
		"release publish web-acme":                                       `{"Release":{"ReleaseID":"release","ReleaseNum":1,"ManifestDigest":"sha256:release"}}`,
		"release list --space web-acme":                                  `[{"Release":{"ReleaseNum":1}}]`,
		"release get 1 --space web-acme":                                 `{"Release":{"ReleaseNum":1}}`,
	})
	dir := t.TempDir()
	marker := filepath.Join(dir, "attached")
	if attached {
		if err := os.WriteFile(marker, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	target := `[{"Space":{"Slug":"dh"},"Target":{"Slug":"target","TargetID":"t1","Annotations":{"confighub.com/apps-space":"dh-argo-apps","confighub.com/cluster-controller":"argo"}}}]`
	script := fmt.Sprintf(`#!/bin/sh
case "$*" in
  *"cluster attach"*) echo "$*" >> %[1]q; touch %[2]q
    echo "Attached dh."; echo; echo "Argo CD: already installed, left as found (initial admin password: %[3]s)"; exit 0;;
  *"target list"*) echo "$*" >> %[1]q; if [ -f %[2]q ]; then echo '%[4]s'; else echo '[]'; fi; exit 0;;
  *"changeorder get switch-to-hub"*) echo "$*" >> %[1]q; if [ -f %[2]q.order ]; then echo '{"ChangeOrder":{"Slug":"switch-to-hub","ReleaseTagID":"tag-1"}}'; exit 0; fi; echo "not found" >&2; exit 1;;
  *"changeorder create"*) touch %[2]q.order;;
esac
exec %[5]q "$@"
`, cubLog, marker, argoSecret, target, base)
	cub = filepath.Join(dir, "cub")
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return cub, cubLog, kubectl
}

// A cluster that is not attached to the hub is refused with the one command
// that attaches it and moves delivery. It named cub cluster attach before,
// which prints Argo CD's admin password, and agents passed that on.
func TestDeployFromHubNamesTheOneLineForAClusterNotAttached(t *testing.T) {
	cub, cubLog, kubectl := gatedCopy(t, false)
	var out bytes.Buffer
	err := deployFromHub(cub, kube{Kubectl: kubectl}, &out, []string{"web", "--variant", "acme", "--kube-context", "kind-dh"})
	want := "kind-dh is not attached to this hub, so nothing on it can pull web-acme from the hub. Nothing was changed. To attach it and move delivery in one command, run this in your own terminal; it leaves Argo CD's admin password out of what it prints:\n  cub mini deploy-from-hub web --variant acme --kube-context kind-dh --attach dh --approve"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant %s", err, want)
	}
	if l := logOf(t, cubLog); strings.Contains(l, "cluster attach") || strings.Contains(l, "changeorder create") || strings.Contains(l, "publish") {
		t.Fatalf("a refusal changed something:\n%s", l)
	}
}

// A copy behind an approval, moved with no change order, is refused with
// the one command that makes the order, approves it and moves delivery. It
// named three commands before.
func TestDeployFromHubNamesTheOneLineForACopyWithNoOrder(t *testing.T) {
	cub, cubLog, kubectl := gatedCopy(t, true)
	var out bytes.Buffer
	err := deployFromHub(cub, kube{Kubectl: kubectl}, &out, []string{"web", "--variant", "acme", "--kube-context", "kind-dh"})
	want := "web-acme is behind an approval, so moving its delivery needs a change order a person has approved. Nothing was changed. To make that order, approve it and move delivery in one command, run this in your own terminal; it shows what it would move and asks you first:\n  cub mini deploy-from-hub web --variant acme --kube-context kind-dh --approve"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant %s", err, want)
	}
	if l := logOf(t, cubLog); strings.Contains(l, "changeorder create") || strings.Contains(l, "publish") {
		t.Fatalf("a refusal changed something:\n%s", l)
	}
}

// The one line works: it attaches the cluster with the password left out,
// makes the order that pins the copy, approves it and moves delivery.
func TestDeployFromHubAttachesMakesTheOrderAndMoves(t *testing.T) {
	cub, cubLog, kubectl := gatedCopy(t, false)
	kubeDir := filepath.Dir(kubectl)
	t.Setenv("PATH", kubeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	var out bytes.Buffer
	err := deployFromHub(cub, kube{Kubectl: kubectl}, &out, []string{"web", "--variant", "acme", "--kube-context", "kind-dh", "--attach", "dh", "--approve", "--yes"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	said := out.String()
	for _, want := range []string{
		"Review the revisions now held in web-acme, which a new change order will pin. Move delivery from git://host.docker.internal:19419/acme.git to the hub, once kind-dh is attached to it as dh.\n",
		"Attached dh.\n",
		"Argo CD's admin password is left out of this output, so that an agent that reads it does not see the password.",
		"Made the change order web-acme/switch-to-hub, which pins web-acme as it is now.\n",
		"Approved web-acme/switch-to-hub.\n",
		"Release 1 of web-acme published for dh/target.\n",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("output lacks %q:\n%s", want, said)
		}
	}
	if strings.Contains(said, argoSecret) {
		t.Fatalf("the password reached the output:\n%s", said)
	}
	l := logOf(t, cubLog)
	if a, o, p := strings.Index(l, "cluster attach dh --kube-context kind-dh --controller argo --no-install --no-k8sbot"), strings.Index(l, "variant approve"), strings.Index(l, "release publish"); a < 0 || o < a || p < o {
		t.Fatalf("not attached, approved and published in that order:\n%s", l)
	}
}

// Asked to approve a copy that waits for no approval, it says so, and the
// line without --approve.
func TestDeployFromHubSaysThereIsNothingToApprove(t *testing.T) {
	cub, _, kubectl, _ := setUp(t, []map[string]any{gitApp("web-from-git", webResources...)}, "", webYAML)
	var out bytes.Buffer
	err := deployFromHub(cub, kube{Kubectl: kubectl}, &out, []string{"web", "--variant", "acme", "--kube-context", "kind-dh", "--approve"})
	want := "web-acme is behind no approval, so there is nothing to approve, and nothing was changed. Run the same line without --approve:\n  cub mini deploy-from-hub web --variant acme --kube-context kind-dh"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant %s", err, want)
	}
}
