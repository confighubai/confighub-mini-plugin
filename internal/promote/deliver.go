package promote

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// Deliver is cub mini deliver APP: production's approved settings, sent to
// the host the app's folder is linked to, Vercel, Fly or Heroku, or the
// Fly app, Vercel project or Unikraft Cloud service the person named, by
// the same checks
// the delivery programs run. It reads the hub as whoever cub is signed in
// as, and finds the rest itself: the app's folder, the host and project, and
// the change that brought production its approved revision. It sends only
// that revision: nothing that waits, and no credential. The first delivery
// to a host is the person's yes, asked once at a terminal and kept; an
// agent's session cannot give it. --compare writes nothing and says whether
// the host holds what was approved.
func Deliver(cub string, args []string, session string) error {
	flags := words.NewFlags("deliver")
	compare := flags.Bool("compare", false, "write nothing; say whether the host holds what was approved, naming each setting that differs")
	cardFlag := flags.Bool("card", false, "with --compare, print the 1:1 live check as a compact ASCII card")
	dir := flags.String("dir", "", "the app's folder, for an app adopted before cub mini kept it; once is enough")
	yes := flags.Bool("yes", false, "the first delivery to this host without being asked, for a script with no terminal; never from an agent's session")
	heroku := flags.String("heroku", "", "the Heroku app production runs as, for a folder with no Git remote to it; once is enough, and never from an agent's session")
	staging := flags.Bool("staging", false, "send staging's settings to the staging app of the app's Heroku pipeline, never to production; the first time is your yes, and from then on your agent may send it")
	unikraft := flags.String("unikraft", "", "the Unikraft Cloud service production runs as, SERVICE or METRO/SERVICE; once is enough, and never from an agent's session")
	fly := flags.String("fly", "", "the Fly app production runs as from now on, moving it from Heroku or another host; asks your yes again, and never from an agent's session. With --compare, only says what the move sends and leaves")
	vercel := flags.String("vercel", "", "the Vercel project production runs as from now on, by name or ID, moving it from Heroku or another host; the app's folder must be linked to it with vercel link. Asks your yes again, and never from an agent's session. With --compare, only says what the move sends and leaves")
	names, err := parseAround(flags, args)
	if err != nil {
		return err
	}
	if len(names) != 1 || !appName.MatchString(names[0]) {
		return fmt.Errorf("say which app: cub mini deliver APP [--compare] [--staging]")
	}
	if *cardFlag && !*compare {
		return fmt.Errorf("--card requires --compare")
	}
	if *staging && *heroku != "" {
		return fmt.Errorf("--heroku names the app production runs as; name it without --staging, then send staging with cub mini deliver %s --staging. Nothing was sent", names[0])
	}
	hosts := 0
	for _, h := range []string{*heroku, *unikraft, *fly, *vercel} {
		if h != "" {
			hosts++
		}
	}
	if hosts > 1 {
		return fmt.Errorf("name one host: --heroku APP, --fly APP, --vercel PROJECT or --unikraft SERVICE. Nothing was sent")
	}
	if *staging && *fly != "" {
		return fmt.Errorf("--fly names the Fly app production runs as, and staging does not go there; name it without --staging. Nothing was sent")
	}
	if *staging && *vercel != "" {
		return fmt.Errorf("--vercel names the Vercel project production runs as, and staging does not go there; name it without --staging. Nothing was sent")
	}
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	if *staging {
		if *unikraft != "" {
			return fmt.Errorf("--staging sends to a Heroku pipeline's staging app; --unikraft names production's service. Nothing was sent")
		}
		return deliverStaging(c, names[0], deliverOptions{compare: *compare, card: *cardFlag, dir: *dir, yes: *yes, session: session, staging: true})
	}
	_, err = deliverApp(c, names[0], deliverOptions{compare: *compare, card: *cardFlag, dir: *dir, yes: *yes, session: session, heroku: *heroku, unikraft: *unikraft, fly: *fly, vercel: *vercel})
	return err
}

type deliverOptions struct {
	compare, card, yes bool
	dir, session string
	// heroku is the Heroku app the person names, for a folder with no Git
	// remote to it.
	heroku string
	// unikraft is the Unikraft Cloud service the person names.
	unikraft string
	// fly is the Fly app the person moves production to.
	fly string
	// vercel is the Vercel project, by name or ID, the person moves
	// production to.
	vercel string
	// approved is set when cub mini approve carries on to delivery.
	approved bool
	// staging sends staging to the Heroku pipeline's staging app; carried
	// is set when cub mini set carries a staging change on, which never
	// asks the person anything.
	staging, carried bool
}

// deliveryRecord is what cub mini keeps on the person's machine of one app's
// delivery: its folder, and, once a person said yes, the host and the
// project or app there that production's approved settings go to. It is
// read again on each delivery, so that nothing in the folder, which an
// agent can change, redirects a delivery after the yes.
type deliveryRecord struct {
	App    string        `json:"app"`
	Hub    string        `json:"hub"`
	Dir    string        `json:"dir"`
	Answer string        `json:"answer,omitempty"`
	At     string        `json:"answeredAt,omitempty"`
	By     string        `json:"answeredBy,omitempty"`
	Vercel *vercelTarget `json:"vercel,omitempty"`
	Fly    *flyTarget    `json:"fly,omitempty"`
	Heroku *herokuTarget `json:"heroku,omitempty"`
	// Unikraft is always named by the person: nothing in a folder names a
	// Unikraft Cloud service.
	Unikraft *unikraftTarget `json:"unikraft,omitempty"`
	Last     *lastDelivery   `json:"last,omitempty"`
	// home is the cub configuration the record was read from, and is
	// written back to.
	home string
	// flyMachines is the Fly app's Machines as last read, for the question
	// that asks the person's yes.
	flyMachines []string
	// unikraftInstances is the Unikraft service's instances as last read,
	// for the question that asks the person's yes.
	unikraftInstances []string
}

// unikraftTarget is the Unikraft Cloud service production runs as, and its
// metro.
type unikraftTarget struct {
	Service string `json:"service"`
	Metro   string `json:"metro"`
}

// vercelTarget is the Vercel project production runs as. Named is a
// project the person named with --vercel, which the folder must still be
// linked to, since Vercel deploys the folder's code; the folder's links to
// other hosts are not read. When the person moved production there from
// Heroku, the record keeps its herokuTarget too, as for Fly.
type vercelTarget struct {
	ProjectID string `json:"projectId"`
	OrgID     string `json:"orgId"`
	Project   string `json:"project,omitempty"`
	Scope     string `json:"scope,omitempty"`
	Named     bool   `json:"named,omitempty"`
}

// flyTarget is the Fly app production runs as. Named is an app the person
// named with --fly, kept whatever the folder links to. When the person
// moved production there from Heroku, the record keeps its herokuTarget
// too, for staging, which stays on Heroku, and to say what stays there.
type flyTarget struct {
	App   string `json:"app"`
	Named bool   `json:"named,omitempty"`
}

