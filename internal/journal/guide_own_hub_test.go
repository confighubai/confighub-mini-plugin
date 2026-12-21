package journal

import (
	"strings"
	"testing"

	pluginassets "github.com/confighubai/confighub-mini-plugin/plugins/confighub"
)

// Agents on a machine with other runs' hubs found them by their processes and
// stopped, unable to tell which was the person's. The guide has them use only
// the hub their own configuration names.
func TestTheGuideUsesOnlyTheHubTheConfigurationNames(t *testing.T) {
	b, err := pluginassets.App.ReadFile("skills/app-with-confighub/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Use only the hub your own configuration names", "Never look for hubs by their processes or ports", "no hub is set up for\n  this folder yet", "belong to other work"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("SKILL.md does not say %q", want)
		}
	}
}
