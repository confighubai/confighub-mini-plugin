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

// webHub is a hub where the web starter connected menu. Adopt made
// pattern-web in one change, as it did before starters, so the hub credits
// each of the starter's values to that one change.
func webHub(t *testing.T) map[string]string {
	comp, _ := json.Marshal(map[string]any{"Component": map[string]any{"ComponentID": "menu-id", "Slug": "menu", "Annotations": map[string]any{
		starter.StarterAnnotation: "web@1"}}})
	made := webPatternChange
	rows := blameAnswer(t,
		blameRow("REPLICAS", "2", false, "pattern-web", made),
		blameRow("RELEASE", "none", false, "pattern-web", made),
		blameRow("PUBLIC", "false", false, "pattern-web", made))
	return map[string]string{
		"component get menu":  string(comp),
		"space list":          `[{"Space":{"Slug":"menu-base","ComponentID":"menu-id","Labels":{"Variant":"base"}}},{"Space":{"Slug":"menu-staging","ComponentID":"menu-id","Labels":{"Variant":"staging"}}},{"Space":{"Slug":"menu-live","ComponentID":"menu-id","Labels":{"Variant":"live"}}}]`,
		"changeworkflow list": `[]`, "serviceaccount list": `[]`, "target list": `[]`,
		"unit list --space menu-base":         `[{"Unit":{"Slug":"app"}}]`,
		"unit list --space menu-staging":      `[{"Unit":{"Slug":"app","UpstreamUnitID":"base-unit"}}]`,
		"unit list --space menu-live":         `[{"Unit":{"Slug":"app","UpstreamUnitID":"base-unit"}}]`,
		"unit data --space pattern-web":       "PORT=8080\nLOG_LEVEL=info\nREPLICAS=2\nRELEASE=none\nPUBLIC=false\nconfigHub.configName=app\n",
		"unit blame app --space menu-base":    rows,
		"unit blame app --space menu-staging": rows,
		"unit blame app --space menu-live":    rows,
	}
}

func webReport(t *testing.T) string {
	cub, _ := fake(t, "cub", webHub(t))
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
	r, err := readSetupReport(c, "menu")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := printSetupReport(&out, r, false); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// The web starter's setup report gave one reason for all three of its
// settings, "what every small web service starts from, as adopt makes it".
// Each now has its own, as starters/web.yaml gives it.
func TestTheWebStartersReportGivesEachSettingItsOwnReason(t *testing.T) {
	text := webReport(t)
	t.Logf("$ cub mini receipts menu --setup\n%s", text)
	for _, want := range []string{
		"    PUBLIC=false in menu-base, menu-live and menu-staging: set by the starter web, version 1: A service is private until someone decides it is public.\n",
		"    RELEASE=none in menu-base, menu-live and menu-staging: set by the starter web, version 1: Nothing is released until a copy names a release.\n",
		"    REPLICAS=2 in menu-base, menu-live and menu-staging: set by the starter web, version 1: Two instances, so that one can restart without the service going down.\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the report does not say %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "as adopt makes it") {
		t.Errorf("the report still gives one reason for every setting:\n%s", text)
	}
}

// The reasons the report gives are the web starter's own, in its file.
func TestTheWebPatternsReasonsAreTheWebStarters(t *testing.T) {
	m, err := starter.Load(filepath.Join("..", "..", "starters", "web.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != 1 || len(m.Defaults) != len(webPatternReasons) {
		t.Fatalf("web.yaml is version %d with %d defaults; the report knows %d reasons of version 1", m.Version, len(m.Defaults), len(webPatternReasons))
	}
	for _, d := range m.Defaults {
		if webPatternReasons[d.Key] != d.Reason {
			t.Errorf("for %s the report says %q, web.yaml %q", d.Key, webPatternReasons[d.Key], d.Reason)
		}
	}
}

// The report's "Change it" line stopped at the starter's Unit and the
// upgrade, which change each app's base. It goes on to staging and to
// production, with commands that work on a hub.
func TestTheStarterReportsChangeItLineReachesStagingAndProduction(t *testing.T) {
	_, text := starterReport(t, true)
	want := "    Change it: cub function set --space pattern-vercel --unit vercel-service --toolchain AppConfig/Env --change-desc WHY -- set-string-path '*' KEY VALUE, then cub mini upgrade pattern-vercel/vercel-service --change-desc WHY. That changes the base of each app made from the starter.\n" +
		"    Staging then takes the change at once: cub mini promote shop-staging --change-desc WHY\n" +
		"    Production takes it only once you approve a change order: cub changeorder create --space shop-base NAME --in-scope-space shop-live --change-workflow workflows/shop-live-approval --description WHY, then cub mini approve shop-base/NAME\n" +
		"    To change staging alone: cub mini set shop KEY=VALUE --variant staging --change-desc WHY\n"
	if !strings.Contains(text, want) {
		t.Errorf("the report does not say\n%s\nit says:\n%s", want, text)
	}
}
