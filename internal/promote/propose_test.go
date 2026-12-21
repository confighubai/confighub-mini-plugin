package promote

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// An upload from a clone proposes what the clone changed since it last
// matched the base, and nothing it merely never took: a value that still says
// what the folder last matched is left as the base has it now, even when
// another upload changed it since.
func TestAnUploadProposesOnlyWhatTheFolderChanged(t *testing.T) {
	last := map[string]string{"PORT": "8080", "RATE_LIMIT_PER_MINUTE": "120", "FEATURE_X": "off", "LOG_LEVEL": "info"}
	// The base by now: another agent set the limit to 30 and the log level to debug.
	base := map[string]held{"PORT": {"app", "8080"}, "RATE_LIMIT_PER_MINUTE": {"app", "30"}, "FEATURE_X": {"app", "off"}, "LOG_LEVEL": {"app", "debug"}}
	// This clone turned FEATURE_X on, and still has the values it was taken with.
	values := map[string]string{"PORT": "8080", "RATE_LIMIT_PER_MINUTE": "120", "FEATURE_X": "on", "LOG_LEVEL": "info"}
	got := proposedValues(values, last, true, base)
	want := []proposed{{path: "FEATURE_X", from: "off", to: "on", inLast: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	// Without a note, every value the base holds differently is proposed, as
	// a folder adopted before the note existed has.
	got = proposedValues(values, nil, false, base)
	if len(got) != 3 {
		t.Errorf("without a note, got %+v", got)
	}
}

// A key the clone changed that someone else changed since is still proposed,
// and the crossing is said with both values.
func TestAKeyChangedBySomeoneElseSinceIsSaid(t *testing.T) {
	last := map[string]string{"RATE_LIMIT_PER_MINUTE": "120"}
	base := map[string]held{"RATE_LIMIT_PER_MINUTE": {"app", "30"}}
	got := proposedValues(map[string]string{"RATE_LIMIT_PER_MINUTE": "600"}, last, true, base)
	want := []proposed{{path: "RATE_LIMIT_PER_MINUTE", from: "120", to: "600", crossed: "30", inLast: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	note := crossingNote("app-base", got)
	for _, s := range []string{"was 120", "is 30 there now", "asks for 600"} {
		if !strings.Contains(note, s) {
			t.Errorf("no %q in %q", s, note)
		}
	}
	// A value the base already holds is not proposed again; a key new to the
	// folder is proposed from what the base has.
	if got := proposedValues(map[string]string{"RATE_LIMIT_PER_MINUTE": "30"}, last, true, base); len(got) != 0 {
		t.Errorf("already there, got %+v", got)
	}
	got = proposedValues(map[string]string{"WELCOME": "hello", "REPLICAS": "3"}, last, true, map[string]held{"REPLICAS": {"app", "2"}})
	want = []proposed{{path: "REPLICAS", from: "2", to: "3"}, {path: "WELCOME", to: "hello"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// The note round-trips: the name on the first line, as before, and the values
// each copy's files last matched, a value with a newline quoted.
func TestTheNoteKeepsWhatTheFilesLastMatched(t *testing.T) {
	dir := t.TempDir()
	n := journal.AdoptedNote{Name: "app", Last: map[string]map[string]string{
		"base":    {"PORT": "8080", "MOTD": "two\nlines", "Deployment/api/spec.replicas": "2"},
		"staging": {"PORT": "9090"},
	}}
	if err := journal.WriteAdoptedNote(dir, n); err != nil {
		t.Fatal(err)
	}
	if journal.AdoptedName(dir) != "app" {
		t.Error("the name is not the first line")
	}
	got, ok := journal.ReadAdoptedNote(dir)
	if !ok || !reflect.DeepEqual(got, n) {
		t.Errorf("got %+v, want %+v", got, n)
	}
	if noteDirOf([]string{filepath.Join(dir, journal.AdoptedFile)}) != dir || noteDirOf([]string{dir}) != dir {
		t.Error("noteDirOf")
	}
}

// What an order proposes is what its upload sent, line by line as cub mini
// waiting shows a change; what promoting it would also carry is what the
// hub's preview says beyond that, and a proposed key the promotion would set
// to another value is named with the value proposed.
func TestAnOrderShowsWhatItProposesApartFromWhatItWouldCarry(t *testing.T) {
	lines := []string{
		proposalLine("app", proposed{path: "FEATURE_X", from: "off", to: "on"}),
		proposalLine("app", proposed{path: "WELCOME", to: "hello"}),
		proposalLine("api", proposed{path: "Deployment/api/spec.replicas", from: "2", to: "3"}),
	}
	want := []string{"app: FEATURE_X=off → FEATURE_X=on", "app: WELCOME=hello added", "api: Deployment/api/spec.replicas 2 → 3"}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("got %q, want %q", lines, want)
	}
	w := waitingOrder{base: "app-base", scope: []string{"app-live"}, proposes: lines[:2], changes: [][]string{{
		"app: RATE_LIMIT_PER_MINUTE=120 → RATE_LIMIT_PER_MINUTE=30",
		"app: FEATURE_X=off → FEATURE_X=on",
		"app: WELCOME=hi added",
	}}}
	got := w.alsoCarried(0)
	want = []string{"app: RATE_LIMIT_PER_MINUTE=120 → RATE_LIMIT_PER_MINUTE=30", "app: WELCOME=hi added, not the hello it proposes"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	// Two orders proposing the same thing go together only when the hub would
	// promote the same thing for each.
	same := waitingOrder{base: "app-base", name: "b", scope: []string{"app-live"}, proposes: lines[:2], changes: [][]string{{"app: FEATURE_X=off → FEATURE_X=on", "app: WELCOME=hello added"}}}
	w.name = "a"
	if groups := sameChange([]waitingOrder{w, same}); len(groups) != 2 {
		t.Errorf("grouped %d, want 2", len(groups))
	}
	if groups := sameChange([]waitingOrder{same, same}); len(groups) != 1 {
		t.Errorf("grouped %d, want 1", len(groups))
	}
	// A preview that says nothing adds nothing.
	w.changes = [][]string{{"nothing: it would change no value"}}
	if got := w.alsoCarried(0); len(got) != 0 {
		t.Errorf("got %q", got)
	}
	// The order carries the proposal in its description, after the reason.
	reason, got := splitProposes("Turn FEATURE_X on" + proposesMarker + strings.Join(lines[:2], "\n"))
	if reason != "Turn FEATURE_X on" || !reflect.DeepEqual(got, lines[:2]) {
		t.Errorf("got %q, %q", reason, got)
	}
	if reason, got := splitProposes("Made by hand\n"); reason != "Made by hand" || got != nil {
		t.Errorf("got %q, %q", reason, got)
	}
}

// Two uploads in one second never ask for one change order name.
func TestOrderNamesInOneSecondDiffer(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 48, 24, 0, time.UTC)
	a, b := orderName(now), orderName(now)
	if a == b {
		t.Errorf("two names in one second are the same: %s", a)
	}
	if !regexp.MustCompile(`^upload-20261107-104824-[a-z0-9]{4}$`).MatchString(a) {
		t.Errorf("name %q", a)
	}
	if !nameTaken(errors.New("Failed: HTTP 409: Error on Tag: A Tag with the same value already exists")) || nameTaken(errors.New("HTTP 403")) {
		t.Error("nameTaken")
	}
}

// A dry run of an upload to a gated app goes the way the real upload goes,
// value by value, since cub's own dry run cannot name a settings file's Unit.
// It prints the line the change order would carry, asks the hub for nothing
// but what the files and the copies hold, and leaves the folder's note as it
// was.
func TestADryRunOfAnUploadProposesAndChangesNothing(t *testing.T) {
	log := filepath.Join(t.TempDir(), "cub.log")
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"unit list --space notes-"*) echo '[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}}]' ;;
  *"unit data app --space notes-"*) printf 'PORT=3000\nLOG_LEVEL=debug\nAPP_NAME=notes\n' ;;
  *"space get notes-live"*) echo '{"Space":{"Slug":"notes-live","ComponentID":"c1"}}' ;;
  *"space get notes-staging"*) echo '{"Space":{"Slug":"notes-staging","ComponentID":"c1"}}' ;;
  *"component get c1"*) echo '{"Component":{"Slug":"notes","AllowedChangeWorkflowIDs":["w1"]}}' ;;
  *"changeworkflow get --space workflows w1"*) echo '{"ChangeWorkflow":{"Slug":"notes-live-approval","Stages":[{"Name":"live","Prerequisites":[{"Kind":"approval"}]}]}}' ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := writeApp(t, map[string]string{".env": "PORT=3000\nLOG_LEVEL=warn\nAPP_NAME=notes\nDATABASE_PASSWORD=hunter2\n"})
	note := journal.AdoptedNote{Name: "notes", Last: map[string]map[string]string{"base": {"PORT": "3000", "LOG_LEVEL": "debug", "APP_NAME": "notes"}}}
	if err := journal.WriteAdoptedNote(dir, note); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, journal.AdoptedFile))
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "hub"}
	var err error
	out := capture(t, func() {
		err = proposeFiles(cub, c, "notes", []string{dir}, []string{"notes-live", "notes-staging"}, "Less noise in the logs", true)
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if want := "ConfigHub did not keep DATABASE_PASSWORD: its value looks like a password or a token. Have the app read it from a file, and name the file in a setting such as DATABASE_PASSWORD_FILE.\n" +
		"Without --dry-run, this would change the shared settings (notes-base) and propose the change:\n" +
		"  LOG_LEVEL: debug → warn\n" +
		"Staging would have LOG_LEVEL=warn at once, from .env.\n" +
		"Production would keep its current settings until you approve the change.\n" +
		"\nNothing has been changed.\n"; out != want {
		t.Errorf("the dry run says\n%s\nnot\n%s", out, want)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, journal.AdoptedFile)); string(after) != string(before) {
		t.Errorf("the note was written:\n%s", after)
	}
	calls, _ := os.ReadFile(log)
	for _, call := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		args := strings.TrimPrefix(call, "--context hub ")
		if !strings.HasPrefix(args, "unit list ") && !strings.HasPrefix(args, "unit data ") && !strings.HasPrefix(args, "space get ") && !strings.HasPrefix(args, "component get ") && !strings.HasPrefix(args, "changeworkflow get ") {
			t.Errorf("the dry run sent the hub more than a read: cub %s", args)
		}
	}
}

