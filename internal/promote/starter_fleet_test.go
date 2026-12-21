package promote

import (
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// The setup report answers, from the hub's data, which apps use the
// starter at which version, what each sets itself, and which are behind.
func TestSetupReportSaysWhichAppsAreBehindTheStarter(t *testing.T) {
	s := &SetupStarter{Name: "web", Version: 2, Fleet: &starter.Fleet{Latest: 2, LatestRevision: 5, Apps: []starter.FleetApp{
		{App: "blog", Version: 2},
		{App: "cart", Version: 1, Overrides: []string{"PORT"}},
	}}}
	var b strings.Builder
	printFleet(&b, "cart", s)
	got := b.String()
	for _, want := range []string{
		"Apps using web: blog at version 2, cart at version 1.",
		"cart sets PORT itself.",
		"The newest version the hub approved is 2 (starters/web revision 5). Behind it: cart.",
		"cub component list --where",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "blog sets") {
		t.Errorf("an app that sets nothing itself was said to:\n%s", got)
	}
	s.Fleet.Apps[1].Version = 2
	b.Reset()
	printFleet(&b, "cart", s)
	if !strings.Contains(b.String(), "Every app holds the newest version") {
		t.Errorf("not behind, yet not said so:\n%s", b.String())
	}
}
