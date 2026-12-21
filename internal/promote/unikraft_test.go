package promote

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
)

// fakeUnikraftState names the folder the unikraft stand-in below keeps its
// state in. The stand-in is this test binary.
const fakeUnikraftState = "UNIKRAFT_TEST_FAKE_UNIKRAFT"

type fakeUnikraftService struct {
	Name      string              `json:"Name"`
	Metro     string              `json:"Metro"`
	Domains   []map[string]string `json:"Domains"`
	Instances []map[string]string `json:"Instances"`
}

type fakeUnikraftInstance struct {
	UUID    string `json:"UUID"`
	Name    string `json:"Name"`
	Image   string `json:"Image"`
	State   string `json:"State"`
	Runtime struct {
		Env map[string]string `json:"Env,omitempty"`
	} `json:"Runtime"`
}

// fakeUnikraft answers as the unikraft command does with -o json, in the
// forms the delivery program was run against on a real service: services
// get lists services, each with its domains and instances; instances get
// lists the instance with its image, state and runtime environment;
// instances run starts one instance and, with a rolling rollout, leaves the
// service with only it. Its calls log holds commands and names, never
// values; its arguments log holds the arguments as other programs see them.
func fakeUnikraft(args []string) int {
	state := os.Getenv(fakeUnikraftState)
	var logged []string
	for _, a := range args {
		if k, _, ok := strings.Cut(a, "="); ok && !strings.HasPrefix(a, "--") {
			a = k + "=..."
		}
		logged = append(logged, a)
	}
	f, _ := os.OpenFile(filepath.Join(state, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	fmt.Fprintln(f, strings.Join(logged, " "))
	f.Close()
	// The arguments as given, values and all, so that a test can see what
	// another program on the machine could.
	f, _ = os.OpenFile(filepath.Join(state, "arguments"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	fmt.Fprintln(f, strings.Join(args, " "))
	f.Close()
	if len(args) < 2 || args[len(args)-2] != "-o" || args[len(args)-1] != "json" {
		return 2
	}
	args = args[:len(args)-2]
	if _, err := os.Stat(filepath.Join(state, "fail-"+args[1])); err == nil {
		return 1
	}
	var services []fakeUnikraftService
	instances := map[string]fakeUnikraftInstance{}
	b, _ := os.ReadFile(filepath.Join(state, "services.json"))
	json.Unmarshal(b, &services)
	b, _ = os.ReadFile(filepath.Join(state, "instances.json"))
	json.Unmarshal(b, &instances)
	save := func() {
		b, _ := json.Marshal(services)
		os.WriteFile(filepath.Join(state, "services.json"), b, 0o644)
		b, _ = json.Marshal(instances)
		os.WriteFile(filepath.Join(state, "instances.json"), b, 0o644)
	}
	print := func(v any) {
		b, _ := json.Marshal(v)
		os.Stdout.Write(append(b, '\n'))
	}
	switch args[0] + " " + args[1] {
	case "services get":
		var out []fakeUnikraftService
		for _, s := range services {
			if s.Name == args[2] {
				if b, err := os.ReadFile(filepath.Join(state, "describe-as")); err == nil {
					s.Name = strings.TrimSpace(string(b))
				}
				out = append(out, s)
			}
		}
		if out == nil {
			out = []fakeUnikraftService{}
		}
		print(out)
	case "instances get":
		in, ok := instances[args[2]]
		if !ok {
			return 1
		}
		print([]fakeUnikraftInstance{in})
	case "instances run":
		env := map[string]string{}
		service, image := "", ""
		replicas := 0
		for i := 2; i < len(args); i++ {
			switch args[i] {
			case "--service":
				service = args[i+1]
			case "--image":
				image = args[i+1]
			case "--replicas":
				replicas, _ = strconv.Atoi(args[i+1])
			case "-e":
				// As the unikraft command does, a name with no value
				// takes it from the command's own environment.
				k, v, has := strings.Cut(args[i+1], "=")
				if !has {
					v = os.Getenv(k)
				}
				env[k] = v
			}
		}
		if b, err := os.ReadFile(filepath.Join(state, "drop-env")); err == nil {
			for _, k := range strings.Fields(string(b)) {
				delete(env, k)
			}
		}
		n := 2
		if b, err := os.ReadFile(filepath.Join(state, "next")); err == nil {
			fmt.Sscan(string(b), &n)
		}
		count := 1 + replicas
		if count < 1 {
			count = 1
		}
		var launched []fakeUnikraftInstance
		var refs []map[string]string
		for k := 0; k < count; k++ {
			in := fakeUnikraftInstance{
				UUID:  fmt.Sprintf("00000000-0000-0000-0000-%012d", n+k),
				Name:  fmt.Sprintf("next-%d", n+k),
				Image: image,
				State: "running",
			}
			in.Runtime.Env = map[string]string{}
			for ek, ev := range env {
				in.Runtime.Env[ek] = ev
			}
			instances[in.UUID] = in
			launched = append(launched, in)
			refs = append(refs, map[string]string{"UUID": in.UUID})
		}
		os.WriteFile(filepath.Join(state, "next"), []byte(fmt.Sprint(n+count)), 0o644)
		for i := range services {
			if services[i].Name == service {
				for _, old := range services[i].Instances {
					delete(instances, old["UUID"])
				}
				services[i].Instances = refs
			}
		}
		save()
		print(launched)
	default:
		return 2
	}
	return 0
}

const unikraftDigest = "acme/shop@sha256:aa5c1e438a603293661880164f6f1cd5c4bb1e89f48ff3f6c6f0227b52253eec"

// unikraftWorld is the stand-in holding the service shop in fra, with one
// running instance started with env.
type unikraftWorld struct {
	t     *testing.T
	state string
}

func newUnikraftState(t *testing.T, state string, env map[string]string) *unikraftWorld {
	t.Helper()
	os.MkdirAll(filepath.Join(state, "bin"), 0o755)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(state, "bin", "unikraft")
	write(t, bin, fmt.Sprintf("#!/bin/sh\n%s=%q exec %q \"$@\"\n", fakeUnikraftState, state, exe), 0o755)
	was, wasWait := unikraftBin, unikraftWait
	unikraftBin, unikraftWait = func() string { return bin }, func() {}
	t.Cleanup(func() { unikraftBin, unikraftWait = was, wasWait })
	w := &unikraftWorld{t: t, state: state}
	in := fakeUnikraftInstance{UUID: "00000000-0000-0000-0000-000000000001", Name: "shop-1", Image: unikraftDigest, State: "running"}
	in.Runtime.Env = env
	w.set([]fakeUnikraftService{{Name: "shop", Metro: "fra", Domains: []map[string]string{{"FQDN": "shop.fra.unikraft.app"}}, Instances: []map[string]string{{"UUID": in.UUID}}}},
		map[string]fakeUnikraftInstance{in.UUID: in})
	return w
}

func (w *unikraftWorld) set(services []fakeUnikraftService, instances map[string]fakeUnikraftInstance) {
	b, _ := json.Marshal(services)
	write(w.t, filepath.Join(w.state, "services.json"), string(b), 0o644)
	b, _ = json.Marshal(instances)
	write(w.t, filepath.Join(w.state, "instances.json"), string(b), 0o644)
}

// env is what the service's one instance runs with now.
func (w *unikraftWorld) env() map[string]string {
	var services []fakeUnikraftService
	instances := map[string]fakeUnikraftInstance{}
	b, _ := os.ReadFile(filepath.Join(w.state, "services.json"))
	json.Unmarshal(b, &services)
	b, _ = os.ReadFile(filepath.Join(w.state, "instances.json"))
	json.Unmarshal(b, &instances)
	return instances[services[0].Instances[0]["UUID"]].Runtime.Env
}

func (w *unikraftWorld) calls() string {
	b, _ := os.ReadFile(filepath.Join(w.state, "calls"))
	return string(b)
}

func (w *unikraftWorld) runs() int { return strings.Count(w.calls(), "instances run") }

const unikraftKey = "sk_" + "live_51UnikraftStandInKey000000000"

func newUnikraftStart(t *testing.T) (*unikraftWorld, string) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "shop")
	os.MkdirAll(folder, 0o755)
	write(t, filepath.Join(folder, "Kraftfile"), "spec: v0.6\nruntime: base:latest\nrootfs: ./Dockerfile\ncmd: [\"/usr/bin/node\", \"/app/server.js\"]\nenv:\n  APP_BANNER: kraftfile-blue\n", 0o644)
	w := newUnikraftState(t, filepath.Join(dir, "unikraft"), map[string]string{
		"APP_BANNER": "baseline", "CACHE_SECONDS": "60", "STRIPE_KEY": unikraftKey,
		"DATABASE_URL": "postgres://u:p4ss@db.internal:5432/shop", "CONFIGHUB_REVISION": "2",
	})
	return w, folder
}

// A folder whose service the person named: production starts from the
// environment the service's one instance runs with. Credentials stay on
// Unikraft, counted, and Unikraft is only read.
func TestStartFromUnikraftReadsTheInstanceEnvironment(t *testing.T) {
	w, folder := newUnikraftStart(t)
	h, err := ReadHostStartFor(folder, "", "shop")
	if err != nil {
		t.Fatal(err)
	}
	if h.Host != "Unikraft" || h.Where != "Unikraft service shop" || h.Service != "shop" || h.Metro != "fra" || h.Kraftfile != "" {
		t.Errorf("starts from %+v", h)
	}
	if envLine(h.Production) != "APP_BANNER=baseline CACHE_SECONDS=60" || h.Left != 2 || h.Staging != nil {
		t.Errorf("production %s, %d left; want two settings and the two credentials left", envLine(h.Production), h.Left)
	}
	for _, l := range strings.Split(strings.TrimSpace(w.calls()), "\n") {
		if !strings.HasPrefix(l, "services get") && !strings.HasPrefix(l, "instances get") {
			t.Errorf("ran %q on Unikraft", l)
		}
	}
	// METRO/SERVICE names the same service.
	if h, err := ReadHostStartFor(folder, "", "fra/shop"); err != nil || h.Service != "shop" {
		t.Errorf("fra/shop: %+v %v", h, err)
	}
	if _, err := ReadHostStartFor(folder, "", "ams/shop"); err == nil {
		t.Errorf("a service in another metro connected")
	}
}

// An instance started with no environment of its own runs with what the
// image carries, the Kraftfile's env:, and production starts from that.
func TestStartFromUnikraftUsesTheKraftfileWhenTheInstanceHasNoEnvironment(t *testing.T) {
	w, folder := newUnikraftStart(t)
	newUnikraftState(t, w.state, nil)
	h, err := ReadHostStartFor(folder, "", "shop")
	if err != nil {
		t.Fatal(err)
	}
	if h.Kraftfile != "Kraftfile" || envLine(h.Production) != "APP_BANNER=kraftfile-blue" {
		t.Errorf("from the Kraftfile: %+v", h)
	}
	write(t, filepath.Join(folder, "Kraftfile"), "spec: v0.6\nenv:\n  - APP_BANNER=list-blue\n  - FROM_THE_SHELL\n  - API_TOKEN=tok_9f8e7d6c5b4a39281706\n", 0o644)
	h, err = ReadHostStartFor(folder, "", "shop")
	if err != nil || envLine(h.Production) != "APP_BANNER=list-blue" || h.Left != 1 {
		t.Errorf("the list form: %+v %v", h, err)
	}
	os.Remove(filepath.Join(folder, "Kraftfile"))
	if _, err := ReadHostStartFor(folder, "", "shop"); err == nil || !strings.Contains(err.Error(), "no Kraftfile with an env:") {
		t.Errorf("no environment and no Kraftfile: %v", err)
	}
}

// A service the unikraft command does not confirm by the name given
// connects nothing, and its instance is not read. Planted, the check is
// seen to be what refuses.
func TestStartFromUnikraftRefusesAServiceUnikraftDoesNotConfirm(t *testing.T) {
	for _, plant := range []string{"", "host-link-unchecked"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, folder := newUnikraftStart(t)
			write(t, filepath.Join(w.state, "describe-as"), "someone-else", 0o644)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			_, err := ReadHostStartFor(folder, "", "shop")
			var mismatch LinkMismatch
			if plant == "" && (!errors.As(err, &mismatch) || strings.Contains(w.calls(), "instances get")) {
				t.Errorf("not refused, or read: %v\n%s", err, w.calls())
			}
			if plant != "" && err != nil {
				t.Errorf("with host-link-unchecked planted it still refused: %v", err)
			}
		})
	}
	w, folder := newUnikraftStart(t)
	write(t, filepath.Join(w.state, "fail-get"), "", 0o644)
	if _, err := ReadHostStartFor(folder, "", "shop"); err == nil || !strings.Contains(err.Error(), "nothing was connected") {
		t.Errorf("the command failing: %v", err)
	}
}