// An upload to an app whose live waits for an approval sets what its files
// changed in the base and in staging, which takes changes now, and asks for
// live with an order of its own. Staging keeps a value it holds as its own.
// The hub here has an older order still open in the base, adopt's for live,
// waiting for the person: staging is never promoted under it, or under any
// order, so that order is never read.
func TestAnUploadSetsStagingAndAsksForLiveUnderItsOwnOrder(t *testing.T) {
	log := filepath.Join(t.TempDir(), "cub.log")
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"space list --where Slug = 'notes-base'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}}]' ;;
  *"space list --where ComponentID = 'c1'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}},{"Space":{"Slug":"notes-staging","SpaceID":"s1","ComponentID":"c1","Labels":{"Variant":"staging"},"Annotations":{"UpstreamSpaceID":"s0"}}},{"Space":{"Slug":"notes-live","SpaceID":"s2","ComponentID":"c1","Labels":{"Variant":"live"},"Annotations":{"UpstreamSpaceID":"s0"}}}]' ;;
  *"unit list --space notes-"*) echo '[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}}]' ;;
  *"unit data app --space notes-staging"*) printf 'PORT=3000\nLOG_LEVEL=debug\nAPP_NAME=notes-staging\n' ;;
  *"unit data app --space notes-"*) printf 'PORT=3000\nLOG_LEVEL=debug\nAPP_NAME=notes\n' ;;
  *"space get notes-"*) echo '{"Space":{"Slug":"notes-base","ComponentID":"c1"}}' ;;
  *"component get c1"*) echo '{"Component":{"Slug":"notes","ChangeWorkflowRequired":true,"AllowedChangeWorkflowIDs":["w1"]}}' ;;
  *"changeworkflow get --space workflows w1"*) echo '{"ChangeWorkflow":{"Slug":"notes-live-approval","Stages":[{"Name":"live","Prerequisites":[{"Kind":"approval"}]}]}}' ;;
  *"function set"*"--dry-run"*) printf 'Resource: NoSchema app\n  ~ [Update] %s\n' "$(echo "$*" | sed 's/.*set-string-path \* //; s/ .*//')" ;;
  *"function set"*) ;;
  *"changeorder create --space notes-base upload-"*"--in-scope-space notes-live --change-workflow workflows/notes-live-approval"*) ;;
  *"changeorder list"*) echo '[{"ChangeOrder":{"ChangeOrderID":"o1","Slug":"adopt","State":"New","CreatedAt":"2026-11-01T00:00:00Z"}}]' ;;
  *"promote"*) echo "not promoting notes-staging: change order 'adopt' is not headed for this space" >&2; exit 1 ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	dir := writeApp(t, map[string]string{".env": "PORT=3000\nLOG_LEVEL=warn\nAPP_NAME=notes2\n"})
	note := journal.AdoptedNote{Name: "notes", Last: map[string]map[string]string{"base": {"PORT": "3000", "LOG_LEVEL": "debug", "APP_NAME": "notes"}}}
	if err := journal.WriteAdoptedNote(dir, note); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: "hub"}
	var err error
	out := capture(t, func() {
		err = proposeFiles(cub, c, "notes", []string{dir}, []string{"notes-live", "notes-staging"}, "Less noise in the logs", false)
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if want := "Changed the shared settings (notes-base), with the reason: Less noise in the logs\n" +
		"  APP_NAME: notes → notes2\n" +
		"  LOG_LEVEL: debug → warn\n" +
		"Staging keeps its own APP_NAME=notes-staging, so this change does not reach it.\n" +
		"Staging has LOG_LEVEL=warn now, from .env.\n" +
		"\nProduction keeps its current settings until you approve this change. To see the change and approve it:\n" +
		"  cub mini approve notes-base/upload-ORDER\n"; regexp.MustCompile(`upload-[0-9]{8}-[0-9]{6}-[a-z0-9]{4}`).ReplaceAllString(out, "upload-ORDER") != want {
		t.Errorf("the upload says\n%s\nnot\n%s", out, want)
	}
	calls, _ := os.ReadFile(log)
	sets := map[string]int{}
	for _, call := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		args := strings.TrimPrefix(call, "--context hub ")
		if strings.HasPrefix(args, "changeorder list") || strings.Contains(args, "promote") {
			t.Errorf("staging was taken under an order the hub chose: cub %s", args)
		}
		if strings.HasPrefix(args, "function set --space ") && !strings.Contains(args, "--dry-run") {
			f := strings.Fields(args)
			sets[f[3]+" "+f[len(f)-2]+"="+f[len(f)-1]]++
		}
	}
	for set, want := range map[string]int{"notes-base LOG_LEVEL=warn": 1, "notes-base APP_NAME=notes2": 1, "notes-staging LOG_LEVEL=warn": 1, "notes-staging APP_NAME=notes2": 0} {
		if sets[set] != want {
			t.Errorf("%s set %d times, want %d:\n%s", set, sets[set], want, calls)
		}
	}
}

