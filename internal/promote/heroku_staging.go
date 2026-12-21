package promote

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// Staging needs no approval, so what it sends to a Heroku pipeline's
// staging app is staging as the hub holds it now. The person says yes once,
// at a terminal, to that staging app; from then on an agent, on its own key
// too, may send it, and a staging change made with cub mini set is carried
// on there in the same command. Production is never written by this path:
// the delivery package refuses any app Heroku does not couple as the
// staging app of production's pipeline.

// stagingHome is where the person's yes to sending staging is kept: the cub
// configuration in use, or, for an agent's own key, the person's beside it
// (require-approval --agent names it CONFIG-agent-NAME), so that the agent
// finds the yes the person gave. Production's delivery does not read it
// from there.
func stagingHome() string {
	home := filepath.Clean(deliveryHome())
	base := filepath.Base(home)
	if i := strings.LastIndex(base, "-agent-"); i > 0 {
		person := filepath.Join(filepath.Dir(home), base[:i])
		if info, err := os.Stat(person); err == nil && info.IsDir() {
			return person
		}
	}
	return home
}

// stagingDeclined is a first yes to sending staging that was not given, or
// could not be asked for.
type stagingDeclined struct{ why, app string }

func (d stagingDeclined) Error() string {
	return fmt.Sprintf("%s. In a terminal of your own: %s mini deliver %s --staging", d.why, personCub(), d.app)
}

// stagingFailed is a staging delivery that stopped at Heroku; it says what
// Heroku holds and how to send it again.
type stagingFailed struct {
	err          error
	app, staging string
}

func (f stagingFailed) Error() string {
	why := strings.TrimSuffix(f.err.Error(), ".")
	state := delivery.HostState(f.err)
	if state != "" {
		state = " " + state
	}
	return fmt.Sprintf("staging was not sent to Heroku app %s: %s.%s To send it again: cub mini deliver %s --staging", f.staging, why, state, f.app)
}

func (f stagingFailed) Unwrap() error { return f.err }

// stagingTarget finds the Heroku staging app staging goes to: the one kept,
// or else the staging app of the pipeline production's app is in, read
// from Heroku. It writes the record only for the person, never from an
// agent's session.
func stagingTarget(r *deliveryRecord, app string, o deliverOptions) error {
	// Production moved from Heroku to Fly or Vercel keeps staging on
	// Heroku.
	moved := (r.Fly != nil || r.Vercel != nil) && r.Heroku != nil
	if (r.Vercel != nil || r.Fly != nil || r.Unikraft != nil) && !moved {
		return fmt.Errorf("--staging sends staging to the staging app of a Heroku pipeline, and %s's production goes to %s; staging stays in the hub. Nothing was sent", app, r.where())
	}
	if r.Heroku != nil && r.Heroku.Staging != "" {
		return nil
	}
	dir, named := "", ""
	if r.Heroku != nil {
		named = r.Heroku.App
	} else {
		var err error
		if dir, err = appFolderOf(*r, o.dir); err != nil {
			return err
		}
		host, err := linkedHost(dir)
		switch {
		case err != nil:
			return err
		case host == "":
			return fmt.Errorf("%s's folder, %s, has no Git remote to a Heroku app, so there is no staging app to send staging to. Nothing was sent", app, dir)
		case host != "Heroku":
			return fmt.Errorf("--staging sends staging to the staging app of a Heroku pipeline, and %s's folder is linked to %s; staging stays in the hub. Nothing was sent", app, host)
		}
	}
	production, staging, err := herokuApps(dir, named, delivery.Heroku{Bin: herokuBin(), ReadOnly: true})
	if err != nil {
		return fmt.Errorf("%s. Nothing was sent", strings.TrimPrefix(err.Error(), "nothing was connected: "))
	}
	if r.Heroku != nil && r.Heroku.App != production {
		return fmt.Errorf("Heroku now couples %s as the production app of the pipeline %s is in, not %s, the app you said production runs as. Nothing was sent. Check the pipeline with heroku pipelines:info", production, r.Heroku.App, r.Heroku.App)
	}
	if staging == "" {
		return fmt.Errorf("Heroku app %s is in no pipeline with a staging app, so staging stays in the hub, and nothing was sent", production)
	}
	if r.Heroku == nil {
		r.Heroku = &herokuTarget{App: production}
	}
	r.Heroku.withStaging(staging)
	if o.session == "" {
		_ = writeDeliveryRecord(*r)
	}
	return nil
}

// stagingYes asks the person, once, whether staging goes to the staging
// app from now on, and keeps the answer. An agent's session cannot give it;
// a script gives it with --yes.
func stagingYes(r *deliveryRecord, app string, send []string, o deliverOptions) error {
	t := r.Heroku
	if o.session != "" && !delivery.Planted("agent-yes") {
		return stagingDeclined{fmt.Sprintf("sending %s's staging settings to Heroku app %s the first time is your yes, given in your own terminal; this runs in %s, so nothing was sent", app, t.Staging, o.session), app}
	}
	question := fmt.Sprintf("Send %s's staging settings to Heroku app %s, the staging app of its pipeline, now and each time staging changes from now on? It sends %s, and no credential, and never sends to Heroku app %s, production. Your agent may send staging there without asking you. Heroku restarts the app each time its config vars change. [y/N] ", app, t.Staging, strings.Join(send, ", "), t.App)
	ok := o.yes
	if !ok {
		if !aTerminal() {
			return stagingDeclined{fmt.Sprintf("sending %s's staging settings to Heroku app %s the first time is your yes, and there is no terminal here to ask you", app, t.Staging), app}
		}
		var err error
		ok, err = ask(question)
		var none noAnswer
		if errors.As(err, &none) {
			return stagingDeclined{fmt.Sprintf("nobody answered, so nothing was sent to Heroku app %s", t.Staging), app}
		}
		if err != nil {
			return err
		}
	}
	t.StagingAt, t.StagingBy = time.Now().UTC().Format(time.RFC3339), "cub mini deliver --staging"
	if !ok {
		t.StagingAnswer = "no"
		_ = writeDeliveryRecord(*r)
		return stagingDeclined{fmt.Sprintf("you said no, so nothing was sent to Heroku app %s, and staging changes stay in the hub", t.Staging), app}
	}
	t.StagingAnswer = "yes"
	if err := writeDeliveryRecord(*r); err != nil {
		return fmt.Errorf("your yes could not be kept: %v. Nothing was sent", err)
	}
	return nil
}