// A credential in the instance's environment never comes into the hub.
// Planted, the check that leaves it out is seen to be what does.
func TestStartFromUnikraftLeavesCredentialsOnUnikraft(t *testing.T) {
	for _, plant := range []string{"", "host-credential-kept"} {
		t.Run("planted="+plant, func(t *testing.T) {
			_, folder := newUnikraftStart(t)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			h, err := ReadHostStartFor(folder, "", "shop")
			if err != nil {
				t.Fatal(err)
			}
			kept := strings.Contains(envLine(h.Production), unikraftKey) || strings.Contains(envLine(h.Production), "p4ss")
			if plant == "" && kept {
				t.Errorf("a credential came in: %s", envLine(h.Production))
			}
			if plant != "" && !kept {
				t.Errorf("with host-credential-kept planted they were still left out")
			}
		})
	}
}

// The start runs only the commands that read: a command that writes is
// refused before it runs. With the check planted out, it runs.
func TestReadOnlyUnikraftRunsNothingThatWrites(t *testing.T) {
	for _, plant := range []string{"", "read-only-off"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, _ := newUnikraftStart(t)
			newUnikraftState(t, w.state, map[string]string{"APP_BANNER": "baseline"})
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			u := delivery.Unikraft{Bin: unikraftBin(), ReadOnly: true}
			_, err := delivery.UnikraftDeliver("apply", u, "shop", "fra", 3, []string{"APP_BANNER"}, false, func() ([]byte, error) { return []byte("APP_BANNER=sale\n"), nil }, func() {})
			ran := w.runs() > 0
			if plant == "" && (ran || err == nil) {
				t.Errorf("a read-only step started an instance: %v\n%s", err, w.calls())
			}
			if plant != "" && !ran {
				t.Errorf("with read-only-off planted nothing ran: %v", err)
			}
		})
	}
}

