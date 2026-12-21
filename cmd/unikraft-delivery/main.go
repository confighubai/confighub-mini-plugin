// unikraft-delivery rolls a disposable, single-instance banner service. The
// reading of the service and the rollout are internal/delivery's, which cub
// mini deliver runs for any app on Unikraft Cloud; what is checked here on
// top is the banner demo's own: a ch-* service, the pinned image and HTTPS
// endpoint of its link file, only the two managed settings, and the banner
// read back over HTTPS.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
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

type destination struct {
	Service  string `json:"service"`
	Metro    string `json:"metro"`
	Image    string `json:"image"`
	Endpoint string `json:"endpoint"`
}

var serviceName = regexp.MustCompile(`^ch-[a-z0-9][a-z0-9-]{1,43}$`)
var metroName = regexp.MustCompile(`^[a-z]{3}$`)
var imageRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9/._:-]+@sha256:[a-f0-9]{64}$`)

func supportedBanner(value string) bool { return value == "blue" || value == "green" }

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
	return delivery.StandIn(args, ".unikraft-contract-stand-in")
}

func run(args []string) error {
	f := flag.NewFlagSet("unikraft-delivery", flag.ContinueOnError)
	dir := f.String("dir", "", "app directory with its Unikraft link")
	space := f.String("space", "", "ConfigHub production space")
	order := f.String("order", "", "approved change order")
	cubContext := f.String("context", os.Getenv("CUB_CONTEXT"), "scoped ConfigHub reader context")
	revision := f.Int("revision", 0, "exact approved revision")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 1 || *dir == "" {
		return errors.New("choose import, apply or compare and give --dir")
	}
	switch f.Arg(0) {
	case "import", "apply", "compare":
	default:
		return errors.New("choose import, apply or compare")
	}
	link, err := readLink(*dir)
	if err != nil {
		return err
	}
	if f.Arg(0) == "import" {
		current, err := link.current()
		if err != nil {
			return err
		}
		value := current.Runtime.Env["APP_BANNER"]
		if !supportedBanner(value) || link.observed(value, current.Runtime.Env["CONFIGHUB_REVISION"]) != nil {
			return errors.New("the service does not serve the expected banner")
		}
		return delivery.WriteNew(filepath.Join(*dir, ".env.production"), []byte("UNIKRAFT_BANNER="+value+"\n"))
	}
	if *space == "" || *order == "" || *cubContext == "" || *revision < 1 {
		return errors.New("set --space, --order, --context and --revision")
	}
	c := cubclient.Client{Config: os.Getenv("CUB_CONFIG"), Context: *cubContext}
	read := func() ([]byte, error) { return delivery.ReleasedData(c, *space, *order, *revision) }
	snapshot, err := read()
	if err != nil {
		return err
	}
	settings, ok := journal.Flat("app.env", snapshot)
	value := settings["UNIKRAFT_BANNER"]
	if !ok || !supportedBanner(value) {
		return errors.New("the approved revision needs UNIKRAFT_BANNER=blue or UNIKRAFT_BANNER=green")
	}
	rev := strconv.Itoa(*revision)
	if f.Arg(0) == "apply" {
		lock, err := os.OpenFile(filepath.Join(*dir, ".confighub-unikraft.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
		if err != nil {
			return errors.New("cannot open the checkout's delivery lock")
		}
		defer lock.Close()
		if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			return errors.New("another delivery is running in this checkout")
		}
	}
	current, err := link.current()
	if err != nil {
		return err
	}
	matches := current.Runtime.Env["APP_BANNER"] == value && current.Runtime.Env["CONFIGHUB_REVISION"] == rev
	result := "unchanged"
	if !matches {
		if f.Arg(0) == "compare" {
			return errors.New("running instance differs in UNIKRAFT_BANNER or CONFIGHUB_REVISION")
		}
		// The service takes the banner as APP_BANNER.
		banner := func() ([]byte, error) {
			data, err := read()
			if err != nil || !bytes.Equal(data, snapshot) {
				return nil, errors.New("approval or production revision changed before rollout")
			}
			return []byte("APP_BANNER=" + value + "\n"), nil
		}
		_, err := delivery.UnikraftDeliver("apply", delivery.Unikraft{Bin: unikraftBin}, link.Service, link.Metro, *revision, []string{"APP_BANNER"}, true, banner, func() { time.Sleep(time.Second) })
		if err != nil {
			return errors.New("rollout was not confirmed; inspect the service before retrying")
		}
		result = "applied"
	}
	if err := link.wait(value, rev); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		Provider, Target, Order, SHA256, Result string
		Revision                                int
	}{"unikraft-cloud", link.Service, *order, cubclient.SHA(snapshot), result, *revision})
}

func readLink(dir string) (destination, error) {
	var link destination
	f, err := os.Open(filepath.Join(dir, ".confighub-unikraft.json"))
	if err != nil {
		return link, errors.New("cannot open the app's Unikraft link")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 8193))
	if err != nil || len(b) > 8192 || json.Unmarshal(b, &link) != nil {
		return link, errors.New("invalid Unikraft link file")
	}
	u, err := url.Parse(link.Endpoint)
	if !serviceName.MatchString(link.Service) || !metroName.MatchString(link.Metro) || !imageRef.MatchString(link.Image) ||
		err != nil || u.Scheme != "https" || u.Hostname() != link.Service+"."+link.Metro+".unikraft.app" || u.Host != u.Hostname() || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "/api/settings") {
		return link, errors.New("link a disposable ch-* service, a metro, a pinned image and its HTTPS banner endpoint")
	}
	return link, nil
}

// unikraftBin is the unikraft command, found on PATH.
const unikraftBin = "unikraft"

func (d destination) current() (delivery.UnikraftInstance, error) {
	u := delivery.Unikraft{Bin: unikraftBin, ReadOnly: true}
	s, err := u.Service(d.Service, d.Metro)
	if err != nil {
		return delivery.UnikraftInstance{}, err
	}
	endpoint, _ := url.Parse(d.Endpoint)
	linked := false
	for _, domain := range s.Domains {
		if strings.EqualFold(strings.TrimSuffix(domain.FQDN, "."), endpoint.Hostname()) {
			linked = true
		}
	}
	if !linked || len(s.Instances) != 1 {
		return delivery.UnikraftInstance{}, errors.New("expected the linked HTTPS domain and one instance on the selected service")
	}
	current, err := u.Instance(s)
	if err != nil || current.Image != d.Image {
		return delivery.UnikraftInstance{}, errors.New("expected a running instance of the linked image")
	}
	for key := range current.Runtime.Env {
		if key != "APP_BANNER" && key != "CONFIGHUB_REVISION" {
			return delivery.UnikraftInstance{}, errors.New("use a disposable banner service with only the two managed runtime settings")
		}
	}
	return current, nil
}

func (d destination) observed(value, revision string) error {
	client := http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Get(d.Endpoint)
	if err != nil {
		return errors.New("cannot read the service endpoint")
	}
	defer response.Body.Close()
	var body struct{ Banner, Revision string }
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&body) != nil ||
		body.Banner != value || body.Revision != revision {
		return errors.New("service endpoint has not returned the expected banner and revision")
	}
	return nil
}

func (d destination) wait(value, revision string) error {
	for try := 0; try < 10; try++ {
		r, err := d.current()
		if err == nil && r.Runtime.Env["APP_BANNER"] == value && r.Runtime.Env["CONFIGHUB_REVISION"] == revision &&
			d.observed(value, revision) == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return errors.New("Unikraft did not report the approved banner and revision at the linked endpoint")
}
