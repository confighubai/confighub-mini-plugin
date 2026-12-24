// The ConfigHub plugin's program: supports the 6 canonical `cub <noun> <verb>`
// groups (env, bundle, agent, repo, secret, local) as well as legacy
// `mini ...` commands. All MIT hub-client commands run in-process against any
// active Local Hub (via official confighub/cub-server) or Cloud Hub (`cub auth login`).
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/hub"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
	"github.com/confighubai/confighub-mini-plugin/internal/reviewpage"
	"github.com/confighubai/confighub-mini-plugin/internal/share"
)

func main() {
	if handled, err := hub.HandleCubPluginHook(); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	promote.OCI, promote.Page = share.OCI{}, reviewpage.Render
	hub.EchoCommandLine(os.Args[1:], os.Stdout)
	if err := hub.RunPluginCLI(os.Args[1:]); err != nil {
		// Asking for help is not a failure; the command has printed its flags.
		if strings.Contains(err.Error(), flag.ErrHelp.Error()) {
			return
		}
		if err.Error() == hub.CoreHubGuidance {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if len(os.Args) >= 2 && os.Args[1] == "mini" {
			fmt.Fprintln(os.Stderr, "cub mini:", err)
		} else {
			fmt.Fprintln(os.Stderr, "cub:", err)
		}
		os.Exit(1)
	}
}