// herokuTarget is the Heroku app production runs as, and the one staging
// does when they are in a pipeline. Named is an app the person named, for a
// folder with no Git remote to it. StagingAnswer is the person's yes or no
// to sending staging to that staging app, and is dropped when the staging
// app changes.
type herokuTarget struct {
	App           string `json:"app"`
	Staging       string `json:"staging,omitempty"`
	Named         bool   `json:"named,omitempty"`
	StagingAnswer string `json:"stagingAnswer,omitempty"`
	StagingAt     string `json:"stagingAnsweredAt,omitempty"`
	StagingBy     string `json:"stagingAnsweredBy,omitempty"`
}

// withStaging is the target with its staging app set to staging; a yes or
// no given for another staging app is not kept.
func (h *herokuTarget) withStaging(staging string) {
	if h.Staging != staging {
		h.Staging, h.StagingAnswer, h.StagingAt, h.StagingBy = staging, "", "", ""
	}
}

// named says the person named production's host, so that the folder's
// links are not read for it.
func (r deliveryRecord) named() bool {
	switch r.host() {
	case "Vercel":
		return r.Vercel.Named
	case "Fly":
		return r.Fly.Named
	case "Heroku":
		return r.Heroku.Named
	case "Unikraft":
		return true
	}
	return false
}

func (r deliveryRecord) host() string {
	switch {
	case r.Vercel != nil:
		return "Vercel"
	case r.Fly != nil:
		return "Fly"
	case r.Heroku != nil:
		return "Heroku"
	case r.Unikraft != nil:
		return "Unikraft"
	}
	return ""
}

// where names the host's project or app as the person knows it.
func (r deliveryRecord) where() string {
	switch {
	case r.Vercel != nil && r.Vercel.Project != "":
		return "Vercel project " + r.Vercel.Project
	case r.Vercel != nil:
		return "the Vercel project " + r.Vercel.ProjectID
	case r.Fly != nil:
		return "Fly app " + r.Fly.App
	case r.Heroku != nil:
		return "Heroku app " + r.Heroku.App
	case r.Unikraft != nil:
		return "Unikraft service " + r.Unikraft.Service
	}
	return "its host"
}

// deliveryHome is the person's cub configuration, as the folder notes kept
// outside a folder find it.
func deliveryHome() string {
	home := os.Getenv("CUB_MINI_ARRIVAL_OWNER_CONFIG")
	if home == "" {
		home = os.Getenv("CUB_CONFIG")
	}
	if home == "" {
		h, _ := os.UserHomeDir()
		home = filepath.Join(h, ".confighub")
	}
	return home
}

// hubKey says which hub a record is for, so that an app of the same name in
// another hub is not taken for this one.
func hubKey(c cubclient.Client) string {
	if co, err := c.Coordinate(); err == nil && co.ServerURL != "" {
		return co.ServerURL
	}
	return "context:" + c.Context
}

func recordPath(home, hub, app string) string {
	return filepath.Join(home, "mini", "deliveries", cubclient.SHA([]byte(hub))[:12], app+".json")
}

func readDeliveryRecord(hub, app string) deliveryRecord {
	return readDeliveryRecordIn(deliveryHome(), hub, app)
}

func readDeliveryRecordIn(home, hub, app string) deliveryRecord {
	r := deliveryRecord{App: app, Hub: hub, home: home}
	b, err := os.ReadFile(recordPath(home, hub, app))
	if err != nil {
		return r
	}
	var kept deliveryRecord
	if json.Unmarshal(b, &kept) != nil || kept.App != app || kept.Hub != hub {
		return r
	}
	kept.home = home
	return kept
}

func writeDeliveryRecord(r deliveryRecord) error {
	home := r.home
	if home == "" {
		home = deliveryHome()
	}
	p := recordPath(home, r.Hub, r.App)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return delivery.Replace(p, append(b, '\n'))
}

// rememberAdopted keeps the app's folder at adopt, so that a later delivery
// needs no flag. live is adopt --live run by a person, which is their yes to
// delivering to the linked Vercel project. Nothing here stops adopt.
func rememberAdopted(cub, app, dir string, live bool) {
	c, err := hubClient(cub)
	if err != nil {
		return
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return
	}
	r := readDeliveryRecord(hubKey(c), app)
	r.Dir = abs
	if live {
		if link, err := delivery.ReadVercelLink(abs); err == nil {
			r.Vercel, r.Fly, r.Heroku, r.Unikraft = &vercelTarget{ProjectID: link.ProjectID, OrgID: link.OrgID}, nil, nil, nil
			r.Answer, r.At, r.By = "yes", time.Now().UTC().Format(time.RFC3339), "cub mini adopt --live"
		}
	}
	_ = writeDeliveryRecord(r)
}

// folderNames is the app a folder's note names.
func folderNames(dir string) string {
	if name := journal.AdoptedName(dir); name != "" {
		return name
	}
	return journal.PrivateNoteName(dir)
}

// appFolder is the app's folder: given with --dir, kept, or the folder this
// runs in or one above it, whose note names the app.
func appFolderOf(r deliveryRecord, dir string) (string, error) {
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return "", err
		}
		if name := folderNames(abs); name != r.App {
			return "", fmt.Errorf("--dir %s is not the folder of %s: it has no %s naming it. Nothing was sent", dir, r.App, journal.AdoptedFile)
		}
		return abs, nil
	}
	if r.Dir != "" {
		if folderNames(r.Dir) == r.App {
			return r.Dir, nil
		}
		return "", fmt.Errorf("%s no longer holds the note that names %s. Nothing was sent. Give the app's folder once: cub mini deliver %s --dir DIR", r.Dir, r.App, r.App)
	}
	home, _ := os.UserHomeDir()
	if cwd, err := os.Getwd(); err == nil {
		for d := cwd; d != home && d != filepath.Dir(d); d = filepath.Dir(d) {
			if folderNames(d) == r.App {
				return d, nil
			}
		}
	}
	return "", fmt.Errorf("the folder of %s is not known here, and it is needed once, to read its link to its host. Nothing was sent. Run this in the app's folder, or give it: cub mini deliver %s --dir DIR", r.App, r.App)
}

var flyTomlApp = regexp.MustCompile(`(?m)^\s*app\s*=\s*["']([a-z0-9-]+)["']\s*$`)

// linkedHosts is the hosts the folder is linked to: Vercel by
// .vercel/project.json, as vercel link leaves it, Fly by fly.toml, and
// Heroku by a Git remote to a Heroku app, as heroku git:remote writes it.
func linkedHosts(dir string) []string {
	var hosts []string
	if _, err := os.Stat(filepath.Join(dir, ".vercel", "project.json")); err == nil {
		hosts = append(hosts, "Vercel")
	}
	if _, err := os.Stat(filepath.Join(dir, "fly.toml")); err == nil {
		hosts = append(hosts, "Fly")
	}
	if len(delivery.HerokuRemotes(dir)) > 0 {
		hosts = append(hosts, "Heroku")
	}
	return hosts
}

