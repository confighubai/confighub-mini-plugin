package promote

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
)

// newVercelMoveWorld is an app connected from Heroku, whose production goes
// to the Heroku app shop and staging to shop-staging, and whose folder the
// person has now also linked to the Vercel project shop (prj_shop) with
// vercel link. The Heroku app holds two credentials, two config vars its
// add-ons set and one of Heroku's own; Vercel holds a credential of its
// own, SESSION_SECRET.
func newVercelMoveWorld(t *testing.T) (*deliveryWorld, string) {
	w, state := newHerokuStaging(t)
	a := herokuApp(t, state, "shop")
	a.Config["STRIPE_KEY"] = herokuStripe
	a.Config["REDIS_URL"] = "redis://h:r3dis@host:6379"
	a.Attached = []string{"REDIS"}
	(&herokuWorld{t: t, state: state}).app(a)
	w.inFolder()
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
		t.Fatal(err)
	}
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop", "--staging"}, ""); err != nil {
		t.Fatal(err)
	}
	aTerminal = func() bool { return false }
	w.linkVercel(t.TempDir())
	return w, state
}

// vercelSecretsShown is the values of the Vercel move world that must
// never be printed.
var vercelSecretsShown = append([]string{"kept-by-vercel"}, secretsShown...)

// vercelWrites is the vercel calls that change the project.
func (w *deliveryWorld) vercelWrites() []string {
	var out []string
	for _, l := range strings.Split(w.calls(), "\n") {
		if strings.HasPrefix(l, "env add") || strings.HasPrefix(l, "deploy") || strings.HasPrefix(l, "promote") {
			out = append(out, l)
		}
	}
	return out
}

func (w *deliveryWorld) linkVercelTo(projectID string) {
	write(w.t, filepath.Join(w.folder, ".vercel", "project.json"), `{"projectId":"`+projectID+`","orgId":"team_1"}`, 0o644)
}

// The line that copies Heroku's credentials to Vercel, one vercel env add a
// credential, reading the value from heroku config:get on standard input.
const vercelCopyLine = `c="$(heroku config:get SESSION_SECRET -a shop)" && printf %s "$c" | vercel env add SESSION_SECRET --environment production --sensitive --force --yes && c="$(heroku config:get STRIPE_KEY -a shop)" && printf %s "$c" | vercel env add STRIPE_KEY --environment production --sensitive --force --yes`

