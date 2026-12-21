package promote

import (
	"strings"
	"testing"
)

func TestReviewOrdersRequiresDistinctExactNames(t *testing.T) {
	for _, names := range [][]string{nil, {"shop-live"}, {"shop-base/a", "shop-base/a"}, {"shop-base/a/b"}} {
		err := ReviewOrders("", names)
		if err == nil || !strings.Contains(err.Error(), "name") {
			t.Fatalf("ReviewOrders(%v): %v", names, err)
		}
	}
}

func TestReviewRejectsAReplacedOrderOrChangedPreview(t *testing.T) {
	before := waitingOrder{
		base: "shop-base", name: "update", id: "first", description: "Raise the pool size",
		scope: []string{"shop-live"}, changes: [][]string{{"POOL: 5 → 20"}},
		heads: []string{"shop-live:app@1"},
	}
	if !sameReview(before, before) {
		t.Fatal("the same order should still be reviewable")
	}
	for _, alter := range []func(*waitingOrder){
		func(w *waitingOrder) { w.id = "replacement" },
		func(w *waitingOrder) { w.heads = []string{"shop-live:app@2"} },
		func(w *waitingOrder) { w.changes = [][]string{{"POOL: 5 → 21"}} },
		func(w *waitingOrder) { w.description = "New reason" },
	} {
		changed := before
		alter(&changed)
		if sameReview(before, changed) {
			t.Fatalf("accepted a changed review: %+v", changed)
		}
	}
}