// linkedHost reads which host the folder is linked to, for the person's
// first yes. "" when it is linked to none.
func linkedHost(dir string) (string, error) {
	hosts := linkedHosts(dir)
	switch len(hosts) {
	case 0:
		return "", nil
	case 1:
		return hosts[0], nil
	}
	return "", fmt.Errorf("%s is linked to %s, and which one production goes to is not guessed. Nothing was sent", dir, hostList(hosts))
}

// hostList is "both Vercel and Fly", or "Vercel, Fly and Heroku".
func hostList(hosts []string) string {
	if len(hosts) == 2 {
		return "both " + hosts[0] + " and " + hosts[1]
	}
	return strings.Join(hosts[:len(hosts)-1], ", ") + " and " + hosts[len(hosts)-1]
}

// notLinked is the error for an app whose folder is linked to no host.
type notLinked struct{ app, dir string }

func (e notLinked) Error() string {
	return fmt.Sprintf("%s's folder, %s, is linked to none of Vercel (vercel link), Fly (fly.toml, or cub mini deliver %s --fly APP), Heroku (heroku git:remote, or cub mini deliver %s --heroku APP) or Unikraft Cloud (cub mini deliver %s --unikraft SERVICE), so there is nowhere to send production's settings. Nothing was sent.\nNew app to host order: 1) create/link the app on your host (e.g. vercel link or fly launch), 2) run /confighub:staging (or cub mini adopt), 3) approve production (cub mini approve), 4) deliver settings (cub mini deliver %s)", e.app, e.dir, e.app, e.app, e.app, e.app)
}

// approvedProduction is production's approved revision: the head of
// APP-live, the change order that brought it, and its data, read only
// through the same check the delivery programs make.
type approvedProduction struct {
	live, order string
	revision    int
	data        []byte
	// unapproved is production as it started, read from the host it runs
	// on, before any change to it was approved: only compared, never sent.
	unapproved bool
}

// holdsWhat is "the 3 settings you approved", or, before any approval,
// "production's 3 settings".
func (a approvedProduction) holdsWhat(n int) string {
	if a.unapproved {
		return fmt.Sprintf("production's %d %s", n, words.Agree(n, "setting", "settings"))
	}
	return settingsWord(n)
}

// readStarted is production as it started, for a comparison before any
// change to it was approved: its head, with nothing waiting to reach it.
func readStarted(c cubclient.Client, app string) (approvedProduction, error) {
	live := app + "-live"
	unit, err := c.Object("Unit", "unit", "get", "--space", live, "app")
	if err != nil {
		return approvedProduction{}, fmt.Errorf("%s's production copy could not be read: %v", app, hubError(err))
	}
	data, err := c.Run("unit", "data", "--space", live, "app")
	if err != nil {
		return approvedProduction{}, fmt.Errorf("%s's production settings could not be read: %v", app, hubError(err))
	}
	return approvedProduction{live: live, revision: cubclient.Number(unit, "HeadRevisionNum"), data: data, unapproved: true}, nil
}

// neverApproved is production that has taken no approved change yet.
type neverApproved struct{ app string }

func (e neverApproved) Error() string {
	return fmt.Sprintf("production for %s has not taken an approved change yet, so there is nothing approved to send, and nothing was sent. The first change you approve is sent", e.app)
}

func readApproved(c cubclient.Client, app string) (approvedProduction, error) {
	live := app + "-live"
	unit, err := c.Object("Unit", "unit", "get", "--space", live, "app")
	if err != nil {
		return approvedProduction{}, fmt.Errorf("%s's production copy could not be read: %v", app, hubError(err))
	}
	head := cubclient.Number(unit, "HeadRevisionNum")
	order, err := lastOrderInto(c, live)
	if err != nil {
		// A starter's first order asks for approval of production as it
		// stands, and promotes nothing.
		if _, cerr := c.Run("changeorder", "get", "--space", live, "connect", "-o", "json"); cerr == nil {
			order = live + "/connect"
		} else if strings.Contains(err.Error(), "nothing came to") {
			return approvedProduction{}, neverApproved{app}
		} else {
			return approvedProduction{}, fmt.Errorf("%v. Nothing was sent", err)
		}
	}
	data, err := delivery.ReleasedData(c, live, order, head)
	if err != nil {
		return approvedProduction{}, fmt.Errorf("%v. Nothing was sent", err)
	}
	return approvedProduction{live: live, order: order, revision: head, data: data}, nil
}

// mutationProtected is what a Unit keeps as its own: the settings a later
// version of what it is made from does not replace.
func mutationProtected(c cubclient.Client, space, unit string) (map[string]bool, error) {
	return unitProtectedPaths(c, "", space, "", unit, nil)
}

// patternDefaults is the settings of one copy of the app, production
// (APP-live) or staging, that are only the defaults of the pattern the app
// is made from: the copy holds the pattern's value, and neither the copy,
// the app's shared settings, nor an app it was made from with adopt
// --pattern set it. They are the app's only by default, and are not sent to
// its host.
func patternDefaults(c cubclient.Client, app, copySpace string, live map[string]string) (map[string]bool, error) {
	fail := func(err error) (map[string]bool, error) {
		return nil, fmt.Errorf("which of %s settings %s set itself could not be read: %v. Nothing was sent", copyWhose(app, copySpace), app, err)
	}
	ownLive, err := mutationProtected(c, copySpace, "app")
	if err != nil {
		return fail(err)
	}
	space := app + "-base"
	values, _, err := unitValues(c, space, "app")
	if err != nil {
		return fail(err)
	}
	defaults := map[string]bool{}
	for k, v := range values {
		if lv, ok := live[k]; ok && lv == v && !ownLive[k] {
			defaults[k] = true
		}
	}
	for depth := 0; depth < 6 && len(defaults) > 0; depth++ {
		own, err := mutationProtected(c, space, "app")
		if err != nil {
			return fail(err)
		}
		for k := range own {
			delete(defaults, k)
		}
		u, err := c.Object("Unit", "unit", "get", "--space", space, "app")
		if err != nil {
			return fail(hubError(err))
		}
		id := cubclient.String(u, "UpstreamUnitID")
		if id == "" {
			// Made from no pattern: everything it holds, it set.
			return map[string]bool{}, nil
		}
		found, err := rows(c, "unit", "list", "--space", "*", "--where", "UnitID = '"+id+"'")
		if err != nil || len(found) != 1 {
			return fail(fmt.Errorf("the pattern %s is made from is not one the hub lists", space))
		}
		upSpace := cubclient.String(object(found[0], "Space"), "Slug")
		upUnit := cubclient.String(object(found[0], "Unit"), "Slug")
		up, _, err := unitValues(c, upSpace, upUnit)
		if err != nil {
			return fail(err)
		}
		for k := range defaults {
			if uv, ok := up[k]; !ok || uv != values[k] {
				delete(defaults, k)
			}
		}
		// An app made from another app's settings takes what that app set as
		// its own; only what came unchanged from a pattern is a default.
		if !strings.HasSuffix(upSpace, "-base") || upUnit != "app" {
			return defaults, nil
		}
		space, values = upSpace, up
	}
	return defaults, nil
}

