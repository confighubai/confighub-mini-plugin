package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

var (
	// UnikraftServiceName is a name Unikraft Cloud gives a service.
	UnikraftServiceName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)
	// UnikraftMetro is a Unikraft Cloud region, such as fra or fra0.
	UnikraftMetro = regexp.MustCompile(`^[a-z]{3}[0-9]?$`)
	// UnikraftPinned is an image named by its digest, so that a new
	// instance runs exactly the image the running one does.
	UnikraftPinned = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9/._:-]+@sha256:[a-f0-9]{64}$`)
	// UnikraftEnvName is an environment variable's name a delivery sends.
	UnikraftEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

// UnikraftMaxValue is the longest value a delivery sends to Unikraft.
const UnikraftMaxValue = 4096

// UnikraftRevision is the environment variable each delivered instance
// carries, naming the production revision it runs: ConfigHub's own mark,
// not a setting of the app.
const UnikraftRevision = "CONFIGHUB_REVISION"

// UnikraftService is a service as unikraft services get -o json lists it:
// its name and metro, its domains, and the instances behind it.
type UnikraftService struct {
	Name, Metro string
	Domains     []struct{ FQDN string }
	Instances   []struct{ UUID string }
}

// UnikraftInstance is an instance as unikraft instances get -o json
// describes it. Runtime.Env is the environment it was started with, nil
// when the command does not report one.
type UnikraftInstance struct {
	UUID, Name, Image, State string
	Runtime                  struct{ Env map[string]string }
}

// Unikraft runs the unikraft command, from an empty folder of its own and
// always asking for JSON, so that nothing in a checkout an agent can change
// decides what it reaches. It uses the person's existing sign-in. ReadOnly
// lets it run only the commands that read, for a step that must change
// nothing on Unikraft. What the command prints is never printed: an
// instance's environment can hold values.
type Unikraft struct {
	Bin      string
	ReadOnly bool
}

func unikraftReads(args []string) bool {
	return len(args) >= 2 && args[1] == "get" && (args[0] == "services" || args[0] == "instances")
}

func (u Unikraft) run(out any, args ...string) error { return u.runWith(out, nil, args...) }

// runWith runs the command with pass added to its environment, so that a
// value it is given as -e NAME, with no value, never appears in its
// arguments, where other programs on the machine could see it.
func (u Unikraft) runWith(out any, pass map[string]string, args ...string) error {
	if u.ReadOnly && !unikraftReads(args) && !plantedIs("read-only-off") {
		return fmt.Errorf("unikraft %s was not run: this step only reads Unikraft", strings.Join(args[:min(2, len(args))], " "))
	}
	empty, err := os.MkdirTemp("", "unikraft-settings-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(empty)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	bin := u.Bin
	if bin == "" {
		bin = "unikraft"
	}
	cmd := exec.CommandContext(ctx, bin, append(args, "-o", "json")...)
	cmd.Dir = empty
	if len(pass) > 0 {
		for _, kv := range os.Environ() {
			if k, _, _ := strings.Cut(kv, "="); !inMap(pass, k) {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		for k, v := range pass {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("unikraft %s %s failed; check that the unikraft command is signed in, with unikraft profile list", args[0], args[1])
	}
	if json.Unmarshal(stdout.Bytes(), out) != nil {
		return fmt.Errorf("unikraft %s %s returned unexpected JSON", args[0], args[1])
	}
	return nil
}

// Service asks Unikraft for the service named name, in metro when one is
// given. It must list exactly one service by that name: which of two is
// meant is not guessed.
func (u Unikraft) Service(name, metro string) (UnikraftService, error) {
	if !UnikraftServiceName.MatchString(name) || (metro != "" && !UnikraftMetro.MatchString(metro)) {
		return UnikraftService{}, fmt.Errorf("%q is not a name Unikraft Cloud gives a service", name)
	}
	var listed []UnikraftService
	if err := u.run(&listed, "services", "get", name); err != nil {
		return UnikraftService{}, err
	}
	var found []UnikraftService
	for _, s := range listed {
		if s.Name == name && (metro == "" || s.Metro == metro) {
			found = append(found, s)
		}
	}
	switch {
	case len(found) == 0 && !plantedIs("host-link-unchecked"):
		return UnikraftService{}, fmt.Errorf("Unikraft lists no service named %s", name)
	case len(found) == 0:
		if len(listed) == 0 {
			return UnikraftService{}, fmt.Errorf("Unikraft lists no service named %s", name)
		}
		found = listed[:1]
	case len(found) > 1:
		return UnikraftService{}, fmt.Errorf("Unikraft lists %d services named %s, in different metros, and which one is meant is not guessed; name it with its metro, as METRO/%s", len(found), name, name)
	}
	return found[0], nil
}

// Instances is the service's instances, ordered by UUID, as Unikraft
// describes them now. A service with none is refused: there is nothing to
// give the settings to. Of a service with one instance, it must be running;
// of a service with several, each must be running or on standby.
func (u Unikraft) Instances(s UnikraftService) ([]UnikraftInstance, error) {
	if len(s.Instances) == 0 {
		return nil, fmt.Errorf("the service %s has no instance, so there is nothing to give the settings to", s.Name)
	}
	seen := map[string]bool{}
	ids := make([]string, 0, len(s.Instances))
	for _, ref := range s.Instances {
		if ref.UUID == "" || seen[ref.UUID] {
			return nil, fmt.Errorf("Unikraft listed an instance UUID for %s that is empty or repeated", s.Name)
		}
		seen[ref.UUID] = true
		ids = append(ids, ref.UUID)
	}
	sort.Strings(ids)
	single := len(ids) == 1
	out := make([]UnikraftInstance, 0, len(ids))
	for _, id := range ids {
		var got []UnikraftInstance
		if err := u.run(&got, "instances", "get", id); err != nil {
			return nil, err
		}
		if len(got) != 1 || got[0].UUID != id {
			if single {
				return nil, fmt.Errorf("Unikraft did not describe the service %s's instance", s.Name)
			}
			return nil, fmt.Errorf("Unikraft did not describe the service %s's %s", s.Name, UnikraftInstancesNamed([]string{id}, ids))
		}
		if single {
			if got[0].State != "running" {
				return nil, fmt.Errorf("the service %s's instance is %s, not running", s.Name, got[0].State)
			}
		} else if got[0].State != "running" && got[0].State != "standby" {
			return nil, fmt.Errorf("the service %s's %s is %s, not running or on standby; wait for it to finish changing state, then try again", s.Name, UnikraftInstancesNamed([]string{id}, ids), got[0].State)
		}
		out = append(out, got[0])
	}
	return out, nil
}

// Instance is the service's one instance, as Unikraft describes it now. A
// service with none, or with several, is refused: which instance's
// settings are meant is not guessed. The instance must be running.
func (u Unikraft) Instance(s UnikraftService) (UnikraftInstance, error) {
	if len(s.Instances) != 1 || s.Instances[0].UUID == "" {
		return UnikraftInstance{}, fmt.Errorf("the service %s has %d instances, and settings are read from and sent to a service with exactly one, so that which one is never guessed", s.Name, len(s.Instances))
	}
	ins, err := u.Instances(s)
	if err != nil {
		return UnikraftInstance{}, err
	}
	return ins[0], nil
}

// UnikraftIDs is the UUIDs of the instances, in order.
func UnikraftIDs(ins []UnikraftInstance) []string {
	ids := make([]string, 0, len(ins))
	for _, in := range ins {
		ids = append(ids, in.UUID)
	}
	return ids
}

// UnikraftInstancesNamed names some of a service's instances as messages do.
// Of a service with one instance, it is "instance" and its full UUID; of a
// service with more, each UUID is cut to the shortest start that tells the
// service's instances apart, "instances a1b2c3d4…, e5f6a7b8…", and more than
// three are counted, "5 instances".
func UnikraftInstancesNamed(ids, among []string) string {
	switch {
	case len(ids) == 0:
		return "no instance"
	case len(ids) > 3:
		return fmt.Sprintf("%d instances", len(ids))
	case len(among) <= 1:
		return "instance " + strings.Join(ids, ", ")
	}
	distinct := map[string]bool{}
	maxLen := 0
	for _, id := range among {
		distinct[id] = true
		if len(id) > maxLen {
			maxLen = len(id)
		}
	}
	n := 8
	for ; n < maxLen; n++ {
		starts := map[string]bool{}
		for id := range distinct {
			starts[id[:min(n, len(id))]] = true
		}
		if len(starts) == len(distinct) {
			break
		}
	}
	var short []string
	for _, id := range ids {
		if n < len(id) {
			short = append(short, id[:n]+"…")
		} else {
			short = append(short, id)
		}
	}
	if len(ids) == 1 {
		return "instance " + short[0]
	}
	return "instances " + strings.Join(short, ", ")
}

// UnikraftSplit names the settings a service's instances do not agree on.
// ConfigHub's mark of a delivered revision is left out.
func UnikraftSplit(ins []UnikraftInstance) []string {
	return unikraftNonManagedSplit(ins, nil)
}

func unikraftNonManagedSplit(ins []UnikraftInstance, skip map[string]string) []string {
	if len(ins) <= 1 {
		return nil
	}
	keys := map[string]bool{}
	for _, in := range ins {
		for k := range in.Runtime.Env {
			keys[k] = true
		}
	}
	var out []string
	for k := range keys {
		if k == UnikraftRevision {
			continue
		}
		if _, managed := skip[k]; managed {
			continue
		}
		first, had := ins[0].Runtime.Env[k]
		for _, in := range ins[1:] {
			if v, has := in.Runtime.Env[k]; has != had || v != first {
				out = append(out, k)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// UnikraftReceipt is what one delivery to Unikraft did: the settings it
// changed, the new instance (or instances) that run them, and the names of
// the credentials handed to them from the instances they replaced.
type UnikraftReceipt struct {
	Changed   []string
	Instance  string
	Instances []string
	Carried   []string
}

// UnikraftDeliver gives a running Unikraft Cloud service, with one or
// several instances, the nonsecret settings named in keys, from the approved
// revision released returns. Unikraft fixes an instance's environment when it
// starts, so a delivery starts new instances matching the service's instance
// count, of the same pinned image, with the approved settings, everything
// else the running instances hold as it is, and CONFIGHUB_REVISION, and rolls
// the service over to them. Nothing is started when every instance already
// holds the approved settings. A credential in the running instances'
// environment goes to the new instances as it is: Unikraft reports it with
// the instance, and it is handed straight to the unikraft command's own
// environment, named as -e NAME with no value, so that it is never in a
// command's arguments, never printed, and never kept by the hub. A credential
// whose name the unikraft command itself reads, such as HOME or a proxy,
// cannot be handed over that way, and stops the delivery. In compare mode it
// writes nothing, and a difference is a *Drift naming the settings (and, for
// a service with several instances, which instances differ). With revisioned,
// CONFIGHUB_REVISION is compared as a setting too. The nonsecret values sent
// are in the command's arguments while it runs.
func UnikraftDeliver(mode string, u Unikraft, service, metro string, revision int, keys []string, revisioned bool, released func() ([]byte, error), wait func()) (UnikraftReceipt, error) {
	if mode != "apply" && mode != "compare" {
		return UnikraftReceipt{}, errors.New("choose apply or compare")
	}
	if !UnikraftServiceName.MatchString(service) || !UnikraftMetro.MatchString(metro) || revision < 1 || len(keys) == 0 {
		return UnikraftReceipt{}, errors.New("give a Unikraft service, its metro, an approved revision and the settings to send")
	}
	data, err := released()
	if err != nil {
		return UnikraftReceipt{}, err
	}
	vals, ok := journal.Flat("app.env", data)
	if !ok {
		return UnikraftReceipt{}, errors.New("the approved settings are not an env file")
	}
	want := map[string]string{}
	for _, key := range keys {
		value, has := vals[key]
		secret := journal.Credential(key, value) || strings.HasPrefix(value, "secret://")
		if _, twice := want[key]; twice || !UnikraftEnvName.MatchString(key) || key == UnikraftRevision || !has || len(value) > UnikraftMaxValue || strings.ContainsAny(value, "\n\r\x00") || (secret && !plantedIs("credential-sent")) {
			return UnikraftReceipt{}, fmt.Errorf("%s needs a nonsecret value on one line in the approved revision, and a name Unikraft takes that ConfigHub does not keep for itself", key)
		}
		want[key] = value
	}
	rev := strconv.Itoa(revision)
	unchanged := func(err error) error { return &HostError{Err: err, State: "Nothing was changed on Unikraft."} }
	read := func() (UnikraftService, []UnikraftInstance, error) {
		s, err := u.Service(service, metro)
		if err != nil {
			return s, nil, err
		}
		ins, err := u.Instances(s)
		return s, ins, err
	}
	differ := func(in UnikraftInstance) []string {
		var out []string
		for k, v := range want {
			if held, ok := in.Runtime.Env[k]; !ok || held != v {
				out = append(out, k)
			}
		}
		if revisioned && in.Runtime.Env[UnikraftRevision] != rev {
			out = append(out, UnikraftRevision)
		}
		sort.Strings(out)
		return out
	}
	_, before, err := read()
	if err != nil {
		return UnikraftReceipt{}, unchanged(err)
	}
	single := len(before) == 1
	beforeIDs := UnikraftIDs(before)
	maybe := func(err error) error {
		if single {
			return &HostError{Err: err, State: fmt.Sprintf("Unikraft may run a new instance with some of the approved settings; check it with unikraft services get %s.", service)}
		}
		return &HostError{Err: err, State: fmt.Sprintf("Unikraft may run new instances with some of the approved settings, or a mix of old and new instances; check them with unikraft services get %s.", service)}
	}
	for _, in := range before {
		if !UnikraftPinned.MatchString(in.Image) {
			if single {
				return UnikraftReceipt{}, unchanged(fmt.Errorf("the service %s's instance runs an image named by a tag, not a digest, so a new instance could run another image. Run it from the image's digest (unikraft images get IMAGE -f digest) and try again", service))
			}
			return UnikraftReceipt{}, unchanged(fmt.Errorf("the service %s's %s runs an image named by a tag, not a digest, so new instances could run another image. Run them from the image's digest (unikraft images get IMAGE -f digest) and try again", service, UnikraftInstancesNamed([]string{in.UUID}, beforeIDs)))
		}
		if !single && in.Image != before[0].Image && !plantedIs("split-instances-ignored") {
			return UnikraftReceipt{}, unchanged(fmt.Errorf("the service %s's %s do not run the same image, so which image to roll out is not guessed; wait for any rollout to finish and try again", service, UnikraftInstancesNamed(beforeIDs, beforeIDs)))
		}
	}
	diffSet := map[string]bool{}
	var off []string
	for _, in := range before {
		if d := differ(in); len(d) > 0 {
			off = append(off, in.UUID)
			for _, k := range d {
				diffSet[k] = true
			}
		}
	}
	allDiffer := make([]string, 0, len(diffSet))
	for k := range diffSet {
		allDiffer = append(allDiffer, k)
	}
	sort.Strings(allDiffer)
	if mode == "compare" {
		if len(off) > 0 {
			d := &Drift{Host: "Unikraft service " + service + "'s", Keys: allDiffer}
			if !single {
				d.Machines = off
			}
			return UnikraftReceipt{}, d
		}
		return UnikraftReceipt{}, nil
	}
	if len(allDiffer) == 0 && !plantedIs("redeploy-always") {
		return UnikraftReceipt{Instance: before[0].UUID, Instances: beforeIDs}, nil
	}
	if !single && !plantedIs("split-instances-ignored") {
		if split := unikraftNonManagedSplit(before, want); len(split) > 0 {
			return UnikraftReceipt{}, unchanged(fmt.Errorf("the service %s's %s do not run with the same %s, so which one's settings to carry over is not guessed; give them the same value first", service, UnikraftInstancesNamed(beforeIDs, beforeIDs), strings.Join(split, ", ")))
		}
	}
	// Everything else the instances run with goes to the new ones as it is:
	// a credential through the command's environment, the rest as arguments.
	carry := map[string]string{}
	pass := map[string]string{}
	var own []string
	for k, v := range before[0].Runtime.Env {
		if _, managed := want[k]; managed || k == UnikraftRevision {
			continue
		}
		if v != "" && unikraftSecret(k, v) && !plantedIs("credential-in-arguments") {
			switch {
			case plantedIs("credential-refused"):
				own = append(own, k)
			case unikraftOwnName(k) || !UnikraftEnvName.MatchString(k) || strings.ContainsAny(v, "\x00"):
				own = append(own, k)
			default:
				pass[k] = v
			}
			continue
		}
		if !UnikraftEnvName.MatchString(k) || strings.ContainsAny(v, "\n\r\x00") {
			if single {
				return UnikraftReceipt{}, unchanged(fmt.Errorf("the service %s's instance runs with %s, which a new instance could not be given as it is", service, k))
			}
			return UnikraftReceipt{}, unchanged(fmt.Errorf("the service %s's instances run with %s, which new instances could not be given as it is", service, k))
		}
		carry[k] = v
	}
	if len(own) > 0 {
		sort.Strings(own)
		if single {
			return UnikraftReceipt{}, unchanged(fmt.Errorf("the service %s's instance runs with %s, which %s a credential that cannot be handed to a new instance: the unikraft command reads that name for itself. Rename %s in the app and on the instance, or give the app %s another way, such as a volume; then deliver again",
				service, strings.Join(own, ", "), words(len(own), "holds", "hold"), words(len(own), "it", "them"), words(len(own), "that setting", "those settings")))
		}
		return UnikraftReceipt{}, unchanged(fmt.Errorf("the service %s's instances run with %s, which %s a credential that cannot be handed to new instances: the unikraft command reads that name for itself. Rename %s in the app and on the instances, or give the app %s another way, such as a volume; then deliver again",
			service, strings.Join(own, ", "), words(len(own), "holds", "hold"), words(len(own), "it", "them"), words(len(own), "that setting", "those settings")))
	}
	again, err := released()
	if (err != nil || !bytes.Equal(again, data)) && !plantedIs("no-recheck") {
		return UnikraftReceipt{}, unchanged(errors.New("the approval or production settings changed before delivery; review them again"))
	}
	args := []string{"instances", "run", "--metro", metro, "--service", service, "--image", before[0].Image}
	if !single && !plantedIs("single-replica-only") {
		args = append(args, "--replicas", strconv.Itoa(len(before)-1))
	}
	env := map[string]string{UnikraftRevision: rev}
	for k, v := range carry {
		env[k] = v
	}
	for k, v := range want {
		env[k] = v
	}
	names := make([]string, 0, len(env))
	for k := range env {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		args = append(args, "-e", k+"="+env[k])
	}
	carried := make([]string, 0, len(pass))
	for k := range pass {
		carried = append(carried, k)
	}
	sort.Strings(carried)
	for _, k := range carried {
		args = append(args, "-e", k)
	}
	args = append(args, "--autostart", "--rollout=type=rolling,healthy-after=2s")
	var launched []UnikraftInstance
	if err := u.runWith(&launched, pass, args...); err != nil {
		return UnikraftReceipt{}, maybe(err)
	}
	wantCount := len(before)
	wantIDs := make([]string, 0, len(launched))
	seenLaunched := map[string]bool{}
	for _, in := range launched {
		if in.UUID != "" && !seenLaunched[in.UUID] {
			seenLaunched[in.UUID] = true
			wantIDs = append(wantIDs, in.UUID)
		}
	}
	sort.Strings(wantIDs)
	if len(wantIDs) != wantCount {
		if single {
			return UnikraftReceipt{}, maybe(errors.New("Unikraft did not confirm the new instance; inspect the service before retrying"))
		}
		return UnikraftReceipt{}, maybe(fmt.Errorf("Unikraft confirmed %d new %s where the service had %d; inspect the service before retrying", len(wantIDs), words(len(wantIDs), "instance", "instances"), wantCount))
	}
	// The rollout can finish before the service lists only the new instances.
	for i := 0; i < 12; i++ {
		_, after, err := read()
		if err == nil && len(after) == wantCount && slices.Equal(UnikraftIDs(after), wantIDs) {
			ok := true
			for _, in := range after {
				if in.Image != before[0].Image || len(differ(in)) != 0 || in.Runtime.Env[UnikraftRevision] != rev {
					ok = false
					break
				}
			}
			if ok {
				for _, in := range after {
					for k, v := range carry {
						if in.Runtime.Env[k] != v {
							if single {
								return UnikraftReceipt{}, maybe(errors.New("the new instance does not run with a setting outside the list as the old one did; check the service before retrying"))
							}
							return UnikraftReceipt{}, maybe(errors.New("the new instances do not run with a setting outside the list as the old ones did; check the service before retrying"))
						}
					}
					for _, k := range carried {
						if in.Runtime.Env[k] != pass[k] && !plantedIs("carry-unchecked") {
							if single {
								return UnikraftReceipt{}, maybe(fmt.Errorf("the new instance does not run with %s as the old one did; check the service before retrying", k))
							}
							return UnikraftReceipt{}, maybe(fmt.Errorf("the new instances do not run with %s as the old ones did; check the service before retrying", k))
						}
					}
				}
				return UnikraftReceipt{Changed: differNames(allDiffer), Instance: after[0].UUID, Instances: wantIDs, Carried: carried}, nil
			}
		}
		wait()
	}
	if single {
		return UnikraftReceipt{}, maybe(errors.New("Unikraft did not report the new instance running the approved settings and the same image"))
	}
	return UnikraftReceipt{}, maybe(errors.New("Unikraft did not report the new instances running the approved settings and the same image"))
}

// unikraftSecret says a setting the running instance holds is a credential,
// or names where one is kept, by the same signs the start leaves one on the
// host by: so that what was never read into the hub is never read here.
func unikraftSecret(k, v string) bool {
	if journal.Credential(k, v) || strings.HasPrefix(v, "secret://") || credentialInURL.MatchString(v) {
		return true
	}
	for _, end := range []string{"PASSWORD", "PASS", "PASSWD", "_PWD", "SECRET", "TOKEN", "_KEY", "APIKEY", "PRIVATE_KEY"} {
		if strings.HasSuffix(strings.ToUpper(k), end) {
			return true
		}
	}
	return false
}

// unikraftOwnName says the unikraft command reads a variable by this name
// for itself, so that a credential by it, handed over through the
// command's environment, would change what the command does.
func unikraftOwnName(k string) bool {
	u := strings.ToUpper(k)
	switch u {
	case "HOME", "PATH", "USER", "LOGNAME", "SHELL", "TMPDIR", "PWD", "SSL_CERT_FILE", "SSL_CERT_DIR", "NO_PROXY":
		return true
	}
	for _, p := range []string{"XDG_", "UNIKRAFT", "UKC_", "KRAFT", "DOCKER_", "GODEBUG"} {
		if strings.HasPrefix(u, p) {
			return true
		}
	}
	return strings.HasSuffix(u, "_PROXY")
}

var credentialInURL = regexp.MustCompile(`^[a-z][a-z0-9+.-]*://[^/\s:@]+:[^/\s@]+@`)

// differNames leaves ConfigHub's own mark out of what changed.
func differNames(d []string) []string {
	var out []string
	for _, k := range d {
		if k != UnikraftRevision {
			out = append(out, k)
		}
	}
	return out
}

func inMap(m map[string]string, k string) bool {
	_, ok := m[k]
	return ok
}

func words(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
