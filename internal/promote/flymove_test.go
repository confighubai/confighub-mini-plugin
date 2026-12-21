package promote

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
)

func (w *deliveryWorld) fleet() []fakeMachine {
	var ms []fakeMachine
	b, _ := os.ReadFile(filepath.Join(w.fly, "machines.json"))
	if err := json.Unmarshal(b, &ms); err != nil {
		w.t.Fatal(err)
	}
	return ms
}

func (w *deliveryWorld) setFleet(ms []fakeMachine) {
	b, _ := json.Marshal(ms)
	write(w.t, filepath.Join(w.fly, "machines.json"), string(b), 0o644)
}

func (w *deliveryWorld) flyCalls() string {
	b, _ := os.ReadFile(filepath.Join(w.fly, "calls"))
	return string(b)
}

// twoMachines gives the Fly app two Machines, as fly launch makes them: the
// first runs, the second is stopped, on standby.
func (w *deliveryWorld) twoMachines() {
	w.machines(2)
	ms := w.fleet()
	ms[1].State = "stopped"
	w.setFleet(ms)
}

// A Fly app with two Machines, one running and one stopped on standby: the
// delivery gives each the approved settings, one at a time, and the stopped
// one stays stopped. Planted, delivering to the first Machine only, or
// starting the standby, is seen by this test.
func TestFlyDeliversToEveryMachineAndLeavesTheStandbyStopped(t *testing.T) {
	for _, plant := range []string{"", "first-machine-only", "standby-started"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w := newDeliveryWorld(t, "Fly")
			w.inFolder()
			w.twoMachines()
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			w.answer("y\n")
			var err error
			out := capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			ms := w.fleet()
			both := envLine(ms[0].Config.Env) == "APP_BANNER=tangerine CONFIGHUB_REVISION=4 EDGE_CACHE_SECONDS=60 PRIMARY_REGION=fra" && envLine(ms[1].Config.Env) == envLine(ms[0].Config.Env)
			standby := ms[0].State == "started" && ms[1].State == "stopped"
			switch plant {
			case "":
				if !both || !standby {
					t.Errorf("Machines hold %s (%s) and %s (%s)", envLine(ms[0].Config.Env), ms[0].State, envLine(ms[1].Config.Env), ms[1].State)
				}
				for _, want := range []string{
					"Its 2 Machines take them one at a time; a stopped one, which Fly keeps on standby, stays stopped. [y/N]",
					"Live on Fly app shop-fly: APP_BANNER, EDGE_CACHE_SECONDS changed (Machines 1234…, aaaa…). The Machines now hold the 2 settings you approved.",
					"Machine aaaa… stays stopped, as Fly keeps it on standby until traffic needs it.",
				} {
					if !strings.Contains(out, want) {
						t.Errorf("missing %q in:\n%s", want, out)
					}
				}
				if !strings.Contains(w.flyCalls(), "machine update aaaa567890abc1 --app shop-fly") || !strings.Contains(w.flyCalls(), "--skip-start") {
					t.Errorf("the standby was not updated without starting it:\n%s", w.flyCalls())
				}
			case "first-machine-only":
				if both {
					t.Errorf("with first-machine-only planted both Machines were still updated")
				}
			case "standby-started":
				if standby {
					t.Errorf("with standby-started planted the standby still stayed stopped")
				}
			}
		})
	}
}

// Compare reads every Machine: Machines that do not agree are drift, naming
// the one that differs, never a value; once delivered, they hold what was
// approved.
func TestFlyCompareNamesTheMachineThatDiffers(t *testing.T) {
	w := newDeliveryWorld(t, "Fly")
	w.inFolder()
	w.twoMachines()
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
		t.Fatal(err)
	}
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--compare"}, "") })
	if err != nil || !strings.Contains(out, "Fly app shop-fly's Machines 1234…, aaaa… hold the 2 settings you approved (revision 4).") {
		t.Errorf("clean compare: %v\n%s", err, out)
	}
	ms := w.fleet()
	ms[1].Config.Env["EDGE_CACHE_SECONDS"] = "5"
	w.setFleet(ms)
	before := w.flyCalls()
	err = Deliver(w.cub, []string{"shop", "--compare"}, "")
	if err == nil || !strings.Contains(err.Error(), "Fly app shop-fly's Machines 1234…, aaaa… do not hold what was approved for production (revision 4): on Machine aaaa…, EDGE_CACHE_SECONDS differs. Nothing was written.") || strings.Contains(err.Error(), "=5") {
		t.Errorf("drift: %v", err)
	}
	if strings.Contains(strings.TrimPrefix(w.flyCalls(), before), "update") {
		t.Errorf("compare wrote to Fly")
	}
	// Delivering again makes the Machine that differs agree, and leaves the
	// other as it is.
	before = w.flyCalls()
	out = capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
	sent := strings.TrimPrefix(w.flyCalls(), before)
	if err != nil || w.fleet()[1].Config.Env["EDGE_CACHE_SECONDS"] != "60" || strings.Contains(sent, "update 1234567890abc0") || w.fleet()[1].State != "stopped" {
		t.Errorf("redelivery: %v\n%s\n%s", err, out, sent)
	}
}

