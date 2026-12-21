package promote

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
)

// A world for delivery: a hub in which shop's production has an approved
// revision, an app folder linked to a host, and stand-ins for the vercel
// and flyctl commands that keep their state in files. Starters are off.
type deliveryWorld struct {
	t                    *testing.T
	cub, answers, folder string
	vercel, fly          string
	rev                  int
}

// hubPatterns are the cub calls a delivery makes, each answered from a file
// the test rewrites as production changes.
var hubPatterns = []struct{ file, pattern string }{
	{"context", "context list -o json"},
	{"unitget", "unit get --space shop-live app -o json"},
	{"unitlist", "unit list --space shop-live -o json"},
	{"revs", "revision list app --space shop-live -o json"},
	{"orders", "changeorder list -o json"},
	{"connect", "changeorder get --space shop-live connect"},
	{"order", "changeorder get --space shop-base"},
	{"released", "revision list --space shop-live app --change-order"},
	{"attestations", "attestation list --space shop-base"},
	{"data", "revision data app"},
	{"ownlive", "unit mutation-sources app --space shop-live"},
	{"ownbase", "unit mutation-sources app --space shop-base"},
	{"baseunit", "unit get --space shop-base app"},
	{"basedata", "unit data app --space shop-base"},
	{"upstream", "unit list --space * --where UnitID = 'p1'"},
	{"patternunit", "unit get --space pattern-web web-service"},
	{"patterndata", "unit data web-service --space pattern-web"},
	{"livedata", "unit data --space shop-live app"},
}

const (
	shopFour = "PORT=8080\nAPP_BANNER=tangerine\nEDGE_CACHE_SECONDS=60\nSESSION_SECRET=s3cr3t-value-4\nAPI_TOKEN=secret://ssm/shop/token\nconfigHub.configName=app\n"
	shopFive = "PORT=8080\nAPP_BANNER=tangerine\nEDGE_CACHE_SECONDS=30\nSESSION_SECRET=s3cr3t-value-4\nAPI_TOKEN=secret://ssm/shop/token\nconfigHub.configName=app\n"
)

func newDeliveryWorld(t *testing.T, host string) *deliveryWorld {
	t.Helper()
	t.Setenv(startersSetting, "")
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", "")
	dir := t.TempDir()
	w := &deliveryWorld{t: t, answers: filepath.Join(dir, "answers"), folder: filepath.Join(dir, "shop")}
	for _, d := range []string{w.answers, w.folder} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var b strings.Builder
	b.WriteString("#!/bin/sh\ncase \"$*\" in\n")
	for _, p := range hubPatterns {
		f := filepath.Join(w.answers, p.file)
		fmt.Fprintf(&b, "  *%q*) [ -f %q.fail ] && exit 1; cat %q;;\n", p.pattern, f, f)
	}
	b.WriteString("  *) echo \"no answer for: $*\" >&2; exit 1;;\nesac\n")
	w.cub = filepath.Join(dir, "cub")
	write(t, w.cub, b.String(), 0o755)
	w.set("context", `[{"name":"owner","coordinate":{"serverURL":"http://127.0.0.1:9"}}]`)
	w.set("unitlist", `[{"Unit":{"Slug":"app"}}]`)
	write(t, filepath.Join(w.answers, "connect.fail"), "", 0o644)
	write(t, filepath.Join(w.answers, "connect"), "", 0o644)
	// What the app set itself: production's own values; PORT is the
	// pattern's default, which it does not set.
	w.set("ownlive", `[{"PathMutationMap":{"APP_BANNER":{"Protected":true},"EDGE_CACHE_SECONDS":{"Protected":true},"SESSION_SECRET":{"Protected":true},"API_TOKEN":{"Protected":true}}}]`)
	w.set("ownbase", `[]`)
	w.set("baseunit", `{"Unit":{"ToolchainType":"AppConfig/Env","UpstreamUnitID":"p1"}}`)
	w.set("basedata", "PORT=8080\nconfigHub.configName=app\n")
	w.set("upstream", `[{"Space":{"Slug":"pattern-web"},"Unit":{"Slug":"web-service"}}]`)
	w.set("patternunit", `{"Unit":{"ToolchainType":"AppConfig/Env"}}`)
	w.set("patterndata", "PORT=8080\nLOG_LEVEL=info\nconfigHub.configName=app\n")
	w.release(4, shopFour, true)

	t.Setenv("CUB_CONFIG", filepath.Join(dir, "config"))
	t.Setenv("CUB_CONTEXT", "owner")
	write(t, filepath.Join(w.folder, ".confighub-app"), "shop\n", 0o644)
	switch host {
	case "Vercel":
		w.linkVercel(dir)
	case "Fly":
		w.linkFly(dir)
	}
	wasWaiting := waitingNow
	waitingNow = func(cubclient.Client) ([]waitingOrder, []map[string]any, error) { return nil, nil, nil }
	t.Cleanup(func() { waitingNow = wasWaiting })
	wasTerminal, wasIn := aTerminal, os.Stdin
	aTerminal = func() bool { return false }
	t.Cleanup(func() { aTerminal, os.Stdin = wasTerminal, wasIn })
	return w
}

