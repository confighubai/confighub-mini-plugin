package promote

import (
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// TestWhatTheStarterBeneathLeftAloneIsKeptWithTheApp: an app two starters
// connected. The web starter, beneath, left the person's LOG_LEVEL alone,
// as their own value in .env. What each starter left alone is kept with
// the app, so that the setup report, which reads it from the hub, credits
// the value to the person's file rather than to someone in the hub.
func TestWhatTheStarterBeneathLeftAloneIsKeptWithTheApp(t *testing.T) {
	cub, _ := fake(t, "cub", map[string]string{})
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
	web := &starter.Manifest{Starter: "web", Defaults: []starter.Default{{Key: "LOG_LEVEL", Value: "info"}}}
	shop := &starter.Manifest{Starter: "shop-service", After: []string{"web"}, Defaults: []starter.Default{{Key: "SHOP_CACHE_SECONDS", Value: "60"}}}
	use := starterUse{plan: &starter.Plan{
		Starter:   shop,
		LeftAlone: []starter.Left{{Key: "SHOP_CACHE_SECONDS", Value: "30", By: "you, in .env.production", Copy: "live"}},
		Under:     &starter.Plan{Starter: web, LeftAlone: []starter.Left{{Key: "LOG_LEVEL", Value: "warn", By: "you, in .env"}}},
	}}
	var left []starter.Left
	var err error
	capture(t, func() { left, err = use.applyDefaults(c, "storefront") })
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]string{}
	for _, e := range starter.ParseLeft(starter.LeftValue(left)) {
		kept[e.Key] = e.By
	}
	for key, by := range map[string]string{"SHOP_CACHE_SECONDS": "you, in .env.production", "LOG_LEVEL": "you, in .env"} {
		if kept[key] != by {
			t.Errorf("what the app keeps of the back-off says %s was left alone by %q, not %q: %v", key, kept[key], by, kept)
		}
	}
}
