package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestApplyChecksApprovalBeforeWriting(t *testing.T) {
	const digest = "sha256:aa5c1e438a603293661880164f6f1cd5c4bb1e89f48ff3f6c6f0227b52253eec"
	const app = "rails-shop-fly"
	const id = "1234567890abcd"
	const before = `[{"id":"1234567890abcd","state":"started","image_ref":{"digest":"` + digest + `"},"config":{"image":"registry.fly.io/rails-shop-fly@` + digest + `","env":{"APP_BANNER":"coral","APP_SUPPORT_HOURS":"Weekdays","UNCHANGED":"yes"}}}]`
	const tagged = `[{"id":"1234567890abcd","state":"started","image_ref":{"registry":"registry.fly.io","repository":"rails-shop-fly","tag":"deployment-123","digest":"` + digest + `"},"config":{"image":"registry.fly.io/rails-shop-fly:deployment-123","env":{"APP_BANNER":"coral","APP_SUPPORT_HOURS":"Weekdays","UNCHANGED":"yes"}}}]`
	const after = `[{"id":"1234567890abcd","state":"started","image_ref":{"digest":"` + digest + `"},"config":{"image":"registry.fly.io/rails-shop-fly@` + digest + `","env":{"APP_BANNER":"coral","APP_SUPPORT_HOURS":"Daily","CONFIGHUB_REVISION":"3","UNCHANGED":"yes"}}}]`
	for _, tc := range []struct {
		name, initial, readback, match string
		failApproval, newApproval      bool
		writes                         int
	}{
		{"approved", before, after, "", false, false, 1},
		{"tagged Machine uses its running digest", tagged, after, "", false, false, 1},
		{"tagged Machine with no reported digest", strings.Replace(tagged, digest, "", 1), after, "digest", false, false, 0},
		{"tagged Machine with wrong reported repository", strings.Replace(tagged, `"repository":"rails-shop-fly"`, `"repository":"other-app"`, 1), after, "digest", false, false, 0},
		{"tagged Machine with external registry", strings.ReplaceAll(tagged, "registry.fly.io", "registry.example.com"), after, "digest", false, false, 0},
		{"Fly readback takes a moment", before, after, "", false, false, 1},
		{"pending", tagged, after, "not released", true, false, 0},
		{"changed after reading", tagged, after, "changed", false, true, 0},
		{"wrong provider value", before, before, "did not start", false, false, 1},
		{"extra machine", strings.TrimSuffix(before, "]") + "," + strings.TrimPrefix(before, "["), after, "exactly one", false, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, reads, writes := 0, 0, 0
			released := func() ([]byte, error) {
				n++
				if tc.failApproval {
					return nil, errors.New("not released")
				}
				if n == 2 && tc.newApproval {
					return []byte("APP_SUPPORT_HOURS=Weekdays\n"), nil
				}
				return []byte("APP_BANNER=coral\nAPP_SUPPORT_HOURS=Daily\n"), nil
			}
			fly := func(args ...string) ([]byte, error) {
				switch args[1] {
				case "list":
					reads++
					if reads == 1 {
						return []byte(tc.initial), nil
					}
					if tc.name == "Fly readback takes a moment" && reads == 2 {
						return []byte(before), nil
					}
					return []byte(tc.readback), nil
				case "update":
					writes++
					for _, want := range []string{app, id, "APP_SUPPORT_HOURS=Daily", "CONFIGHUB_REVISION=3", "registry.fly.io/rails-shop-fly@" + digest} {
						if !slices.Contains(args, want) {
							t.Errorf("missing %q in %v", want, args)
						}
					}
					if slices.Contains(args, "APP_BANNER=coral") || slices.Contains(args, "UNCHANGED=yes") {
						t.Errorf("passed unmanaged value: %v", args)
					}
					return nil, nil
				default:
					t.Fatalf("unexpected Fly command: %v", args)
					return nil, nil
				}
			}
			_, err := deliver("apply", app, []string{id}, 3, []string{"APP_SUPPORT_HOURS"}, released, fly, func() {})
			if tc.match == "" && err != nil || tc.match != "" && (err == nil || !strings.Contains(err.Error(), tc.match)) {
				t.Errorf("error = %v; want %q", err, tc.match)
			}
			if writes != tc.writes || tc.failApproval && reads != 0 {
				t.Errorf("provider reads/writes = %d/%d; expected %d writes", reads, writes, tc.writes)
			}
		})
	}
}

func TestApplyStartsAStoppedMachineWithoutRewritingSettings(t *testing.T) {
	const active = `[{"id":"1234567890abcd","state":"started","image_ref":{"digest":"sha256:aa5c1e438a603293661880164f6f1cd5c4bb1e89f48ff3f6c6f0227b52253eec"},"config":{"image":"registry.fly.io/rails-shop-fly@sha256:aa5c1e438a603293661880164f6f1cd5c4bb1e89f48ff3f6c6f0227b52253eec","env":{"APP_SUPPORT_HOURS":"Daily","CONFIGHUB_REVISION":"3"}}}]`
	started := false
	provider := func(args ...string) ([]byte, error) {
		switch args[1] {
		case "list":
			if !started {
				return []byte(strings.Replace(active, "started", "stopped", 1)), nil
			}
			return []byte(active), nil
		case "start":
			started = true
			return nil, nil
		default:
			t.Fatalf("unexpected provider call: %q", args)
			return nil, nil
		}
	}
	got, err := deliver("apply", "rails-shop-fly", []string{"1234567890abcd"}, 3, []string{"APP_SUPPORT_HOURS"},
		func() ([]byte, error) { return []byte("APP_SUPPORT_HOURS=Daily\n"), nil }, provider, func() {})
	if got != "Started." || err != nil {
		t.Fatalf("got %q: %v", got, err)
	}
}