// linkVercel links the folder to the Vercel project shop (prj_shop) by its
// .vercel/project.json, as vercel link leaves it, and puts the vercel
// stand-in, which keeps its state in dir, in place. Vercel holds one
// credential already.
func (w *deliveryWorld) linkVercel(dir string) {
	t := w.t
	w.vercel = filepath.Join(dir, "vercel-state")
	os.MkdirAll(filepath.Join(w.vercel, "env"), 0o755)
	os.MkdirAll(filepath.Join(w.folder, ".vercel"), 0o755)
	write(t, filepath.Join(w.folder, ".vercel", "project.json"), `{"projectId":"prj_shop","orgId":"team_1"}`, 0o644)
	// A credential Vercel already holds, which a delivery never touches.
	write(t, filepath.Join(w.vercel, "env", "SESSION_SECRET"), "kept-by-vercel", 0o644)
	bin := filepath.Join(dir, "bin", "vercel")
	os.MkdirAll(filepath.Dir(bin), 0o755)
	write(t, bin, fakeVercel(w.vercel), 0o755)
	was := vercelBin
	vercelBin = func() string { return bin }
	t.Cleanup(func() { vercelBin = was })
}

// linkFly links the folder to the Fly app shop-fly by its fly.toml, with one
// Machine, and puts the flyctl stand-in, which keeps its state in dir, in
// place.
func (w *deliveryWorld) linkFly(dir string) {
	t := w.t
	w.fly = filepath.Join(dir, "fly-state")
	os.MkdirAll(w.fly, 0o755)
	write(t, filepath.Join(w.folder, "fly.toml"), "app = \"shop-fly\"\nprimary_region = \"fra\"\n", 0o644)
	w.machines(1)
	bin := filepath.Join(dir, "bin", "flyctl")
	os.MkdirAll(filepath.Dir(bin), 0o755)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	write(t, bin, fmt.Sprintf("#!/bin/sh\n%s=%q exec %q \"$@\"\n", fakeFlyState, w.fly, exe), 0o755)
	was, wasWait := flyBin, flyWait
	flyBin, flyWait = func() string { return bin }, func() {}
	t.Cleanup(func() { flyBin, flyWait = was, wasWait })
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func (w *deliveryWorld) set(file, content string) {
	write(w.t, filepath.Join(w.answers, file), content, 0o644)
}

// release makes rev production's head, brought by the order
// shop-base/upload-REV, approved by the owner when approved is set.
func (w *deliveryWorld) release(rev int, data string, approved bool) {
	w.rev = rev
	order := fmt.Sprintf("upload-%d", rev)
	w.set("unitget", fmt.Sprintf(`{"Unit":{"SpaceID":"prod","HeadRevisionID":"live%d","HeadRevisionNum":%d}}`, rev, rev))
	w.set("revs", fmt.Sprintf(`[{"Revision":{"RevisionNum":%d,"ChangeOrders":{"oid%d":""}}}]`, rev, rev))
	w.set("orders", fmt.Sprintf(`[{"ChangeOrder":{"ChangeOrderID":"oid%d","SpaceSlug":"shop-base","Slug":"%s"}}]`, rev, order))
	w.set("order", fmt.Sprintf(`{"ChangeOrder":{"State":"Released","Stage":"Completed","ChangeOrderID":"oid%d","Promotions":[{"Stage":"live","SpaceIDs":["prod"],"PromotedAt":"2026-11-16T08:00:00Z"}],"PromotionOverrides":[],"ChangeWorkflow":{"Stages":[{"Name":"live","Prerequisites":["approval"]}],"AttestationPrerequisites":[{"Name":"approval","FromUserIDs":["owner"]}]}}}`, rev))
	w.set("released", fmt.Sprintf(`[{"Revision":{"RevisionID":"live%d","RevisionNum":%d,"DataHash":"h"}}]`, rev, rev))
	attestations := "[]"
	if approved {
		attestations = fmt.Sprintf(`[{"Attestation":{"AttestationID":"a%d","ChangeOrderID":"oid%d","Type":"Approval","Result":"Pass","UserID":"owner","Claims":{"confighub.com/change-order":"shop-base/%s","confighub.com/read":"read","confighub.com/read-against":"shop-live:app@%d"}}}]`, rev, rev, order, rev-1)
	}
	w.set("attestations", attestations)
	w.set("data", data)
}

// approving stands in for the hub's approval: it records the arguments, and
// production then holds rev with data, approved.
func (w *deliveryWorld) approving(rev int, data string) *[][]string {
	var got [][]string
	was := approveCommand
	approveCommand = func(_ string, args []string, _ string) error {
		got = append(got, args)
		w.release(rev, data, true)
		return nil
	}
	w.t.Cleanup(func() { approveCommand = was })
	wasWaiting := waitingNow
	waitingNow = func(cubclient.Client) ([]waitingOrder, []map[string]any, error) {
		if len(got) > 0 {
			return nil, nil, nil
		}
		return []waitingOrder{{base: "shop-base", name: fmt.Sprintf("upload-%d", rev), scope: []string{"shop-live"}}}, nil, nil
	}
	w.t.Cleanup(func() { waitingNow = wasWaiting })
	return &got
}

// answer puts a person at the terminal who answers line.
func (w *deliveryWorld) answer(line string) {
	r, pw, err := os.Pipe()
	if err != nil {
		w.t.Fatal(err)
	}
	pw.WriteString(line)
	pw.Close()
	os.Stdin = r
	aTerminal = func() bool { return true }
}

func (w *deliveryWorld) inFolder() {
	was, _ := os.Getwd()
	if err := os.Chdir(w.folder); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { os.Chdir(was) })
}

