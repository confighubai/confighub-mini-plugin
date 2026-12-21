package promote

import (
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

func manifestWiring(t *testing.T, delivery string) *starter.Manifest {
	looks := "  files: [edge.toml]\n"
	if strings.Contains(delivery, "controller") {
		looks = "  gitops: argocd\n"
	}
	t.Helper()
	m, err := starter.Parse("t.yaml", []byte("starter: edge\nversion: 1\nabout: An edge.\nowns: [EDGE_]\ndefaults:\n  - {key: EDGE_X, value: \"1\", reason: because}\nlooks_for:\n"+looks+"wires:\n  approval: live\n"+delivery))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The delivery line is checked against the hub's objects, not against a
// note kept beside them: take the objects away and it differs, whatever a
// note says.
func TestTheDeliveryLineIsCheckedAgainstHubObjects(t *testing.T) {
	addon := manifestWiring(t, "  reader: live\n  delivery: {addon: vercel, target: production}\n")
	if l := deliversLine(addon, deliveryObjects{ReaderKey: true, ConnectOrder: true}); !l.Holds || !strings.Contains(l.Enforced, "no Target") {
		t.Fatalf("with the key and the order the line should hold, and say an add-on has no Target: %+v", l)
	}
	for name, o := range map[string]deliveryObjects{"no key": {ConnectOrder: true}, "no order": {ReaderKey: true}, "neither": {}} {
		if l := deliversLine(addon, o); l.Holds {
			t.Errorf("%s: the line holds: %+v", name, l)
		}
	}
	argo := manifestWiring(t, "  delivery: {controller: argocd}\n")
	if l := deliversLine(argo, deliveryObjects{}); l.Holds || !strings.Contains(l.Enforced, "no argocd cluster is attached") {
		t.Errorf("no cluster attached: %+v", l)
	}
	if l := deliversLine(argo, deliveryObjects{Attached: []string{"argocd-shop"}}); !l.Holds {
		t.Errorf("an attached cluster: %+v", l)
	}
	none := manifestWiring(t, "")
	if l := deliversLine(none, deliveryObjects{}); !l.Holds {
		t.Errorf("no delivery declared and none wired: %+v", l)
	}
	if l := deliversLine(none, deliveryObjects{ConnectOrder: true}); l.Holds {
		t.Errorf("an order waits for a delivery the starter does not declare: %+v", l)
	}
}

// With the check planted out, the line holds from a note, and the test above
// fails.
func TestTheDeliveryCheckIsSeenToFailFromANote(t *testing.T) {
	defer starter.PlantFault("delivers-from-note")()
	addon := manifestWiring(t, "  reader: live\n  delivery: {addon: vercel, target: production}\n")
	if l := deliversLine(addon, deliveryObjects{}); !l.Holds {
		t.Fatal("the planted fault did not make the line hold from a note")
	}
}
