package promote

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
)

// fakeVercelState names the folder the vercel stand-in below keeps its state
// in. The stand-in is this test binary.
const fakeVercelState = "HOSTSTART_TEST_FAKE_VERCEL"

// fakeVercelStart answers as the vercel command does for a linked project:
// project inspect, env ls and env pull for one environment, and the commands
// that write, which it logs and obeys. With the file agent in its folder it
// answers as it does in an agent's session, its JSON wrapped in an object
// with a status. It always writes a line to standard error, as the real one
// does. It logs commands, never values.
func fakeVercelStart(args []string) int {
	state := os.Getenv(fakeVercelState)
	f, _ := os.OpenFile(filepath.Join(state, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	fmt.Fprintln(f, strings.Join(args[:min(2, len(args))], " "))
	f.Close()
	fmt.Fprintln(os.Stderr, "Vercel CLI 99.0.0")
	_, agent := os.Stat(filepath.Join(state, "agent"))
	wrapped := agent == nil
	flag := func(name string) string {
		for i, a := range args {
			if a == name && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	if len(args) < 2 {
		return 2
	}
	switch args[0] + " " + args[1] {
	case "project inspect":
		b, _ := os.ReadFile(filepath.Join(state, "project.json"))
		if wrapped {
			fmt.Printf("{\"status\":\"ok\",\"project\":%s}\n", b)
		} else {
			os.Stdout.Write(b)
		}
	case "env ls":
		rows, err := os.ReadFile(filepath.Join(state, "rows-"+flag("--environment")+".json"))
		if err != nil {
			rows = []byte("[]")
		}
		if wrapped {
			fmt.Printf("{\"status\":\"ok\",\"result\":{\"envs\":%s}}\n", rows)
		} else {
			fmt.Printf("{\"envs\":%s}\n", rows)
		}
	case "env pull":
		values, _ := os.ReadFile(filepath.Join(state, "values-"+flag("--environment")+".env"))
		if err := os.WriteFile(args[2], values, 0o600); err != nil {
			return 1
		}
	default:
		// Anything else would write to Vercel; it is logged above.
		f, _ := os.OpenFile(filepath.Join(state, "writes"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		fmt.Fprintln(f, strings.Join(args[:2], " "))
		f.Close()
	}
	return 0
}

// vercelProject is a folder linked to a Vercel project whose settings the
// stand-in above holds: production's banner and cache time, which can be
// read; a sensitive password, an API token and a setting shared with
// Preview, which stay; and a Preview banner.
type vercelProject struct {
	t             *testing.T
	folder, state string
}

const vercelToken = "tok_9f8e7d6c5b4a39281706f5e4d3c2b1a0"

func newVercelProject(t *testing.T) *vercelProject {
	t.Helper()
	dir := t.TempDir()
	p := &vercelProject{t: t, folder: filepath.Join(dir, "web"), state: filepath.Join(dir, "vercel")}
	for _, d := range []string{filepath.Join(p.folder, ".vercel"), p.state} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(p.folder, ".vercel", "project.json"), `{"projectId":"prj_web","orgId":"team_1"}`, 0o644)
	write(t, filepath.Join(p.state, "project.json"), `{"id":"prj_web","name":"web","owner":{"slug":"team-web"}}`, 0o644)
	write(t, filepath.Join(p.state, "rows-production.json"), `[
		{"key":"APP_BANNER","type":"encrypted","target":["production"]},
		{"key":"EDGE_CACHE_SECONDS","type":"plain","target":["production"]},
		{"key":"DB_PASSWORD","type":"sensitive","target":["production"]},
		{"key":"FEATURE_COPY","type":"sensitive","target":["production"]},
		{"key":"API_TOKEN","type":"encrypted","target":["production"]},
		{"key":"SITE_NAME","type":"plain","target":["production","preview"]}]`, 0o644)
	write(t, filepath.Join(p.state, "values-production.env"), "APP_BANNER=baseline\nEDGE_CACHE_SECONDS=60\nDB_PASSWORD=[SENSITIVE]\nFEATURE_COPY=[SENSITIVE]\nAPI_TOKEN="+vercelToken+"\nSITE_NAME=Web\nVERCEL=1\nTURBO_CACHE=remote:rw\nNX_DAEMON=false\nVERCEL_OIDC_TOKEN=eyJhbGciOi.fixture\n", 0o644)
	write(t, filepath.Join(p.state, "rows-preview.json"), `[
		{"key":"APP_BANNER","type":"encrypted","target":["preview"]},
		{"key":"SITE_NAME","type":"plain","target":["production","preview"]}]`, 0o644)
	write(t, filepath.Join(p.state, "values-preview.env"), "APP_BANNER=preview-coral\nSITE_NAME=Web\n", 0o644)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin", "vercel")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, bin, fmt.Sprintf("#!/bin/sh\n%s=%q exec %q \"$@\"\n", fakeVercelState, p.state, exe), 0o755)
	was := vercelBin
	vercelBin = func() string { return bin }
	t.Cleanup(func() { vercelBin = was })
	return p
}

func (p *vercelProject) read(file string) string {
	b, _ := os.ReadFile(filepath.Join(p.state, file))
	return string(b)
}

// Production starts from the settings Vercel holds for production that can
// be read back and sent again, and staging from the Preview ones. What is
// sensitive, a credential or shared with Preview stays on Vercel, counted,
// and Vercel is only read, whichever way the vercel command prints.
func TestStartFromVercelReadsWhatCanBeReadBack(t *testing.T) {
	for _, form := range []string{"terminal", "agent"} {
		t.Run(form, func(t *testing.T) {
			p := newVercelProject(t)
			if form == "agent" {
				write(t, filepath.Join(p.state, "agent"), "", 0o644)
			}
			h, err := ReadHostStart(p.folder)
			if err != nil {
				t.Fatal(err)
			}
			if h.Where != "Vercel project web" || envLine(h.Production) != "APP_BANNER=baseline EDGE_CACHE_SECONDS=60" {
				t.Errorf("production starts from %s: %s", h.Where, envLine(h.Production))
			}
			if envLine(h.Staging) != "APP_BANNER=preview-coral" {
				t.Errorf("staging starts from %s", envLine(h.Staging))
			}
			if strings.Join(h.Hidden, ",") != "FEATURE_COPY" {
				t.Errorf("named as not shown: %v, want FEATURE_COPY alone", h.Hidden)
			}
			if h.Left != 3 {
				t.Errorf("%d left on Vercel, want 3: the sensitive password, the token and the shared one", h.Left)
			}
			for _, own := range []string{"VERCEL", "TURBO_CACHE", "NX_DAEMON", "VERCEL_OIDC_TOKEN"} {
				if _, ok := h.Production[own]; ok {
					t.Errorf("took Vercel's own %s from the pulled file", own)
				}
			}
			if w := p.read("writes"); w != "" {
				t.Errorf("wrote to Vercel:\n%s", w)
			}
			if !strings.Contains(p.read("calls"), "env pull") {
				t.Errorf("never read the values:\n%s", p.read("calls"))
			}
		})
	}
}

// With no Preview settings, staging starts as production does.
func TestStartFromVercelWithNoPreviewStartsStagingAsProduction(t *testing.T) {
	p := newVercelProject(t)
	write(t, filepath.Join(p.state, "rows-preview.json"), `[]`, 0o644)
	h, err := ReadHostStart(p.folder)
	if err != nil || h.Staging != nil {
		t.Errorf("staging: %v %v", h, err)
	}
}

// A credential Vercel will read back never comes into the hub. Planted, the
// check that leaves it out is seen to be what does.
func TestStartFromVercelLeavesCredentialsOnVercel(t *testing.T) {
	for _, plant := range []string{"", "host-credential-kept"} {
		t.Run("planted="+plant, func(t *testing.T) {
			p := newVercelProject(t)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			h, err := ReadHostStart(p.folder)
			if err != nil {
				t.Fatal(err)
			}
			kept := strings.Contains(envLine(h.Production), vercelToken)
			if plant == "" && kept {
				t.Errorf("the token came into production's starting settings")
			}
			if plant != "" && !kept {
				t.Errorf("with host-credential-kept planted the token was still left out")
			}
		})
	}
}

// A folder whose link names a project Vercel describes otherwise connects
// nothing. Planted, the check is seen to be what refuses.
func TestStartFromVercelRefusesALinkVercelDoesNotConfirm(t *testing.T) {
	for _, plant := range []string{"", "host-link-unchecked"} {
		t.Run("planted="+plant, func(t *testing.T) {
			p := newVercelProject(t)
			write(t, filepath.Join(p.state, "project.json"), `{"id":"prj_other","name":"other","owner":{"slug":"team-web"}}`, 0o644)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			_, err := ReadHostStart(p.folder)
			var mismatch LinkMismatch
			if plant == "" && !errors.As(err, &mismatch) {
				t.Errorf("not refused: %v", err)
			}
			if plant != "" && err != nil {
				t.Errorf("with host-link-unchecked planted it still refused: %v", err)
			}
			if w := p.read("writes"); w != "" {
				t.Errorf("wrote to Vercel:\n%s", w)
			}
		})
	}
}

// Reading the host runs only commands that read: flyctl here, and vercel in
// the delivery package's own test. Planted, a write would go through.
func TestStartFromAHostRunsOnlyCommandsThatRead(t *testing.T) {
	for _, plant := range []string{"", "read-only-off"} {
		t.Run("planted="+plant, func(t *testing.T) {
			var ran []string
			fly := flyReads(func(args ...string) ([]byte, error) {
				ran = append(ran, strings.Join(args, " "))
				return []byte("[]"), nil
			})
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			_, _ = fly("machines", "list", "--app", "cart-fly", "--json")
			_, err := fly("machine", "update", "1234567890abcd", "--app", "cart-fly")
			wrote := len(ran) == 2
			if plant == "" && (wrote || err == nil) {
				t.Errorf("a write to Fly ran: %v", ran)
			}
			if plant != "" && !wrote {
				t.Errorf("with read-only-off planted the write was still refused")
			}
		})
	}
}

// An app on Fly starts from its one Machine's settings. Fly's own, a
// credential and Fly's secrets stay on Fly, counted; ConfigHub's mark of
// what it delivered is no setting. Fly is only read.
func TestStartFromFlyReadsTheMachinesSettings(t *testing.T) {
	w := newDeliveryWorld(t, "Fly")
	var ms []fakeMachine
	b, _ := os.ReadFile(filepath.Join(w.fly, "machines.json"))
	if err := json.Unmarshal(b, &ms); err != nil {
		t.Fatal(err)
	}
	ms[0].Config.Env = map[string]string{"PRIMARY_REGION": "fra", "APP_BANNER": "indigo", "FLY_PROCESS_GROUP": "app", "CONFIGHUB_REVISION": "3", "SESSION_SECRET": "s3cr3t-value-4"}
	b, _ = json.Marshal(ms)
	write(t, filepath.Join(w.fly, "machines.json"), string(b), 0o644)
	write(t, filepath.Join(w.fly, "secrets.json"), `[{"name":"DATABASE_URL","digest":"abc"},{"name":"STRIPE_KEY","digest":"def"}]`, 0o644)
	h, err := ReadHostStart(w.folder)
	if err != nil {
		t.Fatal(err)
	}
	if h.Where != "Fly app shop-fly" || envLine(h.Production) != "APP_BANNER=indigo PRIMARY_REGION=fra" || h.Staging != nil {
		t.Errorf("starts from %s: %s, staging %v", h.Where, envLine(h.Production), h.Staging)
	}
	if h.Left != 4 {
		t.Errorf("%d left on Fly, want 4: Fly's own setting, the credential and two secrets", h.Left)
	}
	calls, _ := os.ReadFile(filepath.Join(w.fly, "calls"))
	for _, l := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		if !strings.HasPrefix(l, "machines list") && !strings.HasPrefix(l, "secrets list") {
			t.Errorf("ran %q on Fly", l)
		}
	}
}

// Adopt started from the host keeps production's settings from it and writes
// no file in the folder, and no credential. A dry run shows it.
func TestAdoptFromTheHostWritesNoFile(t *testing.T) {
	p := newVercelProject(t)
	h, err := ReadHostStart(p.folder)
	if err != nil {
		t.Fatal(err)
	}
	defer StartFromHost(h)()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "cub"), "#!/bin/sh\nexit 1\n", 0o755)
	t.Setenv("CUB_CONFIG", filepath.Join(dir, "config"))
	t.Setenv("CUB_CONTEXT", "owner")
	t.Setenv(startersSetting, "")
	before, _ := os.ReadDir(p.folder)
	var adoptErr error
	out := capture(t, func() {
		adoptErr = Adopt(filepath.Join(dir, "cub"), []string{p.folder, "--name", "web", "--existing-baseline", "--own-values", "--note-outside", "--dry-run"})
	})
	if adoptErr != nil {
		t.Fatal(adoptErr)
	}
	if !strings.Contains(out, "from Vercel project web's production settings, with Vercel project web's Preview settings for staging") {
		t.Errorf("does not say where the settings came from:\n%s", out)
	}
	if strings.Contains(out, vercelToken) || strings.Contains(out, "API_TOKEN") {
		t.Errorf("printed the credential:\n%s", out)
	}
	after, _ := os.ReadDir(p.folder)
	if len(after) != len(before) {
		t.Errorf("wrote into the folder: %v", after)
	}
}

// With settings files too, the files start production, and the settings the
// host holds otherwise are named, without values.
func TestFilesDifferNamesOnlyWhatDiffers(t *testing.T) {
	p := newVercelProject(t)
	write(t, filepath.Join(p.folder, ".env"), "APP_BANNER=baseline\nEDGE_CACHE_SECONDS=30\n", 0o644)
	h, err := ReadHostStart(p.folder)
	if err != nil {
		t.Fatal(err)
	}
	if got := FilesDiffer(p.folder, h); strings.Join(got, ",") != "EDGE_CACHE_SECONDS" {
		t.Errorf("differ: %v", got)
	}
}

// Right after an app is started from its host, nothing has been approved,
// and compare says whether the host still holds what production has; it
// sends nothing, and a later deliver still waits for an approval.
func TestCompareBeforeAnyApprovalReadsProductionAsItStarted(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	w.inFolder()
	w.set("revs", `[{"Revision":{"RevisionNum":2}}]`)
	w.set("livedata", "APP_BANNER=tangerine\nEDGE_CACHE_SECONDS=60\nconfigHub.configName=app\n")
	write(t, filepath.Join(w.vercel, "env", "APP_BANNER"), "tangerine", 0o644)
	write(t, filepath.Join(w.vercel, "env", "EDGE_CACHE_SECONDS"), "60", 0o644)
	before := w.calls()
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--compare"}, "a slash command") })
	if err != nil || !strings.Contains(out, "Vercel project shop holds production's 2 settings (revision 4).") {
		t.Errorf("compare before approval: %v\n%s", err, out)
	}
	write(t, filepath.Join(w.vercel, "env", "EDGE_CACHE_SECONDS"), "5", 0o644)
	err = Deliver(w.cub, []string{"shop", "--compare"}, "")
	if err == nil || !strings.Contains(err.Error(), "does not hold what production has (revision 4): EDGE_CACHE_SECONDS differs") {
		t.Errorf("drift before approval: %v", err)
	}
	if after := strings.TrimPrefix(w.calls(), before); strings.Contains(after, "env add") || strings.Contains(after, "deploy") {
		t.Errorf("compare wrote to Vercel:\n%s", after)
	}
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop"}, ""); err == nil || !strings.Contains(err.Error(), "The first change you approve is sent") {
		t.Errorf("deliver before approval: %v", err)
	}
}

// The same on Fly: before any approval, compare reads the Machine's settings
// against production as it started, without the mark of a delivered revision.
func TestFlyCompareBeforeAnyApprovalReadsProductionAsItStarted(t *testing.T) {
	w := newDeliveryWorld(t, "Fly")
	w.inFolder()
	w.set("revs", `[{"Revision":{"RevisionNum":2}}]`)
	w.set("livedata", "PRIMARY_REGION=fra\nconfigHub.configName=app\n")
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--compare"}, "") })
	if err != nil || !strings.Contains(out, "Fly app shop-fly, Machine 1234567890abc0, holds production's 1 setting (revision 4).") {
		t.Errorf("compare before approval: %v\n%s", err, out)
	}
	w.set("livedata", "PRIMARY_REGION=ams\nconfigHub.configName=app\n")
	err = Deliver(w.cub, []string{"shop", "--compare"}, "")
	if err == nil || !strings.Contains(err.Error(), "does not hold what production has (revision 4): PRIMARY_REGION differs") || strings.Contains(err.Error(), "ams") {
		t.Errorf("drift before approval: %v", err)
	}
}

// Vercel makes a variable sensitive unless told otherwise, so a project may
// show none of production's settings. It still connects: production starts
// with none, and each is named, but a credential's name, which is counted.
func TestStartFromVercelWhenItShowsNoValue(t *testing.T) {
	p := newVercelProject(t)
	write(t, filepath.Join(p.state, "rows-production.json"), `[
		{"key":"APP_BANNER","type":"sensitive","target":["production"]},
		{"key":"EDGE_CACHE_SECONDS","type":"sensitive","target":["production"]},
		{"key":"DB_PASSWORD","type":"sensitive","target":["production"]}]`, 0o644)
	write(t, filepath.Join(p.state, "rows-preview.json"), `[]`, 0o644)
	h, err := ReadHostStart(p.folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Production) != 0 || strings.Join(h.Hidden, ",") != "APP_BANNER,EDGE_CACHE_SECONDS" || h.Left != 1 {
		t.Errorf("production %v, not shown %v, left %d", h.Production, h.Hidden, h.Left)
	}
	if strings.Contains(p.read("calls"), "env pull") {
		t.Errorf("pulled with nothing to read")
	}
}

// The text env pull writes for a value Vercel will not show is never taken
// as a value. Planted, the check that names it as not shown is seen to be
// what does: the variable is then only counted.
func TestStartFromVercelNeverTakesTheSensitiveText(t *testing.T) {
	for _, plant := range []string{"", "sensitive-text-read"} {
		t.Run("planted="+plant, func(t *testing.T) {
			p := newVercelProject(t)
			write(t, filepath.Join(p.state, "values-production.env"), "APP_BANNER=[SENSITIVE]\nEDGE_CACHE_SECONDS=60\n", 0o644)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			h, err := ReadHostStart(p.folder)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := h.Production["APP_BANNER"]; ok {
				t.Errorf("took the sensitive text as a value")
			}
			named := strings.Contains(strings.Join(h.Hidden, ","), "APP_BANNER")
			if plant == "" && !named {
				t.Errorf("APP_BANNER not named as not shown: %v", h.Hidden)
			}
			if plant != "" && named {
				t.Errorf("with sensitive-text-read planted APP_BANNER was still named")
			}
		})
	}
}

// A delivery replaces a value Vercel will not show, counts it as changed and
// says so; the first yes names it, and compare names it as one it cannot
// compare, writing nothing.
func TestDeliveryReplacesAValueVercelWillNotShow(t *testing.T) {
	w := newDeliveryWorld(t, "Vercel")
	w.inFolder()
	os.MkdirAll(filepath.Join(w.vercel, "sensitive"), 0o755)
	write(t, filepath.Join(w.vercel, "env", "EDGE_CACHE_SECONDS"), "5", 0o644)
	write(t, filepath.Join(w.vercel, "sensitive", "EDGE_CACHE_SECONDS"), "", 0o644)
	before := w.calls()
	err := Deliver(w.cub, []string{"shop", "--compare"}, "")
	if err == nil || !strings.Contains(err.Error(), "Vercel will not show EDGE_CACHE_SECONDS, so it cannot be compared") || strings.Contains(err.Error(), "=5") {
		t.Errorf("compare: %v", err)
	}
	if after := strings.TrimPrefix(w.calls(), before); strings.Contains(after, "env add") {
		t.Errorf("compare wrote to Vercel:\n%s", after)
	}
	w.answer("y\n")
	var out string
	out = capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
	if err != nil || !strings.Contains(out, "It replaces what Vercel project shop holds for EDGE_CACHE_SECONDS, which it will not show") ||
		!strings.Contains(out, "EDGE_CACHE_SECONDS changed") || !strings.Contains(out, "Replaced a value Vercel would not show: EDGE_CACHE_SECONDS.") {
		t.Errorf("delivery: %v\n%s", err, out)
	}
	if got := w.live()["EDGE_CACHE_SECONDS"]; got != "60" {
		t.Errorf("live has %q", got)
	}
	if _, err := os.Stat(filepath.Join(w.vercel, "sensitive", "EDGE_CACHE_SECONDS")); err == nil {
		t.Errorf("still sensitive after the delivery")
	}
}

// A variable Vercel will not show that is shared with another environment is
// still refused, never replaced. Planted, it is replaced, so the check is
// seen to be what refuses.
func TestASharedValueVercelWillNotShowIsNotReplaced(t *testing.T) {
	for _, plant := range []string{"", "hidden-any-replaced"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w := newDeliveryWorld(t, "Vercel")
			w.inFolder()
			for _, d := range []string{"sensitive", "shared"} {
				os.MkdirAll(filepath.Join(w.vercel, d), 0o755)
				write(t, filepath.Join(w.vercel, d, "EDGE_CACHE_SECONDS"), "", 0o644)
			}
			write(t, filepath.Join(w.vercel, "env", "EDGE_CACHE_SECONDS"), "5", 0o644)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			w.answer("y\n")
			before := w.calls()
			_ = capture(t, func() { _ = Deliver(w.cub, []string{"shop"}, "") })
			replaced := strings.Contains(strings.TrimPrefix(w.calls(), before), "env add EDGE_CACHE_SECONDS")
			if plant == "" && replaced {
				t.Errorf("a shared variable Vercel will not show was replaced")
			}
			if plant != "" && !replaced {
				t.Errorf("with hidden-any-replaced planted it was still refused")
			}
		})
	}
}