// The set of Machines must stay as it was read: a Machine Fly adds part way
// through stops the delivery, and the state says which Machine holds what.
func TestFlyStopsWhenTheMachinesChange(t *testing.T) {
	w := newDeliveryWorld(t, "Fly")
	w.inFolder()
	w.twoMachines()
	added := w.fleet()[0]
	added.ID = "bbbb567890abc2"
	b, _ := json.Marshal(added)
	write(t, filepath.Join(w.fly, "add-after-update"), string(b), 0o644)
	w.answer("y\n")
	err := Deliver(w.cub, []string{"shop"}, "")
	if err == nil || !strings.Contains(err.Error(), "the Fly app shop-fly's Machines changed: it has Machines 1234…, aaaa…, bbbb… where it had Machines 1234…, aaaa…; deliver again once they stay as they are") {
		t.Fatalf("not stopped: %v", err)
	}
	if got := delivery.HostState(err); got != "Machine 1234… may hold some of them. Machine aaaa… still holds what it held before. Check them with flyctl machines list --app shop-fly." {
		t.Errorf("state: %q", got)
	}
	if strings.Contains(w.flyCalls(), "update aaaa") {
		t.Errorf("the delivery went on:\n%s", w.flyCalls())
	}
}

// An app on Fly with two Machines starts from their settings when they
// agree, and connects nothing when they do not, naming the Machines.
func TestStartFromFlyWithTwoMachines(t *testing.T) {
	w := newDeliveryWorld(t, "Fly")
	w.twoMachines()
	h, err := ReadHostStart(w.folder)
	if err != nil || envLine(h.Production) != "PRIMARY_REGION=fra" {
		t.Fatalf("two Machines that agree: %+v %v", h, err)
	}
	ms := w.fleet()
	ms[1].Config.Env["APP_BANNER"] = "indigo"
	w.setFleet(ms)
	_, err = ReadHostStart(w.folder)
	if err == nil || !strings.Contains(err.Error(), "nothing was connected") || !strings.Contains(err.Error(), "Machines 1234…, aaaa… do not run with the same APP_BANNER") {
		t.Errorf("two Machines that differ: %v", err)
	}
}

// moveWorld is an app connected from Heroku, whose production goes to the
// Heroku app shop and staging to shop-staging, and whose folder now also
// has the fly.toml of the Fly app shop-fly, with two Machines, made by fly
// launch. The Heroku app holds two credentials, two config vars its add-ons
// set and one of Heroku's own.
func newMoveWorld(t *testing.T) (*deliveryWorld, string) {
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
	w.linkFly(t.TempDir())
	w.twoMachines()
	return w, state
}

// secretsShown is the credential values of the move world that must never
// be printed.
var secretsShown = []string{herokuStripe, "kept-by-heroku", "p4ss", "r3dis", "s3cr3t-value-4", "secret://ssm", "st4ging", "tangerine"}

// Moving production to Fly is the person's step: from an agent's session it
// is refused, and the record still sends to Heroku. Planted, the agent's
// name is kept.
func TestMoveToFlyIsRefusedInAnAgentsSession(t *testing.T) {
	for _, plant := range []string{"", "agent-names-fly"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, _ := newMoveWorld(t)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			err := Deliver(w.cub, []string{"shop", "--fly", "shop-fly", "--yes"}, "Claude Code")
			r := readDeliveryRecord("http://127.0.0.1:9", "shop")
			if plant == "" && (err == nil || !strings.Contains(err.Error(), "moving shop's production to Fly app shop-fly is your step, in your own terminal; this runs in Claude Code, so nothing was sent. In a terminal of your own: cub mini deliver shop --fly shop-fly") || r.host() != "Heroku" || r.Answer != "yes") {
				t.Errorf("an agent moved production: %v, %s %q", err, r.host(), r.Answer)
			}
			if plant != "" && r.host() != "Fly" {
				t.Errorf("with agent-names-fly planted the agent's name was still refused: %v", err)
			}
			if strings.Contains(w.flyCalls(), "update") {
				t.Errorf("an agent's session wrote to Fly:\n%s", w.flyCalls())
			}
		})
	}
}

