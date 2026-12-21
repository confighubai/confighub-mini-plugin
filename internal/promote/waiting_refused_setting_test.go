package promote

import (
	"strings"
	"testing"
)

// A person refused TIMEOUT_SECONDS=120. An agent then proposes 180 for the same
// setting. Waiting says it is a setting he refused a change to, and why, as the
// plugin's end-of-turn line does, not only when the value is the same.
func TestWaitingSaysAProposalRepeatsASettingThePersonRefused(t *testing.T) {
	refused := map[string]any{"ChangeOrder": map[string]any{"SpaceSlug": "api-base", "Slug": "upload-1", "State": "Aborted", "AbortedReason": "120 s hides the slow model",
		"Description": "Raise the timeout" + proposesMarker + "app: TIMEOUT_SECONDS=30 → TIMEOUT_SECONDS=120"}}
	waiting := []waitingOrder{{base: "api-base", name: "upload-2", proposes: []string{"app: TIMEOUT_SECONDS=30 → TIMEOUT_SECONDS=180"}}}
	noteRefusals(waiting, []map[string]any{refused})
	got := waiting[0].told("app: TIMEOUT_SECONDS=120 → TIMEOUT_SECONDS=180")
	for _, want := range []string{"you refused a change to TIMEOUT_SECONDS before, to 120", "api-base/upload-1", "120 s hides the slow model"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q does not say %q", got, want)
		}
	}
	if other := waiting[0].told("app: RATE_LIMIT=100 → RATE_LIMIT=200"); strings.Contains(other, "refused") {
		t.Errorf("an unrelated setting was flagged: %q", other)
	}
}

// A person refused TIMEOUT_SECONDS=120, and later refused 150 with another
// reason. The hub lists the newer refusal first. A proposal of 180 is named
// with the latest refusal, 150 and its reason, whatever order the list is in.
func TestWaitingNamesTheLatestRefusalOfASetting(t *testing.T) {
	newer := map[string]any{"ChangeOrder": map[string]any{"SpaceSlug": "api-base", "Slug": "upload-2", "State": "Aborted", "AbortedReason": "150 s is still too long", "UpdatedAt": "2026-11-12T10:00:00Z",
		"Description": "Raise the timeout again" + proposesMarker + "app: TIMEOUT_SECONDS=30 → TIMEOUT_SECONDS=150"}}
	older := map[string]any{"ChangeOrder": map[string]any{"SpaceSlug": "api-base", "Slug": "upload-1", "State": "Aborted", "AbortedReason": "120 s hides the slow model", "UpdatedAt": "2026-11-11T10:00:00Z",
		"Description": "Raise the timeout" + proposesMarker + "app: TIMEOUT_SECONDS=30 → TIMEOUT_SECONDS=120"}}
	for _, orders := range [][]map[string]any{{newer, older}, {older, newer}} {
		waiting := []waitingOrder{{base: "api-base", name: "upload-3", proposes: []string{"app: TIMEOUT_SECONDS=30 → TIMEOUT_SECONDS=180"}}}
		noteRefusals(waiting, orders)
		got := waiting[0].told("app: TIMEOUT_SECONDS=30 → TIMEOUT_SECONDS=180")
		for _, want := range []string{"to 150", "api-base/upload-2", "150 s is still too long"} {
			if !strings.Contains(got, want) {
				t.Errorf("%q does not say %q", got, want)
			}
		}
	}
}
