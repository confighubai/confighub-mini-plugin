package promote

import (
	"strings"
	"testing"
)

// Two different changes waiting for production are approved in the order they
// were made: a person who approved the later first, on Flux, took production
// to it and then back. waiting says which goes first.
func TestWaitingSaysWhichChangeGoesFirst(t *testing.T) {
	older := waitingOrder{base: "orders-base", name: "upload-1", scope: []string{"orders-live"}, createdAt: "2026-11-14T08:00:00Z"}
	newer := waitingOrder{base: "orders-base", name: "upload-2", scope: []string{"orders-live"}, createdAt: "2026-11-14T08:05:00Z"}
	got := approvalOrder([][]waitingOrder{{newer}, {older}})
	if !strings.Contains(got, "orders-base/upload-1, then orders-base/upload-2") {
		t.Errorf("the order to approve them in is not said: %q", got)
	}
	if one := approvalOrder([][]waitingOrder{{older}}); one != "" {
		t.Errorf("a single change has an order: %q", one)
	}
	staging := waitingOrder{base: "orders-base", name: "upload-3", scope: []string{"orders-staging"}, createdAt: "2026-11-14T08:06:00Z"}
	if other := approvalOrder([][]waitingOrder{{older}, {staging}}); other != "" {
		t.Errorf("changes for different copies have an order: %q", other)
	}
}
