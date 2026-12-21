package promote

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// blameRow is one field of a settings Unit as cub unit blame gives it: its
// value, whether the copy keeps it as its own, and the change it came from.
func blameRow(key, value string, protected bool, space, desc string) map[string]any {
	return map[string]any{"ResourceType": "NoSchema", "ResourceName": "app", "Path": key, "Value": value, "Protected": protected,
		"Chain": []any{map[string]any{"SpaceSlug": space, "UnitSlug": "app", "Description": desc + "| Functions: set-string-path"}}}
}

func blameAnswer(t *testing.T, rows ...map[string]any) string {
	b, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// starterHub is a hub where the vercel starter connected shop. The person
// set EDGE_REGION=fra1 in .env.production and EDGE_MAX_DURATION=10, equal to
// the default, in .env.staging; someone in the hub set EDGE_CACHE_SECONDS=30
// in the starter's Unit before the app arrived; and another starter's change
// set LOG_LEVEL in the starter's Unit.
func starterHub(t *testing.T, protectEqual bool) map[string]string {
	left := starter.LeftValue([]starter.Left{
		{Key: "EDGE_REGION", Copy: "live", Value: "fra1", By: "you, in .env.production"},
		{Key: "EDGE_MAX_DURATION", Copy: "staging", Value: "10", By: "you, in .env.staging"},
		{Key: "EDGE_CACHE_SECONDS", Value: "30", By: "someone in the hub, in pattern-vercel/vercel-service"},
	})
	comp, _ := json.Marshal(map[string]any{"Component": map[string]any{"ComponentID": "shop-id", "Slug": "shop", "Annotations": map[string]any{
		starter.StarterAnnotation: "vercel@1", starter.DeliveryAnnotation: "add-on vercel to production", starter.LeftAnnotation: left}}})
	v1 := "Starter vercel, version 1: "
	region := blameRow("EDGE_REGION", "iad1", false, "pattern-vercel", v1+"Functions run in Vercel's default region.")
	cache := blameRow("EDGE_CACHE_SECONDS", "30", false, "pattern-vercel", "Bob: thirty seconds, so that a price change shows before a sale starts")
	duration := blameRow("EDGE_MAX_DURATION", "10", false, "pattern-vercel", v1+"A function stops after ten seconds.")
	logLevel := blameRow("LOG_LEVEL", "info", false, "pattern-vercel", "Starter web, version 1: Logs say what happened.")
	equal := blameRow("EDGE_MAX_DURATION", "10", protectEqual, "pattern-vercel", v1+"A function stops after ten seconds.")
	return map[string]string{
		"component get shop":  string(comp),
		"space list":          `[{"Space":{"Slug":"shop-base","ComponentID":"shop-id","Labels":{"Variant":"base"}}},{"Space":{"Slug":"shop-staging","ComponentID":"shop-id","Labels":{"Variant":"staging"}}},{"Space":{"Slug":"shop-live","ComponentID":"shop-id","Labels":{"Variant":"live"}}}]`,
		"changeworkflow list": `[]`, "serviceaccount list": `[]`, "target list": `[]`,
		"unit list --space shop-base":         `[{"Unit":{"Slug":"app"}}]`,
		"unit list --space shop-staging":      `[{"Unit":{"Slug":"app","UpstreamUnitID":"base-unit"}}]`,
		"unit list --space shop-live":         `[{"Unit":{"Slug":"app","UpstreamUnitID":"base-unit"}}]`,
		"unit data --space pattern-vercel":    "EDGE_REGION=iad1\nEDGE_CACHE_SECONDS=30\nEDGE_MAX_DURATION=10\nLOG_LEVEL=info\nconfigHub.configName=app\n",
		"unit blame app --space shop-base":    blameAnswer(t, region, cache, duration, logLevel),
		"unit blame app --space shop-staging": blameAnswer(t, region, cache, equal, logLevel),
		"unit blame app --space shop-live":    blameAnswer(t, blameRow("EDGE_REGION", "fra1", true, "shop-live", "shop's live, from .env.production"), cache, duration, logLevel),
	}
}

func starterReport(t *testing.T, protectEqual bool) (SetupReport, string) {
	cub, _ := fake(t, "cub", starterHub(t, protectEqual))
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
	r, err := readSetupReport(c, "shop")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := printSetupReport(&out, r, false); err != nil {
		t.Fatal(err)
	}
	return r, out.String()
}

// For an app a starter connected, the report says for each value which
// starter set it and at which version, and for each value the starter left
// alone that it backed off and why: a person in the app's own file, someone
// in the hub, or another starter.
func TestSetupReportSaysWhichStarterSetEachValueAndWhereItBackedOff(t *testing.T) {
	r, text := starterReport(t, true)
	if r.Starter == nil || r.Starter.Name != "vercel" || r.Starter.Version != 1 || r.Starter.KeptIn != "pattern-vercel/vercel-service" {
		t.Fatalf("the report does not name the starter: %+v\n%s", r.Starter, text)
	}
	for _, want := range []string{
		"  Starter: vercel, version 1, connected shop; its defaults are kept in pattern-vercel/vercel-service, which the app is made from. It names the delivery: add-on vercel to production.",
		"    EDGE_REGION=iad1 in shop-base and shop-staging: set by the starter vercel, version 1: Functions run in Vercel's default region.",
		"    EDGE_REGION=fra1 in shop-live: the starter backed off: set by a person in the app's own file, .env.production.",
		"    EDGE_MAX_DURATION=10 in shop-staging: the starter backed off: set by a person in the app's own file, .env.staging.",
		"    EDGE_MAX_DURATION=10 in shop-base and shop-live: set by the starter vercel, version 1: A function stops after ten seconds.",
		`    EDGE_CACHE_SECONDS=30 in shop-base, shop-live and shop-staging: the starter backed off: set by someone in the hub, in pattern-vercel/app: "Bob: thirty seconds, so that a price change shows before a sale starts".`,
		"    LOG_LEVEL=info in shop-base, shop-live and shop-staging: the starter backed off: owned by another starter, web, version 1: Logs say what happened.",
		"    Why: a starter writes once",
		"    Change it: cub function set --space pattern-vercel --unit vercel-service",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the report does not say %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "\n  Starter:") || strings.Index(text, "\n  Starter:") > strings.Index(text, "\n  This report says") {
		t.Errorf("the starter part is not before the report's last line:\n%s", text)
	}
}

// A value the person set equal to the starter's default is theirs only when
// the copy keeps it as its own; left unprotected, the hub credits it to the
// starter, and the report says so rather than what the plan said.
func TestTheReportCreditsAnEqualValueToTheStarterWhenNotKept(t *testing.T) {
	_, text := starterReport(t, false)
	if strings.Contains(text, "EDGE_MAX_DURATION=10 in shop-staging: the starter backed off") {
		t.Errorf("an equal value the copy does not keep is credited to the person:\n%s", text)
	}
	if !strings.Contains(text, "EDGE_MAX_DURATION=10 in shop-base, shop-live and shop-staging: set by the starter vercel, version 1") {
		t.Errorf("an equal value the copy does not keep is not credited to the starter:\n%s", text)
	}
}

// An app no starter connected gets the five parts it had, and no more.
func TestSetupReportWithoutAStarterIsUnchanged(t *testing.T) {
	cub, _ := fake(t, "cub", setupAnswers())
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
	r, err := readSetupReport(c, "api")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	_ = printSetupReport(&out, r, false)
	if r.Starter != nil || strings.Contains(out.String(), "Starter:") || strings.Count(out.String(), "\n    Why: ") != 5 {
		t.Errorf("an app no starter connected has a starter part:\n%s", out.String())
	}
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), `"starter"`) {
		t.Errorf("the JSON names a starter: %s", b)
	}
}

