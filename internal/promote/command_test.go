package promote

import (
	"fmt"
	"strings"
	"testing"
)

func TestALongValueIsCutWithACount(t *testing.T) {
	got := shown(strings.TrimSpace(strings.Repeat("line\n", 40)))
	if n := strings.Count(got, "line"); n != 6 || !strings.Contains(got, "(and 35 more lines)") {
		t.Errorf("%d lines of it shown:\n%s", n, got)
	}
	if got := shown("a\nb"); strings.Contains(got, "more lines") {
		t.Errorf("a short value was cut: %s", got)
	}
}

func TestAManyChangesPreviewEndsWithWhatIsKept(t *testing.T) {
	var many []Change
	for i := 0; i < shortList; i++ {
		many = append(many, Change{Resource: "ConfigMap/x", Path: fmt.Sprintf("data.k%d", i), From: "1", To: "2"})
	}
	many = append(many, Change{Resource: "Deployment/x", Path: "spec.template.spec.containers.1.image", From: "a:1", To: "a:2"})
	s := StageReview{Units: []UnitReview{{Unit: "x", Changes: many,
		Kept: []Kept{{Resource: "Deployment/x", Path: "spec.template.spec.containers.0.image", Yours: "mirror:1", Offered: "vendor:2"}},
		Lost: []Kept{{Resource: "Deployment/y", Path: "spec.replicas", Yours: "7"}}}}}
	got := strings.Join(inShort(s), "\n")
	for _, want := range []string{"In short: 23 values changing in 1 Unit", "a:1 → a:2", "Yours, kept:", "mirror:1 (offered: vendor:2)", "Yours, lost:"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if inShort(StageReview{Units: []UnitReview{{Changes: many[:2]}}}) != nil {
		t.Error("a short list got a summary")
	}
}