// newUnikraftDelivery is the delivery world with shop's production going to
// the Unikraft service shop, named once, whose instance runs with the
// settings it started with and one that is no credential.
func newUnikraftDelivery(t *testing.T) (*deliveryWorld, *unikraftWorld) {
	w := newDeliveryWorld(t, "")
	u := newUnikraftState(t, filepath.Join(t.TempDir(), "unikraft"), map[string]string{
		"APP_BANNER": "tangerine", "EDGE_CACHE_SECONDS": "60", "NODE_ENV": "production",
	})
	if err := RememberUnikraftService(w.cub, "shop", w.folder, "shop", "fra"); err != nil {
		t.Fatal(err)
	}
	return w, u
}

// Approving a change, at a terminal, asks once whether production goes to
// the service, saying a new instance replaces the old one each time, then
// starts one new instance of the same image with the approved settings and
// what else the old one ran with. No value is printed or logged.
func TestApproveDeliversToTheUnikraftService(t *testing.T) {
	w, u := newUnikraftDelivery(t)
	w.inFolder()
	w.approving(5, shopFive)
	w.answer("y\n")
	var err error
	out := capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Logf("what the person sees:\n%s", out)
	for _, want := range []string{
		"Send shop's approved production settings to Unikraft service shop, now and each time you approve a change from now on? It sends APP_BANNER, EDGE_CACHE_SECONDS, and no credential. Each time, Unikraft starts a new instance of the same image with them and stops the old one; any credential the old instance holds is handed to the new one as it is, and ConfigHub does not keep or show it. [y/N]",
		"Live on Unikraft service shop: EDGE_CACHE_SECONDS changed, and instance 00000000-0000-0000-0000-000000000002 now runs the 2 settings you approved, from the same image; Unikraft rolled the service over to it.",
		"Left in Unikraft as they are: 2 secrets.",
		"Not sent, as defaults shop does not set itself: PORT.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if envLine(u.env()) != "APP_BANNER=tangerine CONFIGHUB_REVISION=5 EDGE_CACHE_SECONDS=30 NODE_ENV=production" {
		t.Errorf("the service runs %s", envLine(u.env()))
	}
	if !strings.Contains(u.calls(), "instances run --metro fra --service shop --image "+unikraftDigest+" -e APP_BANNER=... -e CONFIGHUB_REVISION=... -e EDGE_CACHE_SECONDS=... -e NODE_ENV=... --autostart --rollout=type=rolling,healthy-after=2s -o json") {
		t.Errorf("not one rolling instance of the same image:\n%s", u.calls())
	}
	for _, never := range []string{"s3cr3t-value-4", "secret://ssm", "tangerine"} {
		if strings.Contains(out, never) || strings.Contains(u.calls(), never) {
			t.Errorf("%q was printed or logged", never)
		}
	}
	// The yes is kept: the next approval delivers without asking.
	w.approving(6, strings.Replace(shopFive, "=30", "=45", 1))
	aTerminal = func() bool { return false }
	out = capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	if err != nil || u.env()["EDGE_CACHE_SECONDS"] != "45" {
		t.Errorf("the second approval did not deliver: %v\n%s", err, out)
	}
}

