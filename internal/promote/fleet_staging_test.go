package promote

import (
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// A value the base keeps as its own that staging does not hold as the base
// does, as when a teammate set it in the base after staging last took it, is
// not protected in staging: protecting it kept staging's older value, and a
// key staging lacks made the hub refuse, which stopped the whole carry. One
// staging holds as the base does is still protected, and staging then takes
// the base.
func TestFleetProtectsInStagingOnlyWhatStagingHoldsAsTheBaseDoes(t *testing.T) {
	cub, log := fake(t, "cub", map[string]string{
		"unit mutation-sources app --space shop-base": `[{"PathMutationMap":{"LOG_LEVEL":{"Protected":true},"REPLICAS":{"Protected":true},"MEMORY_LIMIT":{"Protected":true},"PORT":{"Protected":false}}}]`,
		"unit get --space shop-staging app":           `{"Unit":{"UnitID":"s1","Slug":"app","ToolchainType":"AppConfig/Env"}}`,
		"unit data app --space shop-staging":          "PORT=3000\nLOG_LEVEL=warn\nREPLICAS=2\n",
		"unit get --space shop-base app":              `{"Unit":{"UnitID":"b1","Slug":"app","ToolchainType":"AppConfig/Env"}}`,
		"unit data app --space shop-base":             "PORT=3000\nLOG_LEVEL=warn\nREPLICAS=3\nMEMORY_LIMIT=512Mi\n",
		"set-protection":                              `{}`,
		"unit update --patch":                         `{}`,
		"changeorder create":                          `{}`,
		"changeorder get":                             "!not read",
		"changeorder list":                            `[]`,
		"space list":                                  `[]`,
	})
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
	var err error
	out := capture(t, func() {
		_, err = fleetPromotion(c, []upgradeApp{{space: "shop-base", unit: "app"}}, nil, "Version 2", false)
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	l := logOf(t, log)
	var protect string
	for _, line := range strings.Split(l, "\n") {
		if strings.Contains(line, "set-protection") {
			protect = line
		}
	}
	if !strings.Contains(protect, "--space shop-staging --protect NoSchema:app:LOG_LEVEL") {
		t.Errorf("staging's copy of a value the base keeps was not protected:\n%s", l)
	}
	if strings.Contains(protect, "MEMORY_LIMIT") {
		t.Errorf("a key staging does not hold was protected there:\n%s", l)
	}
	if strings.Contains(protect, "REPLICAS") {
		t.Errorf("a value staging holds differently from the base was protected there, so staging would keep its older value:\n%s", l)
	}
	if !strings.Contains(l, "unit update --patch --space * --where Slug = 'app' AND Space.Slug IN ('shop-staging') --upgrade") {
		t.Errorf("staging did not take the base:\n%s", l)
	}
}
