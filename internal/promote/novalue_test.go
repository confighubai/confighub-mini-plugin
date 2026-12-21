package promote

import (
	"reflect"
	"testing"
)

// A provider starter's adopt said "Read by the code with no value given
// anywhere: EDGE_CACHE_SECONDS, SHOP_CURRENCY", though the starter gives the
// first and the app's own staging and production files give the second. Only
// a key nothing gives a value is named.
func TestOnlyAKeyNothingGivesIsSaidToHaveNoValue(t *testing.T) {
	unset := []string{"API_URL", "EDGE_CACHE_SECONDS", "SHOP_CURRENCY"}
	pattern := map[string]string{"EDGE_CACHE_SECONDS": "60", "EDGE_MAX_DURATION": "10"}
	own := map[string]ownFile{
		"staging": {File: ".env.staging", Values: map[string]string{"EDGE_REGION": "fra1", "SHOP_CURRENCY": "EUR"}},
		"live":    {File: ".env.production", Values: map[string]string{"EDGE_REGION": "fra1", "SHOP_CURRENCY": "EUR"}},
	}
	got := noValueAnywhere(unset, pattern, own)
	if want := []string{"API_URL"}; !reflect.DeepEqual(got, want) {
		t.Errorf("named as having no value given anywhere: %v, want %v", got, want)
	}
	// A value given as empty is still no value.
	own["live"].Values["API_URL"] = ""
	if got := noValueAnywhere(unset, pattern, own); !reflect.DeepEqual(got, []string{"API_URL"}) {
		t.Errorf("an empty value counted as one: %v", got)
	}
}
