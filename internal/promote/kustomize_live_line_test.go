package promote

import "testing"

// Adopting a Kustomize repository makes no change order: each copy is read
// back and has to be what its overlay renders, so live holds all of it at
// once. Adopt says that, and not that something waits for an approval.
func TestKustomizeAdoptSaysNothingWaits(t *testing.T) {
	for _, c := range []struct{ own, overlay, want string }{
		{", with its own values from overlays/prod: RATE_LIMIT_PER_MINUTE=900, replicas=4, namespace=cart", "overlays/prod",
			"  Production has everything overlays/prod renders, with its own values from overlays/prod: RATE_LIMIT_PER_MINUTE=900, replicas=4, namespace=cart, so nothing waits for your approval now. A later change to the base will reach production only after you approve it.\n"},
		{"", "base",
			"  Production has everything base renders, so nothing waits for your approval now. A later change to the base will reach production only after you approve it.\n"},
	} {
		if got := kustomizeLiveLine("cart", c.own, c.overlay); got != c.want {
			t.Errorf("said\n%q\nwant\n%q", got, c.want)
		}
	}
}
