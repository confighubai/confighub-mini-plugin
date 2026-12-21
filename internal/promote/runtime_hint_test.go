package promote

import (
	"strings"
	"testing"
)

func TestPromotionDoesNotCallAnUnreportedVMAbsent(t *testing.T) {
	out := capture(t, func() {
		printResults(Review{App: "api-base"}, []StageResult{{Space: "api-live", Promoted: true, Unpublished: true}}, true, false)
	})
	if strings.Contains(out, "Nothing runs from") || !strings.Contains(out, "ConfigHub is not told whether a service runs api-live's settings. To have a service on another machine, such as a VM, take them: cub mini pull-key api-live api --variant live, which prints what to run there. For a cluster on this machine: cub cluster up --space api-live.\n") {
		t.Fatalf("an unreported runtime was described as absent:\n%s", out)
	}
	if !strings.Contains(out, "cub mini pull-key") {
		t.Fatal("a new VM service lost its connection hint")
	}
}

func TestPromotionDoesNotContradictReportedRunningState(t *testing.T) {
	out := capture(t, func() {
		printResults(Review{App: "api-base"}, []StageResult{{Space: "api-live", Promoted: true, Unpublished: true, Reported: "healthy"}}, true, false)
	})
	if !strings.Contains(out, "running (healthy)") || strings.Contains(out, "Nothing runs from") || strings.Contains(out, "not reported") {
		t.Fatalf("the runtime report was contradicted:\n%s", out)
	}
}

// Approving a starter version put out the hints for a service: a VM to pull
// the settings, a cluster to run them. A starter is not something that runs.
func TestApprovingAStarterVersionPrintsNoDeliveryHints(t *testing.T) {
	out := capture(t, func() {
		printResults(Review{App: "starters"}, []StageResult{{Space: "starters-approved", Promoted: true, Unpublished: true}}, true, false)
	})
	for _, bad := range []string{"pull-key", "cub cluster up", "No cluster or service takes"} {
		if strings.Contains(out, bad) {
			t.Errorf("a starter's approval says %q:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "starters-approved: updated") {
		t.Errorf("the approval itself was not said:\n%s", out)
	}
}
