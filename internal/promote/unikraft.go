package promote

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// unikraftBin is the unikraft command, Unikraft Cloud's own, as a variable so
// that a test can stand in for it. Unikraft's older kraft cloud commands are
// not used: their maker keeps them for fixes only and points to unikraft.
var unikraftBin = func() string { return "unikraft" }

// Kraftfiles are the names the Unikraft tools read a Kraftfile by.
var Kraftfiles = []string{"Kraftfile", "kraft.yaml", "kraft.yml"}

// KraftfileIn is the folder's Kraftfile, or "" when it has none.
func KraftfileIn(dir string) string {
	for _, f := range Kraftfiles {
		if info, err := os.Lstat(filepath.Join(dir, f)); err == nil && info.Mode().IsRegular() {
			return f
		}
	}
	return ""
}

// UnikraftNamed reads a service as the person names it, NAME or METRO/NAME.
func UnikraftNamed(named string) (service, metro string, err error) {
	service = named
	if m, s, ok := strings.Cut(named, "/"); ok {
		metro, service = m, s
	}
	if !delivery.UnikraftServiceName.MatchString(service) || (metro != "" && !delivery.UnikraftMetro.MatchString(metro)) {
		return "", "", LinkMismatch{fmt.Sprintf("nothing was connected: %q is not a Unikraft Cloud service as SERVICE or METRO/SERVICE", named)}
	}
	return service, metro, nil
}

