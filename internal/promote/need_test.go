package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// A copy takes the provider registered for it before one registered for any;
// several of the same standing are a choice, none is an unmet need.
func TestACopyTakesItsOwnProviderBeforeOneForAny(t *testing.T) {
	providers := []service{{Name: "pg-any", Kind: "postgres"}, {Name: "pg-live", Kind: "postgres", For: "live"}, {Name: "pg-staging", Kind: "postgres", For: "staging"}}
	for variant, want := range map[string]string{"staging": "pg-staging", "live": "pg-live", "demo": "pg-any"} {
		p, several, err := chooseProvider(variant, "", providers)
		if err != nil || p == nil || p.Name != want || len(several) > 0 {
			t.Errorf("%s: got %v, %v, %v; want %s", variant, p, several, err, want)
		}
	}
	two := []service{{Name: "pg-a", For: "staging"}, {Name: "pg-b", For: "staging"}}
	if p, several, err := chooseProvider("staging", "", two); err != nil || p != nil || strings.Join(several, " ") != "pg-a pg-b" {
		t.Errorf("two for staging: got %v, %v, %v; want a choice between them", p, several, err)
	}
	if p, several, err := chooseProvider("staging", "pg-b", two); err != nil || p == nil || p.Name != "pg-b" || len(several) > 0 {
		t.Errorf("named: got %v, %v, %v; want pg-b", p, several, err)
	}
	if p, several, err := chooseProvider("live", "", two); err != nil || p != nil || len(several) > 0 {
		t.Errorf("none for live: got %v, %v, %v; want an unmet need", p, several, err)
	}
	if _, _, err := chooseProvider("live", "pg-a", two); err == nil || !strings.Contains(err.Error(), "registered for staging, not live") {
		t.Errorf("a provider for another copy, named: got %v", err)
	}
	if _, _, err := chooseProvider("live", "pg-z", two); err == nil || !strings.Contains(err.Error(), "no provider pg-z") {
		t.Errorf("a provider that is not there: got %v", err)
	}
}

// A provider's values are settings: a password in them, by name or written
// into the address, is refused and sent to cub mini secret; so is a setting
// the kind does not name, or one it names left out.
func TestAProvidersValuesAreSettingsOnly(t *testing.T) {
	if err := settingsOnly("postgres", env("DATABASE_URL=postgres://app@db.internal:5432/app")); err != nil {
		t.Errorf("a plain address: %v", err)
	}
	if err := settingsOnly("s3", env("S3_BUCKET=app-uploads", "S3_ENDPOINT=https://s3.example.net")); err != nil {
		t.Errorf("two settings: %v", err)
	}
	for _, bad := range []struct{ values, want string }{
		{"DATABASE_URL=postgres://app:hunter2@db.internal:5432/app", "cub mini secret set APP DATABASE_PASSWORD"},
		{"DATABASE_URL=postgres://app@db.internal:5432/app DATABASE_PASSWORD=hunter2", "DATABASE_PASSWORD holds a password"},
		{"DATABASE_URL=postgres://app@db.internal:5432/app POOL_SIZE=5", "a postgres gives DATABASE_URL, not POOL_SIZE"},
		{"S3_BUCKET=app-uploads", "say S3_ENDPOINT=VALUE"},
	} {
		err := settingsOnly(map[bool]string{true: "s3", false: "postgres"}[strings.HasPrefix(bad.values, "S3")], env(strings.Fields(bad.values)...))
		if err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%s: got %v; want %q", bad.values, err, bad.want)
		}
	}
}

