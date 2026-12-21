package journal

import (
	"strings"
	"testing"
	"time"
)

func TestNextSessionResumesTheRecordedOrderOnce(t *testing.T) {
	cfg, project := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	finished, differentOrder := false, false
	read := ReadProposalWait
	t.Cleanup(func() { ReadProposalWait = read })
	ReadProposalWait = func(order, id string) (WaitUpdate, error) {
		if order != "app-base/change" {
			t.Fatalf("looked up a different order: %s", order)
		}
		if differentOrder {
			return WaitUpdate{"another-order-id", "approved by another reviewer", true}, nil
		}
		if finished {
			if id != "hub-order-id" {
				t.Fatalf("lost the order identity: %s", id)
			}
			return WaitUpdate{"hub-order-id", "app-base/change approved by reviewer; the order finished in the hub", true}, nil
		}
		return WaitUpdate{"hub-order-id", "app-base/change is waiting for approval", false}, nil
	}
	if err := NoteWait(project, "proposer", "app-base/change", time.Now()); err != nil {
		t.Fatal(err)
	}
	start := func(id string) string {
		return hookContext(t, project, id, map[string]any{"hook_event_name": "SessionStart"})
	}
	if got := start("pending"); !strings.Contains(got, "waiting for approval") {
		t.Fatalf("missing pending order: %s", got)
	}
	differentOrder = true
	if got := start("different"); strings.Contains(got, "another reviewer") {
		t.Fatalf("a different order resolved the wait: %s", got)
	}
	differentOrder, finished = false, true
	if got := start("resume"); !strings.Contains(got, "approved by reviewer") {
		t.Fatalf("missing decision: %s", got)
	}
	if got := start("again"); strings.Contains(got, "app-base/change") {
		t.Fatalf("repeated the resolved wait: %s", got)
	}
}
