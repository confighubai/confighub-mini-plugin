package promote

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// herokuBin is the heroku command, as a variable so that a test can stand
// in for it.
var herokuBin = func() string { return "heroku" }

// herokuApps is the Heroku apps production and staging run as, for a folder
// linked to Heroku by its Git remotes, or for the app the person named. The
// heroku command confirms each app; an app it does not describe as named
// connects nothing. When the app is in a pipeline, production is the
// pipeline's production app and staging its staging app, whichever of the
// two the folder names; with no pipeline, staging is "" and starts as
// production does.
func herokuApps(dir, named string, h delivery.Heroku) (production, staging string, err error) {
	var candidates []string
	if named != "" {
		if !delivery.HerokuAppName.MatchString(named) {
			return "", "", LinkMismatch{fmt.Sprintf("nothing was connected: %q is not a name Heroku gives an app", named)}
		}
		candidates = []string{named}
	} else {
		for _, r := range delivery.HerokuRemotes(dir) {
			if !slices.Contains(candidates, r.App) {
				candidates = append(candidates, r.App)
			}
		}
	}
	switch {
	case len(candidates) == 0:
		return "", "", LinkMismatch{"nothing was connected: the folder has no Git remote to a Heroku app; link it with heroku git:remote -a APP, or name the app once: /confighub:staging --heroku APP"}
	case len(candidates) > 4:
		return "", "", LinkMismatch{fmt.Sprintf("nothing was connected: the folder's Git remotes name %d Heroku apps, and which one production runs as is not guessed. Name it once: /confighub:staging --heroku APP", len(candidates))}
	}
	if _, err := exec.LookPath(h.Bin); err != nil {
		return "", "", errors.New("nothing was connected: the heroku command is not installed here, and the app's config vars are read from Heroku with it. Install it, sign in with heroku login, and type this again")
	}
	var infos []delivery.HerokuApp
	for _, c := range candidates {
		info, err := h.Info(c)
		if err != nil {
			return "", "", fmt.Errorf("nothing was connected: Heroku did not describe the app %s (%v)", c, err)
		}
		if info.Name != c && !delivery.Planted("host-link-unchecked") {
			return "", "", LinkMismatch{fmt.Sprintf("nothing was connected: Heroku describes another app than %s, the one the folder names. Link the folder again with heroku git:remote -a APP, then type this again", c)}
		}
		info.Name = c
		infos = append(infos, info)
	}
	pick := infos[0]
	if len(infos) > 1 {
		var prod []delivery.HerokuApp
		for _, i := range infos {
			if i.Stage == "production" {
				prod = append(prod, i)
			}
		}
		if len(prod) != 1 {
			return "", "", LinkMismatch{fmt.Sprintf("nothing was connected: the folder's Git remotes name the Heroku apps %s, and which one production runs as is not guessed. Name it once: /confighub:staging --heroku APP", strings.Join(candidates, ", "))}
		}
		pick = prod[0]
	}
	if pick.Pipeline == "" && pick.PipelineID == "" {
		return pick.Name, "", nil
	}
	pipeline := pick.PipelineID
	if pipeline == "" {
		pipeline = pick.Pipeline
	}
	apps, err := h.PipelineApps(pipeline)
	if err != nil {
		return "", "", fmt.Errorf("nothing was connected: the pipeline %s is in could not be read (%v)", pick.Name, err)
	}
	at := func(stage string) []string {
		var out []string
		for _, a := range apps {
			if a.Stage == stage && delivery.HerokuAppName.MatchString(a.Name) {
				out = append(out, a.Name)
			}
		}
		// Of several, the one the folder names.
		if len(out) > 1 {
			var named []string
			for _, n := range out {
				if slices.Contains(candidates, n) {
					named = append(named, n)
				}
			}
			out = named
		}
		return out
	}
	switch pick.Stage {
	case "production":
		if s := at("staging"); len(s) == 1 {
			staging = s[0]
		}
		return pick.Name, staging, nil
	case "staging":
		p := at("production")
		if len(p) != 1 {
			return "", "", LinkMismatch{fmt.Sprintf("nothing was connected: %s is the staging app of a pipeline with %d production apps, and which one production runs as is not guessed. Name it once: /confighub:staging --heroku APP", pick.Name, len(p))}
		}
		info, err := h.Info(p[0])
		if err != nil {
			return "", "", fmt.Errorf("nothing was connected: Heroku did not describe the app %s (%v)", p[0], err)
		}
		if info.Name != p[0] && !delivery.Planted("host-link-unchecked") {
			return "", "", LinkMismatch{fmt.Sprintf("nothing was connected: Heroku describes another app than %s, the pipeline's production app", p[0])}
		}
		return p[0], pick.Name, nil
	}
	return pick.Name, "", nil
}