// The binding names the copy's resource as its file does, and the provider's
// as a file with no name, so that the hub finds both.
func TestBindingsNameEachSideAsTheHubDoes(t *testing.T) {
	got := bindings("postgres", envResource("PORT=8080\nconfigHub.configName=app\n"), envResource("DATABASE_URL=x\n"))
	want := []string{"--manual-binding", "NoSchema:app:DATABASE_URL=NoSchema:NoName:DATABASE_URL"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := bindings("s3", "app", "NoName"); len(got) != 4 || !strings.Contains(got[3], "S3_ENDPOINT") {
		t.Errorf("one binding per setting of the kind: %v", got)
	}
}

// A copy still needs a kind while any of its settings has no value, and names
// it only when it carries every one.
func TestStillNeededAndNamed(t *testing.T) {
	if !stillNeeded("DATABASE_URL=confighubplaceholder\n", kinds["postgres"]) {
		t.Error("a placeholder is a need")
	}
	if stillNeeded("DATABASE_URL=postgres://app@db:5432/app\n", kinds["postgres"]) {
		t.Error("a value is not")
	}
	if !named(env("S3_BUCKET=b", "S3_ENDPOINT=e"), kinds["s3"]) || named(env("S3_BUCKET=b"), kinds["s3"]) {
		t.Error("named wants every setting of the kind")
	}
	if kindOf("REDIS_URL") != "redis" || kindOf("PORT") != "" {
		t.Error("kindOf")
	}
}

// With no provider registered, need names the settings in the base as the
// app's own and in the copy with no value, and says the copy is unmet; nothing
// is linked.
func TestNeedWithNoProviderSaysWhatIsUnmet(t *testing.T) {
	config := t.TempDir()
	cub := filepath.Join(t.TempDir(), "cub")
	log := filepath.Join(config, "calls")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"space list --where Slug = 'notes-base'"*) echo '[{"Space":{"SpaceID":"b1","ComponentID":"c1","Slug":"notes-base"}}]' ;;
  *"space list --where ComponentID = 'c1'"*) echo '[{"Space":{"SpaceID":"b1","Slug":"notes-base","Labels":{"Variant":"base"}}},{"Space":{"SpaceID":"s1","Slug":"notes-staging","Labels":{"Variant":"staging"},"Annotations":{"UpstreamSpaceID":"b1"}}}]' ;;
  *"space get services"*) echo "not found" >&2; exit 1 ;;
  *"unit data"*) printf 'PORT=8080\nconfigHub.configName=app\n' ;;
  *"function set"*) echo ok ;;
  *) echo '[]' ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", config)
	t.Setenv("CUB_CONTEXT", "hub")
	if err := Need(cub, []string{"notes", "postgres"}); err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(log)
	got := string(calls)
	if !strings.Contains(got, "function set --space notes-base --toolchain AppConfig/Env --unit app --change-desc notes needs a postgres --protect -- set-string-path * DATABASE_URL confighubplaceholder") {
		t.Errorf("the base does not name the need as the app's own:\n%s", got)
	}
	if !strings.Contains(got, "function set --space notes-staging --toolchain AppConfig/Env --unit app --change-desc notes needs a postgres -- set-string-path * DATABASE_URL confighubplaceholder") {
		t.Errorf("the copy does not name the need:\n%s", got)
	}
	if strings.Contains(got, "link create") {
		t.Errorf("linked with no provider:\n%s", got)
	}
}