// Delivered already and still held: no instance is started. With the check
// planted out, one is.
func TestUnikraftNothingToChangeStartsNothing(t *testing.T) {
	for _, plant := range []string{"", "redeploy-always"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, u := newUnikraftDelivery(t)
			w.inFolder()
			w.answer("y\n")
			if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
				t.Fatal(err)
			}
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			before := u.runs()
			var err error
			out := capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
			started := u.runs() > before
			if plant == "" && (err != nil || started || !strings.Contains(out, "Already live on Unikraft service shop: its instance holds the 2 settings you approved (revision 4). Nothing was written, and no instance was started.")) {
				t.Errorf("a delivery with nothing to change started an instance: %v\n%s", err, out)
			}
			if plant != "" && !started {
				t.Errorf("with redeploy-always planted nothing was started:\n%s", out)
			}
		})
	}
}

// The first yes, and naming the service, are the person's: an agent's
// session can give neither, and nothing is started. Planted, the agent's
// yes goes through, so the check is what refuses.
func TestUnikraftFirstYesIsRefusedInAnAgentsSession(t *testing.T) {
	for _, plant := range []string{"", "agent-yes"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, u := newUnikraftDelivery(t)
			newUnikraftState(t, u.state, map[string]string{"APP_BANNER": "tangerine", "EDGE_CACHE_SECONDS": "5"})
			w.inFolder()
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			err := Deliver(w.cub, []string{"shop", "--yes"}, "Claude Code")
			started := u.runs() > 0
			if plant == "" && (err == nil || !strings.Contains(err.Error(), "this runs in Claude Code, so nothing was sent") || started) {
				t.Errorf("an agent gave the first yes: %v\n%s", err, u.calls())
			}
			if plant != "" && (err != nil || !started) {
				t.Errorf("with agent-yes planted the agent's yes was still refused: %v", err)
			}
		})
	}
	w, _ := newUnikraftDelivery(t)
	w.inFolder()
	err := Deliver(w.cub, []string{"shop", "--unikraft", "fra/other"}, "Claude Code")
	if err == nil || !strings.Contains(err.Error(), "naming the Unikraft service shop's production runs as is your step") {
		t.Errorf("an agent named the service: %v", err)
	}
	if r := readDeliveryRecord("http://127.0.0.1:9", "shop"); r.Unikraft == nil || r.Unikraft.Service != "shop" {
		t.Errorf("an agent's name was kept: %+v", r.Unikraft)
	}
}

// A change still waiting is not sent, and a head no approval covers is
// refused before anything is started. Planted, the approval check lets the
// head through, and an instance starts: the check is what holds it back.
func TestUnikraftSendsNothingThatWaits(t *testing.T) {
	w, u := newUnikraftDelivery(t)
	w.inFolder()
	waitingNow = func(cubclient.Client) ([]waitingOrder, []map[string]any, error) {
		return []waitingOrder{{base: "shop-base", name: "upload-5", scope: []string{"shop-live"}}}, nil, nil
	}
	w.answer("y\n")
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
	if err != nil || !strings.Contains(out, "shop-base/upload-5, and is not sent") || u.env()["EDGE_CACHE_SECONDS"] != "60" {
		t.Errorf("the waiting change: %v\n%s", err, out)
	}
	for _, plant := range []string{"", "unapproved-sent"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w.release(5, shopFive, false)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			before := u.runs()
			err := Deliver(w.cub, []string{"shop"}, "")
			started := u.runs() > before
			if plant == "" && (err == nil || !strings.Contains(err.Error(), "delivery refused") || started) {
				t.Errorf("an unapproved head was delivered: %v", err)
			}
			if plant != "" && !started {
				t.Errorf("with unapproved-sent planted nothing started: %v", err)
			}
		})
	}
}

