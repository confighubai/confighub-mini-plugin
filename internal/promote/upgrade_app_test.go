package promote

import (
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// webVersions is the web starter at version 2, kept in the hub, which
// changes LOG_LEVEL from version 1's info to warn.
func webVersions() []*starter.Manifest {
	v1 := &starter.Manifest{Starter: "web", Version: 1, Defaults: []starter.Default{{Key: "LOG_LEVEL", Value: "info", Reason: "Info says what happened."}},
		Hub: &starter.HubCopy{Unit: "web", Revision: 2}}
	v2 := &starter.Manifest{Starter: "web", Version: 2, Defaults: []starter.Default{{Key: "LOG_LEVEL", Value: "warn", Reason: "Warn keeps what an incident needs."}},
		Hub: &starter.HubCopy{Unit: "web", Revision: 3, Earlier: []*starter.Manifest{v1}}}
	return []*starter.Manifest{v2}
}

// withStarters gives the starters the hub would count as approved.
func withStarters(t *testing.T, ms []*starter.Manifest) {
	t.Helper()
	was := approvedStarters
	approvedStarters = func(cubclient.Client) ([]*starter.Manifest, error) { return ms, nil }
	t.Cleanup(func() { approvedStarters = was })
}

// appHub answers as a hub where shop and cart were made from the web
// starter's version 1, whose pattern still holds version 1. held is how far
// the pattern was brought, and took is the pattern revision shop's base took.
func appHub(t *testing.T, held, took string, more map[string]string) (string, string) {
	t.Helper()
	answers := map[string]string{
		"space list --where Slug = 'shop-base'": `[{"Space":{"SpaceID":"sb","Slug":"shop-base","ComponentID":"cs"}}]`,
		"space list --where ComponentID = 'cs'": `[{"Space":{"SpaceID":"sb","Slug":"shop-base","ComponentID":"cs"}}]`,
		"space list --where Slug = 'none-base'": `[]`,
		"space list":                            `[{"Space":{"SpaceID":"sb","Slug":"shop-base","ComponentID":"cs"}},{"Space":{"SpaceID":"cb","Slug":"cart-base","ComponentID":"cc"}},{"Space":{"SpaceID":"pw","Slug":"pattern-web","ComponentID":""}}]`,
		"component get shop":                    `{"Component":{"Slug":"shop","Annotations":{"confighub-mini.starter":"web@1"}}}`,
		"component get blog":                    `{"Component":{"Slug":"blog","Annotations":{}}}`,
		"unit get --space pattern-web web-service":                     `{"Unit":{"UnitID":"p1","HeadRevisionNum":4}}`,
		"unit list --space pattern-web --where Slug = 'web-service'":   `[{"Unit":{"UnitID":"p1","HeadRevisionNum":4}}]`,
		"unit list --space shop-base":                                  `[{"Unit":{"UnitID":"s1","Slug":"app","UpstreamUnitID":"p1","UpstreamRevisionNum":` + took + `}}]`,
		"unit list --space * --where UpstreamUnitID = 'p1'":            `[{"Unit":{"UnitID":"s1","SpaceID":"sb","Slug":"app","ToolchainType":"AppConfig/Env","UpstreamRevisionNum":` + took + `}},{"Unit":{"UnitID":"c1","SpaceID":"cb","Slug":"app","ToolchainType":"AppConfig/Env","UpstreamRevisionNum":` + took + `}}]`,
		"revision list web-service --space pattern-web":                `[{"Revision":{"RevisionNum":2,"Description":"Starter web, version ` + held + `: info"}}]`,
		"unit data --space pattern-web web-service":                    "LOG_LEVEL=info\n",
		"revision data web-service":                                    "LOG_LEVEL=info\n",
		"unit data --space shop-base app":                              "LOG_LEVEL=info\n",
		"unit data --space cart-base app":                              "LOG_LEVEL=info\n",
		"mutation-sources":                                             `[]`,
		"space get":                                                    "!no such space",
		"function set":                                                 `{}`,
		"unit update --patch --space *":                                `{}`,
		"component update --patch":                                     `{}`,
		"component get cart":                                           `{"Component":{"Slug":"cart","Annotations":{"confighub-mini.starter":"web@1"}}}`,
		"component list":                                               `[]`,
		"changeorder create":                                           `{}`,
		"changeorder get":                                              "!not read",
		"changeorder list":                                             `[]`,
		"unit get --space shop-base app":                               `{"Unit":{"UnitID":"s1"}}`,
		"unit get --space cart-base app":                               `{"Unit":{"UnitID":"c1"}}`,
		"unit list --space * --where UpstreamUnitID = 's1'":            `[]`,
		"unit list --space * --where UpstreamUnitID = 'c1'":            `[]`,
	}
	for k, v := range more {
		answers[k] = v
	}
	cub, log := fake(t, "cub", answers)
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "owner")
	t.Setenv(startersSetting, "")
	return cub, log
}

