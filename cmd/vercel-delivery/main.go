// vercel-delivery applies selected, nonsecret settings from an approved
// ConfigHub revision to a linked Vercel project. The delivery itself is in
// internal/delivery, which cub mini deliver also runs; this program keeps
// the explicit flags a delivery service signed in with a reader key uses.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
)

type options struct {
	dir, scope, project, space, order, context, keys, vercelConfig string
	revision                                                       int
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	var o options
	flag.StringVar(&o.dir, "dir", "", "directory linked to the Vercel project")
	flag.StringVar(&o.scope, "scope", "", "Vercel scope slug")
	flag.StringVar(&o.project, "project", "", "Vercel project name")
	flag.StringVar(&o.space, "space", "", "ConfigHub production space containing app")
	flag.StringVar(&o.order, "order", "", "released ConfigHub change order as SPACE/NAME")
	flag.StringVar(&o.context, "context", os.Getenv("CUB_CONTEXT"), "scoped ConfigHub reader context")
	flag.StringVar(&o.keys, "keys", "", "comma-separated nonsecret environment variables managed by this adapter")
	flag.StringVar(&o.vercelConfig, "vercel-config", "", "optional directory of the delivery process's Vercel CLI sign-in")
	flag.IntVar(&o.revision, "revision", 0, "exact approved revision to deliver")
	flag.Parse()
	if flag.NArg() != 1 || (flag.Arg(0) != "apply" && flag.Arg(0) != "compare") {
		return errors.New("choose apply or compare")
	}
	if o.dir == "" || o.scope == "" || o.project == "" || o.space == "" || o.context == "" || o.revision < 1 {
		return errors.New("set --dir, --scope, --project, --space, --context and --revision")
	}
	names, err := delivery.VercelNames(o.keys)
	if err != nil {
		return err
	}
	c := cubclient.Client{Config: os.Getenv("CUB_CONFIG"), Context: o.context}
	v := delivery.Vercel{Dir: o.dir, Scope: o.scope, Config: o.vercelConfig}
	receipt, err := delivery.VercelDeliver(flag.Arg(0), v, o.project, o.order, o.revision, names, func() ([]byte, error) {
		return delivery.ReleasedData(c, o.space, o.order, o.revision)
	})
	if err != nil {
		return err
	}
	if flag.Arg(0) == "compare" {
		fmt.Printf("Vercel production project settings match revision %d (project settings only).\n", o.revision)
		return nil
	}
	return json.NewEncoder(os.Stdout).Encode(receipt)
}