// herokuReadable is the config vars of one app that may come into the hub,
// and how many stay on Heroku: Heroku's own, those its add-ons set, such as
// DATABASE_URL, credentials, and values a delivery could not send.
func herokuReadable(h delivery.Heroku, app string) (map[string]string, int, error) {
	config, err := h.Config(app)
	if err != nil {
		return nil, 0, err
	}
	owned, err := h.AddonVars(app)
	if err != nil {
		return nil, 0, err
	}
	out := map[string]string{}
	left := 0
	for k, v := range config {
		addon := owned[k] && !delivery.Planted("host-credential-kept")
		switch {
		case addon || delivery.HerokuOwn(k) || !delivery.HerokuVarName.MatchString(k) || len(v) > delivery.HerokuMaxValue || strings.ContainsAny(v, "\n\r\x00") || !keepable(k, v):
			left++
		default:
			out[k] = v
		}
	}
	return out, left, nil
}

func herokuStart(dir, named string) (*HostStart, error) {
	h := delivery.Heroku{Bin: herokuBin(), ReadOnly: true}
	production, staging, err := herokuApps(dir, named, h)
	if err != nil {
		return nil, err
	}
	s := &HostStart{Host: "Heroku", Where: "Heroku app " + production, App: production, StagingApp: staging}
	s.Production, s.Left, err = herokuReadable(h, production)
	if err != nil {
		return nil, fmt.Errorf("nothing was connected: production's config vars could not be read from %s: %v", s.Where, err)
	}
	if len(s.Production) == 0 {
		if s.Left == 0 {
			return nil, fmt.Errorf("nothing was connected: %s holds no config vars, so there is nothing to start production from", s.Where)
		}
		return nil, fmt.Errorf("nothing was connected: %s holds only %s that stay on Heroku, credentials, Heroku's own, or set by its add-ons, so there is nothing to start production from", s.Where, words.Count(s.Left, "config var"))
	}
	if staging != "" {
		values, _, err := herokuReadable(h, staging)
		if err != nil {
			return nil, fmt.Errorf("nothing was connected: staging's config vars could not be read from Heroku app %s: %v", staging, err)
		}
		s.Staging, s.StagingWhere = values, "Heroku app "+staging
	}
	return s, nil
}

// nameHeroku keeps the Heroku app the person named with --heroku as the one
// production goes to. Naming it is the person's: an agent's session cannot,
// so that it cannot point production elsewhere, nor undo the person's yes.
// A new name needs the person's yes again.
func nameHeroku(r *deliveryRecord, app string, o deliverOptions) error {
	if o.session != "" && !delivery.Planted("agent-yes") {
		return declined{fmt.Sprintf("naming the Heroku app %s's production runs as is your step, in your own terminal; this runs in %s, so nothing was sent", app, o.session), app}
	}
	if _, err := exec.LookPath(herokuBin()); err != nil {
		return &delivery.HostError{Err: errors.New("the heroku command is not installed here; install it and sign in with heroku login"), State: "Nothing was changed on Heroku."}
	}
	production, staging, err := herokuApps("", o.heroku, delivery.Heroku{Bin: herokuBin(), ReadOnly: true})
	if err != nil {
		return fmt.Errorf("%s. Nothing was sent", strings.TrimPrefix(err.Error(), "nothing was connected: "))
	}
	moved := r.Fly != nil || r.Vercel != nil
	if r.Heroku == nil || r.Heroku.App != production || !r.Heroku.Named || r.Heroku.Staging != staging || moved {
		if r.Heroku == nil || r.Heroku.App != production || !r.Heroku.Named || moved {
			kept := r.Heroku
			r.Vercel, r.Fly, r.Unikraft, r.Answer = nil, nil, nil, ""
			r.Heroku = &herokuTarget{App: production, Staging: staging, Named: true}
			// Back from Fly or Vercel to the app staging stayed on: the yes to
			// sending staging there still holds.
			if kept != nil && kept.App == production {
				kept.Named = true
				r.Heroku = kept
			}
		}
		r.Heroku.withStaging(staging)
		if err := writeDeliveryRecord(*r); err != nil {
			return fmt.Errorf("the Heroku app could not be kept: %v. Nothing was sent", err)
		}
	}
	return nil
}

