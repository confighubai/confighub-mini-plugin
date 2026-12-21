package promote

import (
	"strings"
	"testing"
)

// An app's name picks the change that waits for it, as its base or its
// production copy does; several waiting for it are listed to name one, and
// an app with nothing waiting says so.
func TestApproveByTheAppsName(t *testing.T) {
	shop := waitingOrder{base: "shop-base", name: "upload-1", scope: []string{"shop-live"}}
	notes := waitingOrder{base: "notes-base", name: "adopt", scope: []string{"notes-live"}}
	w, err := pickWaiting([]waitingOrder{shop, notes}, "shop", "approve")
	if err != nil || w.base != "shop-base" || w.name != "upload-1" {
		t.Fatalf("shop picked %s/%s, %v", w.base, w.name, err)
	}
	connect := waitingOrder{base: "shop-live", name: "connect", scope: []string{"shop-live"}}
	_, err = pickWaiting([]waitingOrder{shop, notes, connect}, "shop", "refuse")
	if err == nil || !strings.Contains(err.Error(), "2 change orders wait for shop; name one:") ||
		!strings.Contains(err.Error(), "cub mini refuse shop-base/upload-1") || !strings.Contains(err.Error(), "cub mini refuse shop-live/connect") {
		t.Errorf("two waiting for shop: %v", err)
	}
	if _, err := pickWaiting([]waitingOrder{notes}, "shop", "approve"); err == nil || !strings.Contains(err.Error(), "nothing waiting is for shop") {
		t.Errorf("nothing waiting for shop: %v", err)
	}
	// The forms that worked before still pick what they did.
	for _, name := range []string{"shop-base", "shop-live", "shop-base/upload-1"} {
		if w, err := pickWaiting([]waitingOrder{shop, notes}, name, "approve"); err != nil || w.name != "upload-1" {
			t.Errorf("%s picked %s, %v", name, w.name, err)
		}
	}
	// A Space named as the app is comes first: its own orders, not the app's.
	plain := waitingOrder{base: "shop", name: "one", scope: []string{"shop"}}
	if w, err := pickWaiting([]waitingOrder{shop, plain}, "shop", "approve"); err != nil || w.name != "one" {
		t.Errorf("the Space shop picked %s, %v", w.name, err)
	}
	// One app's name is not another's prefix.
	if got := matchWaiting([]waitingOrder{shop}, "sho"); len(got) != 0 {
		t.Errorf("sho matched %d", len(got))
	}
}