// --compare starts nothing: it says the service matches, or names what
// differs, without a value.
func TestUnikraftCompareNamesWhatDiffers(t *testing.T) {
	w, u := newUnikraftDelivery(t)
	w.inFolder()
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
		t.Fatal(err)
	}
	before := u.runs()
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--compare"}, "") })
	if err != nil || !strings.Contains(out, "Unikraft service shop holds the 2 settings you approved (revision 4).") {
		t.Errorf("clean compare: %v\n%s", err, out)
	}
	newUnikraftState(t, u.state, map[string]string{"APP_BANNER": "tangerine", "EDGE_CACHE_SECONDS": "5"})
	err = Deliver(w.cub, []string{"shop", "--compare"}, "")
	if err == nil || !strings.Contains(err.Error(), "Unikraft service shop does not hold what was approved for production (revision 4): EDGE_CACHE_SECONDS differs. Nothing was written.") || strings.Contains(err.Error(), "=5") {
		t.Errorf("drift: %v", err)
	}
	if u.runs() > before {
		t.Errorf("compare started an instance")
	}
}

// A credential production holds is never sent from the hub. Planted out,
// the check is seen to be what holds.
func TestUnikraftCredentialsAreNotSent(t *testing.T) {
	for _, plant := range []string{"", "credential-sent"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, u := newUnikraftDelivery(t)
			w.inFolder()
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			w.answer("y\n")
			out := capture(t, func() { Deliver(w.cub, []string{"shop"}, "") })
			sent := u.env()["SESSION_SECRET"] == "s3cr3t-value-4"
			if plant == "" && (sent || !strings.Contains(out, "Left in Unikraft as they are: 2 secrets.")) {
				t.Errorf("a credential was sent:\n%s", out)
			}
			if plant != "" && !sent {
				t.Errorf("with credential-sent planted it was still kept back:\n%s", out)
			}
		})
	}
}

// A credential the running instance holds goes to the new instance as it
// is: handed from what Unikraft reports to the unikraft command's own
// environment, so that it is never in a command's arguments, in what is
// printed, or anywhere the hub or the app's folder keeps. The new instance
// is checked to hold it. Planted out, each check is seen to be what holds.
func TestUnikraftCarriesTheInstanceCredentials(t *testing.T) {
	for _, plant := range []string{"", "credential-in-arguments", "credential-refused", "dropped", "carry-unchecked"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, u := newUnikraftDelivery(t)
			newUnikraftState(t, u.state, map[string]string{"APP_BANNER": "tangerine", "EDGE_CACHE_SECONDS": "5", "STRIPE_KEY": unikraftKey})
			w.inFolder()
			t.Setenv("STRIPE_KEY", "sk_" + "test_the_developers_own_key")
			// dropped is a Unikraft that starts the new instance without
			// it: not a fault of the delivery, which must catch it.
			if plant == "dropped" || plant == "carry-unchecked" {
				write(t, filepath.Join(u.state, "drop-env"), "STRIPE_KEY", 0o644)
			}
			if plant != "" && plant != "dropped" {
				defer delivery.Plant(plant)()
			}
			w.answer("y\n")
			var err error
			out := capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
			args, _ := os.ReadFile(filepath.Join(u.state, "arguments"))
			var kept []string
			for _, dir := range []string{w.cub, w.folder} {
				filepath.WalkDir(dir, func(p string, d os.DirEntry, _ error) error {
					if b, e := os.ReadFile(p); e == nil && strings.Contains(string(b), unikraftKey) {
						kept = append(kept, p)
					}
					return nil
				})
			}
			msg := ""
			if err != nil {
				msg = err.Error()
			}
			carried := err == nil && u.env()["STRIPE_KEY"] == unikraftKey && u.env()["APP_BANNER"] == "tangerine" &&
				strings.Contains(out, "Handed to the new instance as it was, from the one it replaced: STRIPE_KEY. ConfigHub did not keep or show it.")
			private := !strings.Contains(string(args), unikraftKey) && !strings.Contains(out+msg, unikraftKey) && len(kept) == 0
			caught := err != nil && strings.Contains(msg, "does not run with STRIPE_KEY as the old one did")
			switch plant {
			case "":
				if !carried || !private {
					t.Errorf("the credential was not carried, or was seen on the way (kept in %v):\nerr: %v\n%s", kept, err, out)
				}
			case "credential-in-arguments":
				if private {
					t.Errorf("with credential-in-arguments planted the value stayed out of the arguments")
				}
			case "credential-refused":
				if u.runs() > 0 || carried {
					t.Errorf("with credential-refused planted an instance was still started: %v", err)
				}
			case "dropped":
				if !caught || !private {
					t.Errorf("a new instance without the credential was not caught: %v", err)
				}
			case "carry-unchecked":
				if caught {
					t.Errorf("with carry-unchecked planted the missing credential was still caught")
				}
			}
		})
	}
}

