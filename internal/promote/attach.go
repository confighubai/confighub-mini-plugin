package promote

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// attachWithoutPassword attaches a cluster whose controller is there already to the
// hub, with cub cluster attach, and says what it said with Argo CD's admin
// password left out. cub cluster attach prints that password, and what a
// cub mini command prints is what an agent reads when the person passes the
// output back: in the starter's first measure it reached 59 of 60 agent
// sessions. The person is told where to find it in their own terminal.
func attachWithoutPassword(c cubclient.Client, k kube, cluster, controller string, w io.Writer) error {
	if controller == "argocd" {
		controller = "argo"
	}
	out, err := c.Run("cluster", "attach", cluster, "--kube-context", k.Context,
		"--controller", controller, "--no-install", "--no-k8sbot")
	known := argoPassword(k)
	text, hidden := withoutPassword(string(out), known)
	fmt.Fprint(w, text)
	if err != nil {
		why, hiddenToo := withoutPassword(hubError(err).Error(), known)
		if hidden || hiddenToo {
			fmt.Fprint(w, passwordLeftOut(cluster))
		}
		return errors.New(strings.TrimSpace(why))
	}
	if hidden {
		fmt.Fprint(w, passwordLeftOut(cluster))
	}
	return nil
}

// passwordLeftOut is what the person is told in place of the password: why
// it is not shown, and the command of their own that hands it to them.
func passwordLeftOut(cluster string) string {
	return fmt.Sprintf("Argo CD's admin password is left out of this output, so that an agent that reads it does not see the password. If you need it, run this in your own terminal, and it copies the password to your clipboard:\n  %s cluster open %s\n",
		journal.PersonCub(os.Getenv("CUB_CONFIG")), cluster)
}

var (
	// The shapes cub cluster attach prints the password in: "(initial admin
	// password: X)" for a controller it found, "(admin / X)" for one it put
	// on a port.
	passwordAside = regexp.MustCompile(`\s*\((?:initial )?admin(?: password:| /)\s*[^)\s]*\)`)
	passwordWord  = regexp.MustCompile(`(?i)password|\badmin / `)
)

// withoutPassword is text with every shape of the password taken out: a
// known aside goes, any other line that names a password goes whole, and
// the password itself, where it is known, goes wherever it stands. It says
// whether it took anything out.
func withoutPassword(text, known string) (string, bool) {
	hidden := false
	lines := strings.SplitAfter(text, "\n")
	kept := lines[:0]
	for _, l := range lines {
		if known != "" && strings.Contains(l, known) {
			l, hidden = strings.ReplaceAll(l, known, ""), true
		}
		if passwordAside.MatchString(l) {
			l, hidden = passwordAside.ReplaceAllString(l, ""), true
		}
		if passwordWord.MatchString(l) {
			hidden = true
			continue
		}
		kept = append(kept, l)
	}
	return strings.Join(kept, ""), hidden
}

// argoPassword is Argo CD's initial admin password as the cluster holds it,
// read only to take it out of what attach printed, whatever shape it came
// in. Empty when it cannot be read: the shapes are then all there is.
func argoPassword(k kube) string {
	out, err := k.run(nil, "-n", "argocd", "get", "secret", "argocd-initial-admin-secret", "-o", "jsonpath={.data.password}")
	if err != nil {
		return ""
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
	if err != nil || len(b) < 6 {
		return ""
	}
	return string(b)
}

// kubeIn is kubectl against one context of the person's kubeconfig.
func kubeIn(context string) kube { return kube{Context: context} }
