package promote

import (
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// rshopHub answers as a hub with rshop, whose production waits for an
// approval, and rcart, made from rshop with adopt --pattern.
func rshopHub(t *testing.T) (string, string) {
	t.Helper()
	cub, log := fake(t, "cub", map[string]string{
		"space list --where Slug = 'rshop-base'": `[{"Space":{"SpaceID":"sb","Slug":"rshop-base","ComponentID":"cr"}}]`,
		"space list --where ComponentID = 'cr'": `[{"Space":{"SpaceID":"sb","Slug":"rshop-base","ComponentID":"cr"}},` +
			`{"Space":{"SpaceID":"ss","Slug":"rshop-staging","ComponentID":"cr","Annotations":{"UpstreamSpaceID":"sb"},"Labels":{"Variant":"staging"}}},` +
			`{"Space":{"SpaceID":"sl","Slug":"rshop-live","ComponentID":"cr","Annotations":{"UpstreamSpaceID":"sb"},"Labels":{"Variant":"live"}}}]`,
		"space list": `[{"Space":{"SpaceID":"sb","Slug":"rshop-base","ComponentID":"cr"}},{"Space":{"SpaceID":"ss","Slug":"rshop-staging","ComponentID":"cr"}},` +
			`{"Space":{"SpaceID":"sl","Slug":"rshop-live","ComponentID":"cr"}},{"Space":{"SpaceID":"cb","Slug":"rcart-base","ComponentID":"cc"}},{"Space":{"SpaceID":"cl","Slug":"rcart-live","ComponentID":"cc"}}]`,
		"unit list --space rshop-base":                      `[{"Unit":{"UnitID":"rb1","Slug":"app","ToolchainType":"AppConfig/Env","HeadRevisionNum":5}}]`,
		"unit list --space rshop-base --where Slug = 'app'": `[{"Unit":{"UnitID":"rb1","Slug":"app","ToolchainType":"AppConfig/Env","HeadRevisionNum":5}}]`,
		"space get rshop-base":                              `{"Space":{"Slug":"rshop-base","ComponentID":"cr"}}`,
		"space get rshop-staging":                           `{"Space":{"Slug":"rshop-staging","ComponentID":"cr"}}`,
		"space get rshop-live":                              `{"Space":{"Slug":"rshop-live","ComponentID":"cr"}}`,
		"space get":                                         "!no such space",
		"component get cr":                                  `{"Component":{"Slug":"rshop","AllowedChangeWorkflowIDs":["w1"]}}`,
		"changeworkflow get --space workflows w1":           `{"ChangeWorkflow":{"Slug":"rshop-live-approval","Stages":[{"Name":"live","Prerequisites":[{"Name":"approval"}]}]}}`,
		"unit get --space rshop-base app":                   `{"Unit":{"UnitID":"rb1","ToolchainType":"AppConfig/Env"}}`,
		"unit data app --space rshop-base":                  "APP_BANNER=coral\nAPP_SUPPORT_HOURS=Weekdays\n",
		"--dry-run -o mutations -- set-string-path * APP_SUPPORT_HOURS Daily": "Changes to unit app\n  Resource: NoSchema app\n    ~ [Update] APP_SUPPORT_HOURS\n        Weekdays → Daily\n",
		"--dry-run -o mutations -- set-string-path * APP_BANNER teal":         "Changes to unit app\n  Resource: NoSchema app\n    ~ [Update] APP_BANNER\n        coral → teal\n",
		"unit list --space * --where UpstreamUnitID = 'rb1'": `[{"Unit":{"UnitID":"cb1","SpaceID":"cb","Slug":"app","ToolchainType":"AppConfig/Env","UpstreamRevisionNum":4}},` +
			`{"Unit":{"UnitID":"ss1","SpaceID":"ss","Slug":"app","ToolchainType":"AppConfig/Env","UpstreamRevisionNum":4}}]`,
		"unit list --space * --where UpstreamUnitID = 'cb1'": `[]`,
		"revision data app":                "APP_BANNER=coral\nAPP_SUPPORT_HOURS=Weekdays\n",
		"unit data --space rcart-base app": "APP_BANNER=indigo\nAPP_SUPPORT_HOURS=Weekdays\n",
		"mutation-sources":                 `[]`,
		"unit update --patch":              `{}`,
		"set-protection":                   `{}`,
		"changeorder create":               `{}`,
		"changeorder get":                  "!not read",
		"changeorder list":                 `[]`,
		"unit get --space rcart-base app":  `{"Unit":{"UnitID":"cb1"}}`,
	})
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "owner")
	t.Setenv(startersSetting, "")
	return cub, log
}

