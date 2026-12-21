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
	FlyAppName   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
	flyMachineID = regexp.MustCompile(`^[a-f0-9]{14}$`)
	FlyKeyName   = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	flyDigest    = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	flyImage     = regexp.MustCompile(`^registry\.fly\.io/([a-z0-9-]+)(?:@(sha256:[a-f0-9]{64})|:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})$`)
)

// FlyMaxKeys is how many settings one delivery sends to a Fly Machine.
const FlyMaxKeys = 32

type flyMachine struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	ImageRef struct {
		Registry   string
		Repository string
		Digest     string
	} `json:"image_ref"`
	Config struct {
		Image      string
		Env        map[string]string
		Containers []json.RawMessage
		Processes  []json.RawMessage
	}
	runningImage string
}

// Resolve from the Machine's own image metadata. Resolving the configured tag
// in the registry could select an image that was pushed after the Machine started.
func (m flyMachine) imageAtRunningDigest() (string, error) {
	parts := flyImage.FindStringSubmatch(m.Config.Image)
	if parts == nil || !flyDigest.MatchString(m.ImageRef.Digest) {
		return "", errors.New("Fly did not report a usable digest for the Machine's Fly registry image")
	}
	repository := parts[1]
	pinned := "registry.fly.io/" + repository + "@" + m.ImageRef.Digest
	if configuredDigest := parts[2]; configuredDigest != "" {
		if configuredDigest != m.ImageRef.Digest {
			return "", errors.New("the configured image digest differs from the Machine's running digest")
		}
		// Older responses for pinned images may report only the digest.
		if (m.ImageRef.Registry == "" || m.ImageRef.Registry == "registry.fly.io") &&
			(m.ImageRef.Repository == "" || m.ImageRef.Repository == repository) {
			return pinned, nil
		}
	}
	if m.ImageRef.Registry != "registry.fly.io" || m.ImageRef.Repository != repository {
		return "", errors.New("the Machine's running digest was not reported for its configured Fly registry repository")
	}
	return pinned, nil
}

// FlyRunner runs flyctl from an empty folder of its own. It never reads a
// fly.toml from a checkout an agent can change; Fly still uses the
// operator's existing sign-in. The returned function removes the folder.
func FlyRunner(fly string) (func(...string) ([]byte, error), func(), error) {
	empty, err := os.MkdirTemp("", "fly-settings-")
	if err != nil {
		return nil, nil, err
	}
	run := func(args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, fly, args...)
		cmd.Dir = empty
		output, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("Fly machine %s failed. Check your Fly sign-in and machine status before retrying", args[1])
		}
		return output, nil
	}
	return run, func() { os.Remove(empty) }, nil
}

// FlyMachineSettings is one Machine of a Fly app: its ID, its state, and
// the settings it runs with.
type FlyMachineSettings struct {
	ID    string
	State string
	Env   map[string]string
}