// RememberHerokuApp keeps the Heroku apps production and staging run as
// when the app's folder was connected, so that approving a production
// change sends it there once the person says yes, and a staging change can
// say where it would go. named is an app the person named with --heroku,
// kept whatever the folder says. It is not the person's yes to either.
func RememberHerokuApp(cub, app, dir, production, staging string, named bool) error {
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
	if r.Heroku == nil || r.Heroku.App != production {
		r.Vercel, r.Fly, r.Unikraft, r.Answer = nil, nil, nil, ""
		r.Heroku = &herokuTarget{App: production}
	}
	r.Heroku.Named = r.Heroku.Named || named
	r.Heroku.withStaging(staging)
	return writeDeliveryRecord(r)
}

// readHeroku is what the production app holds now: its config vars, and
// which of them its add-ons set. Heroku is only read.
func readHeroku(app string) (hostNow, error) {
	unchanged := func(err error) error { return &delivery.HostError{Err: err, State: "Nothing was changed on Heroku."} }
	if _, err := exec.LookPath(herokuBin()); err != nil {
		return hostNow{}, unchanged(errors.New("the heroku command is not installed here; install it and sign in with heroku login"))
	}
	h := delivery.Heroku{Bin: herokuBin(), ReadOnly: true}
	info, err := h.Info(app)
	if err != nil {
		return hostNow{}, unchanged(err)
	}
	if info.Name != app {
		return hostNow{}, unchanged(fmt.Errorf("Heroku describes another app than %s", app))
	}
	values, err := h.Config(app)
	if err != nil {
		return hostNow{}, unchanged(err)
	}
	owned, err := h.AddonVars(app)
	if err != nil {
		return hostNow{}, unchanged(err)
	}
	names := map[string]bool{}
	for k := range values {
		names[k] = true
	}
	return hostNow{names: names, values: values, owned: owned}, nil
}

func deliverHeroku(r *deliveryRecord, app string, a approvedProduction, sel selection, now hostNow, released func() ([]byte, error), o deliverOptions) error {
	_ = writeDeliveryRecord(*r)
	values, _ := journal.Flat("app.env", a.data)
	var changed []string
	for _, k := range sel.send {
		if v, ok := now.values[k]; !ok || v != values[k] {
			changed = append(changed, k)
		}
	}
	if a.unapproved {
		// Before any approval, only the config vars are compared, as they
		// were read; nothing is ever sent from production as it started.
		if len(changed) > 0 {
			return fmt.Errorf("%s does not hold what production has (revision %d): %s %s. Nothing was written", r.where(), a.revision, strings.Join(changed, ", "), words.Agree(len(changed), "differs", "differ"))
		}
		fmt.Printf("%s holds %s (revision %d).\n", capital(r.where()), a.holdsWhat(len(sel.send)), a.revision)
		fmt.Print(leftLines(app, "Heroku", sel))
		return nil
	}
	mode := "apply"
	if o.compare {
		mode = "compare"
	}
	receipt, err := delivery.HerokuDeliver(mode, delivery.Heroku{Bin: herokuBin()}, r.Heroku.App, sel.send, released)
	var drift *delivery.Drift
	switch {
	case errors.As(err, &drift):
		return fmt.Errorf("%s does not hold what was approved for production (revision %d): %s %s. Nothing was written. To send what was approved: %s mini deliver %s", r.where(), a.revision, strings.Join(drift.Keys, ", "), words.Agree(len(drift.Keys), "differs", "differ"), personCub(), app)
	case err != nil:
		return err
	}
	if o.compare {
		fmt.Printf("%s holds %s (revision %d).\n", capital(r.where()), settingsWord(len(sel.send)), a.revision)
		fmt.Print(leftLines(app, "Heroku", sel))
		return nil
	}
	runs := receipt.Release
	if l := r.Last; runs == "" && l != nil && l.Target == r.target() {
		runs = l.Runs
	}
	r.Last = &lastDelivery{Target: r.target(), Revision: a.revision, SHA256: cubclient.SHA(a.data), Runs: runs}
	_ = writeDeliveryRecord(*r)
	if len(receipt.Changed) == 0 {
		fmt.Printf("Already live on %s: the app holds %s (revision %d). Nothing was written, and the app was not restarted.\n", r.where(), settingsWord(len(sel.send)), a.revision)
	} else {
		release := ""
		if receipt.Release != "" {
			release = " (release " + receipt.Release + ")"
		}
		fmt.Printf("Live on %s: %s changed, and Heroku restarted the app%s. The app now holds %s.\n", r.where(), strings.Join(receipt.Changed, ", "), release, settingsWord(len(sel.send)))
	}
	fmt.Print(leftLines(app, "Heroku", sel))
	return nil
}