// copyWhose is "production's" for APP-live, and "staging's" for any other
// copy a delivery reads.
func copyWhose(app, space string) string {
	if space == app+"-live" {
		return "production's"
	}
	return "staging's"
}

// selection is what one delivery sends, and what it leaves.
type selection struct {
	send, defaults []string
	secrets        int
}

// toSend is the settings of production's approved revision that go to the
// host: each one the app set, or that the host holds already, that is not a
// credential. Credentials and secret:// references are left on the host and
// counted; the pattern's defaults the app does not set are left out and
// named. A name the host does not take stops the delivery, naming it.
func toSend(data []byte, host string, defaults, onHost, owned map[string]bool) (selection, error) {
	return toSendFrom("production", data, host, defaults, onHost, owned)
}

// toSendFrom is toSend for one copy, "production" or "staging", which its
// messages name.
func toSendFrom(copy string, data []byte, host string, defaults, onHost, owned map[string]bool) (selection, error) {
	values, ok := journal.Flat("app.env", data)
	if !ok {
		what := "production's approved settings"
		if copy != "production" {
			what = copy + "'s settings"
		}
		return selection{}, fmt.Errorf("%s are not an env file, and only those are sent to a host. Nothing was sent", what)
	}
	var keys []string
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var s selection
	for _, k := range keys {
		v := values[k]
		if strings.HasPrefix(k, "configHub.") {
			continue
		}
		if (journal.Credential(k, v) || strings.HasPrefix(v, "secret://")) && !delivery.Planted("credential-sent") {
			s.secrets++
			continue
		}
		// A config var a Heroku add-on sets, such as DATABASE_URL, stays as
		// the add-on sets it, counted with the credentials it holds.
		if owned[k] && !delivery.Planted("addon-sent") {
			s.secrets++
			continue
		}
		if defaults[k] && !onHost[k] && !delivery.Planted("defaults-sent") {
			s.defaults = append(s.defaults, k)
			continue
		}
		switch host {
		case "Vercel":
			if !delivery.VercelEnvName(k) {
				return selection{}, fmt.Errorf("%s's setting %s has a name Vercel does not take. Nothing was sent", copy, k)
			}
		case "Fly":
			if !delivery.FlyKeyName.MatchString(k) || strings.HasPrefix(k, "FLY_") || k == "CONFIGHUB_REVISION" {
				return selection{}, fmt.Errorf("%s's setting %s has a name Fly does not take, or one Fly or ConfigHub keeps for itself. Nothing was sent", copy, k)
			}
		case "Heroku":
			if !delivery.HerokuVarName.MatchString(k) || delivery.HerokuOwn(k) {
				return selection{}, fmt.Errorf("%s's setting %s has a name Heroku does not take, or one Heroku keeps for itself. Nothing was sent", copy, k)
			}
		case "Unikraft":
			if !delivery.UnikraftEnvName.MatchString(k) || k == delivery.UnikraftRevision {
				return selection{}, fmt.Errorf("production's setting %s has a name Unikraft does not take, or one ConfigHub keeps for itself. Nothing was sent", k)
			}
		}
		s.send = append(s.send, k)
	}
	if host == "Fly" && len(s.send) > delivery.FlyMaxKeys {
		return selection{}, fmt.Errorf("%s has %d settings to send, and one delivery sends up to %d to a Fly Machine. Nothing was sent", copy, len(s.send), delivery.FlyMaxKeys)
	}
	return s, nil
}

// waitingInto is the changes that wait to reach the app's production.
func waitingInto(c cubclient.Client, app string) []string {
	waiting, _, err := waitingNow(c)
	if err != nil {
		return nil
	}
	var out []string
	for _, w := range matchWaiting(waiting, app) {
		for _, sp := range w.scope {
			if sp == app+"-live" {
				out = append(out, w.base+"/"+w.name)
				break
			}
		}
	}
	return out
}

// hostNow is what the host holds now, read before anything is sent: the
// names of its production settings, with their values where the host
// gives them (Fly), and, for Fly, its Machines.
type hostNow struct {
	names map[string]bool
	// hidden is the settings the host will not show (Vercel's sensitive
	// ones), which a delivery replaces without seeing what they held.
	hidden map[string]bool
	values map[string]string
	// machine is the Unikraft instance that runs the service when it has
	// one; unikraftInstances is all of the service's instances.
	machine           string
	unikraftInstances []delivery.UnikraftInstance
	// machines is a Fly app's Machines, each with what it holds; values is
	// the first one's.
	machines []delivery.FlyMachineSettings
	// owned is the config vars a Heroku app's add-ons set.
	owned map[string]bool
}

func readHost(r *deliveryRecord) (hostNow, error) {
	switch r.host() {
	case "Unikraft":
		return readUnikraft(r.Unikraft)
	case "Heroku":
		return readHeroku(r.Heroku.App)
	case "Fly":
		return readFly(r.Fly.App)
	}
	if r.Vercel != nil {
		if _, err := exec.LookPath(vercelBin()); err != nil {
			return hostNow{}, &delivery.HostError{Err: errors.New("the vercel command is not installed here; install it and sign in with vercel login"), State: "Nothing was changed on Vercel."}
		}
		if r.Vercel.Scope == "" {
			if err := inspectVercel(r); err != nil {
				return hostNow{}, err
			}
		}
		v := delivery.Vercel{Dir: os.TempDir(), Scope: r.Vercel.Scope, Bin: vercelBin()}
		names, hidden, err := v.ProductionNames(r.Vercel.ProjectID)
		if err != nil {
			return hostNow{}, &delivery.HostError{Err: fmt.Errorf("%v; check that the vercel command is signed in to the project's team (vercel whoami)", err), State: "Nothing was changed on Vercel."}
		}
		return hostNow{names: names, hidden: hidden}, nil
	}
	return hostNow{}, errors.New("no host is known to send production's settings to. Nothing was sent")
}

// readFly is what the Fly app's Machines hold now. Fly is only read.
func readFly(app string) (hostNow, error) {
	bin := flyBin()
	if _, err := exec.LookPath(bin); err != nil {
		return hostNow{}, &delivery.HostError{Err: errors.New("flyctl is not installed here; install it and sign in with flyctl auth login"), State: "Nothing was changed on Fly."}
	}
	run, cleanup, err := delivery.FlyRunner(bin)
	if err != nil {
		return hostNow{}, err
	}
	defer cleanup()
	ms, err := delivery.FlyMachines(app, flyReads(run))
	if err != nil {
		return hostNow{}, &delivery.HostError{Err: err, State: "Nothing was changed on Fly."}
	}
	names := map[string]bool{}
	for _, m := range ms {
		for k := range m.Env {
			names[k] = true
		}
	}
	return hostNow{names: names, values: ms[0].Env, machines: ms}, nil
}

