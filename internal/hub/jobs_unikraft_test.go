package hub

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

// A folder with a Kraftfile and no settings file is told to name its
// service once; named, the step is handed on with the service, which goes
// with the request.
func TestStagingInAFolderOnUnikraftGoesOn(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	installPackage(t, cfg)
	if err := os.Remove(filepath.Join(project, ".env")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "Kraftfile"), []byte("spec: v0.6\nruntime: node:21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	handed := handedJobs(t, "connected\n")
	var out bytes.Buffer
	if err := appJob("staging", nil, &out); err != nil {
		t.Fatal(err)
	}
	if len(*handed) != 0 || !strings.Contains(out.String(), "has a Kraftfile, as an app on Unikraft Cloud has. If it runs there, name its service once and production's settings are read from it: /confighub:staging --unikraft SERVICE") {
		t.Errorf("a Kraftfile alone: %v\n%s", *handed, out.String())
	}
	for _, named := range []string{"shop", "fra/shop"} {
		out.Reset()
		if err := appJob("staging", []string{"--unikraft", named}, &out); err != nil {
			t.Fatal(err)
		}
		last := (*handed)[len(*handed)-1]
		if last.Unikraft != named || last.Heroku != "" || last.Dir != project {
			t.Errorf("named %s: %+v", named, last)
		}
	}
	for _, bad := range [][]string{{"--unikraft"}, {"--unikraft", "Shop_1"}, {"--unikraft", "fra/x/y"}, {"--unikraft", "a", "--unikraft", "b"}, {"--unikraft", "shop", "--heroku", "shop-api"}} {
		if err := appJob("staging", bad, &out); err == nil {
			t.Errorf("%v was taken", bad)
		}
	}
	if err := appJob("start-from", []string{"shop", "--unikraft", "shop"}, &out); err == nil {
		t.Errorf("start-from took --unikraft")
	}
}

// In a folder whose service the person named, production starts from the
// environment the service's instance runs with; the person reads where it
// came from, what stays on Unikraft, that approving starts a new instance,
// and the command. No value is shown, and the service is kept for approving.
func TestStagingStartsProductionFromUnikraft(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
	if err := os.Remove(filepath.Join(project, ".env")); err != nil {
		t.Fatal(err)
	}
	stubSteps(t, nil, "", false, nil)
	var asked []string
	start := promote.HostStart{Host: "Unikraft", Where: "Unikraft service shop", Service: "shop", Metro: "fra",
		Production: map[string]string{"APP_BANNER": "baseline", "CACHE_SECONDS": "60"}, Left: 2}
	appJobSteps.readHost = func(dir, heroku, unikraft string) (*promote.HostStart, error) {
		asked = append(asked, heroku+"|"+unikraft)
		return &start, nil
	}
	var kept []string
	appJobSteps.keepUnikraft = func(cub, app, dir, service, metro string) error {
		kept = append(kept, app, service, metro)
		return nil
	}
	said, err := runAppJob(pkg, appJobRequest{Job: "staging", Dir: project, Unikraft: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("what the person sees:\n%s", said)
	want := []string{
		"shop now has a staging and a production copy of its settings, in a hub on this machine. Production starts from the 2 settings Unikraft service shop holds for production, and staging starts with the same settings. Nothing on Unikraft was changed, and no settings file was written in this folder.",
		stagingProductionSaid,
		"Left on Unikraft as they are, and not in the hub: 2 settings that hold a credential.",
		"Approving a production change puts it live on Unikraft service shop. In a terminal of your own: " + journal.PersonCub(cfg) + " variant approve --change-order shop; the first time, it asks you once whether production's settings go there. Each time, Unikraft starts a new instance of the same image with production's settings and stops the old one. The credentials in the instance's environment are handed to each new instance as they are, and ConfigHub does not keep or show them.",
		nextSessionSaid,
	}
	if said != strings.Join(want, "\n")+"\n" {
		t.Errorf("got:\n%s\nwant:\n%s", said, strings.Join(want, "\n"))
	}
	checkAppWords(t, said)
	for _, value := range []string{"baseline", "=60"} {
		if strings.Contains(said, value) {
			t.Errorf("shows a value, %s", value)
		}
	}
	if strings.Join(asked, ",") != "|shop" || strings.Join(kept, ",") != "shop,shop,fra" {
		t.Errorf("read %v, kept %v", asked, kept)
	}
	// Started from the Kraftfile, it says so, and no credential line
	// follows: the image carries them, not the instance.
	start.Kraftfile, start.Left = "Kraftfile", 1
	have, live := hostHaveSaid("shop", &start), liveOnApprovalSaid("shop", &start, nil, "cub")
	if !strings.Contains(have, "Unikraft service shop's instance runs with no environment of its own, so production starts from the 2 settings in the Kraftfile's env:, which unikraft build puts in the image, and staging starts with the same settings.") || strings.Contains(live, "While the instance runs with") {
		t.Errorf("from the Kraftfile:\n%s\n%s", have, live)
	}
	// A service with several instances says how many new instances approving rolls over to.
	start.Instances, start.Kraftfile, start.Left = 3, "", 2
	live = liveOnApprovalSaid("shop", &start, nil, "cub")
	if !strings.Contains(live, "Each time, Unikraft rolls the service over to 3 new instances of the same image with production's settings and stops the old ones.") || !strings.Contains(live, "The credentials in the instances' environment are handed to the new instances as they are") {
		t.Errorf("several instances:\n%s", live)
	}
	start.Kraftfile = "Kraftfile"
	have = hostHaveSaid("shop", &start)
	if !strings.Contains(have, "Unikraft service shop's 3 instances run with no environment of their own") {
		t.Errorf("several instances from Kraftfile:\n%s", have)
	}
}

// A folder with a Kraftfile and a settings file is connected from its files
// and says how to name its service if it runs there too.
func TestStagingLinesForAKraftfileApp(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
	if err := os.WriteFile(filepath.Join(project, "Kraftfile"), []byte("spec: v0.6\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := noSettingsSaid("staging", project); !strings.Contains(got, "--unikraft SERVICE") {
		t.Errorf("found none: %s", got)
	}
	stubSteps(t, nil, "", false, nil)
	said, err := runAppJob(pkg, appJobRequest{Job: "staging", Dir: project})
	if err != nil {
		t.Fatal(err)
	}
	person := journal.PersonCub(cfg)
	if !strings.HasSuffix(said, runWithCopySaid(person)+"\n") || !strings.Contains(said, "If shop also runs on Unikraft Cloud, name its service once, and approving a production change puts it live there too: "+person+" repo deliver shop --unikraft SERVICE") {
		t.Errorf("a Kraftfile app with files:\n%s", said)
	}
	checkAppWords(t, said)
}