// --vercel --compare prints the move and does nothing: what goes to
// Vercel's production and what differs or is hidden there, what stays on
// Heroku by name, the line that copies the credentials straight from Heroku
// to Vercel, and that Heroku keeps running. Nothing is written to Vercel or
// Heroku, nothing is asked, and the record is as it was. Run by the
// person's shell with the stand-ins, the copy line carries each value
// whole, without the newline heroku config:get prints. Planted, a
// credential's value is printed, which this test sees.
func TestMoveToVercelCompareDescribesTheMove(t *testing.T) {
	for _, plant := range []string{"", "plan-shows-value"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, state := newVercelMoveWorld(t)
			write(t, filepath.Join(w.vercel, "env", "EDGE_CACHE_SECONDS"), "15", 0o644)
			write(t, filepath.Join(w.vercel, "env", "APP_BANNER"), "plum", 0o644)
			os.MkdirAll(filepath.Join(w.vercel, "sensitive"), 0o755)
			write(t, filepath.Join(w.vercel, "sensitive", "APP_BANNER"), "", 0o644)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			record, _ := os.ReadFile(recordPath(deliveryHome(), "http://127.0.0.1:9", "shop"))
			heroku := herokuCalls(state)
			var err error
			out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--vercel", "shop", "--compare"}, "") })
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			t.Logf("what the person sees:\n%s", out)
			for _, want := range []string{
				"Moving shop's production from Heroku app shop to Vercel project shop:",
				"1. The hub sends APP_BANNER, EDGE_CACHE_SECONDS to the production of Vercel project shop. EDGE_CACHE_SECONDS differs from what it holds now. APP_BANNER is hidden, as Vercel holds it as sensitive, and will be replaced.",
				"2. These stay on Heroku app shop, and the hub never sends them: the credentials SESSION_SECRET, STRIPE_KEY; what its add-ons set, DATABASE_URL, REDIS_URL; Heroku's own HEROKU_APP_NAME.",
				"3. To copy the credentials straight from Heroku to Vercel, without the hub seeing them, run this in your own terminal before production moves, in the app's folder, which is linked to Vercel project shop:\n   " + vercelCopyLine + "\n",
				"DATABASE_URL, REDIS_URL are left out: they point to Heroku's add-ons, such as its database, and Vercel needs its own, for example a database from the Vercel Marketplace. Add them to Vercel project shop and set them there.",
				"4. Heroku app shop keeps running, with its config vars, until you remove it.",
				"Staging still goes to Heroku app shop-staging; only production moves.",
			} {
				if plant == "" && !strings.Contains(out, want) {
					t.Errorf("missing %q", want)
				}
			}
			shown := false
			for _, never := range append([]string{"plum"}, vercelSecretsShown...) {
				shown = shown || strings.Contains(out, never)
			}
			if plant == "" && shown {
				t.Errorf("a value was printed:\n%s", out)
			}
			if plant != "" && !shown {
				t.Errorf("with plan-shows-value planted no value was printed")
			}
			after, _ := os.ReadFile(recordPath(deliveryHome(), "http://127.0.0.1:9", "shop"))
			if string(after) != string(record) || len(w.vercelWrites()) > 0 || strings.Contains(strings.TrimPrefix(herokuCalls(state), heroku), "config:set") {
				t.Errorf("compare changed something: record %v, vercel %v, heroku %s", string(after) != string(record), w.vercelWrites(), herokuCalls(state))
			}
			if plant != "" {
				return
			}
			// The person runs the line in their own shell. A read from
			// Heroku that fails stops it before anything is set on Vercel,
			// so that no credential is set empty.
			path := "PATH=" + filepath.Dir(vercelBin()) + ":" + filepath.Dir(herokuBin()) + ":" + os.Getenv("PATH")
			failed := exec.Command("sh", "-c", vercelCopyLine)
			failed.Dir = w.folder
			failed.Env = append(os.Environ(), path, "HEROKU_TEST_FAIL_CONFIG_GET=1")
			before := fmt.Sprint(w.vercelEnv("env"))
			if failed.Run() == nil {
				t.Errorf("a failed read from Heroku did not stop the copy line")
			}
			if fmt.Sprint(w.vercelEnv("env")) != before || len(w.vercelWrites()) > 0 {
				t.Errorf("a failed read from Heroku still set a credential on Vercel")
			}
			sh := exec.Command("sh", "-c", vercelCopyLine)
			sh.Dir = w.folder
			sh.Env = append(os.Environ(), path)
			if b, err := sh.CombinedOutput(); err != nil {
				t.Fatalf("the copy line failed: %v\n%s", err, b)
			}
			env := w.vercelEnv("env")
			if env["STRIPE_KEY"] != herokuStripe || env["SESSION_SECRET"] != "kept-by-heroku" {
				t.Errorf("the copy line did not carry the values whole: STRIPE_KEY %t, SESSION_SECRET %t", env["STRIPE_KEY"] == herokuStripe, env["SESSION_SECRET"] == "kept-by-heroku")
			}
		})
	}
}

// Moving production to Vercel is the person's step: from an agent's
// session it is refused, and the record still sends to Heroku. Planted, the
// agent's name is kept.
func TestMoveToVercelIsRefusedInAnAgentsSession(t *testing.T) {
	for _, plant := range []string{"", "agent-names-vercel"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, _ := newVercelMoveWorld(t)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			err := Deliver(w.cub, []string{"shop", "--vercel", "shop", "--yes"}, "Claude Code")
			r := readDeliveryRecord("http://127.0.0.1:9", "shop")
			if plant == "" && (err == nil || !strings.Contains(err.Error(), "moving shop's production to Vercel project shop is your step, in your own terminal; this runs in Claude Code, so nothing was sent. In a terminal of your own: cub mini deliver shop --vercel shop") || r.host() != "Heroku" || r.Answer != "yes") {
				t.Errorf("an agent moved production: %v, %s %q", err, r.host(), r.Answer)
			}
			if plant != "" && r.host() != "Vercel" {
				t.Errorf("with agent-names-vercel planted the agent's name was still refused: %v", err)
			}
			if len(w.vercelWrites()) > 0 {
				t.Errorf("an agent's session wrote to Vercel: %v", w.vercelWrites())
			}
		})
	}
}