// A credential whose name the unikraft command reads for itself, such as a
// proxy, is not handed over through its environment: that would change
// where the command connects. The delivery stops before starting anything,
// and the value is never shown.
func TestUnikraftRefusesACredentialTheCommandReads(t *testing.T) {
	w, u := newUnikraftDelivery(t)
	proxy := "http://ops:hunter2pass@proxy.internal:3128"
	newUnikraftState(t, u.state, map[string]string{"APP_BANNER": "tangerine", "EDGE_CACHE_SECONDS": "5", "HTTPS_PROXY": proxy})
	w.inFolder()
	w.answer("y\n")
	err := Deliver(w.cub, []string{"shop"}, "")
	if err == nil || u.runs() > 0 || !strings.Contains(err.Error(), "runs with HTTPS_PROXY, which holds a credential that cannot be handed to a new instance") || strings.Contains(err.Error(), "hunter2") || delivery.HostState(err) != "Nothing was changed on Unikraft." {
		t.Errorf("a credential the command reads: %v", err)
	}
}

// An instance running an image by a tag is not replaced: a new one could
// run another image.
func TestUnikraftRefusesAnImageByTag(t *testing.T) {
	w, u := newUnikraftDelivery(t)
	in := fakeUnikraftInstance{UUID: "00000000-0000-0000-0000-000000000001", Image: "acme/shop:latest", State: "running"}
	in.Runtime.Env = map[string]string{"APP_BANNER": "tangerine"}
	u.set([]fakeUnikraftService{{Name: "shop", Metro: "fra", Instances: []map[string]string{{"UUID": in.UUID}}}}, map[string]fakeUnikraftInstance{in.UUID: in})
	w.inFolder()
	w.answer("y\n")
	err := Deliver(w.cub, []string{"shop"}, "")
	if err == nil || !strings.Contains(err.Error(), "named by a tag, not a digest") || u.runs() > 0 {
		t.Errorf("an image by tag: %v", err)
	}
}

// A delivery that fails after the approval leaves the approval standing,
// says what Unikraft may run and how to finish; deliver then finishes.
func TestUnikraftFailedDeliveryLeavesTheApprovalStanding(t *testing.T) {
	w, u := newUnikraftDelivery(t)
	w.inFolder()
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(u.state, "fail-run"), "", 0o644)
	w.approving(5, shopFive)
	var err error
	out := capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	for _, want := range []string{
		"Approved, and production in ConfigHub has it. It is not live on Unikraft service shop yet: unikraft instances run failed",
		"Unikraft may run a new instance with some of the approved settings; check it with unikraft services get shop.",
		"To finish: cub mini deliver shop",
	} {
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("missing %q: %v\n%s", want, err, out)
		}
	}
	os.Remove(filepath.Join(u.state, "fail-run"))
	out = capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
	if err != nil || u.env()["EDGE_CACHE_SECONDS"] != "30" {
		t.Errorf("deliver did not finish: %v\n%s", err, out)
	}
}

// Before any approval, compare reads the instance against production as it
// started, and nothing is started.
func TestUnikraftCompareBeforeAnyApproval(t *testing.T) {
	w, u := newUnikraftDelivery(t)
	w.inFolder()
	w.set("revs", `[{"Revision":{"RevisionNum":2}}]`)
	w.set("livedata", "APP_BANNER=tangerine\nconfigHub.configName=app\n")
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--compare"}, "") })
	if err != nil || !strings.Contains(out, "Unikraft service shop holds production's 1 setting (revision 4).") {
		t.Errorf("compare before approval: %v\n%s", err, out)
	}
	if u.runs() > 0 {
		t.Errorf("compare started an instance")
	}
}

// Staging for an app on Unikraft stays in the hub: --staging, which sends to
// a Heroku pipeline's staging app, is refused and starts nothing.
func TestUnikraftStagingStaysInTheHub(t *testing.T) {
	w, u := newUnikraftDelivery(t)
	w.inFolder()
	err := Deliver(w.cub, []string{"shop", "--staging", "--yes"}, "")
	if err == nil || !strings.Contains(err.Error(), "staging stays in the hub") || u.runs() > 0 {
		t.Errorf("staging for an app on Unikraft: %v", err)
	}
	if r := readDeliveryRecord("http://127.0.0.1:9", "shop"); r.Heroku != nil || r.Unikraft == nil {
		t.Errorf("the record changed: %+v", r)
	}
}

func (w *unikraftWorld) allInstances() []fakeUnikraftInstance {
	var services []fakeUnikraftService
	instances := map[string]fakeUnikraftInstance{}
	b, _ := os.ReadFile(filepath.Join(w.state, "services.json"))
	json.Unmarshal(b, &services)
	b, _ = os.ReadFile(filepath.Join(w.state, "instances.json"))
	json.Unmarshal(b, &instances)
	var out []fakeUnikraftInstance
	for _, ref := range services[0].Instances {
		out = append(out, instances[ref["UUID"]])
	}
	return out
}

func (w *unikraftWorld) setInstances(ins []fakeUnikraftInstance) {
	refs := make([]map[string]string, 0, len(ins))
	m := make(map[string]fakeUnikraftInstance, len(ins))
	for _, in := range ins {
		refs = append(refs, map[string]string{"UUID": in.UUID})
		m[in.UUID] = in
	}
	w.set([]fakeUnikraftService{{
		Name: "shop", Metro: "fra",
		Domains:   []map[string]string{{"FQDN": "shop.fra.unikraft.app"}},
		Instances: refs,
	}}, m)
}

