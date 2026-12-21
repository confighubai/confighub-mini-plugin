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

// A folder with a Git remote to a Heroku app and no settings file is handed
// on; so is one whose app the person names with --heroku, which goes with
// the request. A folder with only a Procfile is told how to name the app.
func TestStagingInAFolderOnHerokuGoesOn(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	installPackage(t, cfg)
	if err := os.Remove(filepath.Join(project, ".env")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "Procfile"), []byte("web: bundle exec puma\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	handed := handedJobs(t, "connected\n")
	var out bytes.Buffer
	if err := appJob("staging", nil, &out); err != nil {
		t.Fatal(err)
	}
	if len(*handed) != 0 || !strings.Contains(out.String(), "has a Procfile, as an app on Heroku has, and no Git remote to a Heroku app. If it runs on Heroku, name the app once and its config vars are read from there: /confighub:staging --heroku APP") {
		t.Errorf("a Procfile alone: %v\n%s", *handed, out.String())
	}
	out.Reset()
	if err := appJob("staging", []string{"--heroku", "shop-api"}, &out); err != nil {
		t.Fatal(err)
	}
	if len(*handed) != 1 || (*handed)[0].Heroku != "shop-api" || (*handed)[0].Dir != project {
		t.Errorf("named: %+v", *handed)
	}
	if err := os.WriteFile(filepath.Join(project, ".git", "config"), []byte("[remote \"heroku\"]\n\turl = https://git.heroku.com/shop-api.git\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := appJob("staging", nil, &out); err != nil {
		t.Fatal(err)
	}
	if len(*handed) != 2 || (*handed)[1].Heroku != "" || out.String() != "connected\n" {
		t.Errorf("remote: %+v %q", *handed, out.String())
	}
	for _, bad := range [][]string{{"--heroku"}, {"--heroku", "Shop_API"}, {"--heroku", "a", "--heroku", "b"}} {
		if err := appJob("staging", bad, &out); err == nil {
			t.Errorf("%v was taken", bad)
		}
	}
	if err := appJob("start-from", []string{"shop", "--heroku", "shop-api"}, &out); err == nil {
		t.Errorf("start-from took --heroku")
	}
}

// In a folder on Heroku with no settings file, production starts from the
// production app's config vars and staging from the pipeline's staging
// app's; the person reads both apps, what stays on Heroku, that approving
// puts a production change live there and restarts the app, and the
// command. No value is shown, and an app the person named is kept for
// approving.
func TestStagingStartsProductionFromHeroku(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
	if err := os.Remove(filepath.Join(project, ".env")); err != nil {
		t.Fatal(err)
	}
	stubSteps(t, nil, "", false, nil)
	var asked []string
	appJobSteps.readHost = func(dir, heroku, _ string) (*promote.HostStart, error) {
		asked = append(asked, heroku)
		return &promote.HostStart{Host: "Heroku", Where: "Heroku app shop-api", App: "shop-api", StagingApp: "shop-api-staging",
			Production: map[string]string{"APP_BANNER": "baseline", "WEB_CONCURRENCY": "4"}, Staging: map[string]string{"APP_BANNER": "teal", "WEB_CONCURRENCY": "2"},
			StagingWhere: "Heroku app shop-api-staging", Left: 3}, nil
	}
	var kept []string
	appJobSteps.keepHeroku = func(cub, app, dir, production, staging string, named bool) error {
		kept = append(kept, app, production, staging)
		return nil
	}
	said, err := runAppJob(pkg, appJobRequest{Job: "staging", Dir: project, Heroku: "shop-api"})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("what the person sees:\n%s", said)
	want := []string{
		"shop now has a staging and a production copy of its settings, in a hub on this machine. Production starts from the 2 settings Heroku app shop-api holds for production, and staging from the 2 settings Heroku app shop-api-staging holds. Nothing on Heroku was changed, and no settings file was written in this folder.",
		stagingProductionSaid,
		"Left on Heroku as they are, and not in the hub: 3 settings that hold a credential, are set by the app's add-ons, such as DATABASE_URL, or are Heroku's own.",
		"Approving a production change puts it live on Heroku app shop-api. In a terminal of your own: " + journal.PersonCub(cfg) + " variant approve --change-order shop; the first time, it asks you once whether production's settings go there. Heroku restarts the app each time its config vars change.",
		"Staging changes can reach Heroku app shop-api-staging, the staging app, and never production. To send them there from now on, say yes once, in a terminal of your own: " + journal.PersonCub(cfg) + " repo deliver shop --staging",
		nextSessionSaid,
	}
	if said != strings.Join(want, "\n")+"\n" {
		t.Errorf("got:\n%s\nwant:\n%s", said, strings.Join(want, "\n"))
	}
	checkAppWords(t, said)
	for _, value := range []string{"baseline", "teal", "=4", "=2"} {
		if strings.Contains(said, value) {
			t.Errorf("shows a value, %s", value)
		}
	}
	if strings.Join(asked, ",") != "shop-api" || strings.Join(kept, ",") != "shop,shop-api,shop-api-staging" {
		t.Errorf("read %v, kept %v", asked, kept)
	}
}

// A folder with no settings file and no link is told every link looked
// for, Heroku's among them. A folder with a Procfile and a settings file is
// connected from its files, says how to name its Heroku app if it runs
// there too, and still ends with how to run the app with a copy's settings;
// a folder on Heroku gets neither line.
func TestStagingLinesForAProcfileApp(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
	if err := os.WriteFile(filepath.Join(project, "Procfile"), []byte("web: gunicorn app:app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := noSettingsSaid("staging", project); !strings.Contains(got, "Fly (fly.toml) or Heroku (a Git remote from heroku git:remote), and found none.") {
		t.Errorf("found none: %s", got)
	}
	stubSteps(t, nil, "", false, nil)
	said, err := runAppJob(pkg, appJobRequest{Job: "staging", Dir: project})
	if err != nil {
		t.Fatal(err)
	}
	person := journal.PersonCub(cfg)
	if !strings.HasSuffix(said, runWithCopySaid(person)+"\n") || !strings.Contains(said, "If shop also runs on Heroku, name its Heroku app once, and approving a production change puts it live there too: "+person+" repo deliver shop --heroku APP") {
		t.Errorf("a Procfile app with files:\n%s", said)
	}
	checkAppWords(t, said)
}
