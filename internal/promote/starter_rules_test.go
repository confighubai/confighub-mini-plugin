package promote

import (
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// TestTheWebRulesHoldOnlyForAppsMadeFromTheWebStarter: the web pattern's
// rules are about the web starter's settings. An app another starter made
// does not have them, so it would break the rules, and adopt would open no
// order for production: the team's own values would never reach it. Such
// an app reads the one rule that holds for any settings.
func TestTheWebRulesHoldOnlyForAppsMadeFromTheWebStarter(t *testing.T) {
	web := &starter.Manifest{Starter: "web"}
	team := &starter.Manifest{Starter: "team-api"}
	shop := &starter.Manifest{Starter: "shop-service", After: []string{"web"}}
	webRules, anyRule := rulesFor(false), rulesFor(true)
	for _, tc := range []struct {
		name string
		use  *starterUse
		own  bool
		want string
	}{
		{"no starter", nil, false, webRules},
		{"no starter, own values", nil, true, anyRule},
		{"the web starter", &starterUse{plan: &starter.Plan{Starter: web}}, false, webRules},
		{"a team's starter", &starterUse{plan: &starter.Plan{Starter: team}}, false, anyRule},
		{"a starter after web", &starterUse{plan: &starter.Plan{Starter: shop, Under: &starter.Plan{Starter: web}}}, false, webRules},
	} {
		if got := tc.use.rules(tc.own); got != tc.want {
			t.Errorf("%s: the app reads %q, not %q", tc.name, got, tc.want)
		}
	}
}

// TestAPersonsValueEqualToTheStarterBeneathIsKeptAsTheirs: an app two
// starters connected. The person set LOG_LEVEL, a key of the starter
// beneath, equal to its default. It is the person's, so it is kept as the
// base's own, and the next version of the starter beneath does not move it.
func TestAPersonsValueEqualToTheStarterBeneathIsKeptAsTheirs(t *testing.T) {
	cub, log := fake(t, "cub", map[string]string{"unit set-protection": `{}`})
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
	web := &starter.Manifest{Starter: "web", Defaults: []starter.Default{{Key: "LOG_LEVEL", Value: "info"}}}
	shop := &starter.Manifest{Starter: "shop-service", After: []string{"web"}, Defaults: []starter.Default{{Key: "SHOP_TIMEOUT_SECONDS", Value: "10"}}}
	use := starterUse{plan: &starter.Plan{
		Starter:   shop,
		LeftAlone: []starter.Left{{Key: "SHOP_TIMEOUT_SECONDS", Value: "10", By: "you, in .env"}},
		Under:     &starter.Plan{Starter: web, LeftAlone: []starter.Left{{Key: "LOG_LEVEL", Value: "info", By: "you, in .env"}}},
	}}
	var err error
	capture(t, func() { err = use.keepPersons(c, "storefront") })
	if err != nil {
		t.Fatal(err)
	}
	commands := logOf(t, log)
	for _, key := range []string{"SHOP_TIMEOUT_SECONDS", "LOG_LEVEL"} {
		if !strings.Contains(commands, "--space storefront-base --protect NoSchema:app:"+key) {
			t.Errorf("%s, set by the person equal to the default, is not kept as storefront-base's own:\n%s", key, commands)
		}
	}
}
