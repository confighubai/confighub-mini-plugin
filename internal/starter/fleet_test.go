package starter

import (
	"reflect"
	"testing"
)

// A value set in the app's own Unit is an override; a value that came from
// the starter's Unit, through a merge, is not.
func TestOverridesAreTheKeysAnAppSetItself(t *testing.T) {
	blame := `[
 {"Ref":"a","ResourceName":"app"},
 {"Path":"LOG_LEVEL","Value":"info","Chain":[{"SpaceSlug":"cart-base","Source":"CloneUnit"},{"SpaceSlug":"pattern-web","Source":"MergeExternal"}]},
 {"Path":"PORT","Value":"3002","Protected":true,"Chain":[{"SpaceSlug":"cart-base","Source":"Invoke","SetBy":"set-string-path"}]},
 {"Path":"REPLICAS","Value":"5","Chain":[{"SpaceSlug":"cart-base","Source":"Invoke"}]},
 {"Path":"configHub.configName","Value":"app","Chain":[{"SpaceSlug":"cart-base","Source":"Invoke"}]}
]`
	got := OverridesFromBlame([]byte(blame))
	if want := []string{"PORT", "REPLICAS"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := OverridesFromBlame([]byte("not json")); got != nil {
		t.Fatalf("got %v from text that is not blame", got)
	}
}
