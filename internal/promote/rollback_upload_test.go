package promote

import (
	"reflect"
	"strings"
	"testing"
)

// What an upload wrote at once is carried by its change order, value by
// value, with what each replaced, and read back exactly, whatever the values
// hold; the reason and what it proposes read as before.
func TestAnUploadsWritesAreReadBackFromItsOrder(t *testing.T) {
	wrote := []uploadWrite{
		{space: "rb-base", unit: "app", path: "RATE", from: "30", to: "600"},
		{space: "rb-dev", unit: "app", path: "RATE", from: "30", to: "600"},
		{space: "rb-staging", unit: "config", path: "server.url", from: `http://a → "b"`, to: ""},
		{space: "rb-staging", unit: "app", path: "LOG", from: "info", to: "debug", own: true},
		{space: "rb-base", unit: "app", path: "EMPTY", from: "", to: "x"},
		{space: "rb-base", unit: "app", path: "NEW", added: true, to: "1"},
	}
	var lines []string
	for _, w := range wrote {
		lines = append(lines, w.String())
	}
	desc := "Faster" + proposesMarker + "app: RATE=70 → RATE=600" + wroteMarker + strings.Join(lines, "\n")
	got, recorded := splitWrote(desc)
	if !recorded || !reflect.DeepEqual(got, wrote) {
		t.Errorf("read back\n%v\nnot\n%v", got, wrote)
	}
	if reason, proposes := splitProposes(desc); reason != "Faster" || len(proposes) != 1 || proposes[0] != "app: RATE=70 → RATE=600" {
		t.Errorf("the record of what was written was read as what is proposed: %q %q", reason, proposes)
	}
	if _, recorded := splitWrote("Faster" + proposesMarker + "app: RATE=70 → RATE=600"); recorded {
		t.Errorf("an order that records nothing was read as recording")
	}
}