// --fly --compare prints the move and does nothing: what goes to Fly and
// what differs there, what stays on Heroku by name, the line that copies
// the credentials straight from Heroku to Fly, and that Heroku keeps
// running. Nothing is written to Fly or Heroku, nothing is asked, and the
// record is as it was. Planted, a credential's value is printed, which this
// test sees.
func TestMoveToFlyCompareDescribesTheMove(t *testing.T) {
	for _, plant := range []string{"", "plan-shows-value"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, state := newMoveWorld(t)
			ms := w.fleet()
			for i := range ms {
				ms[i].Config.Env["EDGE_CACHE_SECONDS"] = "15"
			}
			w.setFleet(ms)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			record, _ := os.ReadFile(recordPath(deliveryHome(), "http://127.0.0.1:9", "shop"))
			heroku := herokuCalls(state)
			var err error
			out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--fly", "shop-fly", "--compare"}, "") })
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			t.Logf("what the person sees:\n%s", out)
			for _, want := range []string{
				"Moving shop's production from Heroku app shop to Fly app shop-fly:",
				"1. The hub sends APP_BANNER, EDGE_CACHE_SECONDS to Fly app shop-fly. EDGE_CACHE_SECONDS differs from what its 2 Machines hold now. APP_BANNER is not there yet.",
				"2. These stay on Heroku app shop, and the hub never sends them: the credentials SESSION_SECRET, STRIPE_KEY; what its add-ons set, DATABASE_URL, REDIS_URL; Heroku's own HEROKU_APP_NAME.",
				flyCopyLine,
				"DATABASE_URL, REDIS_URL are left out: they point to Heroku's add-ons, such as its database, and Fly needs its own. Attach them to shop-fly and set them there.",
				"4. Heroku app shop keeps running, with its config vars, until you remove it.",
				"Staging still goes to Heroku app shop-staging; only production moves.",
			} {
				if plant == "" && !strings.Contains(out, want) {
					t.Errorf("missing %q", want)
				}
			}
			shown := false
			for _, never := range secretsShown {
				shown = shown || strings.Contains(out, never)
			}
			if plant == "" && shown {
				t.Errorf("a value was printed:\n%s", out)
			}
			if plant != "" && !shown {
				t.Errorf("with plan-shows-value planted no value was printed")
			}
			after, _ := os.ReadFile(recordPath(deliveryHome(), "http://127.0.0.1:9", "shop"))
			if string(after) != string(record) || strings.Contains(w.flyCalls(), "update") || strings.Contains(strings.TrimPrefix(herokuCalls(state), heroku), "config:set") {
				t.Errorf("compare changed something: record %v, fly %s, heroku %s", string(after) != string(record), w.flyCalls(), herokuCalls(state))
			}
			if plant != "" {
				return
			}
			// The person runs the line in their own shell, with a fly that
			// keeps what it was given. A read from Heroku that fails stops
			// it before fly runs, so that no credential is set empty.
			bin := t.TempDir()
			got := filepath.Join(bin, "got")
			write(t, filepath.Join(bin, "fly"), "#!/bin/sh\nprintf '%s\\n' \"$@\" > \""+got+"\"\n", 0o755)
			path := "PATH=" + bin + ":" + filepath.Dir(herokuBin()) + ":" + os.Getenv("PATH")
			failed := exec.Command("sh", "-c", flyCopyLine)
			failed.Env = append(os.Environ(), path, "HEROKU_TEST_FAIL_CONFIG_GET=1")
			if failed.Run() == nil {
				t.Errorf("a failed read from Heroku did not stop the copy line")
			}
			if _, err := os.Stat(got); err == nil {
				t.Errorf("a failed read from Heroku still ran fly secrets set")
			}
			sh := exec.Command("sh", "-c", flyCopyLine)
			sh.Env = append(os.Environ(), path)
			if b, err := sh.CombinedOutput(); err != nil {
				t.Fatalf("the copy line failed: %v\n%s", err, b)
			}
			args, _ := os.ReadFile(got)
			if string(args) != "secrets\nset\nSESSION_SECRET=kept-by-heroku\nSTRIPE_KEY="+herokuStripe+"\n-a\nshop-fly\n" {
				t.Errorf("fly was not given each value whole:\n%s", strings.ReplaceAll(strings.ReplaceAll(string(args), herokuStripe, "<stripe>"), "kept-by-heroku", "<session>"))
			}
		})
	}
}