// What is in use takes a version that went into the base as a whole under no
// change order: the hub's newest open one is not it. Where the Component takes
// changes only by change order, the copy is not promoted here: the command
// that makes an order of its own for it is named, and the hub is asked for
// nothing else.
func TestTakingALaterVersionNamesNoOrderOfTheHubsChoosing(t *testing.T) {
	for _, required := range []bool{true, false} {
		log := filepath.Join(t.TempDir(), "cub.log")
		cub := filepath.Join(t.TempDir(), "cub")
		script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"space get notes-staging"*) echo '{"Space":{"Slug":"notes-staging","SpaceID":"s1","ComponentID":"c1","Annotations":{"UpstreamSpaceID":"s0"}}}' ;;
  *"space get s0"*|*"space get notes-base"*) echo '{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}}' ;;
  *"component get c1"*) echo '{"Component":{"Slug":"notes","ChangeWorkflowRequired":` + fmt.Sprint(required) + `}}' ;;
  *"context list"*) echo '[{"name":"hub","coordinate":{"serverURL":"http://hub"}}]' ;;
  *"api POST promote"*) cat >> ` + log + `.body; echo '{"Plan":"p1","Spaces":[{"SpaceSlug":"notes-staging","Action":"Unchanged"}]}' ;;
  *"changeorder list"*) echo '[{"ChangeOrder":{"ChangeOrderID":"o1","Slug":"adopt","State":"New","CreatedAt":"2026-11-01T00:00:00Z"}}]' ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
		if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CUB_CONFIG", t.TempDir())
		t.Setenv("CUB_CONTEXT", "hub")
		var err error
		out := capture(t, func() { err = takeLater(cub, []string{"notes-staging"}, "A later version", false, true) })
		if err != nil {
			t.Fatalf("required %v: %v\n%s", required, err, out)
		}
		calls, _ := os.ReadFile(log)
		if strings.Contains(string(calls), "changeorder list") {
			t.Errorf("required %v: the hub was asked for its open orders:\n%s", required, calls)
		}
		body, _ := os.ReadFile(log + ".body")
		switch {
		case required && !strings.Contains(out, "cub mini promote notes-staging"):
			t.Errorf("the command that makes an order of its own is not named:\n%s", out)
		case required && len(body) > 0:
			t.Errorf("a promotion was previewed under no order, which the hub refuses:\n%s", body)
		case !required && (!strings.Contains(string(body), `"WhereSpace"`) || strings.Contains(string(body), "ChangeOrderID")):
			t.Errorf("the preview should name no order: %s", body)
		case !required && !strings.Contains(out, "notes-staging: nothing to take."):
			t.Errorf("got:\n%s", out)
		}
	}
}

