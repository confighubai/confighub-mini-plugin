package promote

import (
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// TestConnectingAgainRecordsTheOrderAtTheNewVersion: an app two starters
// connected, the team's starter after the web starter. Connecting it again
// once the team's starter is at version 2 records version 2 on the app's
// Component, in the order as well as in the starter's own record, so the
// two say the same.
func TestConnectingAgainRecordsTheOrderAtTheNewVersion(t *testing.T) {
	cub, log := fake(t, "cub", map[string]string{
		"component get storefront":               `{"Component":{"Slug":"storefront","Annotations":{"confighub-mini.starter":"shop-service@1","confighub-mini.starter-order":"web@1 then shop-service@1"}}}`,
		"unit data --space pattern-shop-service": "configHub.configName=app\nSHOP_TIMEOUT_SECONDS=10\n",
		"component update --patch storefront":    `{}`,
	})
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
	web := &starter.Manifest{Starter: "web", Version: 1}
	shop := &starter.Manifest{Starter: "shop-service", Version: 2, After: []string{"web"}, Defaults: []starter.Default{{Key: "SHOP_TIMEOUT_SECONDS", Value: "10"}}}
	plan := &starter.Plan{Starter: shop, Under: &starter.Plan{Starter: web}}
	var err error
	capture(t, func() { _, err = connectAgain(c, plan, "storefront", "shop-service", 1, false, false) })
	if err != nil {
		t.Fatal(err)
	}
	commands := logOf(t, log)
	if !strings.Contains(commands, "confighub-mini.starter=shop-service@2") {
		t.Fatalf("connecting again did not record version 2:\n%s", commands)
	}
	if !strings.Contains(commands, "confighub-mini.starter-order=web@1 then shop-service@2") {
		t.Errorf("connecting again recorded version 2 of shop-service and left the order at version 1:\n%s", commands)
	}
}

// TestAnUpgradeRecordsTheVersionTheAppNowHolds: an app that takes a newer
// version of its starter's Unit by cub mini upgrade alone, without being
// connected again, records that version on its Component, with the hub's
// revision of it, so the query of which app is on which version is true.
// For two starters the order says the version of each that the app holds.
func TestAnUpgradeRecordsTheVersionTheAppNowHolds(t *testing.T) {
	revisions := func(descs ...string) string {
		var rows []string
		for i, d := range descs {
			rows = append(rows, `{"Revision":{"RevisionNum":`+string(rune('1'+i))+`,"Description":"`+d+`"}}`)
		}
		return "[" + strings.Join(rows, ",") + "]"
	}
	t.Run("one starter kept in the hub", func(t *testing.T) {
		cub, log := fake(t, "cub", map[string]string{
			"component get search-api":                                `{"Component":{"Slug":"search-api","Annotations":{"confighub-mini.starter":"team-api@1","confighub-mini.starter-source":"starters/team-api@2"}}}`,
			"revision list team-api-service --space pattern-team-api": revisions("Starter team-api, version 1: An internal API", "Starter team-api, version 1: ten seconds", "Starter team-api, version 2: five seconds"),
			"component list":                                          `[]`,
			"space get starters":                                      "!no such space",
			"component update --patch search-api":                     `{}`,
		})
		c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
		hub := []*starter.Manifest{{Starter: "team-api", Version: 2, Hub: &starter.HubCopy{Unit: "team-api", Revision: 3,
			Earlier: []*starter.Manifest{{Starter: "team-api", Version: 1, Hub: &starter.HubCopy{Unit: "team-api", Revision: 2}}}}}}
		said, err := starter.RecordTaken(c, "search-api", "pattern-team-api/team-api-service", hub)
		if err != nil {
			t.Fatal(err)
		}
		commands := logOf(t, log)
		if !strings.Contains(commands, "confighub-mini.starter=team-api@2") || !strings.Contains(commands, "confighub-mini.starter-source=starters/team-api@3") {
			t.Errorf("an upgrade to version 2 did not record it, with its revision in the hub:\n%s", commands)
		}
		if !strings.Contains(said, "search-api") || !strings.Contains(said, "version 2") {
			t.Errorf("the upgrade does not say what it recorded: %q", said)
		}
	})
	t.Run("two starters", func(t *testing.T) {
		cub, log := fake(t, "cub", map[string]string{
			"component get storefront": `{"Component":{"Slug":"storefront","Annotations":{"confighub-mini.starter":"shop-service@1","confighub-mini.starter-order":"web@1 then shop-service@1"}}}`,
			"revision list shop-service-service --space pattern-shop-service": revisions("Starter shop-service, version 1, after web: A service of the shop", "Starter shop-service, version 2: a limit"),
			"unit get --space pattern-shop-service shop-service-service":      `{"Unit":{"UpstreamRevisionNum":2}}`,
			"revision list web-service --space pattern-web":                   revisions("What every small web service starts from", "Starter web, version 2: warn", "Starter web, version 3: error"),
			"component update --patch storefront":                             `{}`,
		})
		c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
		if _, err := starter.RecordTaken(c, "storefront", "pattern-shop-service/shop-service-service", nil); err != nil {
			t.Fatal(err)
		}
		commands := logOf(t, log)
		if !strings.Contains(commands, "confighub-mini.starter=shop-service@2") || !strings.Contains(commands, "confighub-mini.starter-order=web@2 then shop-service@2") {
			t.Errorf("the order does not say the versions the app now holds, web 2 (the revision the team's Unit took) and shop-service 2:\n%s", commands)
		}
	})
	t.Run("an app made from another Unit", func(t *testing.T) {
		cub, log := fake(t, "cub", map[string]string{
			"component get menu": `{"Component":{"Slug":"menu","Annotations":{"confighub-mini.starter":"web@1"}}}`,
		})
		c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
		if _, err := starter.RecordTaken(c, "menu", "pattern-team-api/team-api-service", nil); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(logOf(t, log), "component update") {
			t.Errorf("an app made from another Unit was given a new record")
		}
	})
}