// The person moves production to Fly with --fly and --yes, in a folder that
// has both a Heroku Git remote and a fly.toml: both Machines take the
// approved settings, the standby stays stopped, and Heroku is not written. A
// later approval goes to Fly, without asking again; staging still goes to
// the Heroku staging app. No credential's value is printed anywhere.
// The line that copies Heroku's credentials to Fly: each read into a shell
// variable, then one fly secrets set.
const flyCopyLine = `c1="$(heroku config:get SESSION_SECRET -a shop)" && c2="$(heroku config:get STRIPE_KEY -a shop)" && fly secrets set SESSION_SECRET="$c1" STRIPE_KEY="$c2" -a shop-fly`

func TestMoveFromHerokuToFly(t *testing.T) {
	w, state := newMoveWorld(t)
	herokuBefore := envLine(herokuApp(t, state, "shop").Config)
	var outs []string
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--fly", "shop-fly", "--yes"}, "") })
	outs = append(outs, out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Logf("what the person sees:\n%s", out)
	for _, want := range []string{
		"Moving shop's production from Heroku app shop to Fly app shop-fly:",
		"-a shop-fly\n",
		"Live on Fly app shop-fly: APP_BANNER, EDGE_CACHE_SECONDS changed (Machines 1234…, aaaa…). The Machines now hold the 2 settings you approved.",
		"Machine aaaa… stays stopped",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	ms := w.fleet()
	if envLine(ms[0].Config.Env) != "APP_BANNER=tangerine CONFIGHUB_REVISION=4 EDGE_CACHE_SECONDS=60 PRIMARY_REGION=fra" || envLine(ms[1].Config.Env) != envLine(ms[0].Config.Env) || ms[1].State != "stopped" {
		t.Errorf("Machines hold %s and %s (%s)", envLine(ms[0].Config.Env), envLine(ms[1].Config.Env), ms[1].State)
	}
	if r := readDeliveryRecord("http://127.0.0.1:9", "shop"); r.host() != "Fly" || r.Answer != "yes" || !r.Fly.Named || r.Heroku == nil || r.Heroku.Staging != "shop-staging" {
		t.Errorf("record: %s %q %+v %+v", r.host(), r.Answer, r.Fly, r.Heroku)
	}
	// A later approval goes to Fly, not Heroku, asking nothing.
	w.approving(5, shopFive)
	out = capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	outs = append(outs, out)
	if err != nil || !strings.Contains(out, "Live on Fly app shop-fly: EDGE_CACHE_SECONDS changed (Machines 1234…, aaaa…).") || w.fleet()[1].Config.Env["EDGE_CACHE_SECONDS"] != "30" {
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
		for _, never := range secretsShown {
			if strings.Contains(o, never) {
				t.Errorf("%q was printed:\n%s", never, o)
			}
		}
	}
}

// --fly names production's host, so it goes with neither another host nor
// --staging.
func TestFlyGoesWithNoOtherHost(t *testing.T) {
	w, _ := newMoveWorld(t)
	for _, args := range [][]string{
		{"shop", "--fly", "shop-fly", "--heroku", "shop"},
		{"shop", "--fly", "shop-fly", "--unikraft", "shop"},
		{"shop", "--fly", "shop-fly", "--staging"},
	} {
		err := Deliver(w.cub, args, "")
		if err == nil || !strings.Contains(err.Error(), "Nothing was sent") || !(strings.Contains(err.Error(), "name one host: --heroku APP, --fly APP, --vercel PROJECT or --unikraft SERVICE") || strings.Contains(err.Error(), "staging does not go there")) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if r := readDeliveryRecord("http://127.0.0.1:9", "shop"); r.host() != "Heroku" {
		t.Errorf("a refused --fly changed the record: %s", r.host())
	}
	if strings.Contains(notLinked{"shop", "/x"}.Error(), "--fly APP") == false {
		t.Errorf("notLinked does not name --fly: %s", notLinked{"shop", "/x"}.Error())
	}
}