// A kind this does not know, and an app that is not here, are refused by name.
func TestNeedRefusesWhatItDoesNotKnow(t *testing.T) {
	config := t.TempDir()
	cub := filepath.Join(t.TempDir(), "cub")
	if err := os.WriteFile(cub, []byte("#!/bin/sh\necho '[]'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", config)
	t.Setenv("CUB_CONTEXT", "hub")
	if err := Need(cub, []string{"notes", "kafka"}); err == nil || !strings.Contains(err.Error(), "not a kind of service") {
		t.Errorf("kafka: %v", err)
	}
	if err := Need(cub, []string{"notes", "postgres"}); err == nil || !strings.Contains(err.Error(), "no app named notes") {
		t.Errorf("an app that is not here: %v", err)
	}
	if err := Provide(cub, []string{"pg", "postgres", "DATABASE_URL=postgres://a:b@c/d", "--change-desc", "x"}); err == nil || !strings.Contains(err.Error(), "cub mini secret") {
		t.Errorf("a password in the address: %v", err)
	}
}

// gatedHub is a fake cub for an app whose live copy is behind approval, with a
// Postgres registered for staging and one for live. ME is who it is signed in
// as; services, when "hidden", cannot be read, as an agent's key cannot.
func gatedHub(t *testing.T, me, services, liveData, providerLive string) (string, string) {
	t.Helper()
	config := t.TempDir()
	cub := filepath.Join(t.TempDir(), "cub")
	log := filepath.Join(config, "calls")
	servicesGet := "echo ok"
	if services == "hidden" {
		servicesGet = `echo 'space "services" not found' >&2; exit 1`
	}
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"space list --where Slug = 'notes-base'"*) echo '[{"Space":{"SpaceID":"b1","ComponentID":"c1","Slug":"notes-base"}}]' ;;
  *"space list --where ComponentID = 'c1'"*) echo '[{"Space":{"SpaceID":"b1","Slug":"notes-base","Labels":{"Variant":"base"}}},{"Space":{"SpaceID":"s1","Slug":"notes-staging","Labels":{"Variant":"staging"},"Annotations":{"UpstreamSpaceID":"b1"}}},{"Space":{"SpaceID":"l1","Slug":"notes-live","Labels":{"Variant":"live"},"Annotations":{"UpstreamSpaceID":"b1"}}}]' ;;
  *"space get services"*) ` + servicesGet + ` ;;
  *"space get notes-"*"-o json"*) echo '{"Space":{"ComponentID":"c1"}}' ;;
  *"component get c1"*) echo '{"Component":{"Slug":"notes","AllowedChangeWorkflowIDs":["wf1"]}}' ;;
  *"changeworkflow get --space workflows wf1"*) echo '{"ChangeWorkflow":{"Slug":"notes-live-approval","Stages":[{"Name":"live","Prerequisites":["approval"]}]}}' ;;
  *"changeworkflow get --space workflows notes-live-approval"*) echo '{"ChangeWorkflow":{"Slug":"notes-live-approval","AttestationPrerequisites":[{"Name":"approval","FromUserIDs":["u-ana"]}]}}' ;;
  *"context get -o json"*) echo '{"coordinate":{"user":"` + me + `"}}' ;;
  *"user list"*) echo '[{"User":{"UserID":"u-ana","Username":"ana@example.com"}}]' ;;
  *"unit list --space services"*) echo '[{"Unit":{"Slug":"pg-live","UnitID":"p-live","Labels":{"Provides":"postgres","For":"live"}}},{"Unit":{"Slug":"pg-staging","UnitID":"p-staging","Labels":{"Provides":"postgres","For":"staging"}}}]' ;;
  *"unit data --space services pg-live"*) printf '` + providerLive + `\n' ;;
  *"unit data --space services pg-staging"*) printf 'DATABASE_URL=postgres://notes@db.staging.internal:5432/notes\n' ;;
  *"unit data --space notes-staging app"*) printf 'PORT=8080\nconfigHub.configName=app\nDATABASE_URL=postgres://notes@db.staging.internal:5432/notes\n' ;;
  *"unit data --space notes-live app"*) printf '` + liveData + `' ;;
  *"unit data --space notes-base app"*) printf 'PORT=8080\nconfigHub.configName=app\nDATABASE_URL=confighubplaceholder\n' ;;
  *) echo '[]' ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", config)
	t.Setenv("CUB_CONTEXT", "hub")
	return cub, log
}

func calls(t *testing.T, log string) string {
	t.Helper()
	b, _ := os.ReadFile(log)
	return string(b)
}

