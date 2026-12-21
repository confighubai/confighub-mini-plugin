// fly-settings gives an already running Fly app's Machines the nonsecret
// settings an owner approved in ConfigHub, one Machine at a time.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
)

// deliver is the delivery itself, kept in internal/delivery so that cub mini
// deliver runs the same checks.
var deliver = delivery.FlyDeliver

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "fly-settings:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(os.Stdout, "Use fly-settings apply or compare. Run fly-settings apply --help for the settings it needs.")
		return nil
	}
	if len(args) == 0 || (args[0] != "apply" && args[0] != "compare") {
		return errors.New("choose apply or compare")
	}
	f := flag.NewFlagSet("fly-settings "+args[0], flag.ContinueOnError)
	app := f.String("app", "", "Fly app name")
	id := f.String("machine", "", "IDs of all the app's Fly Machines, comma-separated")
	keys := f.String("keys", "", "comma-separated names of nonsecret settings to send")
	space := f.String("space", "", "production space in ConfigHub")
	order := f.String("order", "", "exact change order as SPACE/ORDER")
	contextName := f.String("context", os.Getenv("CUB_CONTEXT"), "ConfigHub context")
	revision := f.Int("revision", 0, "approved production revision")
	cub := f.String("cub", "cub", "path to cub")
	fly := f.String("fly", "flyctl", "path to flyctl")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 || *space == "" || *order == "" || *contextName == "" {
		return errors.New("set --space, --order and --context")
	}
	signedIn := cubclient.Client{Cub: *cub, Config: os.Getenv("CUB_CONFIG"), Context: *contextName}
	// Do not read a fly.toml from the checkout the agent can change. Fly
	// still uses the operator's existing sign-in.
	provider, cleanup, err := delivery.FlyRunner(*fly)
	if err != nil {
		return err
	}
	defer cleanup()
	ids := strings.Split(*id, ",")
	result, err := deliver(args[0], *app, ids, *revision, strings.Split(*keys, ","), func() ([]byte, error) {
		return delivery.ReleasedData(signedIn, *space, *order, *revision)
	}, provider, func() { time.Sleep(time.Second) })
	if err != nil {
		return err
	}
	fmt.Printf("%s Fly app %s, %s, matches ConfigHub revision %d. Check the running app to see how it uses these settings.\n", result, *app, strings.ToLower(delivery.FlyMachinesNamed(ids, ids)), *revision)
	return nil
}