// deliverApp sends app's approved production settings to its host, or,
// with compare, says whether the host holds them. It returns the record as
// it now stands.
func deliverApp(c cubclient.Client, app string, o deliverOptions) (deliveryRecord, error) {
	hub := hubKey(c)
	r := readDeliveryRecord(hub, app)
	dir, err := appFolderOf(r, o.dir)
	if err != nil {
		return r, err
	}
	if r.Dir != dir {
		r.Dir = dir
		_ = writeDeliveryRecord(r)
	}
	if o.heroku != "" {
		if err := nameHeroku(&r, app, o); err != nil {
			return r, err
		}
	}
	if o.unikraft != "" {
		if err := nameUnikraft(&r, app, o); err != nil {
			return r, err
		}
	}
	if o.fly != "" {
		if err := nameFly(&r, app, o); err != nil {
			return r, err
		}
	}
	if o.vercel != "" {
		if err := nameVercel(&r, app, dir, o); err != nil {
			return r, err
		}
	}
	if r.Answer != "yes" || r.host() == "" {
		host, err := linkedHost(dir)
		named := r.named()
		switch {
		case named:
			// The app or service the person named is kept, whatever the
			// folder says.
			host, err = r.host(), nil
		case err != nil:
			return r, err
		case host == "":
			return r, notLinked{app, dir}
		}
		if r.host() != "" && r.host() != host {
			r.Vercel, r.Fly, r.Heroku, r.Unikraft, r.Answer = nil, nil, nil, nil, ""
		}
		switch host {
		case "Vercel":
			if named {
				// Checked against the folder's link below.
				break
			}
			link, err := delivery.ReadVercelLink(dir)
			if err != nil {
				return r, fmt.Errorf("%s's Vercel link could not be read: %v. Nothing was sent", app, err)
			}
			if r.Vercel == nil || r.Vercel.ProjectID != link.ProjectID || r.Vercel.OrgID != link.OrgID {
				r.Vercel, r.Answer = &vercelTarget{ProjectID: link.ProjectID, OrgID: link.OrgID}, ""
			}
		case "Fly":
			if named {
				break
			}
			m := flyTomlApp.FindSubmatch(readSmall(filepath.Join(dir, "fly.toml")))
			if m == nil || !delivery.FlyAppName.MatchString(string(m[1])) {
				return r, fmt.Errorf("%s's fly.toml names no Fly app as app = \"NAME\". Nothing was sent", app)
			}
			if r.Fly == nil || r.Fly.App != string(m[1]) {
				r.Fly, r.Answer = &flyTarget{App: string(m[1])}, ""
			}
		case "Heroku":
			if named {
				break
			}
			production, staging, err := herokuApps(dir, "", delivery.Heroku{Bin: herokuBin(), ReadOnly: true})
			if err != nil {
				return r, fmt.Errorf("%s. Nothing was sent", strings.TrimPrefix(err.Error(), "nothing was connected: "))
			}
			if r.Heroku == nil || r.Heroku.App != production {
				r.Heroku, r.Answer = &herokuTarget{App: production, Staging: staging}, ""
			}
			r.Heroku.withStaging(staging)
		}
	}
	host := r.host()
	// The yes was for the project the folder was linked to then. A link
	// changed since, by anyone, is not followed, and the host is not asked.
	if r.Vercel != nil {
		link, err := delivery.ReadVercelLink(dir)
		if err != nil {
			return r, fmt.Errorf("%s's Vercel link could not be read: %v. Nothing was sent", app, err)
		}
		if link.ProjectID != r.Vercel.ProjectID || link.OrgID != r.Vercel.OrgID {
			return r, fmt.Errorf("%s's folder is now linked to another Vercel project than the one you said yes to, %s. Nothing was sent. To send to the new one, say yes to it in your own terminal: %s mini deliver %s", app, r.where(), personCub(), app)
		}
	}

	// A change waiting for production is not sent: production stays as it
	// was last approved, and so does the host.
	waiting := waitingInto(c, app)
	approved, err := readApproved(c, app)
	var never neverApproved
	if errors.As(err, &never) && len(waiting) > 0 {
		return r, fmt.Errorf("nothing has been approved for %s's production yet, so nothing was sent. %s waits for your approval; approve it, and it is sent: %s mini approve %s", app, waiting[0], personCub(), waiting[0])
	}
	if errors.As(err, &never) && o.compare {
		// Production as it started holds what the host held: a comparison
		// says whether the host still holds it. Nothing is ever sent from it.
		approved, err = readStarted(c, app)
	}
	if err != nil {
		return r, err
	}
	for _, w := range waiting {
		fmt.Printf("A newer change to %s's production waits for your approval, %s, and is not sent: production stays as last approved until you approve it: %s mini approve %s\n", app, w, personCub(), w)
	}
	live, _ := journal.Flat("app.env", approved.data)
	defaults, err := patternDefaults(c, app, app+"-live", live)
	if err != nil {
		return r, err
	}
	now, err := readHost(&r)
	if err != nil {
		return r, err
	}
	r.flyMachines = delivery.FlyIDs(now.machines)
	r.unikraftInstances = delivery.UnikraftIDs(now.unikraftInstances)
	sel, err := toSend(approved.data, host, defaults, now.names, now.owned)
	if err != nil {
		return r, err
	}
	if len(sel.send) == 0 {
		return r, fmt.Errorf("production for %s holds no setting it set itself other than credentials, which are left on %s as they are. Nothing was sent", app, host)
	}
	snapshot := approved.data
	released := func() ([]byte, error) {
		if approved.unapproved {
			if !o.compare {
				return nil, errors.New("production has not taken an approved change yet, so nothing is sent")
			}
			return snapshot, nil
		}
		data, err := delivery.ReleasedData(c, approved.live, approved.order, approved.revision)
		if err != nil {
			return nil, err
		}
		if string(data) != string(snapshot) {
			return nil, errors.New("production's approved settings changed while delivering; review them again")
		}
		return data, nil
	}

	if o.fly != "" || o.vercel != "" {
		// The move is the person's to check before the yes: what goes to
		// the new host, and what stays where it was.
		fmt.Print(movePlan(&r, app, sel, approved, now))
		if o.compare {
			return r, nil
		}
	}
	if r.Answer != "yes" && !o.compare {
		if err := firstYes(&r, app, host, sel.send, replacing(sel.send, now.hidden), o); err != nil {
			return r, err
		}
	}
	switch host {
	case "Vercel":
		return r, deliverVercel(&r, app, dir, approved, sel, released, o)
	case "Heroku":
		return r, deliverHeroku(&r, app, approved, sel, now, released, o)
	case "Unikraft":
		return r, deliverUnikraft(&r, app, approved, sel, now, released, o)
	}
	return r, deliverFly(&r, app, approved, sel, now, released, o)
}