// vercelEnv is the production settings the Vercel stand-in holds, and live
// the ones its promoted deployment serves.
func (w *deliveryWorld) vercelEnv(dir string) map[string]string {
	out := map[string]string{}
	entries, _ := os.ReadDir(filepath.Join(w.vercel, dir))
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(w.vercel, dir, e.Name()))
		out[e.Name()] = string(b)
	}
	return out
}

func (w *deliveryWorld) live() map[string]string {
	b, err := os.ReadFile(filepath.Join(w.vercel, "live"))
	if err != nil {
		return nil
	}
	return w.vercelEnv(strings.TrimSpace(string(b)))
}

func (w *deliveryWorld) calls() string {
	b, _ := os.ReadFile(filepath.Join(w.vercel, "calls"))
	return string(b)
}

// fakeVercel answers the vercel command's calls a delivery makes. Values
// come on standard input and are never logged.
func fakeVercel(state string) string {
	return fmt.Sprintf(`#!/bin/sh
S=%q
echo "$1 $2 $3" >> "$S/calls"
[ -f "$S/fail-$1" ] && exit 1
case "$1" in
project)
  case "$3" in shop|prj_shop) echo '{"id":"prj_shop","name":"shop","owner":{"slug":"team-shop"}}';; *) echo "{\"id\":\"$3\",\"name\":\"$3\",\"owner\":{\"slug\":\"team-shop\"}}";; esac;;
env)
  case "$2" in
  ls) printf '{"envs":['; sep=''; for f in "$S"/env/*; do [ -e "$f" ] || continue; k=$(basename "$f"); t=encrypted; [ -f "$S/sensitive/$k" ] && t=sensitive; g='"production"'; [ -f "$S/shared/$k" ] && g='"production","preview"'; printf '%%s{"key":"%%s","type":"%%s","target":[%%s]}' "$sep" "$k" "$t" "$g"; sep=','; done; echo ']}';;
  pull) : > "$3"; for f in "$S"/env/*; do [ -e "$f" ] || continue; k=$(basename "$f"); v=$(cat "$f"); [ -f "$S/sensitive/$k" ] && v='[SENSITIVE]'; printf '%%s=%%s\n' "$k" "$v" >> "$3"; done;;
  add) cat > "$S/env/$3"; rm -f "$S/sensitive/$3";;
  esac;;
deploy) n=$(( $(cat "$S/n" 2>/dev/null || echo 0) + 1 )); echo $n > "$S/n"; rm -rf "$S/dpl_$n"; cp -R "$S/env" "$S/dpl_$n"; if [ -f "$S/terminal" ]; then printf '{"id":"dpl_%%s","url":"shop.invalid","readyState":"READY"}\n' $n; else printf '{"deployment":{"id":"dpl_%%s","url":"shop.invalid","readyState":"READY"}}\n' $n; fi;;
promote) echo "$2" > "$S/live";;
*) exit 2;;
esac
`, state)
}

const fakeFlyState = "DELIVER_TEST_FAKE_FLY"

type fakeMachine struct {
	ID       string            `json:"id"`
	State    string            `json:"state"`
	ImageRef map[string]string `json:"image_ref"`
	Config   struct {
		Image string            `json:"image"`
		Env   map[string]string `json:"env"`
	} `json:"config"`
}

const flyDigest = "sha256:aa5c1e438a603293661880164f6f1cd5c4bb1e89f48ff3f6c6f0227b52253eec"

