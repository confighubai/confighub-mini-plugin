package delivery

import (
	"strings"
	"testing"
)

// An approval that changes between the first read and the write stops the
// delivery before Fly is written; with the recheck planted out, Fly is
// written, so the recheck is what stops it.
func TestFlyRecheckIsWhatStopsAChangedApproval(t *testing.T) {
	const digest = "sha256:aa5c1e438a603293661880164f6f1cd5c4bb1e89f48ff3f6c6f0227b52253eec"
	const machine = `[{"id":"1234567890abcd","state":"started","image_ref":{"digest":"` + digest + `"},"config":{"image":"registry.fly.io/shop@` + digest + `","env":{"APP_BANNER":"coral"}}}]`
	for _, plant := range []string{"", "no-recheck"} {
		t.Run("planted="+plant, func(t *testing.T) {
			if plant != "" {
				defer Plant(plant)()
			}
			reads, writes := 0, 0
			released := func() ([]byte, error) {
				reads++
				if reads > 1 {
					return []byte("APP_BANNER=someone-elses\n"), nil
				}
				return []byte("APP_BANNER=tangerine\n"), nil
			}
			fly := func(args ...string) ([]byte, error) {
				if args[1] == "update" {
					writes++
				}
				return []byte(machine), nil
			}
			_, err := FlyDeliver("apply", "shop-fly", []string{"1234567890abcd"}, 3, []string{"APP_BANNER"}, released, fly, func() {})
			if plant == "" && (writes != 0 || err == nil || !strings.Contains(err.Error(), "changed before delivery") || HostState(err) != "Nothing was changed on Fly.") {
				t.Errorf("a changed approval was written: %d writes, %v", writes, err)
			}
			if plant != "" && writes == 0 {
				t.Errorf("with no-recheck planted the delivery still stopped: %v", err)
			}
		})
	}
}

// A comparison names the settings that differ, never their values.
func TestFlyCompareNamesWhatDiffers(t *testing.T) {
	const digest = "sha256:aa5c1e438a603293661880164f6f1cd5c4bb1e89f48ff3f6c6f0227b52253eec"
	const machine = `[{"id":"1234567890abcd","state":"started","image_ref":{"digest":"` + digest + `"},"config":{"image":"registry.fly.io/shop@` + digest + `","env":{"APP_BANNER":"coral","CONFIGHUB_REVISION":"3"}}}]`
	_, err := FlyDeliver("compare", "shop-fly", []string{"1234567890abcd"}, 3, []string{"APP_BANNER"},
		func() ([]byte, error) { return []byte("APP_BANNER=tangerine\n"), nil },
		func(args ...string) ([]byte, error) { return []byte(machine), nil }, func() {})
	if err == nil || !strings.Contains(err.Error(), "APP_BANNER") || strings.Contains(err.Error(), "tangerine") || strings.Contains(err.Error(), "coral") {
		t.Errorf("compare: %v", err)
	}
}