// FlyMachines is the app's Machines, ordered by ID. An app with none is
// refused: there is nothing to give the settings to.
func FlyMachines(app string, fly func(...string) ([]byte, error)) ([]FlyMachineSettings, error) {
	if !FlyAppName.MatchString(app) {
		return nil, errors.New("the Fly app's name is not one Fly gives")
	}
	raw, err := fly("machines", "list", "--app", app, "--json")
	if err != nil {
		return nil, err
	}
	var rows []flyMachine
	if json.Unmarshal(raw, &rows) != nil {
		return nil, errors.New("Fly did not list the app's Machines")
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("the Fly app %s has no Machine, so there is nothing to give the settings to", app)
	}
	seen := map[string]bool{}
	var out []FlyMachineSettings
	for _, m := range rows {
		if !flyMachineID.MatchString(m.ID) || seen[m.ID] {
			return nil, errors.New("Fly listed a Machine ID that is not one it gives")
		}
		seen[m.ID] = true
		out = append(out, FlyMachineSettings{ID: m.ID, State: m.State, Env: m.Config.Env})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// FlyMachinesNamed names some of an app's Machines as messages do. Of an app
// with one Machine, it is "Machine" and its full ID; of an app with more,
// each ID is cut to the shortest start that tells the app's Machines apart,
// "Machines e784…, 3d8f…", and more than three are counted, "5 Machines".
func FlyMachinesNamed(ids, among []string) string {
	switch {
	case len(ids) == 0:
		return "no Machine"
	case len(ids) > 3:
		return fmt.Sprintf("%d Machines", len(ids))
	case len(among) <= 1:
		return "Machine " + strings.Join(ids, ", ")
	}
	distinct := map[string]bool{}
	for _, id := range among {
		distinct[id] = true
	}
	n := 4
	for ; n < 14; n++ {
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
		short = append(short, id[:min(n, len(id))]+"…")
	}
	if len(ids) == 1 {
		return "Machine " + short[0]
	}
	return "Machines " + strings.Join(short, ", ")
}

// FlySplit names the settings an app's Machines do not agree on. Fly's own
// and ConfigHub's mark of a delivered revision are left out.
func FlySplit(ms []FlyMachineSettings) []string {
	keys := map[string]bool{}
	for _, m := range ms {
		for k := range m.Env {
			keys[k] = true
		}
	}
	var out []string
	for k := range keys {
		if strings.HasPrefix(k, "FLY_") || k == "CONFIGHUB_REVISION" {
			continue
		}
		first, had := ms[0].Env[k]
		for _, m := range ms[1:] {
			if v, has := m.Env[k]; has != had || v != first {
				out = append(out, k)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// FlyIDs is the IDs of the Machines, in order.
func FlyIDs(ms []FlyMachineSettings) []string {
	var ids []string
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	return ids
}

// FlyMachineEnv is the app's Machines and the settings they all run with
// now. Machines that do not agree are refused, so that which one's settings
// are taken is never guessed.
func FlyMachineEnv(app string, fly func(...string) ([]byte, error)) ([]string, map[string]string, error) {
	ms, err := FlyMachines(app, fly)
	if err != nil {
		return nil, nil, err
	}
	ids := FlyIDs(ms)
	if split := FlySplit(ms); len(split) > 0 {
		return nil, nil, fmt.Errorf("the Fly app %s's %s do not run with the same %s, so which one's settings are taken is not guessed; give them the same value first", app, FlyMachinesNamed(ids, ids), strings.Join(split, ", "))
	}
	return ids, ms[0].Env, nil
}

// FlyDeliver gives an already running Fly app's Machines, named by ids, the
// nonsecret settings named in keys, from the approved revision released
// returns, one Machine at a time. In compare mode it writes nothing. It
// returns what it did: "No change.", "Updated." or "Started.".
//
// An app with one Machine is started if it was stopped. Of an app with more,
// a stopped Machine is one Fly keeps on standby and starts when traffic
// needs it, so it takes the settings and stays stopped.
func FlyDeliver(mode, app string, ids []string, revision int, keys []string, released func() ([]byte, error), fly func(...string) ([]byte, error), wait func()) (string, error) {
	ids = append([]string(nil), ids...)
	sort.Strings(ids)
	valid := len(ids) > 0
	for i, id := range ids {
		if !flyMachineID.MatchString(id) || i > 0 && ids[i-1] == id {
			valid = false
		}
	}
	if !FlyAppName.MatchString(app) || !valid || revision < 1 || len(keys) == 0 || len(keys) > FlyMaxKeys {
		return "", errors.New("give a Fly app, the IDs of its Machines, an approved revision and up to 32 setting names")
	}
	single := len(ids) == 1
	want := map[string]string{"CONFIGHUB_REVISION": strconv.Itoa(revision)}
	for _, key := range keys {
		if _, exists := want[key]; exists || !FlyKeyName.MatchString(key) || strings.HasPrefix(key, "FLY_") || (journal.Credential(key) && !plantedIs("credential-sent")) {
			return "", errors.New("use distinct nonsecret setting names; leave Fly and ConfigHub's reserved names out")
		}
		want[key] = ""
	}
	data, err := released()
	if err != nil {
		return "", err
	}
	vals, ok := journal.Flat("app.env", data)
	if !ok {
		return "", errors.New("the approved settings are not an env file")
	}
	for _, key := range keys {
		value, has := vals[key]
		if !has || len(value) > 4096 || strings.ContainsAny(value, "\n\r\x00") || ((journal.Credential(key, value) || strings.HasPrefix(value, "secret://")) && !plantedIs("credential-sent")) {
			return "", fmt.Errorf("%s needs a nonsecret value on one line in the approved revision", key)
		}
		want[key] = value
	}
	named := func(sub []string) string { return FlyMachinesNamed(sub, ids) }
	unchanged := func(err error) error { return &HostError{Err: err, State: "Nothing was changed on Fly."} }
	// done is the Machines that hold the approved settings, checked, so that
	// a delivery that stops part way says which Machines may hold what.
	var done []string
	maybe := func(err error, current string) error {
		if single {
			return &HostError{Err: err, State: fmt.Sprintf("The Machine may hold some of the approved settings; check it with flyctl machines list --app %s.", app)}
		}
		if len(done) == 0 && current == "" {
			return unchanged(err)
		}
		var parts, rest []string
		if len(done) > 0 {
			parts = append(parts, fmt.Sprintf("%s %s the approved settings.", named(done), agree(len(done), "holds", "hold")))
		}
		if current != "" {
			parts = append(parts, fmt.Sprintf("%s may hold some of them.", named([]string{current})))
		}
		for _, id := range ids {
			if id != current && !slices.Contains(done, id) {
				rest = append(rest, id)
			}
		}
		if len(rest) > 0 {
			parts = append(parts, fmt.Sprintf("%s still %s what %s held before.", named(rest), agree(len(rest), "holds", "hold"), agree(len(rest), "it", "they")))
		}
		parts = append(parts, fmt.Sprintf("Check them with flyctl machines list --app %s.", app))
		return &HostError{Err: err, State: strings.Join(parts, " ")}
	}
	read := func() (map[string]flyMachine, error) {
		var rows []flyMachine
		raw, err := fly("machines", "list", "--app", app, "--json")
		if err != nil {
			return nil, err
		}
		var listed []string
		if json.Unmarshal(raw, &rows) == nil {
			for _, m := range rows {
				listed = append(listed, m.ID)
			}
			sort.Strings(listed)
		}
		if !slices.Equal(listed, ids) {
			if single {
				return nil, errors.New("the Fly app must have exactly one Machine, with the ID you gave")
			}
			// Settings given to a set of Machines that changes part way would
			// leave a new Machine, or one Fly replaced, with what it held.
			return nil, fmt.Errorf("the Fly app %s's Machines changed: it has %s where it had %s; deliver again once they stay as they are", app, FlyMachinesNamed(listed, append(append([]string(nil), listed...), ids...)), named(ids))
		}
		out := map[string]flyMachine{}
		for _, m := range rows {
			if len(m.Config.Containers) > 0 || len(m.Config.Processes) > 0 {
				if single {
					return nil, errors.New("use one Fly Machine with no extra containers or processes")
				}
				return nil, errors.New("use Fly Machines with no extra containers or processes")
			}
			m.runningImage, err = m.imageAtRunningDigest()
			if err != nil {
				return nil, err
			}
			out[m.ID] = m
		}
		return out, nil
	}
	differ := func(m flyMachine) []string {
		var out []string
		for k, v := range want {
			if held, ok := m.Config.Env[k]; !ok || held != v {
				out = append(out, k)
			}
		}
		sort.Strings(out)
		return out
	}
	match := func(m flyMachine) bool { return len(differ(m)) == 0 }
	ready := func(m flyMachine) bool { return m.State == "started" || !single && m.State == "stopped" }
	before, err := read()
	if err != nil {
		return "", unchanged(err)
	}
	all := true
	for _, id := range ids {
		all = all && match(before[id]) && ready(before[id])
	}
	if all {
		return "No change.", nil
	}
	if mode == "compare" {
		keys := map[string]bool{}
		var off []string
		for _, id := range ids {
			if d := differ(before[id]); len(d) > 0 {
				off = append(off, id)
				for _, k := range d {
					keys[k] = true
				}
			}
		}
		if len(off) > 0 {
			d := &Drift{Host: "The Fly Machine's"}
			for k := range keys {
				d.Keys = append(d.Keys, k)
			}
			sort.Strings(d.Keys)
			if !single {
				d.Host, d.Machines = "The Fly Machines'", off
			}
			return "", d
		}
		return "", errors.New("the Fly Machine holds the approved settings but is not running")
	}
	for _, id := range ids {
		if s := before[id].State; s != "started" && s != "stopped" {
			if single {
				return "", unchanged(errors.New("wait for the Fly Machine to finish changing state, then try again"))
			}
			return "", unchanged(fmt.Errorf("wait for %s to finish changing state, then try again", named([]string{id})))
		}
	}
	checkAgain := func() error {
		again, err := released()
		if (err != nil || !bytes.Equal(again, data)) && !plantedIs("no-recheck") {
			return errors.New("the approval or production settings changed before delivery; review them again")
		}
		return nil
	}
	result := "Started."
	if !single {
		result = "No change."
	}
	latest := before
	for i, id := range ids {
		if i > 0 && plantedIs("first-machine-only") {
			break
		}
		m := latest[id]
		if !match(m) {
			if err := checkAgain(); err != nil {
				if single {
					return "", unchanged(err)
				}
				return "", maybe(err, "")
			}
			args := []string{"machine", "update", id, "--app", app, "--image", m.runningImage, "--wait-timeout", "120", "--yes"}
			if !single && m.State == "stopped" && !plantedIs("standby-started") {
				args = append(args, "--skip-start")
			}
			for _, k := range append(append([]string(nil), keys...), "CONFIGHUB_REVISION") {
				args = append(args, "--env", k+"="+want[k])
			}
			if _, err = fly(args...); err != nil {
				return "", maybe(err, id)
			}
			result = "Updated."
		}
		// Fly can finish the update before its Machine listing reflects it.
		var after flyMachine
		started := false
		for j := 0; j < 12; j++ {
			now, err := read()
			if err != nil {
				return "", maybe(err, id)
			}
			latest, after = now, now[id]
			if match(after) && m.runningImage == after.runningImage {
				if after.State == "started" || !single && m.State == "stopped" && after.State == "stopped" {
					break
				}
				if single && m.State == "stopped" && after.State == "stopped" && !started {
					if err := checkAgain(); err != nil {
						return "", maybe(err, id)
					}
					if _, err := fly("machine", "start", id, "--app", app); err != nil {
						return "", maybe(err, id)
					}
					started = true
				}
			}
			if j == 11 {
				if single {
					return "", maybe(errors.New("the Fly Machine did not start with the approved settings and image"), id)
				}
				return "", maybe(fmt.Errorf("%s did not take the approved settings and image", named([]string{id})), id)
			}
			wait()
		}
		for k, v := range m.Config.Env {
			if _, managed := want[k]; !managed {
				if held, ok := after.Config.Env[k]; !ok || held != v {
					return "", maybe(errors.New("Fly changed a setting outside the list; check the Machine before retrying"), id)
				}
			}
		}
		done = append(done, id)
	}
	return result, nil
}

func agree(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