// machines gives the Fly app n started Machines: the first is
// 1234567890abc0, and each other one starts with its own letter, aaaa,
// bbbb, as Fly's IDs differ from their start.
func (w *deliveryWorld) machines(n int) {
	var ms []fakeMachine
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("1234567890abc%d", i)
		if i > 0 {
			id = strings.Repeat(string(rune('a'+i-1)), 4) + fmt.Sprintf("567890abc%d", i)
		}
		m := fakeMachine{ID: id, State: "started", ImageRef: map[string]string{"digest": flyDigest}}
		m.Config.Image = "registry.fly.io/shop-fly@" + flyDigest
		m.Config.Env = map[string]string{"PRIMARY_REGION": "fra"}
		ms = append(ms, m)
	}
	b, _ := json.Marshal(ms)
	write(w.t, filepath.Join(w.fly, "machines.json"), string(b), 0o644)
}

func (w *deliveryWorld) flyEnv() map[string]string {
	var ms []fakeMachine
	b, _ := os.ReadFile(filepath.Join(w.fly, "machines.json"))
	json.Unmarshal(b, &ms)
	if len(ms) == 0 {
		return nil
	}
	return ms[0].Config.Env
}

// fakeFly is the flyctl stand-in, run as this test binary. It logs the
// command and the names of the settings it is given, never their values.
func fakeFly(args []string) int {
	state := os.Getenv(fakeFlyState)
	var logged []string
	for _, a := range args {
		if k, _, ok := strings.Cut(a, "="); ok {
			a = k + "=..."
		}
		logged = append(logged, a)
	}
	f, _ := os.OpenFile(filepath.Join(state, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	fmt.Fprintln(f, strings.Join(logged, " "))
	f.Close()
	if _, err := os.Stat(filepath.Join(state, "fail")); err == nil {
		return 1
	}
	path := filepath.Join(state, "machines.json")
	b, _ := os.ReadFile(path)
	var ms []fakeMachine
	json.Unmarshal(b, &ms)
	switch {
	case len(args) >= 2 && args[0] == "machines" && args[1] == "list":
		os.Stdout.Write(b)
		return 0
	case len(args) >= 3 && args[0] == "machine" && args[1] == "update":
		m := machineIn(ms, args[2])
		if m == nil {
			return 1
		}
		for i, a := range args {
			if a == "--env" && i+1 < len(args) {
				k, v, _ := strings.Cut(args[i+1], "=")
				m.Config.Env[k] = v
			}
		}
		// Fly starts a Machine it updates, unless told not to.
		if !slices.Contains(args, "--skip-start") {
			m.State = "started"
		}
		// A Machine Fly adds part way through, as autoscaling may.
		if extra, err := os.ReadFile(filepath.Join(state, "add-after-update")); err == nil {
			var added fakeMachine
			json.Unmarshal(extra, &added)
			ms = append(ms, added)
			os.Remove(filepath.Join(state, "add-after-update"))
		}
	case len(args) >= 3 && args[0] == "machine" && args[1] == "start":
		m := machineIn(ms, args[2])
		if m == nil {
			return 1
		}
		m.State = "started"
	case len(args) >= 2 && args[0] == "secrets" && args[1] == "list":
		// Fly lists its secrets' names and digests, never their values.
		secrets, err := os.ReadFile(filepath.Join(state, "secrets.json"))
		if err != nil {
			secrets = []byte("[]")
		}
		os.Stdout.Write(secrets)
		return 0
	default:
		return 2
	}
	out, _ := json.Marshal(ms)
	os.WriteFile(path, out, 0o644)
	return 0
}

func machineIn(ms []fakeMachine, id string) *fakeMachine {
	for i := range ms {
		if ms[i].ID == id {
			return &ms[i]
		}
	}
	return nil
}

func envLine(m map[string]string) string {
	var ks []string
	for k := range m {
		ks = append(ks, k+"="+m[k])
	}
	sort.Strings(ks)
	return strings.Join(ks, " ")
}

// Approving a change, at a terminal, asks once whether production goes to
// the linked Vercel project, then delivers it in the same command: the
// settings, a deployment, promoted. Credentials stay as Vercel holds them,
// and no value is printed.
func TestApproveDeliversToTheLinkedVercelProject(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	w.inFolder()
	approved := w.approving(5, shopFive)
	w.answer("y\n")
	var err error
	out := capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(*approved) != 1 {
		t.Fatalf("approved %v", *approved)
	}
	for _, want := range []string{
		"Send shop's approved production settings to Vercel project shop, now and each time you approve a change from now on? It sends APP_BANNER, EDGE_CACHE_SECONDS, and no credential.",
		"Live on Vercel project shop: APP_BANNER, EDGE_CACHE_SECONDS changed (deployment dpl_1). The project now holds the 2 settings you approved.",
		"Left in Vercel as they are: 2 secrets.",
		"Not sent, as defaults shop does not set itself: PORT.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if got := envLine(w.live()); got != "APP_BANNER=tangerine EDGE_CACHE_SECONDS=30 SESSION_SECRET=kept-by-vercel" {
		t.Errorf("production serves %s", got)
	}
	for _, never := range []string{"s3cr3t-value-4", "secret://ssm", "tangerine", "API_TOKEN"} {
		if strings.Contains(out, never) || strings.Contains(w.calls(), never) {
			t.Errorf("%q was printed or sent:\n%s\n%s", never, out, w.calls())
		}
	}
	// The yes is kept: the next approval asks nothing.
	w.approving(6, strings.Replace(shopFive, "=30", "=45", 1))
	aTerminal = func() bool { return false }
	out = capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	if err != nil || !strings.Contains(out, "Live on Vercel project shop: EDGE_CACHE_SECONDS changed (deployment dpl_2).") || w.live()["EDGE_CACHE_SECONDS"] != "45" {
		t.Errorf("the second approval did not deliver without asking: %v\n%s", err, out)
	}
}

// --no-deliver approves only: nothing reaches the host.
func TestApproveNoDeliverApprovesOnly(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	w.inFolder()
	approved := w.approving(5, shopFive)
	w.answer("y\n")
	out := capture(t, func() {
		if err := ApproveCarrying(w.cub, []string{"shop", "--yes", "--no-deliver"}, ""); err != nil {
			t.Error(err)
		}
	})
	if len(*approved) != 1 || strings.Join((*approved)[0], " ") != "shop --yes" {
		t.Errorf("approved %v", *approved)
	}
	if w.calls() != "" || strings.Contains(out, "Live on") {
		t.Errorf("--no-deliver reached Vercel:\n%s\n%s", w.calls(), out)
	}
}

// A delivery that fails after the approval leaves the approval standing,
// says what Vercel holds and how to finish; cub mini deliver then finishes.
func TestDeliverFinishesAfterAFailedDelivery(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	w.inFolder()
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(w.vercel, "fail-deploy"), "", 0o644)
	w.approving(5, shopFive)
	var err error
	out := capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	if err != nil {
		t.Fatalf("a failed delivery was reported as a failed approval: %v\n%s", err, out)
	}
	for _, want := range []string{
		"Approved, and production in ConfigHub has it. It is not live on Vercel project shop yet: Vercel deploy failed",
		"Vercel's project settings may hold some of the approved values; the deployment serving production was not changed.",
		"To finish: cub mini deliver shop",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "tangerine") || w.live()["EDGE_CACHE_SECONDS"] != "60" {
		t.Errorf("a value was printed, or production changed:\n%s", out)
	}
	os.Remove(filepath.Join(w.vercel, "fail-deploy"))
	out = capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
	if err != nil || w.live()["EDGE_CACHE_SECONDS"] != "30" || !strings.Contains(out, "Live on Vercel project shop") {
		t.Errorf("deliver did not finish: %v\n%s", err, out)
	}
}

// --compare writes nothing: it says Vercel matches, or names what differs.
func TestDeliverCompareSaysWhatDiffers(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	w.inFolder()
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
		t.Fatal(err)
	}
	before := w.calls()
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--compare"}, "") })
	if err != nil || !strings.Contains(out, "Vercel project shop holds the 2 settings you approved (revision 4).") {
		t.Errorf("clean compare: %v\n%s", err, out)
	}
	write(t, filepath.Join(w.vercel, "env", "EDGE_CACHE_SECONDS"), "5", 0o644)
	err = Deliver(w.cub, []string{"shop", "--compare"}, "")
	if err == nil || !strings.Contains(err.Error(), "Vercel project shop does not hold what was approved for production (revision 4): EDGE_CACHE_SECONDS differs. Nothing was written.") {
		t.Errorf("drift: %v", err)
	}
	if strings.Contains(err.Error(), "60") || strings.Contains(err.Error(), "=5") {
		t.Errorf("a value is in the error: %v", err)
	}
	if after := strings.TrimPrefix(w.calls(), before); strings.Contains(after, "env add") || strings.Contains(after, "deploy") || strings.Contains(after, "promote") {
		t.Errorf("compare wrote to Vercel:\n%s", after)
	}
}

