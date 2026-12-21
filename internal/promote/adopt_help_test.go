package promote

import (
	"strings"
	"testing"
)

// Three agents in forty ran cub mini adopt --new-app, read in the help as
// "for files an agent wrote in this turn", which left .env.production for a
// proposal none of them made. --new-app and --existing-baseline are
// arrival's: kept out of adopt's help, and still taken when arrival passes
// them.
func TestAdoptHelpLeavesOutArrivalsModes(t *testing.T) {
	help := stderrOf(t, func() { _ = Adopt("/no/such/cub", []string{"--help"}) })
	if !strings.Contains(help, "The flags of cub mini adopt:") {
		t.Fatalf("no help:\n%s", help)
	}
	for _, mode := range []string{"--new-app", "--existing-baseline"} {
		if strings.Contains(help, mode) {
			t.Errorf("the help lists %s:\n%s", mode, help)
		}
	}
	for _, args := range [][]string{{"--new-app", "x", "y"}, {"--existing-baseline", "x", "y"}} {
		err := Adopt("/no/such/cub", args)
		if err == nil || strings.Contains(err.Error(), "no flag") {
			t.Errorf("adopt %v: %v", args, err)
		}
	}
}
