package promote

import (
	"strings"
	"testing"
)

func TestFormatApprovalRefusal(t *testing.T) {
	withOrder := FormatApprovalRefusal("bot", "shop", "live", "shop-base/upload-20261122-abc1")
	for _, want := range []string{
		"ConfigHub did not take your approval",
		"shop-live",
		"bot is not one",
		"Nothing was changed",
		"mini approve shop-base/upload-20261122-abc1 --note",
	} {
		if !strings.Contains(withOrder, want) {
			t.Errorf("withOrder missing %q:\n%s", want, withOrder)
		}
	}

	withoutOrder := FormatApprovalRefusal("", "", "live", "")
	for _, want := range []string{
		"this key is not one",
		"mini waiting",
	} {
		if !strings.Contains(withoutOrder, want) {
			t.Errorf("withoutOrder missing %q:\n%s", want, withoutOrder)
		}
	}
}