func readSmall(path string) []byte {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return nil
	}
	b, _ := os.ReadFile(path)
	return b
}

// declined is a person's no to delivering to the host, or a yes that could
// not be asked for.
type declined struct{ why, app string }

func (d declined) Error() string {
	return fmt.Sprintf("%s. In a terminal of your own: %s mini deliver %s", d.why, personCub(), d.app)
}

// saidNo is an approval's delivery to a host the person said no to.
type saidNo struct{}

func (saidNo) Error() string { return "you said no to sending production's settings there" }

// firstYes asks the person, once, whether production's approved settings go
// to this host from now on, and keeps the answer. An agent's session cannot
// give it; a script gives it with --yes.
func firstYes(r *deliveryRecord, app, host string, send, hidden []string, o deliverOptions) error {
	if r.Answer == "no" && o.approved {
		return saidNo{}
	}
	// Vercel is asked only for the project's name and team, to name it.
	if r.Vercel != nil && r.Vercel.Scope == "" {
		if err := inspectVercel(r); err != nil {
			return err
		}
	}
	if o.session != "" && !delivery.Planted("agent-yes") {
		return declined{fmt.Sprintf("sending %s's approved production settings to %s the first time is your yes, given in your own terminal; this runs in %s, so nothing was sent", app, r.where(), o.session), app}
	}
	replaces := ""
	if len(hidden) > 0 {
		replaces = fmt.Sprintf(" It replaces what %s holds for %s, which it will not show, so you cannot see it first.", r.where(), strings.Join(hidden, ", "))
	}
	switch host {
	case "Heroku":
		replaces += " Heroku restarts the app each time its config vars change."
	case "Fly":
		if n := len(r.flyMachines); n > 1 {
			replaces += fmt.Sprintf(" Its %d Machines take them one at a time; a stopped one, which Fly keeps on standby, stays stopped.", n)
		}
	case "Vercel":
		if r.Heroku != nil {
			replaces += fmt.Sprintf(" This moves production from Heroku app %s to Vercel: each time, Vercel deploys the code in the app's folder, %s, to production with them.", r.Heroku.App, r.Dir)
		}
	}
	if r.Unikraft != nil {
		if n := len(r.unikraftInstances); n > 1 {
			replaces += fmt.Sprintf(" Each time, Unikraft rolls the service over to %d new instances of the same image with them and stops the old ones; any credential the old instances hold is handed to the new ones as it is, and ConfigHub does not keep or show it.", n)
		} else {
			replaces += " Each time, Unikraft starts a new instance of the same image with them and stops the old one; any credential the old instance holds is handed to the new one as it is, and ConfigHub does not keep or show it."
		}
	}
	question := fmt.Sprintf("Send %s's approved production settings to %s, now and each time you approve a change from now on? It sends %s, and no credential.%s [y/N] ", app, r.where(), strings.Join(send, ", "), replaces)
	ok := o.yes
	if !ok {
		if !aTerminal() {
			return declined{fmt.Sprintf("sending %s's approved production settings to %s the first time is your yes, and there is no terminal here to ask you", app, r.where()), app}
		}
		var err error
		ok, err = ask(question)
		var none noAnswer
		if errors.As(err, &none) {
			return declined{fmt.Sprintf("nobody answered, so nothing was sent to %s", r.where()), app}
		}
		if err != nil {
			return err
		}
	}
	r.At, r.By = time.Now().UTC().Format(time.RFC3339), "cub mini deliver"
	if o.approved {
		r.By = "cub mini approve"
	}
	if !ok {
		r.Answer = "no"
		_ = writeDeliveryRecord(*r)
		return declined{fmt.Sprintf("you said no, so nothing was sent to %s, and approving a change will not send it there", r.where()), app}
	}
	r.Answer = "yes"
	if err := writeDeliveryRecord(*r); err != nil {
		return fmt.Errorf("your yes could not be kept: %v. Nothing was sent", err)
	}
	return nil
}

// replacing is the settings a delivery sends that the host will not show.
func replacing(send []string, hidden map[string]bool) []string {
	var out []string
	for _, k := range send {
		if hidden[k] {
			out = append(out, k)
		}
	}
	return out
}

// differWords names the settings that differ, and those the host will not
// show, which cannot be compared.
func differWords(host string, d *delivery.Drift) string {
	var parts []string
	if len(d.Keys) > 0 {
		parts = append(parts, strings.Join(d.Keys, ", ")+" "+words.Agree(len(d.Keys), "differs", "differ"))
	}
	if len(d.Hidden) > 0 {
		parts = append(parts, fmt.Sprintf("%s will not show %s, so %s cannot be compared", host, strings.Join(d.Hidden, ", "), words.Agree(len(d.Hidden), "it", "they")))
	}
	return strings.Join(parts, "; ")
}

// inspectVercel asks Vercel, in the linked team, for the project's name and
// team, which the delivery checks again each time.
func inspectVercel(r *deliveryRecord) error {
	if _, err := exec.LookPath(vercelBin()); err != nil {
		return &delivery.HostError{Err: errors.New("the vercel command is not installed here; install it and sign in with vercel login"), State: "Nothing was changed on Vercel."}
	}
	v := delivery.Vercel{Dir: os.TempDir(), Scope: r.Vercel.OrgID, Bin: vercelBin()}
	project := r.Vercel.ProjectID
	remote, err := v.Inspect(project)
	if err != nil {
		return &delivery.HostError{Err: fmt.Errorf("%v; check that the vercel command is signed in to the project's team (vercel whoami)", err), State: "Nothing was changed on Vercel."}
	}
	if remote.ID != r.Vercel.ProjectID || remote.Owner.Slug == "" {
		return &delivery.HostError{Err: errors.New("Vercel does not describe the linked project as the folder names it"), State: "Nothing was changed on Vercel."}
	}
	r.Vercel.Project, r.Vercel.Scope = remote.Name, remote.Owner.Slug
	if r.Vercel.Project == "" {
		r.Vercel.Project = r.Vercel.ProjectID
	}
	return nil
}

// vercelBin and flyBin are the host commands, as variables so that a test
// can stand in for them.
var vercelBin = func() string { return "vercel" }

var flyBin = func() string {
	if _, err := exec.LookPath("flyctl"); err == nil {
		return "flyctl"
	}
	return "fly"
}