// Vercel deploys the code in the app's folder, so the folder must be linked
// to the project named: with no link, a link to another project, or a name
// Vercel describes as another project than the linked one, nothing is sent
// and the record still sends to Heroku.
func TestMoveToVercelNeedsTheFolderLinkedToTheProjectNamed(t *testing.T) {
	for _, c := range []struct{ name, link, project, want string }{
		{"no link", "", "shop", "is not linked to a Vercel project, and Vercel deploys the code in it: run vercel link in it first, choosing shop. Nothing was sent"},
		{"linked to another project", "prj_other", "shop", "is linked to another Vercel project than shop, the one you named. Nothing was sent. Run vercel link in it again, choosing shop"},
		{"another project named", "prj_shop", "shop-next", "is linked to another Vercel project than shop-next, the one you named. Nothing was sent"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, _ := newVercelMoveWorld(t)
			if c.link == "" {
				os.RemoveAll(filepath.Join(w.folder, ".vercel"))
			} else {
				w.linkVercelTo(c.link)
			}
			for _, compare := range []bool{false, true} {
				args := []string{"shop", "--vercel", c.project, "--yes"}
				if compare {
					args = []string{"shop", "--vercel", c.project, "--compare"}
				}
				err := Deliver(w.cub, args, "")
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("%v: %v", args, err)
				}
			}
			if r := readDeliveryRecord("http://127.0.0.1:9", "shop"); r.host() != "Heroku" || r.Answer != "yes" {
				t.Errorf("a refused --vercel changed the record: %s %q", r.host(), r.Answer)
			}
			if len(w.vercelWrites()) > 0 {
				t.Errorf("a refused move wrote to Vercel: %v", w.vercelWrites())
			}
		})
	}
}