// A change still waiting is not sent: the host keeps production's last
// approved revision, and the approve command is given. A head no approval
// covers is refused before Vercel is asked anything.
func TestDeliverSendsNothingThatWaits(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	w.inFolder()
	waitingNow = func(cubclient.Client) ([]waitingOrder, []map[string]any, error) {
		return []waitingOrder{{base: "shop-base", name: "upload-5", scope: []string{"shop-live"}}}, nil, nil
	}
	w.answer("y\n")
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "A newer change to shop's production waits for your approval, shop-base/upload-5, and is not sent: production stays as last approved until you approve it: cub mini approve shop-base/upload-5") {
		t.Errorf("the waiting change was not named:\n%s", out)
	}
	if w.live()["EDGE_CACHE_SECONDS"] != "60" {
		t.Errorf("production serves %v", w.live())
	}
	// Production's head moved with no approval: nothing is sent.
	w.release(5, shopFive, false)
	before := w.calls()
	err = Deliver(w.cub, []string{"shop"}, "")
	if err == nil || !strings.Contains(err.Error(), "delivery refused") || w.calls() != before {
		t.Errorf("an unapproved head was delivered: %v\n%s", err, strings.TrimPrefix(w.calls(), before))
	}
}

// A rollback is approved like any change, and its restored value is
// delivered the same way.
func TestApprovedRollbackIsDelivered(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	w.inFolder()
	w.answer("y\n")
	w.approving(5, shopFive)
	if err := ApproveCarrying(w.cub, []string{"shop", "--yes"}, ""); err != nil {
		t.Fatal(err)
	}
	if w.live()["EDGE_CACHE_SECONDS"] != "30" {
		t.Fatalf("the change was not delivered: %v", w.live())
	}
	// The rollback's order brings back the value it replaced.
	w.approving(6, shopFour)
	out := capture(t, func() {
		if err := ApproveCarrying(w.cub, []string{"shop", "--yes"}, ""); err != nil {
			t.Error(err)
		}
	})
	if w.live()["EDGE_CACHE_SECONDS"] != "60" || !strings.Contains(out, "EDGE_CACHE_SECONDS changed") {
		t.Errorf("the rollback was not delivered: %v\n%s", w.live(), out)
	}
}

