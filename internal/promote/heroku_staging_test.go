package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
)

func init() {
	// What a staging delivery reads of the hub: staging's head, its data,
	// and what it keeps as its own.
	hubPatterns = append(hubPatterns,
		struct{ file, pattern string }{"stagingget", "unit get --space shop-staging app"},
		struct{ file, pattern string }{"stagingdata", "unit data --space shop-staging app"},
		struct{ file, pattern string }{"ownstaging", "unit mutation-sources app --space shop-staging"},
	)
}

// shopStaging is staging as the agent left it: the pattern's PORT, two
// settings of staging's own, a credential and a database URL the staging
// app's add-on sets.
const shopStaging = "PORT=8080\nAPP_BANNER=teal\nEDGE_CACHE_SECONDS=30\nSESSION_SECRET=s3cr3t-value-4\nDATABASE_URL=sqlite-file\nconfigHub.configName=app\n"

// newHerokuStaging is the Heroku delivery world with a staging copy in the
// hub at revision 3, and a staging app whose add-on sets DATABASE_URL.
func newHerokuStaging(t *testing.T) (*deliveryWorld, string) {
	w, state := newHerokuDelivery(t)
	w.set("stagingget", `{"Unit":{"SpaceID":"stg","HeadRevisionNum":3}}`)
	w.set("stagingdata", shopStaging)
	w.set("ownstaging", `[{"PathMutationMap":{"APP_BANNER":{"Protected":true},"EDGE_CACHE_SECONDS":{"Protected":true},"SESSION_SECRET":{"Protected":true},"DATABASE_URL":{"Protected":true}}}]`)
	(&herokuWorld{t: t, state: state}).app(fakeHerokuApp{Name: "shop-staging", Pipeline: "shop-pipe", Stage: "staging",
		Config: map[string]string{"DATABASE_URL": "postgres://u:st4ging@db/stg"}, Addons: [][]string{{"DATABASE_URL"}}})
	return w, state
}

func herokuSets(calls string) []string {
	var out []string
	for _, l := range strings.Split(calls, "\n") {
		if strings.HasPrefix(l, "config:set") {
			out = append(out, l)
		}
	}
	return out
}

// The person's one yes, at a terminal, sends staging's own settings to the
// pipeline's staging app, and only those that differ: the pattern's default,
// the credential and the add-on's database URL stay back, the production
// app is not touched, and no value is printed or logged. With nothing
// changed nothing is set, so the app is not restarted. After the yes, an
// agent's session sends a later staging change without asking anyone;
// compare names a setting changed on Heroku by hand, without its value.
func TestStagingGoesToTheHerokuStagingApp(t *testing.T) {
	w, state := newHerokuStaging(t)
	w.inFolder()
	production := herokuApp(t, state, "shop")
	w.answer("y\n")
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--staging"}, "") })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Logf("what the person sees:\n%s", out)
	for _, want := range []string{
		"Send shop's staging settings to Heroku app shop-staging, the staging app of its pipeline, now and each time staging changes from now on? It sends APP_BANNER, EDGE_CACHE_SECONDS, and no credential, and never sends to Heroku app shop, production. Your agent may send staging there without asking you. Heroku restarts the app each time its config vars change. [y/N]",
		"Staging is live on Heroku app shop-staging: APP_BANNER, EDGE_CACHE_SECONDS changed, and Heroku restarted the app (release v1). The app now holds staging's 2 settings (revision 3).",
		"Left in Heroku as they are: 2 secrets.",
		"Not sent, as defaults shop does not set itself: PORT.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if got := envLine(herokuApp(t, state, "shop-staging").Config); got != "APP_BANNER=teal DATABASE_URL=postgres://u:st4ging@db/stg EDGE_CACHE_SECONDS=30" {
		t.Errorf("the staging app holds %s", got)
	}
	if after := herokuApp(t, state, "shop"); envLine(after.Config) != envLine(production.Config) || after.Release != production.Release {
		t.Errorf("the production app was changed: %s", envLine(after.Config))
	}
	if sets := herokuSets(herokuCalls(state)); len(sets) != 1 || sets[0] != "config:set -a shop-staging APP_BANNER=... EDGE_CACHE_SECONDS=..." {
		t.Errorf("set on Heroku: %v", sets)
	}
	for _, never := range []string{"teal", "s3cr3t", "sqlite-file", "st4ging", "p4ss"} {
		if strings.Contains(out, never) || strings.Contains(herokuCalls(state), never) {
			t.Errorf("%q was printed or logged", never)
		}
	}

	before := herokuCalls(state)
	out = capture(t, func() { err = Deliver(w.cub, []string{"shop", "--staging"}, "") })
	if err != nil || len(herokuSets(strings.TrimPrefix(herokuCalls(state), before))) != 0 ||
		!strings.Contains(out, "Staging is already live on Heroku app shop-staging: the app holds staging's 2 settings (revision 3). Nothing was written, and the app was not restarted.") {
		t.Errorf("nothing to change: %v\n%s", err, out)
	}

	// An agent's session, after the person's yes, sends the next change.
	w.set("stagingget", `{"Unit":{"SpaceID":"stg","HeadRevisionNum":4}}`)
	w.set("stagingdata", strings.Replace(shopStaging, "=30", "=45", 1))
	aTerminal = func() bool { return false }
	out = capture(t, func() { err = Deliver(w.cub, []string{"shop", "--staging"}, "Claude Code") })
	if err != nil || !strings.Contains(out, "Staging is live on Heroku app shop-staging: EDGE_CACHE_SECONDS changed, and Heroku restarted the app (release v2).") {
		t.Errorf("the agent's session after the yes: %v\n%s", err, out)
	}

	out = capture(t, func() { err = Deliver(w.cub, []string{"shop", "--staging", "--compare"}, "Claude Code") })
	if err != nil || !strings.Contains(out, "Heroku app shop-staging holds staging's 2 settings (revision 4).") {
		t.Errorf("clean compare: %v\n%s", err, out)
	}
	a := herokuApp(t, state, "shop-staging")
	a.Config["APP_BANNER"] = "by-hand"
	(&herokuWorld{t: t, state: state}).app(a)
	before = herokuCalls(state)
	err = Deliver(w.cub, []string{"shop", "--staging", "--compare"}, "")
	if err == nil || !strings.Contains(err.Error(), "Heroku app shop-staging does not hold what staging has (revision 4): APP_BANNER differs. Nothing was written.") ||
		strings.Contains(err.Error(), "by-hand") || len(herokuSets(strings.TrimPrefix(herokuCalls(state), before))) != 0 {
		t.Errorf("drift: %v", err)
	}
}