// need writes nothing into a copy behind approval: staging takes its
// provider by a Link that updates it, and live's provider is proposed with a
// change order of its own, under live's workflow, that says who provides what.
func TestNeedProposesTheProviderForACopyBehindApproval(t *testing.T) {
	cub, log := gatedHub(t, "ana@example.com", "", `PORT=8080\nconfigHub.configName=app\n`, "DATABASE_URL=postgres://notes@db.example.net:5432/notes")
	if err := Need(cub, []string{"notes", "postgres"}); err != nil {
		t.Fatal(err)
	}
	got := calls(t, log)
	if !strings.Contains(got, "link create --space notes-staging needs-postgres app pg-staging services --update-type NeedsProvides --auto-update") {
		t.Errorf("staging does not take its provider by a Link that updates it:\n%s", got)
	}
	for _, l := range strings.Split(got, "\n") {
		if strings.Contains(l, "--space notes-live") && (strings.HasPrefix(l, "function set") || strings.HasPrefix(l, "link create") || strings.HasPrefix(l, "unit update")) {
			t.Errorf("live was written without an approval: %s", l)
		}
	}
	want := "changeorder create --space notes-base need-postgres-"
	i := strings.Index(got, want)
	if i < 0 {
		t.Fatalf("no change order asks for live:\n%s", got)
	}
	order := got[i : i+strings.Index(got[i:], "\n")]
	for _, part := range []string{"--in-scope-space notes-live", "--change-workflow workflows/notes-live-approval",
		"--description provided by pg-live: DATABASE_URL=postgres://notes@db.example.net:5432/notes", "app: DATABASE_URL=postgres://notes@db.example.net:5432/notes added",
		"--label Need=postgres", "--label Copy=notes-live", "--label Provider=pg-live"} {
		if !strings.Contains(got[i:], part) {
			t.Errorf("the order lacks %q: %s", part, order)
		}
	}
}

// An agent on a key of its own cannot read the providers. Its need still
// proposes for live, naming no values: the person's approval reads them.
func TestAnAgentsNeedProposesAndWritesNothingIntoLive(t *testing.T) {
	cub, log := gatedHub(t, "bot@serviceaccount", "hidden", `PORT=8080\nconfigHub.configName=app\n`, "")
	if err := Need(cub, []string{"notes", "postgres"}); err != nil {
		t.Fatal(err)
	}
	got := calls(t, log)
	if !strings.Contains(got, "changeorder create --space notes-base need-postgres-") || !strings.Contains(got, "--description notes needs a postgres: the provider registered for it gives its settings once approved") {
		t.Errorf("the agent's need does not propose for live:\n%s", got)
	}
	if strings.Contains(got, "--label Provider=") {
		t.Errorf("an order naming a provider the agent could not read:\n%s", got)
	}
	for _, l := range strings.Split(got, "\n") {
		if strings.Contains(l, "--space notes-live") && (strings.HasPrefix(l, "function set") || strings.HasPrefix(l, "link create") || strings.HasPrefix(l, "unit update")) {
			t.Errorf("live was written: %s", l)
		}
	}
}

