package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWaitingResumeNamesTheDecisionOnOneOrder(t *testing.T) {
	dir := t.TempDir()
	cub := filepath.Join(dir, "cub")
	script := `#!/bin/sh
case "$*" in
  *"changeorder get pending --space orders-base -o json"*) echo '{"ChangeOrder":{"ChangeOrderID":"order-p","State":"New"}}';;
  *"changeorder get approved --space orders-base -o json"*) echo '{"ChangeOrder":{"ChangeOrderID":"order-a","State":"New"}}';;
  *"changeorder get done --space orders-base -o json"*) echo '{"ChangeOrder":{"ChangeOrderID":"order-a","State":"Released","Stage":"Completed"}}';;
  *"changeorder get refused --space orders-base -o json"*) echo '{"ChangeOrder":{"ChangeOrderID":"order-r","State":"Aborted","AbortedReason":"Keep the current limits"}}';;
  *"attestation list --space orders-base -o json"*) echo '[{"Attestation":{"Type":"Approval","Result":"Pass","ChangeOrderID":"order-a","UserID":"u1","CreatedAt":"2026-11-14T19:15:00Z"}}]';;
  *"user list -o json"*) echo '[{"User":{"UserID":"u1","Username":"reviewer"}}]';;
  *) exit 1;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", dir)
	t.Setenv("CUB_CONTEXT", "fixture")
	for _, tc := range []struct{ order, expected string }{
		{"pending", "waiting for approval"},
		{"approved", "approved by reviewer at 2026-11-14 19:15:00 UTC; the order is still in progress"},
		{"done", "approved by reviewer at 2026-11-14 19:15:00 UTC; the order finished in the hub"},
		{"refused", "closed: Keep the current limits"},
	} {
		t.Run(tc.order, func(t *testing.T) {
			var err error
			got := capture(t, func() { err = Waiting(cub, []string{"--resume-hint", "orders-base/" + tc.order}) })
			if err != nil || !strings.Contains(got, tc.expected) || strings.Contains(got, "running") {
				t.Fatalf("output %q, error %v; want %q", got, err, tc.expected)
			}
		})
	}
}