// The first yes to sending staging is the person's: an agent's session, on
// the person's sign-in or on its own key, cannot give it, and nothing is
// set. With the check planted out, the agent's yes goes through, so the
// check is what refuses.
func TestStagingFirstYesIsRefusedInAnAgentsSession(t *testing.T) {
	for _, plant := range []string{"", "agent-yes"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, state := newHerokuStaging(t)
			w.inFolder()
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			var err error
			capture(t, func() { err = Deliver(w.cub, []string{"shop", "--staging", "--yes"}, "an agent's key") })
			set := len(herokuSets(herokuCalls(state))) > 0
			if plant == "" && (err == nil || !strings.Contains(err.Error(), "the first time is your yes, given in your own terminal; this runs in an agent's key, so nothing was sent. In a terminal of your own: cub mini deliver shop --staging") || set) {
				t.Errorf("an agent gave the first yes: %v\n%s", err, herokuCalls(state))
			}
			if plant != "" && (err != nil || !set) {
				t.Errorf("with agent-yes planted the agent's yes was still refused: %v", err)
			}
		})
	}
}

// Staging is never sent to production. Whatever the kept record names, the
// app written must be the one Heroku couples as the staging app of the
// pipeline production is the production app of: production itself, an app
// Heroku now couples as production, and one in another pipeline are each
// refused before anything is set, saying nothing changed. With the check
// planted out, each is written, production included, so the check is what
// keeps production safe.
func TestStagingIsNeverSentToProduction(t *testing.T) {
	for _, c := range []struct {
		name string
		make func(w *deliveryWorld, hw *herokuWorld)
	}{
		{"the record names production", func(w *deliveryWorld, hw *herokuWorld) {
			r := readDeliveryRecord("http://127.0.0.1:9", "shop")
			r.Heroku = &herokuTarget{App: "shop", Staging: "shop", StagingAnswer: "yes"}
			if err := writeDeliveryRecord(r); err != nil {
				w.t.Fatal(err)
			}
		}},
		{"Heroku now couples it as production", func(w *deliveryWorld, hw *herokuWorld) {
			a := herokuApp(w.t, hw.state, "shop-staging")
			a.Stage = "production"
			hw.app(a)
		}},
		{"it is in another pipeline", func(w *deliveryWorld, hw *herokuWorld) {
			a := herokuApp(w.t, hw.state, "shop-staging")
			a.Pipeline = "other-pipe"
			hw.app(a)
		}},
	} {
		for _, plant := range []string{"", "staging-stage-unchecked"} {
			t.Run(c.name+"/planted="+plant, func(t *testing.T) {
				w, state := newHerokuStaging(t)
				w.inFolder()
				r := readDeliveryRecord("http://127.0.0.1:9", "shop")
				r.Heroku = &herokuTarget{App: "shop", Staging: "shop-staging", StagingAnswer: "yes"}
				if err := writeDeliveryRecord(r); err != nil {
					t.Fatal(err)
				}
				c.make(w, &herokuWorld{t: t, state: state})
				if plant != "" {
					defer delivery.Plant(plant)()
				}
				production := envLine(herokuApp(t, state, "shop").Config)
				var err error
				capture(t, func() { err = Deliver(w.cub, []string{"shop", "--staging"}, "Claude Code") })
				sets := herokuSets(herokuCalls(state))
				if plant == "" {
					if err == nil || !strings.Contains(err.Error(), "so staging is not sent there") || !strings.Contains(err.Error(), "Nothing was changed on Heroku.") || len(sets) != 0 {
						t.Errorf("not refused: %v\n%v", err, sets)
					}
					if envLine(herokuApp(t, state, "shop").Config) != production {
						t.Errorf("production was written")
					}
				}
				if plant != "" && len(sets) == 0 {
					t.Errorf("with staging-stage-unchecked planted nothing was written, so the check is not what refuses: %v", err)
				}
			})
		}
	}
}