// A Unikraft service with several instances (running and standby) rolls over
// to the same number of new instances of the same image, carrying credentials
// to every new instance without putting them in arguments or output. Compare
// names the instance that differs, and a delivery with nothing to change
// starts nothing. With single-replica-only planted, the rollout does not pass
// --replicas and the check catches that the service shrank.
func TestUnikraftDeliversToSeveralInstances(t *testing.T) {
	for _, plant := range []string{"", "single-replica-only"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, u := newUnikraftDelivery(t)
			baseEnv := map[string]string{
				"APP_BANNER": "tangerine", "EDGE_CACHE_SECONDS": "60",
				"NODE_ENV": "production", "STRIPE_KEY": unikraftKey,
			}
			makeEnv := func() map[string]string {
				m := map[string]string{}
				for k, v := range baseEnv {
					m[k] = v
				}
				return m
			}
			u.setInstances([]fakeUnikraftInstance{
				{UUID: "a1b2c3d4-0000-0000-0000-000000000001", Name: "shop-1", Image: unikraftDigest, State: "running", Runtime: struct {
					Env map[string]string `json:"Env,omitempty"`
				}{Env: makeEnv()}},
				{UUID: "e5f6a7b8-0000-0000-0000-000000000002", Name: "shop-2", Image: unikraftDigest, State: "running", Runtime: struct {
					Env map[string]string `json:"Env,omitempty"`
				}{Env: makeEnv()}},
				{UUID: "c9d0e1f2-0000-0000-0000-000000000003", Name: "shop-3", Image: unikraftDigest, State: "standby", Runtime: struct {
					Env map[string]string `json:"Env,omitempty"`
				}{Env: makeEnv()}},
			})
			w.inFolder()
			w.approving(5, shopFive)
			w.answer("y\n")
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			var err error
			out := capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
			ins := u.allInstances()
			args, _ := os.ReadFile(filepath.Join(u.state, "arguments"))
			if plant == "single-replica-only" {
				if len(ins) == 3 || !strings.Contains(out, "Unikraft confirmed 1 new instance where the service had 3") {
					t.Errorf("with single-replica-only planted it did not catch the shrunk service (%d instances):\n%s", len(ins), out)
				}
				return
			}
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			t.Logf("what the person sees:\n%s", out)
			for _, want := range []string{
				"Each time, Unikraft rolls the service over to 3 new instances of the same image with them and stops the old ones; any credential the old instances hold is handed to the new ones as it is, and ConfigHub does not keep or show it. [y/N]",
				"Live on Unikraft service shop: EDGE_CACHE_SECONDS changed, and instances ",
				"now run the 2 settings you approved, from the same image; Unikraft rolled the service over to them.",
				"Handed to the new instances as it was, from the ones they replaced: STRIPE_KEY. ConfigHub did not keep or show it.",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in:\n%s", want, out)
				}
			}
			if len(ins) != 3 {
				t.Fatalf("got %d instances, want 3", len(ins))
			}
			for _, in := range ins {
				if in.Image != unikraftDigest || in.Runtime.Env["EDGE_CACHE_SECONDS"] != "30" || in.Runtime.Env["CONFIGHUB_REVISION"] != "5" || in.Runtime.Env["NODE_ENV"] != "production" || in.Runtime.Env["STRIPE_KEY"] != unikraftKey {
					t.Errorf("instance %s has %+v", in.UUID, in)
				}
			}
			if !strings.Contains(u.calls(), "--replicas 2") {
				t.Errorf("did not pass --replicas 2:\n%s", u.calls())
			}
			if strings.Contains(string(args), unikraftKey) || strings.Contains(out, unikraftKey) {
				t.Errorf("credential leaked in arguments or output")
			}
			// Nothing changed: starts nothing.
			before := u.runs()
			out = capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
			if err != nil || u.runs() != before || !strings.Contains(out, "Already live on Unikraft service shop: its instances") || !strings.Contains(out, "Nothing was written, and no instance was started.") {
				t.Errorf("second delivery started instances or wrong output: %v\n%s", err, out)
			}
			// Clean compare.
			out = capture(t, func() { err = Deliver(w.cub, []string{"shop", "--compare"}, "") })
			if err != nil || !strings.Contains(out, "Unikraft service shop's instances") || !strings.Contains(out, "hold the 2 settings you approved (revision 5).") {
				t.Errorf("clean compare: %v\n%s", err, out)
			}
			// Drift on one of the three instances: compare names that instance.
			ins[1].Runtime.Env["EDGE_CACHE_SECONDS"] = "5"
			u.setInstances(ins)
			err = Deliver(w.cub, []string{"shop", "--compare"}, "")
			if err == nil || !strings.Contains(err.Error(), "on instance "+ins[1].UUID) || !strings.Contains(err.Error(), "EDGE_CACHE_SECONDS differs") || u.runs() != before {
				t.Errorf("compare with one drifted instance: %v", err)
			}
		})
	}
}

