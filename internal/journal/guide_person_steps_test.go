package journal

import (
	"strings"
	"testing"

	pluginassets "github.com/confighubai/confighub-mini-plugin/plugins/confighub"
)

// The agent's key is a proposer's on purpose, so moving an app to a shared hub
// and deleting it are the person's. The guide says so before the agent starts,
// where it used to find out by being refused, and it names the plugin's program
// as the session holds it: CLAUDE_PLUGIN_ROOT is empty outside hooks and
// commands, and the plugin sets CONFIGHUB_PLUGIN_PROGRAM in every session.
func TestTheGuideSaysWhichStepsArePersonsAndHowToFindTheProgram(t *testing.T) {
	read := func(name string) string {
		b, err := pluginassets.App.ReadFile("skills/app-with-confighub/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	skill, ref := read("SKILL.md"), read("references/app-operations.md")
	for _, want := range []string{"Some steps are the person's from the start", "moving\n  the app to a shared hub", "deleting an app or its Spaces", "do not try it first"} {
		if !strings.Contains(skill, want) {
			t.Errorf("SKILL.md does not say %q", want)
		}
	}
	if !strings.Contains(ref, "is empty in a\nshell you run yourself") {
		t.Errorf("the guide does not say CLAUDE_PLUGIN_ROOT is empty in an agent's own shell")
	}
	if !strings.Contains(ref, "`CONFIGHUB_PLUGIN_PROGRAM`") {
		t.Errorf("the guide does not give the program the plugin sets in each session")
	}
	// Sessions searched ~/.claude/plugins for the program, a reach outside
	// the work that the stranger check counts against them.
	if strings.Contains(ref, "plugins/cache") {
		t.Errorf("the guide still sends agents to search the plugin cache")
	}
}
