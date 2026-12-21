// temporal-worker-delivery publishes an approved Activity policy for a worker.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

const policyFile = "temporal-activity-policy.json"

type policy struct {
	Space    string `json:"space"`
	Unit     string `json:"unit"`
	Revision int    `json:"revision"`
	SHA256   string `json:"sha256"`
	Settings string `json:"settings"`
}

func main() {
	if err := dispatch(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func dispatch(args []string) error {
	if len(args) > 0 && args[0] == "--live" {
		return run(args[1:])
	}
	return delivery.StandIn(args, ".temporal-worker-contract-stand-in")
}

func run(args []string) error {
	f := flag.NewFlagSet("temporal-worker-delivery", flag.ContinueOnError)
	runtime := f.String("runtime", "", "private worker's settings directory")
	dir := f.String("dir", "", "app directory for import")
	space := f.String("space", "", "production space")
	order := f.String("order", "", "released order as SPACE/NAME")
	revision := f.Int("revision", 0, "exact approved revision")
	context := f.String("context", os.Getenv("CUB_CONTEXT"), "scoped production reader")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 1 || *runtime == "" {
		return errors.New("choose import, apply or compare and give --runtime")
	}
	if f.Arg(0) == "import" {
		if *dir == "" {
			return errors.New("give --dir to import the worker's current policy")
		}
		b, err := os.ReadFile(filepath.Join(*runtime, "app.env"))
		if err != nil {
			return err
		}
		data, err := activitySettings(b)
		if err != nil {
			return err
		}
		return delivery.WriteNew(filepath.Join(*dir, ".env.production"), data)
	}
	if f.Arg(0) != "apply" && f.Arg(0) != "compare" {
		return errors.New("choose import, apply or compare")
	}
	if *space == "" || *order == "" || *revision < 1 || *context == "" {
		return errors.New("set --space, --order, --context and --revision")
	}
	c := cubclient.Client{Config: os.Getenv("CUB_CONFIG"), Context: *context}
	snapshot, err := delivery.ReleasedData(c, *space, *order, *revision)
	if err != nil {
		return err
	}
	settings, err := activitySettings(snapshot)
	if err != nil {
		return err
	}
	p := policy{Space: *space, Unit: "app", Revision: *revision, SHA256: cubclient.SHA(settings), Settings: string(settings)}
	stamp, err := json.Marshal(p)
	if err != nil {
		return err
	}
	path := filepath.Join(*runtime, policyFile)
	lock, err := os.OpenFile(filepath.Join(*runtime, ".confighub-delivery.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errors.New("another worker delivery is running")
	}
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	matches := bytes.Equal(old, stamp)
	if f.Arg(0) == "compare" && !matches {
		var previous policy
		_ = json.Unmarshal(old, &previous)
		diff, ok := journal.Diff("app.env", []byte(previous.Settings), settings)
		if ok && len(diff) > 0 {
			keys := make([]string, 0, len(diff))
			for _, value := range diff {
				keys = append(keys, value.Path)
			}
			return fmt.Errorf("worker settings differ: %s", strings.Join(keys, ", "))
		}
		return errors.New("the worker's Activity policy receipt differs from the approved revision")
	}
	if !matches {
		latest, err := delivery.ReleasedData(c, *space, *order, *revision)
		if err != nil || !bytes.Equal(latest, snapshot) {
			return errors.New("approval or production revision changed before delivery")
		}
		if err := delivery.Replace(path, stamp); err != nil {
			return err
		}
	}
	result := "unchanged"
	if !matches {
		result = "applied"
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		Revision                       int
		SHA256, SettingsSHA256, Result string
	}{*revision, cubclient.SHA(snapshot), p.SHA256, result})
}

func activitySettings(data []byte) ([]byte, error) {
	values, ok := journal.Flat("app.env", data)
	if !ok {
		return nil, errors.New("expected environment settings")
	}
	var out strings.Builder
	for _, key := range []string{"ACTIVITY_TIMEOUT_SECONDS", "ACTIVITY_MAX_ATTEMPTS", "ACTIVITY_INITIAL_RETRY_SECONDS"} {
		n, err := strconv.ParseInt(values[key], 10, 32)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("%s must be a positive integer", key)
		}
		fmt.Fprintf(&out, "%s=%d\n", key, n)
	}
	return []byte(out.String()), nil
}
