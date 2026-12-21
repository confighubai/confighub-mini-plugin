// parameter-store-delivery copies one explicitly managed, nonsecret setting
// between an approved ConfigHub revision and AWS Systems Manager Parameter Store.
package main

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
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

type parameter struct {
	Name, Type, Value string
	Version           int
}

var (
	pathForm    = regexp.MustCompile(`^/confighub-test/[a-zA-Z0-9_.-]+(/[a-zA-Z0-9_.-]+)*$`)
	keyForm     = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	valueForm   = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,256}$`)
	regionForm  = regexp.MustCompile(`^[a-z]{2}(-[a-z0-9]+)+-[0-9]+$`)
	profileForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	f := flag.NewFlagSet("parameter-store-delivery", flag.ContinueOnError)
	profile := f.String("profile", "", "AWS CLI profile for this operation")
	region := f.String("region", "", "AWS region")
	root := f.String("path", "", "exclusive Parameter Store path under /confighub-test/")
	key := f.String("key", "", "one nonsecret setting name; also the parameter's final path segment")
	dir := f.String("dir", "", "directory to import environment files into")
	space := f.String("space", "", "ConfigHub production space")
	order := f.String("order", "", "released ConfigHub change order as SPACE/NAME")
	cubContext := f.String("context", os.Getenv("CUB_CONTEXT"), "scoped ConfigHub delivery context")
	revision := f.Int("revision", 0, "exact approved revision to deliver")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 1 || !profileForm.MatchString(*profile) || !regionForm.MatchString(*region) ||
		!pathForm.MatchString(*root) || !keyForm.MatchString(*key) || journal.Credential(*key, "") {
		return errors.New("choose import, apply, or compare and set --profile, --region, --path under /confighub-test/, and a nonsecret --key")
	}
	for _, segment := range strings.Split(*root, "/") {
		if segment == "." || segment == ".." {
			return errors.New("the parameter path cannot contain . or .. segments")
		}
	}
	aws := func(operation string, output any, args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		a := append([]string{"--profile", *profile, "--region", *region, "--no-cli-pager", "--output", "json", "ssm", operation}, args...)
		cmd := exec.CommandContext(ctx, "aws", a...)
		b, err := cmd.Output()
		if err != nil || json.Unmarshal(b, output) != nil {
			// Provider error text may contain configuration data.
			return fmt.Errorf("AWS %s failed; check the profile, region, and access to the test parameter", operation)
		}
		return nil
	}
	valid := func(v string) bool { return valueForm.MatchString(v) && !journal.Credential(*key, v) }
	get := func(name string) (parameter, error) {
		var r struct{ Parameter parameter }
		err := aws("get-parameter", &r, "--name", name, "--no-with-decryption")
		if err == nil && (r.Parameter.Name != strings.SplitN(name, ":", 2)[0] || r.Parameter.Type != "String" ||
			r.Parameter.Version < 1 || !valid(r.Parameter.Value)) {
			err = errors.New("expected a nonsecret Standard String setting")
		}
		return r.Parameter, err
	}
	link, err := json.Marshal(map[string]string{"region": *region, "path": *root, "parameter": *key})
	if err != nil {
		return err
	}
	production := *root + "/production/" + *key
	switch f.Arg(0) {
	case "import":
		if *dir == "" {
			return errors.New("import requires --dir")
		}
		p, err := get(production)
		if err != nil {
			return err
		}
		s, err := get(*root + "/staging/" + *key)
		if err != nil {
			return err
		}
		return importFiles(*dir, *key, s.Value, p.Value, link)
	case "compare", "apply":
		if *space == "" || *order == "" || *cubContext == "" || *revision < 1 || *dir == "" {
			return errors.New("set --dir, --space, --order, --context and --revision")
		}
		linked, err := os.ReadFile(filepath.Join(*dir, ".confighub-parameter-store.json"))
		var actual map[string]string
		if err != nil || json.Unmarshal(linked, &actual) != nil || actual["path"] != *root ||
			actual["region"] != *region || actual["parameter"] != *key {
			return errors.New("the app's import link does not match this region, path and parameter")
		}
	default:
		return errors.New("choose import, apply, or compare")
	}
	c := cubclient.Client{Config: os.Getenv("CUB_CONFIG"), Context: *cubContext}
	snapshot, err := delivery.ReleasedData(c, *space, *order, *revision)
	if err != nil {
		return err
	}
	settings, ok := journal.Flat("app.env", snapshot)
	want := settings[*key]
	if !ok || !valid(want) {
		return errors.New("the approved revision does not contain a supported nonsecret value for the selected key")
	}
	if f.Arg(0) == "apply" {
		lock, err := os.OpenFile(filepath.Join(*dir, ".confighub-parameter-store.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
		if err != nil {
			return errors.New("cannot open the local delivery lock")
		}
		defer lock.Close()
		if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			return errors.New("another delivery is running in this checkout")
		}
	}
	current, err := get(production)
	if err != nil {
		return err
	}
	if f.Arg(0) == "compare" {
		if current.Value != want {
			return fmt.Errorf("AWS production setting differs: %s", *key)
		}
		fmt.Printf("AWS production setting matches revision %d (Parameter Store version %d).\n", *revision, current.Version)
		return nil
	}
	again, err := delivery.ReleasedData(c, *space, *order, *revision)
	if err != nil || !bytes.Equal(snapshot, again) {
		return errors.New("approval or production revision changed before writing")
	}
	version, result := current.Version, "unchanged"
	if current.Value != want {
		var r struct{ Version int }
		if err := aws("put-parameter", &r, "--name", production, "--type", "String", "--value", want, "--overwrite"); err != nil {
			return err
		}
		version, result = r.Version, "applied"
	}
	pinned, err := get(production + ":" + strconv.Itoa(version))
	if err != nil || pinned.Version != version || pinned.Value != want {
		return errors.New("AWS did not return the expected version and setting")
	}
	head, err := get(production)
	if err != nil || head.Version != version {
		return errors.New("AWS production changed during delivery")
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		Provider, Target, Order, SHA256, Result string
		Revision, ParameterVersion              int
	}{"aws-parameter-store", production, *order, cubclient.SHA(snapshot), result, *revision, version})
}

func importFiles(dir, key, staging, production string, link []byte) error {
	var created []string
	ok := false
	defer func() {
		if !ok {
			for _, name := range created {
				_ = os.Remove(name)
			}
		}
	}()
	for _, entry := range []struct{ file, content string }{
		{".env.staging", key + "=" + staging + "\n"}, {".env.production", key + "=" + production + "\n"}, {".confighub-parameter-store.json", string(link) + "\n"},
	} {
		name := filepath.Join(dir, entry.file)
		want := []byte(entry.content)
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			info, statErr := os.Lstat(name)
			if statErr != nil || !info.Mode().IsRegular() || info.Size() != int64(len(want)) {
				return fmt.Errorf("refusing to overwrite %s", entry.file)
			}
			got, readErr := os.ReadFile(name)
			if readErr != nil || !bytes.Equal(got, want) {
				return fmt.Errorf("refusing to overwrite %s", entry.file)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("cannot create %s", entry.file)
		}
		created = append(created, name)
		_, err = f.Write(want)
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			return fmt.Errorf("cannot write %s", entry.file)
		}
	}
	ok = true
	fmt.Println("Imported staging and production settings. Connect the app with cub mini adopt.")
	return nil
}