// Approving a need order: someone the workflow does not name is refused
// before anything is written; a provider that moved since the order was made
// is refused too; otherwise the copy takes exactly what was proposed, by a
// Link that does not update it by itself, the approval is recorded on the
// copy's revision, and the order is marked taken.
func TestApproveNeedWritesOnlyWhatThePersonRead(t *testing.T) {
	proposed := "DATABASE_URL=postgres://notes@db.example.net:5432/notes"
	w := waitingOrder{base: "notes-base", name: "need-postgres-x", scope: []string{"notes-live"},
		need:     needOrder{base: "notes-base", name: "need-postgres-x", kind: "postgres", copy: "notes-live", provider: "pg-live", description: "provided by pg-live: " + proposed, values: env(proposed)},
		proposes: []string{"app: " + proposed + " added"}}
	yes := func() (bool, error) { return true, nil }

	cub, log := gatedHub(t, "bot@serviceaccount", "", `PORT=8080\nconfigHub.configName=app\n`, proposed)
	c := mustClient(t, cub)
	if err := approveNeed(c, w, "ok", yes); err == nil || !strings.Contains(err.Error(), "only someone workflows/notes-live-approval names may approve") {
		t.Errorf("an agent approved: %v", err)
	}
	if got := calls(t, log); strings.Contains(got, "unit update") || strings.Contains(got, "link create") {
		t.Errorf("written before the approval was refused:\n%s", got)
	}

	cub, log = gatedHub(t, "ana@example.com", "", `PORT=8080\nconfigHub.configName=app\n`, "DATABASE_URL=postgres://notes@db9.example.net:5432/notes")
	if err := approveNeed(mustClient(t, cub), w, "ok", yes); err == nil || !strings.Contains(err.Error(), "now gives DATABASE_URL=postgres://notes@db9.example.net:5432/notes, not the DATABASE_URL=postgres://notes@db.example.net:5432/notes this order proposes") {
		t.Errorf("a provider that moved since: %v", err)
	}
	if got := calls(t, log); strings.Contains(got, "unit update") {
		t.Errorf("written though the provider moved:\n%s", got)
	}

	cub, log = gatedHub(t, "ana@example.com", "", `PORT=8080\nconfigHub.configName=app\n`+proposed+`\n`, proposed)
	if err := approveNeed(mustClient(t, cub), w, "ok", yes); err != nil {
		t.Fatal(err)
	}
	got := calls(t, log)
	for _, want := range []string{
		"link create --space notes-live needs-postgres app pg-live services --update-type NeedsProvides --no-auto-update --protect",
		"unit update --space notes-live app --patch --resolve Link:needs-postgres",
		"variant approve notes-live --all --note ok",
		"changeorder update need-postgres-x --space notes-base --patch --label Taken=true",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("approving did not run %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "--auto-update ") {
		t.Errorf("live was linked so that it updates by itself:\n%s", got)
	}
}

// A need order is read back from its labels and description; one taken or
// refused no longer waits, whatever the hub's own state of it says.
func TestANeedOrderIsReadFromItsLabels(t *testing.T) {
	co := map[string]any{"SpaceSlug": "notes-base", "Slug": "need-postgres-x", "State": "Released",
		"Description": "provided by pg-live: DATABASE_URL=postgres://notes@db.example.net:5432/notes" + proposesMarker + "app: DATABASE_URL=a → DATABASE_URL=b",
		"Labels":      map[string]any{"Need": "postgres", "Copy": "notes-live", "Provider": "pg-live"}}
	o, ok := asNeedOrder(co)
	if !ok || o.copy != "notes-live" || o.provider != "pg-live" || o.values["DATABASE_URL"] != "postgres://notes@db.example.net:5432/notes" {
		t.Errorf("read as %+v, %v", o, ok)
	}
	co["Labels"].(map[string]any)["Taken"] = "true"
	if _, ok := asNeedOrder(co); ok {
		t.Error("a taken order still waits")
	}
	delete(co["Labels"].(map[string]any), "Taken")
	co["AbortedReason"] = "no"
	if _, ok := asNeedOrder(co); ok {
		t.Error("a refused order still waits")
	}
	if got := needLines(env("DATABASE_URL=confighubplaceholder"), env("DATABASE_URL=x"), kinds["postgres"]); strings.Join(got, "|") != "app: DATABASE_URL=confighubplaceholder → DATABASE_URL=x" {
		t.Errorf("lines: %v", got)
	}
	if !strings.HasPrefix(needOrderName("postgres", time.Now()), "need-postgres-") {
		t.Error("named like an upload's order, by its kind")
	}
}

func mustClient(t *testing.T, cub string) cubclient.Client {
	t.Helper()
	return cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: os.Getenv("CUB_CONTEXT")}
}