// deliverStaging is cub mini deliver APP --staging: staging's settings,
// sent to the staging app of the app's Heroku pipeline, by the rules
// production's delivery keeps. Only the settings the app set are sent; no
// credential and no config var an add-on sets; nothing is set when nothing
// differs, so the app is not restarted; and a failure says what Heroku
// holds. With compare it writes nothing.
func deliverStaging(c cubclient.Client, app string, o deliverOptions) error {
	r := readDeliveryRecordIn(stagingHome(), hubKey(c), app)
	if err := stagingTarget(&r, app, o); err != nil {
		return err
	}
	t := r.Heroku
	if t.StagingAnswer == "no" && o.carried {
		return nil
	}
	space := app + "-staging"
	unit, err := c.Object("Unit", "unit", "get", "--space", space, "app")
	if err != nil {
		return fmt.Errorf("%s's staging copy could not be read: %v. Nothing was sent", app, hubError(err))
	}
	revision := cubclient.Number(unit, "HeadRevisionNum")
	data, err := c.Run("unit", "data", "--space", space, "app")
	if err != nil {
		return fmt.Errorf("%s's staging settings could not be read: %v. Nothing was sent", app, hubError(err))
	}
	values, ok := journal.Flat("app.env", data)
	if !ok {
		return errors.New("staging's settings are not an env file, and only those are sent to a host. Nothing was sent")
	}
	defaults, err := patternDefaults(c, app, space, values)
	if err != nil {
		return err
	}
	now, err := readHeroku(t.Staging)
	if err != nil {
		return stagingFailed{err, app, t.Staging}
	}
	sel, err := toSendFrom("staging", data, "Heroku", defaults, now.names, now.owned)
	if err != nil {
		return err
	}
	if len(sel.send) == 0 {
		return fmt.Errorf("staging for %s holds no setting it set itself other than credentials, which are left on Heroku as they are. Nothing was sent", app)
	}
	if t.StagingAnswer != "yes" && !o.compare {
		if err := stagingYes(&r, app, sel.send, o); err != nil {
			return err
		}
	}
	current := func() ([]byte, error) {
		again, err := c.Run("unit", "data", "--space", space, "app")
		if err != nil {
			return nil, hubError(err)
		}
		if !bytes.Equal(again, data) {
			return nil, errors.New("staging's settings changed while they were being sent; send them again")
		}
		return again, nil
	}
	mode := "apply"
	if o.compare {
		mode = "compare"
	}
	receipt, err := delivery.HerokuDeliverStaging(mode, delivery.Heroku{Bin: herokuBin()}, t.Staging, t.App, sel.send, current)
	var drift *delivery.Drift
	switch {
	case errors.As(err, &drift):
		return fmt.Errorf("Heroku app %s does not hold what staging has (revision %d): %s %s. Nothing was written. To send staging there: cub mini deliver %s --staging", t.Staging, revision, strings.Join(drift.Keys, ", "), words.Agree(len(drift.Keys), "differs", "differ"), app)
	case err != nil:
		return stagingFailed{err, app, t.Staging}
	}
	held := fmt.Sprintf("staging's %s (revision %d)", words.Count(len(sel.send), "setting"), revision)
	switch {
	case o.compare:
		fmt.Printf("Heroku app %s holds %s.\n", t.Staging, held)
	case len(receipt.Changed) == 0:
		fmt.Printf("Staging is already live on Heroku app %s: the app holds %s. Nothing was written, and the app was not restarted.\n", t.Staging, held)
	default:
		release := ""
		if receipt.Release != "" {
			release = " (release " + receipt.Release + ")"
		}
		fmt.Printf("Staging is live on Heroku app %s: %s changed, and Heroku restarted the app%s. The app now holds %s.\n", t.Staging, strings.Join(receipt.Changed, ", "), release, held)
	}
	fmt.Print(leftLines(app, "Heroku", sel))
	return nil
}

// carryStaging carries a staging change made with cub mini set on to the
// Heroku staging app, once the person said yes to it; before that, it says
// in one line that staging is only in the hub and how to say yes. The set
// stands whatever happens here.
func carryStaging(c cubclient.Client, app string) {
	r := readDeliveryRecordIn(stagingHome(), hubKey(c), app)
	if r.Heroku == nil || r.Heroku.Staging == "" || r.Heroku.StagingAnswer == "no" {
		return
	}
	if r.Heroku.StagingAnswer != "yes" {
		fmt.Printf("Staging's change is in the hub; Heroku app %s, the staging app, still has what it had. To send staging there from now on, say yes once, in a terminal of your own: %s mini deliver %s --staging\n", r.Heroku.Staging, personCub(), app)
		return
	}
	if err := deliverStaging(c, app, deliverOptions{staging: true, carried: true}); err != nil {
		fmt.Println(capital(strings.TrimSuffix(err.Error(), ".") + "."))
	}
}
