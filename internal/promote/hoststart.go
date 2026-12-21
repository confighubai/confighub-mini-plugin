package promote

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// HostStart is what an app already running on Vercel, Fly, Heroku or
// Unikraft Cloud starts
// from, read from the host the folder is linked to: production's settings
// that can be read back and sent again, and staging's where the host keeps
// its own. Nothing else is read, and nothing on the host is changed.
type HostStart struct {
	// Host is Vercel, Fly, Heroku or Unikraft; Where names the project, app
	// or service as the person knows it: "Vercel project shop", "Fly app
	// cart-fly", "Heroku app shop", "Unikraft service shop".
	Host, Where string
	// App is the Heroku app production runs as, and StagingApp the one
	// staging does, from the pipeline they are in.
	App, StagingApp string
	// Service and Metro are the Unikraft Cloud service production runs as,
	// Instances is how many instances it runs, and Kraftfile is the file
	// production started from when its instances run with no environment of
	// their own.
	Service, Metro, Kraftfile string
	Instances                 int
	Production                map[string]string
	// Staging is the host's own settings for staging, Vercel's Preview ones
	// or the Heroku staging app's; nil when it has none, and staging starts
	// as production does. StagingWhere names where they were read.
	Staging      map[string]string
	StagingWhere string
	// Hidden is production's settings the host will not show, by name:
	// Vercel's sensitive variables, which is how Vercel keeps a variable
	// unless told otherwise. They stay as they are until a value is set for
	// them through ConfigHub. A credential's name is never among them.
	Hidden []string
	// Left is how many of production's settings stay on the host as they
	// are, and are not named: credentials, and those shared with another
	// environment, tied to a branch, or that a delivery could not send.
	Left int
}

// LinkMismatch is a folder whose link names a project or app the host does
// not describe the same way. Nothing is connected.
type LinkMismatch struct{ Why string }

func (e LinkMismatch) Error() string { return e.Why }

// hostStart is the host's settings the next adopt starts from, in place of
// the folder's files. Only the package's program sets it, for one adopt.
var hostStart *HostStart

// StartFromHost makes the next adopt start from h rather than from the
// folder's files, and returns the function that undoes it.
func StartFromHost(h *HostStart) func() {
	was := hostStart
	hostStart = h
	return func() { hostStart = was }
}

// HostStarting is the host's settings the next adopt starts from, or nil.
func HostStarting() *HostStart { return hostStart }

// files is the host's settings as adopt reads a folder's: production's as
// the shared settings, which staging and production start from, and the
// host's staging settings as staging's own.
func (h *HostStart) files() appFiles {
	out := appFiles{format: "env", own: map[string]ownFile{}}
	from := h.Where + "'s production settings"
	if h.Kraftfile != "" {
		from = "the " + h.Kraftfile + "'s env:, which " + h.Where + " runs with"
	}
	for _, k := range sortedKeys(h.Production) {
		out.base = append(out.base, setting{Key: k, Value: h.Production[k], From: from})
	}
	if h.Staging != nil {
		where := h.Where + "'s Preview settings"
		if h.StagingWhere != "" {
			where = h.StagingWhere + "'s settings"
		}
		out.own["staging"] = ownFile{File: where, Values: h.Staging}
	}
	return out
}

// ReadHostStart reads, without changing anything there, the settings of the
// host the folder is linked to: nil when it is linked to none.
func ReadHostStart(dir string) (*HostStart, error) { return ReadHostStartNamed(dir, "") }

// ReadHostStartNamed is ReadHostStart for a folder whose Heroku app the
// person named, heroku: that app is read, whatever the folder is linked to.
func ReadHostStartNamed(dir, heroku string) (*HostStart, error) {
	return ReadHostStartFor(dir, heroku, "")
}

// ReadHostStartFor is ReadHostStart for a folder whose Heroku app, or
// Unikraft Cloud service, the person named: that one is read, whatever the
// folder is linked to.
func ReadHostStartFor(dir, heroku, unikraft string) (*HostStart, error) {
	if heroku != "" && unikraft != "" {
		return nil, LinkMismatch{"nothing was connected: name one host, a Heroku app or a Unikraft service, not both"}
	}
	if unikraft != "" {
		return unikraftStart(dir, unikraft)
	}
	if heroku != "" {
		return herokuStart(dir, heroku)
	}
	host, err := linkedHost(dir)
	if err != nil {
		return nil, LinkMismatch{fmt.Sprintf("nothing was connected: %s is linked to %s, and which one production runs on is not guessed", dir, hostList(linkedHosts(dir)))}
	}
	switch host {
	case "Vercel":
		return vercelStart(dir)
	case "Fly":
		return flyStart(dir)
	case "Heroku":
		return herokuStart(dir, "")
	}
	return nil, nil
}

// keepable leaves out a setting that is a credential, or names where one is
// kept: it stays on the host, and is counted, never read into the hub.
func keepable(k, v string) bool {
	if delivery.Planted("host-credential-kept") {
		return true
	}
	return !journal.Credential(k, v) && !secretSetting(k, v) && !strings.HasPrefix(v, "secret://")
}