// leftLines are the lines that say what a delivery left: the secrets on the
// host, and the pattern's defaults the app does not set.
func leftLines(app, host string, s selection) string {
	var b strings.Builder
	if s.secrets > 0 {
		fmt.Fprintf(&b, "Left in %s as they are: %d %s.\n", host, s.secrets, words.Agree(s.secrets, "secret", "secrets"))
	}
	if len(s.defaults) > 0 {
		fmt.Fprintf(&b, "Not sent, as defaults %s does not set itself: %s.\n", app, strings.Join(s.defaults, ", "))
	}
	return b.String()
}

// settingsWord is "the 3 settings you approved".
func settingsWord(n int) string {
	return fmt.Sprintf("the %d %s you approved", n, words.Agree(n, "setting", "settings"))
}

// lastDelivery is what a delivery last put on the host: which revision of
// production, its digest, and the deployment or Machine that runs it.
type lastDelivery struct {
	Target   string `json:"target"`
	Revision int    `json:"revision"`
	SHA256   string `json:"sha256"`
	Runs     string `json:"runs"`
}

func (r deliveryRecord) target() string {
	switch {
	case r.Vercel != nil:
		return "vercel:" + r.Vercel.ProjectID
	case r.Fly != nil:
		return "fly:" + r.Fly.App
	case r.Heroku != nil:
		return "heroku:" + r.Heroku.App
	case r.Unikraft != nil:
		return "unikraft:" + r.Unikraft.Metro + "/" + r.Unikraft.Service
	}
	return ""
}

func deliverVercel(r *deliveryRecord, app, dir string, a approvedProduction, sel selection, released func() ([]byte, error), o deliverOptions) error {
	_ = writeDeliveryRecord(*r)
	v := delivery.Vercel{Dir: dir, Scope: r.Vercel.Scope, Bin: vercelBin()}
	project := r.Vercel.Project
	if project == "" {
		project = r.Vercel.ProjectID
	}
	sha := cubclient.SHA(a.data)
	compare := func() error {
		_, err := delivery.VercelDeliver("compare", v, project, a.order, a.revision, sel.send, released)
		return err
	}
	var drift *delivery.Drift
	if o.compare {
		err := compare()
		switch {
		case errors.As(err, &drift):
			if o.card {
				renderCompareCard(os.Stdout, app, r.where(), a.revision, sel, drift)
			}
			if a.unapproved {
				return fmt.Errorf("%s does not hold what production has (revision %d): %s. Nothing was written", r.where(), a.revision, differWords("Vercel", drift))
			}
			return fmt.Errorf("%s does not hold what was approved for production (revision %d): %s. Nothing was written. To send what was approved: %s mini deliver %s", r.where(), a.revision, differWords("Vercel", drift), personCub(), app)
		case err != nil:
			return err
		}
		if o.card {
			renderCompareCard(os.Stdout, app, r.where(), a.revision, sel, nil)
			return nil
		}
		fmt.Printf("%s holds %s (revision %d).\n", capital(r.where()), a.holdsWhat(len(sel.send)), a.revision)
		fmt.Print(leftLines(app, "Vercel", sel))
		return nil
	}
	// Delivered already, and the project still holds it: a new production
	// deployment would change nothing.
	if l := r.Last; l != nil && l.Target == r.target() && l.Revision == a.revision && l.SHA256 == sha && !delivery.Planted("redeploy-always") {
		if err := compare(); err == nil {
			fmt.Printf("Already live on %s: %s (revision %d), in deployment %s. Nothing was written.\n", r.where(), settingsWord(len(sel.send)), a.revision, l.Runs)
			fmt.Print(leftLines(app, "Vercel", sel))
			return nil
		}
	}
	receipt, err := delivery.VercelDeliver("apply", v, project, a.order, a.revision, sel.send, released)
	if err != nil {
		return err
	}
	r.Last = &lastDelivery{Target: r.target(), Revision: a.revision, SHA256: sha, Runs: receipt.Deployment}
	_ = writeDeliveryRecord(*r)
	if len(receipt.Changed) > 0 {
		fmt.Printf("Live on %s: %s changed (deployment %s). The project now holds %s.\n", r.where(), strings.Join(receipt.Changed, ", "), receipt.Deployment, settingsWord(len(sel.send)))
	} else {
		fmt.Printf("Live on %s: deployment %s now serves %s; none of them changed.\n", r.where(), receipt.Deployment, settingsWord(len(sel.send)))
	}
	if len(receipt.Replaced) > 0 {
		fmt.Printf("Replaced %s Vercel would not show: %s.\n", words.Agree(len(receipt.Replaced), "a value", "values"), strings.Join(receipt.Replaced, ", "))
	}
	fmt.Print(leftLines(app, "Vercel", sel))
	return nil
}

func deliverFly(r *deliveryRecord, app string, a approvedProduction, sel selection, now hostNow, released func() ([]byte, error), o deliverOptions) error {
	run, cleanup, err := delivery.FlyRunner(flyBin())
	if err != nil {
		return err
	}
	defer cleanup()
	ids := delivery.FlyIDs(now.machines)
	named := func(sub []string) string { return delivery.FlyMachinesNamed(sub, ids) }
	who := named(ids)
	many := len(ids) > 1
	values, _ := journal.Flat("app.env", a.data)
	var changed, off []string
	for _, k := range sel.send {
		for _, m := range now.machines {
			if v, ok := m.Env[k]; !ok || v != values[k] {
				changed = append(changed, k)
				break
			}
		}
	}
	for _, m := range now.machines {
		for _, k := range sel.send {
			if v, ok := m.Env[k]; !ok || v != values[k] {
				off = append(off, m.ID)
				break
			}
		}
	}
	// differs says which settings differ, and, of an app with several
	// Machines, on which of them.
	differs := func(keys, on []string) string {
		said := strings.Join(keys, ", ") + " " + words.Agree(len(keys), "differs", "differ")
		if many {
			return "on " + named(on) + ", " + said
		}
		return said
	}
	whose := capital(r.where()) + ", " + who + ","
	if many {
		whose = capital(r.where()) + "'s " + who
	}
	if a.unapproved {
		// Before any approval the Machines carry no mark of a delivered
		// revision: only the settings are compared, as they were read.
		if len(changed) > 0 {
			return fmt.Errorf("%s %s not hold what production has (revision %d): %s. Nothing was written", whose, words.Agree(len(ids), "does", "do"), a.revision, differs(changed, off))
		}
		fmt.Printf("%s %s %s (revision %d).\n", whose, words.Agree(len(ids), "holds", "hold"), a.holdsWhat(len(sel.send)), a.revision)
		fmt.Print(leftLines(app, "Fly", sel))
		return nil
	}
	mode := "apply"
	if o.compare {
		mode = "compare"
	}
	result, err := delivery.FlyDeliver(mode, r.Fly.App, ids, a.revision, sel.send, released, run, flyWait)
	var drift *delivery.Drift
	switch {
	case errors.As(err, &drift):
		if o.compare && o.card {
			renderCompareCard(os.Stdout, app, r.where(), a.revision, sel, drift)
		}
		return fmt.Errorf("%s %s not hold what was approved for production (revision %d): %s. Nothing was written. To send what was approved: %s mini deliver %s", whose, words.Agree(len(ids), "does", "do"), a.revision, differs(drift.Keys, drift.Machines), personCub(), app)
	case err != nil:
		return err
	}
	if o.compare {
		if o.card {
			renderCompareCard(os.Stdout, app, r.where(), a.revision, sel, nil)
			return nil
		}
		fmt.Printf("%s %s %s (revision %d).\n", whose, words.Agree(len(ids), "holds", "hold"), settingsWord(len(sel.send)), a.revision)
		fmt.Print(leftLines(app, "Fly", sel))
		return nil
	}
	r.Last = &lastDelivery{Target: r.target(), Revision: a.revision, SHA256: cubclient.SHA(a.data), Runs: strings.Join(ids, ",")}
	_ = writeDeliveryRecord(*r)
	switch {
	case result == "No change.":
		fmt.Printf("Already live on %s: %s %s %s (revision %d). Nothing was written.\n", r.where(), who, words.Agree(len(ids), "holds", "hold"), settingsWord(len(sel.send)), a.revision)
	case len(changed) > 0:
		fmt.Printf("Live on %s: %s changed (%s). The %s now %s %s.\n", r.where(), strings.Join(changed, ", "), who, words.Agree(len(ids), "Machine", "Machines"), words.Agree(len(ids), "holds", "hold"), settingsWord(len(sel.send)))
	case many:
		fmt.Printf("Live on %s: %s now hold %s (revision %d); none of them changed.\n", r.where(), who, settingsWord(len(sel.send)), a.revision)
	default:
		fmt.Printf("Live on %s: %s was started with %s.\n", r.where(), who, settingsWord(len(sel.send)))
	}
	if many {
		var standby []string
		for _, m := range now.machines {
			if m.State == "stopped" {
				standby = append(standby, m.ID)
			}
		}
		if len(standby) > 0 {
			fmt.Printf("%s %s stopped, as Fly keeps %s on standby until traffic needs %s.\n", named(standby), words.Agree(len(standby), "stays", "stay"), words.Agree(len(standby), "it", "them"), words.Agree(len(standby), "it", "them"))
		}
	}
	fmt.Print(leftLines(app, "Fly", sel))
	return nil
}