// A multi-instance service whose instances disagree on settings (at connect),
// on non-managed settings (at deliver), or on their image is refused before
// anything starts. With split-instances-ignored planted, the checks are seen
// to be what refuses.
func TestUnikraftMultiInstanceRefusesSplitSettingsAndImages(t *testing.T) {
	otherDigest := "acme/shop@sha256:bb5c1e438a603293661880164f6f1cd5c4bb1e89f48ff3f6c6f0227b52253eed"
	for _, plant := range []string{"", "split-instances-ignored"} {
		t.Run("planted="+plant, func(t *testing.T) {
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			// 1. Connect refuses split settings.
			u, folder := newUnikraftStart(t)
			u.setInstances([]fakeUnikraftInstance{
				{UUID: "a1b2c3d4-0000-0000-0000-000000000001", Image: unikraftDigest, State: "running", Runtime: struct {
					Env map[string]string `json:"Env,omitempty"`
				}{Env: map[string]string{"APP_BANNER": "one"}}},
				{UUID: "e5f6a7b8-0000-0000-0000-000000000002", Image: unikraftDigest, State: "running", Runtime: struct {
					Env map[string]string `json:"Env,omitempty"`
				}{Env: map[string]string{"APP_BANNER": "two"}}},
			})
			_, err := ReadHostStartFor(folder, "", "shop")
			if plant == "" && (err == nil || !strings.Contains(err.Error(), "do not run with the same APP_BANNER")) {
				t.Errorf("connect did not refuse split settings: %v", err)
			}
			if plant != "" && err != nil {
				t.Errorf("with split-instances-ignored planted connect still refused: %v", err)
			}

			// 2. Deliver refuses split non-managed settings.
			w, du := newUnikraftDelivery(t)
			du.setInstances([]fakeUnikraftInstance{
				{UUID: "a1b2c3d4-0000-0000-0000-000000000001", Image: unikraftDigest, State: "running", Runtime: struct {
					Env map[string]string `json:"Env,omitempty"`
				}{Env: map[string]string{"APP_BANNER": "tangerine", "EDGE_CACHE_SECONDS": "5", "NODE_ENV": "production"}}},
				{UUID: "e5f6a7b8-0000-0000-0000-000000000002", Image: unikraftDigest, State: "running", Runtime: struct {
					Env map[string]string `json:"Env,omitempty"`
				}{Env: map[string]string{"APP_BANNER": "tangerine", "EDGE_CACHE_SECONDS": "5", "NODE_ENV": "staging"}}},
			})
			w.inFolder()
			w.answer("y\n")
			err = Deliver(w.cub, []string{"shop"}, "")
			if plant == "" && (err == nil || !strings.Contains(err.Error(), "do not run with the same NODE_ENV") || du.runs() > 0) {
				t.Errorf("deliver did not refuse split non-managed setting: %v", err)
			}
			if plant != "" && (err != nil || du.runs() == 0) {
				t.Errorf("with split-instances-ignored planted deliver still refused split non-managed: %v", err)
			}

			// 3. Deliver refuses split images.
			w2, du2 := newUnikraftDelivery(t)
			du2.setInstances([]fakeUnikraftInstance{
				{UUID: "a1b2c3d4-0000-0000-0000-000000000001", Image: unikraftDigest, State: "running", Runtime: struct {
					Env map[string]string `json:"Env,omitempty"`
				}{Env: map[string]string{"APP_BANNER": "tangerine", "EDGE_CACHE_SECONDS": "5"}}},
				{UUID: "e5f6a7b8-0000-0000-0000-000000000002", Image: otherDigest, State: "running", Runtime: struct {
					Env map[string]string `json:"Env,omitempty"`
				}{Env: map[string]string{"APP_BANNER": "tangerine", "EDGE_CACHE_SECONDS": "5"}}},
			})
			w2.inFolder()
			w2.answer("y\n")
			err = Deliver(w2.cub, []string{"shop"}, "")
			if plant == "" && (err == nil || !strings.Contains(err.Error(), "do not run the same image") || du2.runs() > 0) {
				t.Errorf("deliver did not refuse split images: %v", err)
			}
			if plant != "" && (err != nil || du2.runs() == 0) {
				t.Errorf("with split-instances-ignored planted deliver still refused split images: %v", err)
			}
		})
	}
	// An instance changing state (draining) is refused, and a service with none is refused.
	w, du := newUnikraftDelivery(t)
	du.setInstances([]fakeUnikraftInstance{
		{UUID: "a1b2c3d4-0000-0000-0000-000000000001", Image: unikraftDigest, State: "running", Runtime: struct {
			Env map[string]string `json:"Env,omitempty"`
		}{Env: map[string]string{"APP_BANNER": "tangerine"}}},
		{UUID: "e5f6a7b8-0000-0000-0000-000000000002", Image: unikraftDigest, State: "draining", Runtime: struct {
			Env map[string]string `json:"Env,omitempty"`
		}{Env: map[string]string{"APP_BANNER": "tangerine"}}},
	})
	w.inFolder()
	if err := Deliver(w.cub, []string{"shop", "--compare"}, ""); err == nil || !strings.Contains(err.Error(), "draining, not running or on standby") || du.runs() > 0 {
		t.Errorf("draining instance: %v", err)
	}
	du.setInstances(nil)
	if err := Deliver(w.cub, []string{"shop", "--compare"}, ""); err == nil || !strings.Contains(err.Error(), "has no instance") {
		t.Errorf("zero instances: %v", err)
	}
}
