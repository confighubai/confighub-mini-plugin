package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// StandIn exercises the delivery contract against a marked local directory.
// It has no provider credentials and cannot call a provider.
func StandIn(args []string, marker string) error {
	if len(args) == 0 {
		return errors.New("choose import, apply or compare")
	}
	flags := flag.NewFlagSet("stand-in delivery", flag.ContinueOnError)
	root := flags.String("provider-root", "", "marked stand-in directory")
	dir := flags.String("dir", "", "app directory for import")
	target := flags.String("target", "production", "stand-in target")
	staging := flags.String("staging", "production", "stand-in staging target")
	live := flags.String("live", "production", "stand-in live target")
	space := flags.String("space", "", "ConfigHub space")
	unit := flags.String("unit", "app", "ConfigHub unit")
	revision := flags.Int("revision", 0, "pinned revision (defaults to current head)")
	receipt := flags.String("receipt", "", "delivery receipt file")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || *target != "production" || *live != "production" || *staging != "production" {
		return errors.New("this stand-in supports the production target")
	}
	if info, err := os.Lstat(filepath.Join(*root, marker)); *root == "" || err != nil || !info.Mode().IsRegular() {
		return errors.New("the provider root must be a marked stand-in directory")
	}
	path := filepath.Join(*root, "production.env")
	current, err := regularFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if args[0] == "import" {
		if *dir == "" || err != nil {
			return errors.New("import needs an app directory and a stand-in with production settings")
		}
		return WriteNew(filepath.Join(*dir, ".env.production"), current)
	}
	if args[0] != "apply" && args[0] != "compare" {
		return errors.New("choose import, apply or compare")
	}
	if *space == "" || *unit == "" || *revision < 0 {
		return errors.New("set a ConfigHub space, unit and valid revision")
	}
	if *revision == 0 {
		meta, err := standInRead("unit", "get", "--space", *space, "-o", "json", "--", *unit)
		if err != nil {
			return err
		}
		var response struct{ Unit struct{ HeadRevisionNum int } }
		if json.Unmarshal(meta, &response) != nil || response.Unit.HeadRevisionNum < 1 {
			return errors.New("cannot identify the stand-in's source revision")
		}
		*revision = response.Unit.HeadRevisionNum
	}
	data, err := standInRead("revision", "data", "--space", *space, "--", *unit, strconv.Itoa(*revision))
	if err != nil {
		return err
	}
	diffs, ok := journal.Diff("app.env", current, data)
	if !ok {
		return errors.New("the stand-in needs environment settings")
	}
	if args[0] == "compare" {
		var keys []string
		for _, diff := range diffs {
			keys = append(keys, diff.Path)
		}
		if len(keys) > 0 {
			slices.Sort(keys)
			return fmt.Errorf("settings differ: %s", strings.Join(keys, ", "))
		}
		return nil
	}
	result := "unchanged"
	if !bytes.Equal(current, data) {
		if err := Replace(path, data); err != nil {
			return err
		}
		result = "applied"
	}
	stamp, err := json.Marshal(struct {
		Revision int    `json:"revision"`
		SHA256   string `json:"sha256"`
		Result   string `json:"result"`
	}{*revision, cubclient.SHA(data), result})
	if err != nil {
		return err
	}
	if *receipt != "" {
		return Replace(*receipt, stamp)
	}
	fmt.Println(string(stamp))
	return nil
}

func standInRead(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "cub", args...)
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New("cub could not read the requested revision using this context")
	}
	return out, nil
}

func regularFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular settings file")
	}
	return os.ReadFile(path)
}

// WriteNew imports settings without overwriting a different file.
func WriteNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		if existing, err := regularFile(path); err == nil && bytes.Equal(existing, data) {
			return nil
		}
		return errors.New("refusing to overwrite the production settings file")
	}
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		os.Remove(path)
		return errors.Join(err, closeErr)
	}
	return nil
}

// Replace writes a private file and publishes it in one rename.
func Replace(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".delivery-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