// --fleet carries a change to the shared settings; a copy's own value
// reaches no other copy, so it is refused with any other variant, before
// anything is read or written.
func TestSetFleetIsRefusedForAnyVariantButBase(t *testing.T) {
	cub, log := rshopHub(t)
	for _, args := range [][]string{
		{"rshop", "APP_SUPPORT_HOURS=Daily", "--variant", "live", "--fleet", "--change-desc", "Daily"},
		{"rshop", "APP_SUPPORT_HOURS=Daily", "--fleet", "--change-desc", "Daily"},
	} {
		err := Set(cub, args)
		if err == nil || !strings.Contains(err.Error(), "--variant base") || !strings.Contains(err.Error(), "Nothing was changed") {
			t.Errorf("%v was not refused with the reason: %v", args, err)
		}
	}
	if l := logOf(t, log); l != "" {
		t.Errorf("a refused --fleet ran cub:\n%s", l)
	}
}

// --dry-run with --fleet says which staging copies would take it, and that
// each production would wait for its owner; nothing is written.
func TestSetFleetDryRunSaysWhatWouldBeCarried(t *testing.T) {
	cub, log := rshopHub(t)
	var err error
	out := capture(t, func() {
		err = Set(cub, []string{"rshop", "APP_SUPPORT_HOURS=Daily", "--variant", "base", "--fleet", "--dry-run", "--change-desc", "The help desk now opens daily"})
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "With --fleet, rshop-staging would take it at once, and so would the staging of each app made from rshop: rcart. Each production would get a change order that waits for its owner's approval.") {
		t.Errorf("the dry run does not say what would be carried:\n%s", out)
	}
	if w := writesIn(logOf(t, log)); w != "" {
		t.Errorf("a dry run wrote:\n%s", w)
	}
	// Without --fleet, the dry run says nothing of carrying, as before.
	out = capture(t, func() {
		err = Set(cub, []string{"rshop", "APP_SUPPORT_HOURS=Daily", "--variant", "base", "--dry-run", "--change-desc", "The help desk now opens daily"})
	})
	if err != nil || strings.Contains(out, "--fleet") {
		t.Errorf("set without --fleet changed: %v\n%s", err, out)
	}
}

// Several settings in one set, each with the one reason.
func TestSetTakesSeveralSettingsWithOneReason(t *testing.T) {
	cub, log := rshopHub(t)
	var err error
	out := capture(t, func() {
		err = Set(cub, []string{"rshop", "APP_SUPPORT_HOURS=Daily", "APP_BANNER=teal", "--variant", "base", "--dry-run", "--change-desc", "New hours and colors"})
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	commands := logOf(t, log)
	for _, want := range []string{"--change-desc New hours and colors --dry-run -o mutations -- set-string-path * APP_SUPPORT_HOURS Daily", "--change-desc New hours and colors --dry-run -o mutations -- set-string-path * APP_BANNER teal"} {
		if !strings.Contains(commands, want) {
			t.Errorf("did not set %q with the one reason:\n%s", want, commands)
		}
	}
	for _, c := range []struct {
		words []string
		pairs bool
	}{{[]string{"A=1", "B=2"}, true}, {[]string{"env", "A=1"}, false}, {[]string{"*", "K", "V"}, false}, {[]string{"apps/v1/Deployment", "spec.replicas", "2"}, false}} {
		if allPairs(c.words) != c.pairs {
			t.Errorf("allPairs(%v) = %v", c.words, !c.pairs)
		}
	}
}

// Carrying a change just set in the base: the app's own staging takes it at
// once, so does the staging of each app made from it, each production gets a
// change order behind its owner, the approve line is given for each, and
// nothing approves or promotes production.
func TestSetFleetCarriesTheChangeOnAndApprovesNothing(t *testing.T) {
	cub, log := rshopHub(t)
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
	variants := []made{{Slug: "rshop-live", Variant: "live"}, {Slug: "rshop-staging", Variant: "staging"}}
	listed := []map[string]any{{"Unit": map[string]any{"UnitID": "rb1", "Slug": "app"}}}
	var err error
	out := capture(t, func() {
		err = carrySetting(c, "rshop", variants, listed, "The help desk now opens daily", []waits{{"rshop-live", "rshop-base/upload-1"}})
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		"rshop-staging took it now.",
		"Staging took it now: rcart.",
		"cub mini approve rcart-live",
		"cub mini approve rshop-live",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "own copies") {
		t.Errorf("it named rshop's own copies as left to promotion, though it carried them:\n%s", out)
	}
	commands := logOf(t, log)
	for _, want := range []string{
		"unit update --patch --space rshop-staging --where Slug IN ('app') --upgrade --change-desc The help desk now opens daily",
		"changeorder create --space rcart-base",
		"--in-scope-space rcart-live",
	} {
		if !strings.Contains(commands, want) {
			t.Errorf("did not run %q:\n%s", want, commands)
		}
	}
	for _, never := range []string{"--space rshop-live --where", " variant approve ", " variant promote "} {
		if strings.Contains(commands, never) {
			t.Errorf("it ran %q, which writes or approves production:\n%s", never, commands)
		}
	}
}
