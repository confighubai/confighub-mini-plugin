package promote

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// The password the fake cluster holds, in every shape cub cluster attach
// could print it, and some it does not print yet.
const argoSecret = "Zq7-hunter-Pw4xL"

// attachSaying runs the starter's attach with a cub that says out, or fails
// with it, and a kubectl that reads the cluster's secret, or cannot.
func attachSaying(t *testing.T, out string, fails, secretReadable bool) (string, error) {
	t.Helper()
	answer := out
	if fails {
		answer = "!" + out
	}
	cub, _ := fake(t, "cub", map[string]string{"cluster attach trial": answer})
	secret := "!Error from server (Forbidden): secrets is forbidden"
	if secretReadable {
		secret = base64.StdEncoding.EncodeToString([]byte(argoSecret))
	}
	kubectl, _ := fake(t, "kubectl", map[string]string{"get secret argocd-initial-admin-secret": secret})
	t.Setenv("PATH", filepath.Dir(kubectl)+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfg := t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	c := cubclient.Client{Cub: cub, Config: cfg, Context: "owner"}
	use := starterUse{plan: &starter.Plan{Starter: &starter.Manifest{Wires: starter.Wires{Delivery: starter.Delivery{Controller: "argocd"}}}}}
	var err error
	said := capture(t, func() { err = use.attachCluster(c, "orders", "trial", "kind-trial") })
	return said, err
}

func TestAttachLeavesArgoPasswordOutOfWhatAdoptPrints(t *testing.T) {
	for _, tc := range []struct {
		name, out       string
		fails, readable bool
		kept            string
	}{
		{name: "as cub prints it for a controller it found",
			out:  "Attached trial.\n\nArgo CD: already installed, left as found (initial admin password: " + argoSecret + ")\n\nLoad the cluster and its cub context into your shell:\n",
			kept: "Argo CD: already installed, left as found\n", readable: true},
		{name: "hostile: as cub prints it for one it installed",
			out: "Argo CD: installed (admin / " + argoSecret + "). It is not exposed outside the cluster\n", readable: true},
		{name: "hostile: on a port, and the secret cannot be read",
			out:  "Argo CD: http://localhost:31080  (admin / " + argoSecret + ")\nUser NodePort window: 31080-31089\n",
			kept: "User NodePort window: 31080-31089\n"},
		{name: "hostile: a line of its own the shapes do not know",
			out: "Password for admin: " + argoSecret + "\nAttached trial.\n", kept: "Attached trial.\n"},
		{name: "hostile: a shape with no word for it, found by its value",
			out: "Argo CD login: admin " + argoSecret + "\nAttached trial.\n", readable: true, kept: "Attached trial.\n"},
		{name: "hostile: attach fails after printing it",
			out: "Argo CD: already installed, left as found (initial admin password: " + argoSecret + ")\nError: the registry credentials could not be written", fails: true, readable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			said, err := attachSaying(t, tc.out, tc.fails, tc.readable)
			all := said
			if err != nil {
				all += err.Error()
			}
			if strings.Contains(all, argoSecret) {
				t.Fatalf("the password reached what adopt prints:\n%s", all)
			}
			if (err != nil) != tc.fails {
				t.Fatalf("error %v, want failure %t", err, tc.fails)
			}
			if tc.kept != "" && !strings.Contains(said, tc.kept) {
				t.Fatalf("what attach said besides the password was lost; want %q in:\n%s", tc.kept, said)
			}
			want := "Argo CD's admin password is left out of this output, so that an agent that reads it does not see the password. If you need it, run this in your own terminal, and it copies the password to your clipboard:\n  cub cluster open trial\n"
			if !strings.Contains(said, want) {
				t.Fatalf("the person was not told where the password is; want\n%s\nin:\n%s", want, said)
			}
		})
	}
}

// Nothing is said about a password when attach printed none.
func TestAttachWithNoPasswordSaysNothingOfOne(t *testing.T) {
	said, err := attachSaying(t, "Attached trial.\nArgo CD: already installed, left as found\n", false, false)
	if err != nil || strings.Contains(said, "password") || !strings.Contains(said, "Attached trial.\nArgo CD: already installed, left as found\n") {
		t.Fatalf("err=%v said:\n%s", err, said)
	}
}