// A staging delivery that fails says what Heroku may hold and how to send
// it again; carried on from cub mini set, it says the same and the set
// stands.
func TestStagingFailureSaysWhatHerokuHolds(t *testing.T) {
	w, state := newHerokuStaging(t)
	w.inFolder()
	w.answer("y\n")
	write(t, filepath.Join(state, "fail-config:set"), "", 0o644)
	var err error
	capture(t, func() { err = Deliver(w.cub, []string{"shop", "--staging"}, "") })
	if err == nil || !strings.Contains(err.Error(), "staging was not sent to Heroku app shop-staging: heroku config:set failed") ||
		!strings.Contains(err.Error(), "Heroku may hold some of staging's settings; check them with heroku config -a shop-staging. To send it again: cub mini deliver shop --staging") {
		t.Errorf("the failure: %v", err)
	}
	c, _ := hubClient(w.cub)
	out := capture(t, func() { carryStaging(c, "shop") })
	if !strings.Contains(out, "Staging was not sent to Heroku app shop-staging: heroku config:set failed") {
		t.Errorf("carried on from set:\n%s", out)
	}
	os.Remove(filepath.Join(state, "fail-config:set"))
	out = capture(t, func() { carryStaging(c, "shop") })
	if !strings.Contains(out, "Staging is live on Heroku app shop-staging: APP_BANNER, EDGE_CACHE_SECONDS changed") {
		t.Errorf("carried on once Heroku took it:\n%s", out)
	}
}

// A staging change made with cub mini set is carried on only after the
// person's yes. Before it, one line says staging is only in the hub and
// names the command for the yes, and Heroku is not asked anything; after a
// no, nothing is said or sent.
func TestStagingCarriedOnOnlyAfterTheYes(t *testing.T) {
	w, state := newHerokuStaging(t)
	w.inFolder()
	c, _ := hubClient(w.cub)
	if out := capture(t, func() { carryStaging(c, "shop") }); out != "" || herokuCalls(state) != "" {
		t.Errorf("with nothing kept: %q %s", out, herokuCalls(state))
	}
	if err := RememberHerokuApp(w.cub, "shop", w.folder, "shop", "shop-staging", false); err != nil {
		t.Fatal(err)
	}
	out := capture(t, func() { carryStaging(c, "shop") })
	if out != "Staging's change is in the hub; Heroku app shop-staging, the staging app, still has what it had. To send staging there from now on, say yes once, in a terminal of your own: cub mini deliver shop --staging\n" || herokuCalls(state) != "" {
		t.Errorf("before the yes: %q %s", out, herokuCalls(state))
	}
	w.answer("n\n")
	if err := Deliver(w.cub, []string{"shop", "--staging"}, ""); err == nil || !strings.Contains(err.Error(), "you said no") {
		t.Errorf("the no: %v", err)
	}
	before := herokuCalls(state)
	if out := capture(t, func() { carryStaging(c, "shop") }); out != "" || herokuCalls(state) != before {
		t.Errorf("after a no: %q", out)
	}
}

// An agent's own key, whose cub configuration is beside the person's, finds
// the yes the person gave, and sends staging.
func TestStagingTheAgentsOwnKeyFindsThePersonsYes(t *testing.T) {
	w, state := newHerokuStaging(t)
	w.inFolder()
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop", "--staging"}, ""); err != nil {
		t.Fatal(err)
	}
	person := os.Getenv("CUB_CONFIG")
	agent := person + "-agent-bot"
	if err := os.MkdirAll(agent, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", agent)
	w.set("stagingdata", strings.Replace(shopStaging, "=teal", "=coral", 1))
	aTerminal = func() bool { return false }
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--staging"}, "an agent's key") })
	if err != nil || herokuApp(t, state, "shop-staging").Config["APP_BANNER"] != "coral" {
		t.Errorf("the agent's own key: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(agent, "mini", "deliveries")); err == nil {
		t.Errorf("a record was written in the agent's configuration")
	}
}