// The first yes is the person's: an agent's session cannot give it, with or
// without --yes, and nothing is sent. After the person's yes, an agent may
// deliver, and it sends production's approved revision, which it cannot
// choose: deliver takes no order or revision.
func TestTheFirstYesIsRefusedInAnAgentsSession(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	w.inFolder()
	w.answer("y\n")
	err := Deliver(w.cub, []string{"shop", "--yes"}, "Claude Code")
	if err == nil || !strings.Contains(err.Error(), "the first time is your yes, given in your own terminal; this runs in Claude Code, so nothing was sent") {
		t.Errorf("an agent gave the first yes: %v", err)
	}
	// Vercel is only read, to name the project and what it holds.
	if strings.Contains(w.calls(), "env add") || strings.Contains(w.calls(), "deploy") || readDeliveryRecord("http://127.0.0.1:9", "shop").Answer == "yes" {
		t.Errorf("Vercel was asked, or a yes was kept:\n%s", w.calls())
	}
	// From approve, in an agent's session, the approval's own line says so.
	w.approving(5, shopFive)
	out := capture(t, func() { ApproveCarrying(w.cub, []string{"shop", "--yes"}, "Claude Code") })
	if !strings.Contains(out, "It is not live on Vercel project shop yet: sending shop's approved production settings") || w.live() != nil {
		t.Errorf("approve in an agent's session:\n%s", out)
	}
	if err := Deliver(w.cub, []string{"shop", "--revision", "3"}, "Claude Code"); err == nil || !strings.Contains(err.Error(), "has no flag --revision") {
		t.Errorf("deliver took a revision: %v", err)
	}
	if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
		t.Fatal(err)
	}
	w.approving(6, strings.Replace(shopFive, "=30", "=45", 1))
	approveCommand("", nil, "")
	if err := Deliver(w.cub, []string{"shop"}, "Claude Code"); err != nil || w.live()["EDGE_CACHE_SECONDS"] != "45" {
		t.Errorf("an agent could not deliver the approved revision after the yes: %v", err)
	}
}

// With the check planted out, an agent's session gives the first yes: the
// check is what refuses it.
func TestPlantedAgentYesIsWhatRefuses(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	w.inFolder()
	defer delivery.Plant("agent-yes")()
	if err := Deliver(w.cub, []string{"shop", "--yes"}, "Claude Code"); err != nil || w.live() == nil {
		t.Errorf("with agent-yes planted the agent's yes was still refused: %v", err)
	}
}

// A credential is never sent; with the check planted out, it is.
func TestCredentialsAreLeftOnTheHost(t *testing.T) {
	for _, plant := range []string{"", "credential-sent"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w := newDeliveryWorld(t, "Vercel")
			w.inFolder()
			// A credential whose value Vercel's literal check would also
			// refuse is not used, so that only this check stands.
			w.release(4, "APP_BANNER=tangerine\nSESSION_SECRET=s3cr3t-value-4\n", true)
			// Vercel's read-back also refuses a credential it holds; this
			// project holds none, so that only the check that selects
			// what is sent stands.
			os.Remove(filepath.Join(w.vercel, "env", "SESSION_SECRET"))
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			w.answer("y\n")
			out := capture(t, func() { Deliver(w.cub, []string{"shop"}, "") })
			sent := w.vercelEnv("env")["SESSION_SECRET"] == "s3cr3t-value-4"
			if plant == "" && (sent || !strings.Contains(out, "Left in Vercel as they are: 1 secret.")) {
				t.Errorf("a credential was sent:\n%s", out)
			}
			if plant != "" && !sent {
				t.Errorf("with credential-sent planted the credential was still left alone:\n%s", out)
			}
		})
	}
}