func vercelStart(dir string) (*HostStart, error) {
	link, err := delivery.ReadVercelLink(dir)
	if err != nil {
		return nil, fmt.Errorf("nothing was connected: the folder's Vercel link, .vercel/project.json, could not be read; run vercel link in it first")
	}
	if _, err := exec.LookPath(vercelBin()); err != nil {
		return nil, errors.New("nothing was connected: the vercel command is not installed here, and production's settings are read from Vercel with it. Install it, sign in with vercel login, and type this again")
	}
	v := delivery.Vercel{Dir: os.TempDir(), Scope: link.OrgID, Bin: vercelBin(), ReadOnly: true}
	remote, err := v.Inspect(link.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("nothing was connected: Vercel did not describe the project the folder is linked to (%v). Check that the vercel command is signed in to the project's team with vercel whoami", err)
	}
	if (remote.ID != link.ProjectID || remote.Owner.Slug == "") && !delivery.Planted("host-link-unchecked") {
		return nil, LinkMismatch{"nothing was connected: Vercel describes another project than the one the folder's .vercel/project.json names. Link the folder again with vercel link, then type this again"}
	}
	name := remote.Name
	if name == "" {
		name = link.ProjectID
	}
	v.Scope = remote.Owner.Slug
	h := &HostStart{Host: "Vercel", Where: "Vercel project " + name}
	production, hidden, left, err := v.Readable(link.ProjectID, "production")
	if err != nil {
		return nil, fmt.Errorf("nothing was connected: production's settings could not be read from %s: %v", h.Where, err)
	}
	h.Left = left
	h.Production = keep(production, &h.Left)
	for _, k := range hidden {
		if !keepable(k, "") {
			h.Left++
		} else {
			h.Hidden = append(h.Hidden, k)
		}
	}
	preview, _, _, err := v.Readable(link.ProjectID, "preview")
	if err != nil {
		return nil, fmt.Errorf("nothing was connected: the Preview settings could not be read from %s: %v", h.Where, err)
	}
	var unused int
	if preview = keep(preview, &unused); len(preview) > 0 {
		h.Staging = preview
	}
	return h, nil
}

// keep is the settings that may go into the hub, counting the others in left.
func keep(values map[string]string, left *int) map[string]string {
	out := map[string]string{}
	for k, v := range values {
		if keepable(k, v) {
			out[k] = v
		} else {
			*left++
		}
	}
	return out
}

// flyReads are the flyctl commands that read an app and write nothing to Fly.
func flyReads(fly func(...string) ([]byte, error)) func(...string) ([]byte, error) {
	return func(args ...string) ([]byte, error) {
		if len(args) < 2 || !(args[0] == "machines" && args[1] == "list" || args[0] == "secrets" && args[1] == "list") {
			if !delivery.Planted("read-only-off") {
				return nil, fmt.Errorf("flyctl %s was not run: this step only reads Fly", strings.Join(args[:min(2, len(args))], " "))
			}
		}
		return fly(args...)
	}
}

func flyStart(dir string) (*HostStart, error) {
	m := flyTomlApp.FindSubmatch(readSmall(filepath.Join(dir, "fly.toml")))
	if m == nil || !delivery.FlyAppName.MatchString(string(m[1])) {
		return nil, LinkMismatch{"nothing was connected: the folder's fly.toml names no Fly app as app = \"NAME\""}
	}
	app := string(m[1])
	bin := flyBin()
	if _, err := exec.LookPath(bin); err != nil {
		return nil, errors.New("nothing was connected: flyctl is not installed here, and production's settings are read from Fly with it. Install it, sign in with flyctl auth login, and type this again")
	}
	run, cleanup, err := delivery.FlyRunner(bin)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	fly := flyReads(run)
	h := &HostStart{Host: "Fly", Where: "Fly app " + app}
	// Of an app with several Machines, each runs with the same settings, or
	// none is taken.
	ids, env, err := delivery.FlyMachineEnv(app, fly)
	if err != nil {
		return nil, fmt.Errorf("nothing was connected: production's settings could not be read from %s: %v", h.Where, err)
	}
	h.Production = map[string]string{}
	for k, v := range env {
		switch {
		case k == "CONFIGHUB_REVISION":
			// ConfigHub's own mark of what it delivered, not a setting.
		case !delivery.FlyKeyName.MatchString(k) || strings.HasPrefix(k, "FLY_") || len(v) > 4096 || strings.ContainsAny(v, "\n\r\x00") || !keepable(k, v):
			h.Left++
		default:
			h.Production[k] = v
		}
	}
	// Fly's secrets are never read; only how many there are, to say they
	// stay on Fly. A list that cannot be read leaves them uncounted.
	if raw, err := fly("secrets", "list", "--app", app, "--json"); err == nil {
		var secrets []json.RawMessage
		if json.Unmarshal(raw, &secrets) == nil {
			h.Left += len(secrets)
		}
	}
	if len(h.Production) == 0 {
		return nil, fmt.Errorf("nothing was connected: %s's %s with no readable setting yet. Add a non-secret setting under [env] in fly.toml or in .env (for example APP_SUPPORT_HOURS = \"Weekdays\"), deploy, and run /confighub:staging again", h.Where, machinesRun(len(ids)))
	}
	if len(h.Production) > delivery.FlyMaxKeys {
		return nil, fmt.Errorf("nothing was connected: %s's %s with %d settings, and one delivery sends up to %d to a Fly Machine", h.Where, machinesRun(len(ids)), len(h.Production), delivery.FlyMaxKeys)
	}
	return h, nil
}

// machinesRun is "Machine runs", or "2 Machines run".
func machinesRun(n int) string {
	if n == 1 {
		return "Machine runs"
	}
	return fmt.Sprintf("%d Machines run", n)
}

// FilesDiffer names the settings the host holds for production with another
// value than the folder's files give production, without their values.
func FilesDiffer(dir string, h *HostStart) []string {
	files := readAppFiles(dir)
	production := map[string]string{}
	for _, s := range files.base {
		if !s.NoValue {
			production[s.Key] = s.Value
		}
	}
	if f, ok := files.own["live"]; ok {
		for k, v := range f.Values {
			production[k] = v
		}
	}
	var out []string
	for k, v := range h.Production {
		if fv, ok := production[k]; ok && fv != v {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