// --vercel names production's host, so it goes with neither another host
// nor --staging.
func TestVercelGoesWithNoOtherHost(t *testing.T) {
	w, _ := newVercelMoveWorld(t)
	for _, args := range [][]string{
		{"shop", "--vercel", "shop", "--fly", "shop-fly"},
		{"shop", "--vercel", "shop", "--unikraft", "shop"},
		{"shop", "--vercel", "shop", "--heroku", "shop"},
		{"shop", "--vercel", "shop", "--staging"},
	} {
		err := Deliver(w.cub, args, "")
		if err == nil || !strings.Contains(err.Error(), "Nothing was sent") || !(strings.Contains(err.Error(), "name one host: --heroku APP, --fly APP, --vercel PROJECT or --unikraft SERVICE") || strings.Contains(err.Error(), "staging does not go there")) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if r := readDeliveryRecord("http://127.0.0.1:9", "shop"); r.host() != "Heroku" {
		t.Errorf("a refused --vercel changed the record: %s", r.host())
	}
	if len(w.vercelWrites()) > 0 {
		t.Errorf("a refused --vercel wrote to Vercel: %v", w.vercelWrites())
	}
}

// The person moves production to Vercel with --vercel, at a terminal, in a
// folder that has both a Heroku Git remote and a Vercel link: the question
// says it is a move from Heroku and that Vercel deploys the folder's code,
// the approved settings land in Vercel's production, a deployment is made
// and promoted, Vercel's own credential is left alone, and Heroku is not
// written. A later approval goes to Vercel without asking again; staging
// still goes to the Heroku staging app. No credential's value is printed
// anywhere.
func TestMoveFromHerokuToVercel(t *testing.T) {
	w, state := newVercelMoveWorld(t)
	herokuBefore := envLine(herokuApp(t, state, "shop").Config)
	dir := readDeliveryRecord("http://127.0.0.1:9", "shop").Dir
	var outs []string
	var err error
	w.answer("y\n")
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--vercel", "shop"}, "") })
	outs = append(outs, out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Logf("what the person sees:\n%s", out)
	for _, want := range []string{
		"Moving shop's production from Heroku app shop to Vercel project shop:",
		"1. The hub sends APP_BANNER, EDGE_CACHE_SECONDS to the production of Vercel project shop. APP_BANNER, EDGE_CACHE_SECONDS are not there yet.",
		vercelCopyLine,
		"Send shop's approved production settings to Vercel project shop, now and each time you approve a change from now on? It sends APP_BANNER, EDGE_CACHE_SECONDS, and no credential. This moves production from Heroku app shop to Vercel: each time, Vercel deploys the code in the app's folder, " + dir + ", to production with them. [y/N]",
		"Live on Vercel project shop: APP_BANNER, EDGE_CACHE_SECONDS changed (deployment dpl_1). The project now holds the 2 settings you approved.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if got := w.live(); got["APP_BANNER"] != "tangerine" || got["EDGE_CACHE_SECONDS"] != "60" || got["SESSION_SECRET"] != "kept-by-vercel" {
		t.Errorf("production serves %v", got)
	}
	if r := readDeliveryRecord("http://127.0.0.1:9", "shop"); r.host() != "Vercel" || r.Answer != "yes" || !r.Vercel.Named || r.Vercel.ProjectID != "prj_shop" || r.Heroku == nil || r.Heroku.Staging != "shop-staging" {
		t.Errorf("record: %s %q %+v %+v", r.host(), r.Answer, r.Vercel, r.Heroku)
	}
	// A later approval goes to Vercel, not Heroku, asking nothing.
	aTerminal = func() bool { return false }
	w.approving(5, shopFive)
	out = capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	outs = append(outs, out)
	if err != nil || !strings.Contains(out, "Live on Vercel project shop: EDGE_CACHE_SECONDS changed (deployment dpl_2).") || w.live()["EDGE_CACHE_SECONDS"] != "30" {
		t.Errorf("the later approval: %v\n%s", err, out)
	}
	if got := envLine(herokuApp(t, state, "shop").Config); got != herokuBefore {
		t.Errorf("Heroku was written: %s", got)
	}
	// Staging still goes to the Heroku staging app, which an agent may send.
	w.set("stagingdata", strings.Replace(shopStaging, "APP_BANNER=teal", "APP_BANNER=coral", 1))
	out = capture(t, func() { err = Deliver(w.cub, []string{"shop", "--staging"}, "Claude Code") })
	outs = append(outs, out)
	if err != nil || herokuApp(t, state, "shop-staging").Config["APP_BANNER"] != "coral" {
		t.Errorf("staging: %v\n%s", err, out)
	}
	for _, o := range outs {
		for _, never := range vercelSecretsShown {
			if strings.Contains(o, never) {
				t.Errorf("%q was printed:\n%s", never, o)
			}
		}
	}
}

// Once production moved to the Vercel project the person named, a folder
// linked again to another project is not followed: nothing is sent, and
// the person is asked to say yes to the new one in their own terminal.
func TestMovedToVercelRefusesAFolderLinkedElsewhere(t *testing.T) {
	w, _ := newVercelMoveWorld(t)
	if err := Deliver(w.cub, []string{"shop", "--vercel", "shop", "--yes"}, ""); err != nil {
		t.Fatal(err)
	}
	before := len(w.vercelWrites())
	w.linkVercelTo("prj_other")
	err := Deliver(w.cub, []string{"shop"}, "")
	if err == nil || !strings.Contains(err.Error(), "shop's folder is now linked to another Vercel project than the one you said yes to, Vercel project shop. Nothing was sent.") {
		t.Errorf("a relinked folder: %v", err)
	}
	if len(w.vercelWrites()) != before {
		t.Errorf("a relinked folder was sent to: %v", w.vercelWrites()[before:])
	}
}