// A folder linked to another project since the yes is not followed.
func TestAChangedVercelLinkIsNotFollowed(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	w.inFolder()
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(w.folder, ".vercel", "project.json"), `{"projectId":"prj_other","orgId":"team_1"}`, 0o644)
	before := w.calls()
	err := Deliver(w.cub, []string{"shop"}, "Claude Code")
	if err == nil || !strings.Contains(err.Error(), "is now linked to another Vercel project than the one you said yes to") || w.calls() != before {
		t.Errorf("the changed link was followed: %v", err)
	}
}

// With no folder kept and none here, deliver asks for --dir once, and
// keeps it.
func TestDeliverFindsTheFolderOnceGiven(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	was, _ := os.Getwd()
	os.Chdir(t.TempDir())
	defer os.Chdir(was)
	if err := Deliver(w.cub, []string{"shop"}, ""); err == nil || !strings.Contains(err.Error(), "cub mini deliver shop --dir DIR") {
		t.Errorf("no folder: %v", err)
	}
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop", "--dir", w.folder}, ""); err != nil {
		t.Fatal(err)
	}
	w.release(5, shopFive, true)
	if err := Deliver(w.cub, []string{"shop"}, ""); err != nil || w.live()["EDGE_CACHE_SECONDS"] != "30" {
		t.Errorf("the kept folder was not used: %v", err)
	}
}

// Fly: approving delivers to the app's one Machine, found by itself, from
// the app name in fly.toml read at the person's yes; credentials stay out.
func TestApproveDeliversToTheFlyAppsOneMachine(t *testing.T) {
	w := newDeliveryWorld(t, "Fly")
	w.inFolder()
	w.approving(5, shopFive)
	w.answer("y\n")
	var err error
	out := capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		"Send shop's approved production settings to Fly app shop-fly",
		"Live on Fly app shop-fly: APP_BANNER, EDGE_CACHE_SECONDS changed (Machine 1234567890abc0). The Machine now holds the 2 settings you approved.",
		"Left in Fly as they are: 2 secrets.",
		"Not sent, as defaults shop does not set itself: PORT.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	env := w.flyEnv()
	if got := envLine(env); got != "APP_BANNER=tangerine CONFIGHUB_REVISION=5 EDGE_CACHE_SECONDS=30 PRIMARY_REGION=fra" {
		t.Errorf("the Machine holds %s", got)
	}
	// fly.toml is not read again: an edit to it does not redirect delivery.
	write(t, filepath.Join(w.folder, "fly.toml"), "app = \"someone-else\"\n", 0o644)
	w.approving(6, shopFour)
	out = capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	if err != nil || !strings.Contains(out, "Live on Fly app shop-fly") || w.flyEnv()["EDGE_CACHE_SECONDS"] != "60" {
		t.Errorf("the second delivery: %v\n%s", err, out)
	}
	if err := Deliver(w.cub, []string{"shop", "--compare"}, ""); err != nil {
		t.Errorf("compare after delivery: %v", err)
	}
}

// An app whose folder is linked to no host is approved as before, with
// nothing said of delivery.
func TestApproveOfAnAppWithNoHostSaysNothingOfDelivery(t *testing.T) {
	w := newDeliveryWorld(t, "")
	w.inFolder()
	w.approving(5, shopFive)
	out := capture(t, func() {
		if err := ApproveCarrying(w.cub, []string{"shop", "--yes"}, ""); err != nil {
			t.Error(err)
		}
	})
	if strings.Contains(out, "live on") || strings.Contains(out, "Vercel") || strings.Contains(out, "Fly") {
		t.Errorf("delivery was mentioned:\n%s", out)
	}
}