// fakeGatedHub is a cub that answers reads for notes-base, notes-staging and
// notes-live, live waiting for an approval, with each copy's settings file as
// given, and refuses anything else.
func fakeGatedHub(t *testing.T, data map[string]string) string {
	cub := filepath.Join(t.TempDir(), "cub")
	script := "#!/bin/sh\ncase \"$*\" in\n"
	for space, d := range data {
		script += fmt.Sprintf("  *\"unit data app --space %s\"*) printf '%s' ;;\n", space, strings.ReplaceAll(d, "\n", `\n`))
	}
	script += `  *"unit list --space notes-"*) echo '[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}}]' ;;
  *"space get notes-live"*) echo '{"Space":{"Slug":"notes-live","ComponentID":"c1"}}' ;;
  *"space get notes-staging"*) echo '{"Space":{"Slug":"notes-staging","ComponentID":"c1"}}' ;;
  *"component get c1"*) echo '{"Component":{"Slug":"notes","AllowedChangeWorkflowIDs":["w1"]}}' ;;
  *"changeworkflow get --space workflows w1"*) echo '{"ChangeWorkflow":{"Slug":"notes-live-approval","Stages":[{"Name":"live","Prerequisites":[{"Kind":"approval"}]}]}}' ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return cub
}

// An agent's key is not shown staging. Its upload of a folder that keeps
// .env.staging proposes what .env changed, and leaves .env.staging out, named:
// read as the base's, staging's own values would have replaced the base's.
func TestAnAgentsUploadLeavesOutTheOwnFileOfACopyItCannotRead(t *testing.T) {
	cub := fakeGatedHub(t, map[string]string{
		"notes-base": "PORT=3000\nLOG_LEVEL=info\nGREETING=hi\n",
		"notes-live": "PORT=3000\nLOG_LEVEL=warn\nGREETING=hi\n",
	})
	dir := writeApp(t, map[string]string{
		".env":            "PORT=3000\nLOG_LEVEL=info\nGREETING=hello\n",
		".env.staging":    "LOG_LEVEL=debug\n",
		".env.production": "LOG_LEVEL=warn\n",
	})
	note := journal.AdoptedNote{Name: "notes", Last: map[string]map[string]string{
		"base": {"PORT": "3000", "LOG_LEVEL": "info", "GREETING": "hi"}, "staging": {"LOG_LEVEL": "debug"}, "live": {"LOG_LEVEL": "warn"}}}
	if err := journal.WriteAdoptedNote(dir, note); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "agent"}
	var err error
	out := capture(t, func() {
		err = proposeFiles(cub, c, "notes", []string{dir}, []string{"notes-live"}, "A warmer greeting", true)
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "propose the change:\n  GREETING: hi → hello\n") || strings.Contains(out, "LOG_LEVEL: info → debug") {
		t.Errorf("staging's own value went into the base's proposal:\n%s", out)
	}
	if !strings.Contains(out, "Not proposed: .env.staging, notes-staging's own. This key cannot read that copy, so nothing from that file is proposed or put in the shared settings.\n") {
		t.Errorf("the file left out is not named:\n%s", out)
	}
}

// Staging keeps a value its own file sets, even where the base holds the same
// value, which an earlier upload could have put there: a change to the base
// does not replace it.
func TestStagingKeepsWhatItsOwnFileSetsWhenTheBaseHasTheSame(t *testing.T) {
	cub := fakeGatedHub(t, map[string]string{
		"notes-base":    "PORT=3000\nLOG_LEVEL=debug\n",
		"notes-staging": "PORT=3000\nLOG_LEVEL=debug\n",
		"notes-live":    "PORT=3000\nLOG_LEVEL=warn\n",
	})
	dir := writeApp(t, map[string]string{".env": "PORT=3001\nLOG_LEVEL=info\n", ".env.staging": "LOG_LEVEL=debug\n"})
	note := journal.AdoptedNote{Name: "notes", Last: map[string]map[string]string{
		"base": {"PORT": "3000", "LOG_LEVEL": "debug"}, "staging": {"LOG_LEVEL": "debug"}}}
	if err := journal.WriteAdoptedNote(dir, note); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "hub"}
	var err error
	out := capture(t, func() {
		err = proposeFiles(cub, c, "notes", []string{dir}, []string{"notes-live", "notes-staging"}, "Quieter logs", true)
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"Staging keeps its own LOG_LEVEL=debug, so this change does not reach it.\n", "Staging would have PORT=3001 at once, from .env.\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Staging would have LOG_LEVEL") {
		t.Errorf("staging's own value would be replaced:\n%s", out)
	}
}

// With staging readable, as require-approval --agent now gives it, an agent's
// upload compares .env.staging with staging and sets what it changed there as
// staging's own; nothing in it goes into the base or the order for live.
func TestAnAgentsUploadSetsStagingsOwnFileInStagingOnly(t *testing.T) {
	cub := fakeGatedHub(t, map[string]string{
		"notes-base":    "PORT=3000\nLOG_LEVEL=info\nRATE_LIMIT=100\n",
		"notes-staging": "PORT=3000\nLOG_LEVEL=debug\nRATE_LIMIT=50\n",
		"notes-live":    "PORT=3000\nLOG_LEVEL=warn\nRATE_LIMIT=100\n",
	})
	dir := writeApp(t, map[string]string{
		".env":         "PORT=3000\nLOG_LEVEL=info\nRATE_LIMIT=100\n",
		".env.staging": "LOG_LEVEL=debug\nRATE_LIMIT=40\n",
	})
	note := journal.AdoptedNote{Name: "notes", Last: map[string]map[string]string{
		"base": {"PORT": "3000", "LOG_LEVEL": "info", "RATE_LIMIT": "100"}, "staging": {"LOG_LEVEL": "debug", "RATE_LIMIT": "50"}}}
	if err := journal.WriteAdoptedNote(dir, note); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "agent"}
	var err error
	out := capture(t, func() {
		err = proposeFiles(cub, c, "notes", []string{dir}, []string{"notes-live", "notes-staging"}, "Staging is load tested at 40", true)
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "Staging would have its own RATE_LIMIT=40, from .env.staging.\n") {
		t.Errorf("staging's own value is not set in staging:\n%s", out)
	}
	if strings.Contains(out, "change the shared settings") || strings.Contains(out, "Not proposed: .env.staging") {
		t.Errorf("staging's own file went to the base, or was left out:\n%s", out)
	}
}

// The copies an agent's key may change at once are those with no approval in
// front of them: staging, not live.
func TestOpenCopiesAreThoseNoApprovalGates(t *testing.T) {
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
echo "$*" >> "$(dirname "$0")/reads"
case "$*" in
  *"space list --where Slug = 'notes-base'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}}]' ;;
  *"space list --where ComponentID = 'c1'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}},{"Space":{"Slug":"notes-staging","SpaceID":"s1","ComponentID":"c1","Annotations":{"UpstreamSpaceID":"s0"}}},{"Space":{"Slug":"notes-live","SpaceID":"s2","ComponentID":"c1","Annotations":{"UpstreamSpaceID":"s0"}}}]' ;;
  *"space get notes-live"*) echo '{"Space":{"Slug":"notes-live","ComponentID":"c1"}}' ;;
  *"space get notes-staging"*) echo '{"Space":{"Slug":"notes-staging","ComponentID":"c1"}}' ;;
  *"component get c1"*) echo '{"Component":{"Slug":"notes","AllowedChangeWorkflowIDs":["w1","w2"]}}' ;;
  *"changeworkflow get --space workflows w1"*) echo '{"ChangeWorkflow":{"Slug":"notes-live-approval","Stages":[{"Name":"live","Prerequisites":[{"Kind":"approval"}]}]}}' ;;
  *"changeworkflow get --space workflows w2"*) echo '{"ChangeWorkflow":{"Slug":"notes-staging","Stages":[{"Name":"staging"}]}}' ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := OpenCopies(cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "hub"}, "notes")
	if err != nil || !reflect.DeepEqual(got, []string{"notes-staging"}) {
		t.Errorf("got %v, %v", got, err)
	}
	reads, err := os.ReadFile(filepath.Join(filepath.Dir(cub), "reads"))
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"component get c1", "changeworkflow get --space workflows w1", "changeworkflow get --space workflows w2"} {
		if n := strings.Count(string(reads), op); n != 1 {
			t.Errorf("%s read %d times during one scan; want once", op, n)
		}
	}

}