// flyWait is the pause between reading a Machine again, as a variable so
// that a test need not wait.
var flyWait = func() { time.Sleep(time.Second) }

// deliverAfterApproval is the delivery cub mini approve carries on to once
// production took the change. Whatever happens, the approval stands: a
// delivery that cannot run says so, with the host's state and the one
// command that finishes it.
func deliverAfterApproval(c cubclient.Client, app, session string) {
	r, err := deliverApp(c, app, deliverOptions{approved: true, session: session})
	if err == nil {
		return
	}
	where := r.where()
	if where == "its host" {
		where = "the app's host"
	}
	var nl notLinked
	if errors.As(err, &nl) {
		return
	}
	var no saidNo
	if errors.As(err, &no) {
		fmt.Printf("Approved, and production in ConfigHub has it. It was not sent to %s, as you said no to sending there. To send it: %s mini deliver %s\n", where, personCub(), app)
		return
	}
	var d declined
	if errors.As(err, &d) {
		fmt.Printf("Approved, and production in ConfigHub has it. It is not live on %s yet: %s. To send it, in a terminal of your own: %s mini deliver %s\n", where, d.why, personCub(), app)
		return
	}
	state := delivery.HostState(err)
	if state != "" {
		state = " " + state
	}
	why := strings.TrimSuffix(strings.TrimSuffix(err.Error(), "."), ". Nothing was sent")
	fmt.Printf("Approved, and production in ConfigHub has it. It is not live on %s yet: %s.%s To finish: %s mini deliver %s\n", where, why, state, personCub(), app)
}

// approveDelivering is cub mini approve for any change but a starter's
// version: approved as it always is, then, for each app whose production
// took it and whose folder is linked to Vercel, Fly or Heroku, delivered there.
// What production held before is read first, so that an approval the person
// declined, or one the hub refused, delivers nothing.
func approveDelivering(cub string, args []string, target, session string) error {
	c, err := hubClient(cub)
	if err != nil {
		return approveCommand(cub, args, session)
	}
	before := productionMarks(c, target)
	if err := approveCommand(cub, args, session); err != nil {
		return err
	}
	var apps []string
	for app := range before {
		apps = append(apps, app)
	}
	sort.Strings(apps)
	for _, app := range apps {
		if productionTook(c, app, before[app]) {
			deliverAfterApproval(c, app, session)
		}
	}
	return nil
}

// productionMark is an app's production as it was before an approval: its
// head revision, and whether a starter's first order, which promotes
// nothing, waited for it.
type productionMark struct {
	head    int
	connect bool
}

// productionMarks reads, for each app whose production the approval named
// by target may change and which is linked to a host, what production held.
func productionMarks(c cubclient.Client, target string) map[string]productionMark {
	waiting, _, err := waitingNow(c)
	if err != nil {
		return nil
	}
	hub := hubKey(c)
	marks := map[string]productionMark{}
	linked := map[string]bool{}
	for _, w := range matchWaiting(waiting, target) {
		for _, sp := range append([]string{w.base}, w.scope...) {
			app, ok := strings.CutSuffix(sp, "-live")
			if !ok || !appName.MatchString(app) {
				continue
			}
			if _, seen := linked[app]; !seen {
				linked[app] = linkedForDelivery(hub, app)
			}
			if !linked[app] {
				continue
			}
			m := marks[app]
			m.head = liveHead(c, app)
			if w.base == sp && w.name == "connect" {
				m.connect = true
			}
			marks[app] = m
		}
	}
	return marks
}

// linkedForDelivery says whether an approval should go on to deliver the
// app: the person said yes to its host, or its folder, kept or the one this
// runs in, is linked to one.
func linkedForDelivery(hub, app string) bool {
	r := readDeliveryRecord(hub, app)
	if r.host() != "" && (r.Answer == "yes" || r.named()) {
		return true
	}
	dir, err := appFolderOf(r, "")
	if err != nil {
		return false
	}
	host, err := linkedHost(dir)
	return err != nil || host != ""
}

func liveHead(c cubclient.Client, app string) int {
	unit, err := c.Object("Unit", "unit", "get", "--space", app+"-live", "app")
	if err != nil {
		return 0
	}
	return cubclient.Number(unit, "HeadRevisionNum")
}

// productionTook says production changed with the approval: a new head, or,
// for a starter's first order, an approval that now covers it.
func productionTook(c cubclient.Client, app string, before productionMark) bool {
	if head := liveHead(c, app); head != 0 && head != before.head {
		return true
	}
	if before.connect {
		_, err := readApproved(c, app)
		return err == nil
	}
	return false
}
