package promote

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// OnThisMachine reports whether the hub listens on a loopback address.
func OnThisMachine(server string) bool { return cubclient.OnThisMachine(server) }

// NeedsReachableHub is the one sentence said when something elsewhere needs a
// hub it can reach: a service on a VM, a cluster, or a copy from another
// machine, pointed at a hub that listens on its own machine only. then is the
// command that does it.
func NeedsReachableHub(context, server, then string) string {
	return fmt.Sprintf("This needs a hub it can reach: the context %s points at %s, a hub that listens on its own machine only. Connect to your team's hub, or run one on a server, then: %s", context, server, then)
}

// hubHere says whether this cub configuration runs a hub on this machine.
func hubHere(config string) bool {
	_, err := os.Stat(filepath.Join(config, "servers", "mini", "runtime.json"))
	return err == nil
}

// Unreachable turns a failed call to the hub into the one sentence, when the
// call could not connect, the hub's address is one only its own machine can
// reach, and this machine runs none; any other failure is the hub's error.
func Unreachable(c cubclient.Client, err error, then string) error {
	text := err.Error()
	if hubHere(c.Config) || !(strings.Contains(text, "connection refused") || strings.Contains(text, "dial tcp") || strings.Contains(text, "no such host") || strings.Contains(text, "connect:")) {
		return hubError(err)
	}
	coord, cerr := c.Coordinate()
	if cerr != nil || !OnThisMachine(coord.ServerURL) {
		return hubError(err)
	}
	return fmt.Errorf("%s", NeedsReachableHub(c.Context, coord.ServerURL, then))
}