// One command takes the starter's next version: the pattern is caught up as
// adopting again would do it, every app made from it takes it in staging,
// production gets a change order for each, and the approve line is given.
// Nothing is approved.
func TestUpgradeAppTakesItsStartersVersionIntoEveryAppMadeFromIt(t *testing.T) {
	withStarters(t, webVersions())
	cub, log := appHub(t, "1", "4", nil)
	var err error
	out := capture(t, func() { err = Upgrade(cub, []string{"shop"}) })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		"shop was made from the starter web, version 1; the newest approved is version 2.",
		"pattern-web/web-service is shared: every app made from it takes this, not only shop: cart, shop.",
		"wrote LOG_LEVEL=warn in pattern-web/web-service",
		"Staging took it now: cart, shop.",
		"cub mini approve cart-live",
		"cub mini approve shop-live",
		"Or answer once for all 2, in a terminal of your own:",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "takes it by cub mini upgrade") {
		t.Errorf("it handed the person the command it has just run:\n%s", out)
	}
	commands := logOf(t, log)
	for _, want := range []string{
		"function set --space pattern-web --unit web-service",
		"--upgrade --change-desc Take the starter web, version 2",
		"Space.Slug IN ('cart-staging', 'shop-staging')",
		"changeorder create --space cart-base",
		"--in-scope-space cart-live",
		"changeorder create --space shop-base",
		"confighub-mini.starter=web@2",
	} {
		if !strings.Contains(commands, want) {
			t.Errorf("did not run %q:\n%s", want, commands)
		}
	}
	for _, never := range []string{" variant approve ", " variant promote ", " mini approve "} {
		if strings.Contains(commands, never) {
			t.Errorf("it ran %q, which approves or delivers production:\n%s", never, commands)
		}
	}
}

// With nothing newer, the command says so and writes nothing.
func TestUpgradeAppWithNothingNewerChangesNothing(t *testing.T) {
	withStarters(t, webVersions())
	cub, log := appHub(t, "2", "4", map[string]string{
		"component get shop": `{"Component":{"Slug":"shop","Annotations":{"confighub-mini.starter":"web@2"}}}`,
	})
	var err error
	out := capture(t, func() { err = Upgrade(cub, []string{"shop"}) })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "shop holds the starter web, version 2, the newest approved, and has taken all of pattern-web/web-service. Nothing was changed.") {
		t.Errorf("did not say there is nothing to take:\n%s", out)
	}
	if writesIn(logOf(t, log)) != "" {
		t.Errorf("wrote with nothing to take:\n%s", writesIn(logOf(t, log)))
	}
}

// The pattern caught up already, by another app, and this app's base behind
// it: the app takes it, with no write to the pattern.
func TestUpgradeAppBehindAPatternCaughtUpAlready(t *testing.T) {
	withStarters(t, webVersions())
	cub, log := appHub(t, "2", "3", nil)
	var err error
	out := capture(t, func() { err = Upgrade(cub, []string{"shop"}) })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	commands := logOf(t, log)
	if strings.Contains(commands, "function set") {
		t.Errorf("wrote the pattern again:\n%s", commands)
	}
	if !strings.Contains(commands, "--upgrade") || !strings.Contains(out, "Staging took it now") {
		t.Errorf("the app did not take what the pattern holds:\n%s\n%s", out, commands)
	}
}

// --dry-run says what the pattern would be given and which apps would take
// it, and changes nothing.
func TestUpgradeAppDryRunChangesNothing(t *testing.T) {
	withStarters(t, webVersions())
	cub, log := appHub(t, "1", "4", nil)
	var err error
	out := capture(t, func() { err = Upgrade(cub, []string{"shop", "--dry-run"}) })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"would write LOG_LEVEL=warn", "not only shop: cart, shop", "With --dry-run nothing was changed."} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if w := writesIn(logOf(t, log)); w != "" {
		t.Errorf("a dry run wrote:\n%s", w)
	}
}

// An app no starter made: said, and nothing changed. A name that is no app
// is refused, with both forms named.
func TestUpgradeAppRefusals(t *testing.T) {
	withStarters(t, webVersions())
	cub, log := appHub(t, "1", "4", map[string]string{
		"space list --where Slug = 'blog-base'": `[{"Space":{"SpaceID":"bb","Slug":"blog-base","ComponentID":"cbl"}}]`,
		"space list --where ComponentID = 'cbl'": `[{"Space":{"SpaceID":"bb","Slug":"blog-base","ComponentID":"cbl"}}]`,
	})
	var err error
	out := capture(t, func() { err = Upgrade(cub, []string{"blog"}) })
	if err != nil || !strings.Contains(out, "blog was not made from a starter") || !strings.Contains(out, "Nothing was changed") {
		t.Errorf("an app no starter made: %v\n%s", err, out)
	}
	capture(t, func() { err = Upgrade(cub, []string{"none"}) })
	if err == nil || !strings.Contains(err.Error(), "no app named none") || !strings.Contains(err.Error(), "SPACE/UNIT") {
		t.Errorf("a name that is no app was not refused well: %v", err)
	}
	if w := writesIn(logOf(t, log)); w != "" {
		t.Errorf("a refusal wrote:\n%s", w)
	}
}

// The SPACE/UNIT form is as it was: it still needs a reason, and it says
// what it said before, with no approve lines of the new form.
func TestUpgradePatternFormIsUnchanged(t *testing.T) {
	cub, _ := appHub(t, "1", "4", nil)
	if err := Upgrade(cub, []string{"pattern-web/web-service"}); err == nil || !strings.Contains(err.Error(), "--change-desc") {
		t.Errorf("the pattern form no longer needs a reason: %v", err)
	}
	var err error
	out := capture(t, func() {
		err = Upgrade(cub, []string{"pattern-web/web-service", "--change-desc", "Warn", "--fleet"})
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"2 apps took pattern-web/web-service's version 4.", "Staging took it now: cart, shop.", "Production waits for each app's own approval: cart-base/fleet-"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "mini approve") {
		t.Errorf("the pattern form now prints approve lines:\n%s", out)
	}
}

// writesIn is the commands in a log that write to the hub; a dry run writes
// nothing.
func writesIn(log string) string {
	var out []string
	for _, l := range strings.Split(log, "\n") {
		if strings.Contains(l, "--dry-run") {
			continue
		}
		for _, w := range []string{"function set", "unit update", "component update", "changeorder create", "changeorder update", "set-protection", "variant approve", "variant promote"} {
			if strings.Contains(l, " "+w+" ") {
				out = append(out, l)
			}
		}
	}
	return strings.Join(out, "\n")
}