// TestTheSetupReportGivesTheStartersKeyReference: the reference of the keys
// the starter owns, kept on the Component when it connected the app, is
// said again by the setup report, a line a key.
func TestTheSetupReportGivesTheStartersKeyReference(t *testing.T) {
	m, err := starter.Load(filepath.Join("..", "..", "starters", "vercel.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	hub := starterHub(t, true)
	var comp map[string]map[string]any
	json.Unmarshal([]byte(hub["component get shop"]), &comp)
	for _, a := range starter.KeyAnnotations(m) {
		k, v, _ := strings.Cut(a, "=")
		comp["Component"]["Annotations"].(map[string]any)[k] = v
	}
	comp["Component"]["Annotations"].(map[string]any)[starter.ConsideredAnnotation] = starter.ConsideredValue(starter.Consider([]starter.Match{
		{Starter: m, Matched: true, Found: []string{".env.production is there"}},
		{Starter: &starter.Manifest{Starter: "web", Version: 1}, Matched: false, Missing: []string{"none of app.env, .env"}}}, m))
	b, _ := json.Marshal(comp)
	hub["component get shop"] = string(b)
	cub, _ := fake(t, "cub", hub)
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
	r, err := readSetupReport(c, "shop")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := printSetupReport(&out, r, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"    When it connected shop:\n",
		"      vercel, version 1: fits, and is the one used: .env.production is there.\n",
		"      web, version 1: does not fit: none of app.env, .env.\n",
		"    Keys vercel owns (EDGE_):\n",
		"      EDGE_CACHE_SECONDS=60, in every copy: base, staging and live, from pattern-vercel/vercel-service: Pages are cached at the edge for a minute",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, out.String())
		}
	}
}