// Adopt keeps the app's folder for delivery; adopt --live, run by a person,
// is the yes to the linked Vercel project, and in an agent's session it is
// not. (rememberAdopted is what adopt runs at its end.)
func TestAdoptKeepsTheFolderAndLiveIsTheYes(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	rememberAdopted(w.cub, "shop", w.folder, false)
	r := readDeliveryRecord("http://127.0.0.1:9", "shop")
	if r.Dir != w.folder || r.Answer != "" {
		t.Errorf("adopt kept %+v", r)
	}
	rememberAdopted(w.cub, "shop", w.folder, true)
	r = readDeliveryRecord("http://127.0.0.1:9", "shop")
	if r.Answer != "yes" || r.Vercel == nil || r.Vercel.ProjectID != "prj_shop" {
		t.Errorf("adopt --live kept %+v", r)
	}
	// With the yes kept, approval delivers with no question and no terminal.
	w.approving(5, shopFive)
	out := capture(t, func() { ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	if !strings.Contains(out, "Live on Vercel project shop") || strings.Contains(out, "[y/N]") {
		t.Errorf("after adopt --live:\n%s", out)
	}
}

// The pattern's defaults the app does not set are not sent, and named; one
// the host already holds is sent. With the check planted out, a default is
// sent, so the check is what keeps it back.
func TestPatternDefaultsAreNotSent(t *testing.T) {
	for _, tc := range []struct{ name, plant, onHost string }{{"defaults", "", ""}, {"held by the host", "", "PORT"}, {"planted", "defaults-sent", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			w := newDeliveryWorld(t, "Vercel")
			w.inFolder()
			if tc.onHost != "" {
				write(t, filepath.Join(w.vercel, "env", tc.onHost), "3000", 0o644)
			}
			if tc.plant != "" {
				defer delivery.Plant(tc.plant)()
			}
			w.answer("y\n")
			out := capture(t, func() {
				if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
					t.Error(err)
				}
			})
			port := w.live()["PORT"]
			switch {
			case tc.name == "defaults" && (port != "" || !strings.Contains(out, "Not sent, as defaults shop does not set itself: PORT.") || !strings.Contains(out, "It sends APP_BANNER, EDGE_CACHE_SECONDS, and no credential.")):
				t.Errorf("a default was sent, or not named:\n%s", out)
			case tc.onHost != "" && port != "8080":
				t.Errorf("a setting the host holds was not sent: PORT=%q\n%s", port, out)
			case tc.plant != "" && port != "8080":
				t.Errorf("with defaults-sent planted the default was still kept back:\n%s", out)
			}
		})
	}
}

// Delivered already and still held: nothing is written and no production
// deployment is made. With the check planted out, one is made.
func TestNothingToChangeMakesNoDeployment(t *testing.T) {
	for _, plant := range []string{"", "redeploy-always"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w := newDeliveryWorld(t, "Vercel")
			w.inFolder()
			w.answer("y\n")
			if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
				t.Fatal(err)
			}
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			before := w.calls()
			var err error
			out := capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
			deployed := strings.Contains(strings.TrimPrefix(w.calls(), before), "deploy")
			if plant == "" && (err != nil || deployed || !strings.Contains(out, "Already live on Vercel project shop: the 2 settings you approved (revision 4), in deployment dpl_1. Nothing was written.")) {
				t.Errorf("a delivery with nothing to change deployed: %v\n%s", err, out)
			}
			if plant != "" && !deployed {
				t.Errorf("with redeploy-always planted nothing was deployed:\n%s", out)
			}
		})
	}
}

// Right after adopt, nothing has been approved: deliver says the first
// approved change is sent; with a change waiting too, it says one thing.
func TestNothingApprovedYetSaysWhatIsSentNext(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	w.inFolder()
	w.set("revs", `[{"Revision":{"RevisionNum":2}}]`)
	err := Deliver(w.cub, []string{"shop"}, "")
	if err == nil || !strings.HasSuffix(err.Error(), "The first change you approve is sent") {
		t.Errorf("never approved: %v", err)
	}
	waitingNow = func(cubclient.Client) ([]waitingOrder, []map[string]any, error) {
		return []waitingOrder{{base: "shop-base", name: "adopt", scope: []string{"shop-live"}}}, nil, nil
	}
	var out string
	out = capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
	if out != "" || err == nil || err.Error() != "nothing has been approved for shop's production yet, so nothing was sent. shop-base/adopt waits for your approval; approve it, and it is sent: cub mini approve shop-base/adopt" {
		t.Errorf("never approved, one waiting: %v\n%s", err, out)
	}
}

// The vercel command answers a deployment in two shapes: at the top level in
// a person's terminal, and inside "deployment" in an agent's session.
func TestDeliverReadsTheDeploymentAPersonsTerminalIsGiven(t *testing.T) {
	for _, plant := range []string{"", "agent-shape-only"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w := newDeliveryWorld(t, "Vercel")
			w.inFolder()
			w.answer("y\n")
			write(t, filepath.Join(w.vercel, "terminal"), "", 0o644)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			var err error
			out := capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
			live := strings.Contains(out, "Live on Vercel project shop")
			if plant == "" && (err != nil || !live) {
				t.Errorf("the deployment a person's terminal is given was not read: %v\n%s", err, out)
			}
			if plant != "" && err == nil {
				t.Errorf("with agent-shape-only planted the delivery still read it:\n%s", out)
			}
		})
	}
}