// kraftfileEnv is the env: of the folder's Kraftfile, as a list of KEY=VALUE
// or as a map; unikraft build puts it in the image, so an instance started
// with no environment of its own runs with it.
func kraftfileEnv(dir string) (map[string]string, string, error) {
	name := KraftfileIn(dir)
	if name == "" {
		return nil, "", nil
	}
	b := readSmall(filepath.Join(dir, name))
	if b == nil {
		return nil, name, fmt.Errorf("%s could not be read", name)
	}
	var doc struct {
		Env yaml.Node `yaml:"env"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, name, fmt.Errorf("%s is not YAML the Unikraft tools read", name)
	}
	out := map[string]string{}
	switch doc.Env.Kind {
	case 0:
	case yaml.MappingNode:
		for i := 0; i+1 < len(doc.Env.Content); i += 2 {
			out[doc.Env.Content[i].Value] = doc.Env.Content[i+1].Value
		}
	case yaml.SequenceNode:
		for _, item := range doc.Env.Content {
			k, v, ok := strings.Cut(item.Value, "=")
			if !ok {
				// A name alone takes its value from where kraft runs, which
				// is not the service's.
				continue
			}
			out[k] = v
		}
	default:
		return nil, name, fmt.Errorf("%s's env: is neither a list nor a map", name)
	}
	return out, name, nil
}

// unikraftStart reads, and only reads, the service the person named: the
// unikraft command must describe it by that name, with one or more running
// (or standby, when several) instances that agree on their settings.
// Production starts from the environment those instances were started with;
// when they were started with none, from the folder's Kraftfile's env:,
// which the image carries.
func unikraftStart(dir, named string) (*HostStart, error) {
	service, metro, err := UnikraftNamed(named)
	if err != nil {
		return nil, err
	}
	u := delivery.Unikraft{Bin: unikraftBin(), ReadOnly: true}
	if _, err := exec.LookPath(u.Bin); err != nil {
		return nil, errors.New("nothing was connected: the unikraft command is not installed here, and the service's settings are read from Unikraft Cloud with it. Install it, sign in with unikraft login, and type this again")
	}
	s, err := u.Service(service, metro)
	if err != nil {
		return nil, LinkMismatch{fmt.Sprintf("nothing was connected: Unikraft did not confirm the service %s (%v). Check its name with unikraft services list, then type this again", named, err)}
	}
	h := &HostStart{Host: "Unikraft", Where: "Unikraft service " + s.Name, Service: s.Name, Metro: s.Metro}
	ins, err := u.Instances(s)
	if err != nil {
		return nil, fmt.Errorf("nothing was connected: %v", err)
	}
	h.Instances = len(ins)
	if len(ins) > 1 && !delivery.Planted("split-instances-ignored") {
		if split := delivery.UnikraftSplit(ins); len(split) > 0 {
			ids := delivery.UnikraftIDs(ins)
			return nil, fmt.Errorf("nothing was connected: %s's %s do not run with the same %s, so which one's settings are taken is not guessed; give them the same value first", h.Where, delivery.UnikraftInstancesNamed(ids, ids), strings.Join(split, ", "))
		}
	}
	env := ins[0].Runtime.Env
	if len(env) == 0 || len(env) == 1 && env[delivery.UnikraftRevision] != "" {
		values, file, err := kraftfileEnv(dir)
		if err != nil {
			if len(ins) > 1 {
				return nil, fmt.Errorf("nothing was connected: %s's %d instances run with no environment of their own, and %v", h.Where, len(ins), err)
			}
			return nil, fmt.Errorf("nothing was connected: %s runs with no environment of its own, and %v", h.Where, err)
		}
		env, h.Kraftfile = values, file
	}
	h.Production = map[string]string{}
	for k, v := range env {
		switch {
		case k == delivery.UnikraftRevision:
			// ConfigHub's own mark of what it delivered, not a setting.
		case !delivery.UnikraftEnvName.MatchString(k) || len(v) > delivery.UnikraftMaxValue || strings.ContainsAny(v, "\n\r\x00") || !keepable(k, v):
			h.Left++
		default:
			h.Production[k] = v
		}
	}
	if len(h.Production) == 0 {
		if h.Left > 0 {
			return nil, fmt.Errorf("nothing was connected: %s holds only %s that stay on Unikraft, so there is nothing to start production from", h.Where, words.Count(h.Left, "credential"))
		}
		if len(ins) > 1 {
			return nil, fmt.Errorf("nothing was connected: %s's %d instances run with no setting, and the folder has no Kraftfile with an env:, so there is nothing to start production from", h.Where, len(ins))
		}
		return nil, fmt.Errorf("nothing was connected: %s's instance runs with no setting, and the folder has no Kraftfile with an env:, so there is nothing to start production from", h.Where)
	}
	return h, nil
}

// nameUnikraft keeps the service the person named with --unikraft as the one
// production goes to. Naming it is the person's: an agent's session cannot.
func nameUnikraft(r *deliveryRecord, app string, o deliverOptions) error {
	if o.session != "" && !delivery.Planted("agent-yes") {
		return declined{fmt.Sprintf("naming the Unikraft service %s's production runs as is your step, in your own terminal; this runs in %s, so nothing was sent", app, o.session), app}
	}
	service, metro, err := UnikraftNamed(o.unikraft)
	if err != nil {
		return fmt.Errorf("%s. Nothing was sent", strings.TrimPrefix(err.Error(), "nothing was connected: "))
	}
	if _, err := exec.LookPath(unikraftBin()); err != nil {
		return &delivery.HostError{Err: errors.New("the unikraft command is not installed here; install it and sign in with unikraft login"), State: "Nothing was changed on Unikraft."}
	}
	s, err := (delivery.Unikraft{Bin: unikraftBin(), ReadOnly: true}).Service(service, metro)
	if err != nil {
		return fmt.Errorf("Unikraft did not confirm the service %s (%v). Nothing was sent", o.unikraft, err)
	}
	if r.Unikraft == nil || r.Unikraft.Service != s.Name || r.Unikraft.Metro != s.Metro {
		r.Vercel, r.Fly, r.Heroku, r.Answer = nil, nil, nil, ""
		r.Unikraft = &unikraftTarget{Service: s.Name, Metro: s.Metro}
		if err := writeDeliveryRecord(*r); err != nil {
			return fmt.Errorf("the Unikraft service could not be kept: %v. Nothing was sent", err)
		}
	}
	return nil
}

// RememberUnikraftService keeps the service the person named when the app's
// folder was connected, so that approving a production change sends it
// there once the person says yes. It is not that yes.
func RememberUnikraftService(cub, app, dir, service, metro string) error {
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	r := readDeliveryRecord(hubKey(c), app)
	r.Dir = abs
	if r.Unikraft == nil || r.Unikraft.Service != service || r.Unikraft.Metro != metro {
		r.Vercel, r.Fly, r.Heroku, r.Answer = nil, nil, nil, ""
		r.Unikraft = &unikraftTarget{Service: service, Metro: metro}
	}
	return writeDeliveryRecord(r)
}

// readUnikraft is what the service's instances run with now. Unikraft is
// only read.
func readUnikraft(t *unikraftTarget) (hostNow, error) {
	unchanged := func(err error) error { return &delivery.HostError{Err: err, State: "Nothing was changed on Unikraft."} }
	if _, err := exec.LookPath(unikraftBin()); err != nil {
		return hostNow{}, unchanged(errors.New("the unikraft command is not installed here; install it and sign in with unikraft login"))
	}
	u := delivery.Unikraft{Bin: unikraftBin(), ReadOnly: true}
	s, err := u.Service(t.Service, t.Metro)
	if err != nil {
		return hostNow{}, unchanged(err)
	}
	ins, err := u.Instances(s)
	if err != nil {
		return hostNow{}, unchanged(err)
	}
	names := map[string]bool{}
	for _, in := range ins {
		for k := range in.Runtime.Env {
			names[k] = true
		}
	}
	return hostNow{names: names, values: ins[0].Runtime.Env, machine: ins[0].UUID, unikraftInstances: ins}, nil
}

func deliverUnikraft(r *deliveryRecord, app string, a approvedProduction, sel selection, now hostNow, released func() ([]byte, error), o deliverOptions) error {
	_ = writeDeliveryRecord(*r)
	ids := delivery.UnikraftIDs(now.unikraftInstances)
	many := len(ids) > 1
	named := func(sub []string) string { return delivery.UnikraftInstancesNamed(sub, ids) }
	who := named(ids)
	values, _ := journal.Flat("app.env", a.data)
	var changed, off []string
	for _, k := range sel.send {
		for _, in := range now.unikraftInstances {
			if v, ok := in.Runtime.Env[k]; !ok || v != values[k] {
				changed = append(changed, k)
				break
			}
		}
	}
	for _, in := range now.unikraftInstances {
		for _, k := range sel.send {
			if v, ok := in.Runtime.Env[k]; !ok || v != values[k] {
				off = append(off, in.UUID)
				break
			}
		}
	}
	sort.Strings(changed)
	differs := func(keys, on []string) string {
		said := strings.Join(keys, ", ") + " " + words.Agree(len(keys), "differs", "differ")
		if many {
			return "on " + named(on) + ", " + said
		}
		return said
	}
	if a.unapproved {
		// Before any approval, only the settings are compared, as they
		// were read; nothing is ever sent from production as it started.
		if len(changed) > 0 {
			if many {
				return fmt.Errorf("%s's %s do not hold what production has (revision %d): %s. Nothing was written", capital(r.where()), who, a.revision, differs(changed, off))
			}
			return fmt.Errorf("%s does not hold what production has (revision %d): %s. Nothing was written", r.where(), a.revision, differs(changed, off))
		}
		if many {
			fmt.Printf("%s's %s hold %s (revision %d).\n", capital(r.where()), who, a.holdsWhat(len(sel.send)), a.revision)
		} else {
			fmt.Printf("%s holds %s (revision %d).\n", capital(r.where()), a.holdsWhat(len(sel.send)), a.revision)
		}
		fmt.Print(leftLines(app, "Unikraft", sel))
		return nil
	}
	mode := "apply"
	if o.compare {
		mode = "compare"
	}
	receipt, err := delivery.UnikraftDeliver(mode, delivery.Unikraft{Bin: unikraftBin()}, r.Unikraft.Service, r.Unikraft.Metro, a.revision, sel.send, false, released, unikraftWait)
	var drift *delivery.Drift
	switch {
	case errors.As(err, &drift):
		if many {
			return fmt.Errorf("%s's %s do not hold what was approved for production (revision %d): %s. Nothing was written. To send what was approved: %s mini deliver %s", capital(r.where()), who, a.revision, differs(drift.Keys, drift.Machines), personCub(), app)
		}
		return fmt.Errorf("%s does not hold what was approved for production (revision %d): %s. Nothing was written. To send what was approved: %s mini deliver %s", r.where(), a.revision, differs(drift.Keys, drift.Machines), personCub(), app)
	case err != nil:
		return err
	}
	if o.compare {
		if many {
			fmt.Printf("%s's %s hold %s (revision %d).\n", capital(r.where()), who, settingsWord(len(sel.send)), a.revision)
		} else {
			fmt.Printf("%s holds %s (revision %d).\n", capital(r.where()), settingsWord(len(sel.send)), a.revision)
		}
		fmt.Print(leftLines(app, "Unikraft", sel))
		return nil
	}
	runs := receipt.Instance
	if len(receipt.Instances) > 0 {
		runs = strings.Join(receipt.Instances, ",")
	}
	r.Last = &lastDelivery{Target: r.target(), Revision: a.revision, SHA256: cubclient.SHA(a.data), Runs: runs}
	_ = writeDeliveryRecord(*r)
	unchanged := (!many && receipt.Instance == now.machine) || (many && slices.Equal(receipt.Instances, ids))
	if unchanged {
		if many {
			fmt.Printf("Already live on %s: its %s hold %s (revision %d). Nothing was written, and no instance was started.\n", r.where(), who, settingsWord(len(sel.send)), a.revision)
		} else {
			fmt.Printf("Already live on %s: its instance holds %s (revision %d). Nothing was written, and no instance was started.\n", r.where(), settingsWord(len(sel.send)), a.revision)
		}
	} else {
		which := strings.Join(receipt.Changed, ", ") + " changed"
		if len(receipt.Changed) == 0 {
			which = "none of them changed"
		}
		if many {
			fmt.Printf("Live on %s: %s, and %s now run %s, from the same image; Unikraft rolled the service over to them.\n", r.where(), which, delivery.UnikraftInstancesNamed(receipt.Instances, receipt.Instances), settingsWord(len(sel.send)))
		} else {
			fmt.Printf("Live on %s: %s, and instance %s now runs %s, from the same image; Unikraft rolled the service over to it.\n", r.where(), which, receipt.Instance, settingsWord(len(sel.send)))
		}
	}
	if len(receipt.Carried) > 0 {
		n := len(receipt.Carried)
		if many {
			fmt.Printf("Handed to the new instances as %s, from the ones they replaced: %s. ConfigHub did not keep or show %s.\n", words.Agree(n, "it was", "they were"), strings.Join(receipt.Carried, ", "), words.Agree(n, "it", "them"))
		} else {
			fmt.Printf("Handed to the new instance as %s, from the one it replaced: %s. ConfigHub did not keep or show %s.\n", words.Agree(n, "it was", "they were"), strings.Join(receipt.Carried, ", "), words.Agree(n, "it", "them"))
		}
	}
	fmt.Print(leftLines(app, "Unikraft", sel))
	return nil
}

// unikraftWait is the pause between reading the service again, as a
// variable so that a test need not wait.
var unikraftWait = func() { flyWait() }
