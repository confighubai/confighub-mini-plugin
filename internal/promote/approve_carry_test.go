package promote

import (
	"errors"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// approving stands in for the hub's approval of an order: it records what it
// was given and answers err. The hub counted version 1 of web before it.
func approving(t *testing.T, err error) *[][]string {
	t.Helper()
	var got [][]string
	was, wasVersions := approveCommand, hubVersions
	approveCommand = func(_ string, args []string, _ string) error {
		got = append(got, args)
		return err
	}
	hubVersions = func(cubclient.Client) map[string]int { return map[string]int{"web": 1} }
	t.Cleanup(func() { approveCommand, hubVersions = was, wasVersions })
	return &got
}

// carryHub is appHub with who is signed in and who may change each app.
func carryHub(t *testing.T, more map[string]string) (string, string) {
	t.Helper()
	answers := map[string]string{
		"context get":                 `"owner@local"`,
		"user get owner@local":        `{"User":{"UserID":"me"}}`,
		"space get shop-base -o json": `{"Space":{"Slug":"shop-base","Permissions":{"Manage":{"UserIDs":{"me":true}}}}}`,
		"space get cart-base -o json": `{"Space":{"Slug":"cart-base","Permissions":{"Manage":{"UserIDs":{"me":true}}}}}`,
		"component list":              `[{"Component":{"Slug":"shop","Annotations":{"confighub-mini.starter":"web@1"}}},{"Component":{"Slug":"cart","Annotations":{"confighub-mini.starter":"web@1"}}},{"Component":{"Slug":"blog","Annotations":{}}}]`,
	}
	for k, v := range more {
		answers[k] = v
	}
	return appHub(t, "1", "4", answers)
}

// Once a starter's next version is approved, each app made from it takes the
// version: staging at once, production as a change order that waits. The
// approval is the only one given.
func TestApprovingAStartersVersionCarriesItToEveryApp(t *testing.T) {
	withStarters(t, webVersions())
	approved := approving(t, nil)
	cub, log := carryHub(t, nil)
	var err error
	out := capture(t, func() { err = ApproveCarrying(cub, []string{"starters/web-v2", "--yes", "--note", "Read it"}, "") })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(*approved) != 1 || strings.Join((*approved)[0], " ") != "starters/web-v2 --yes --note Read it" {
		t.Errorf("approved %v", *approved)
	}
	for _, want := range []string{
		"Carrying the starter web, version 2, on to the apps made from it.",
		"Staging took it now: cart, shop.",
		"cub mini approve cart-live",
		"cub mini approve shop-live",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	commands := logOf(t, log)
	for _, never := range []string{" variant approve ", " variant promote ", " mini approve "} {
		if strings.Contains(commands, never) {
			t.Errorf("the carry-on ran %q:\n%s", never, commands)
		}
	}
	if !strings.Contains(commands, "changeorder create --space shop-base") {
		t.Errorf("no order for production was left waiting:\n%s", commands)
	}
}

// An app the signed-in person may not change is left out, and said to wait
// for its owner, with the command that takes it.
func TestApprovingAStartersVersionLeavesOthersAppsToTheirOwners(t *testing.T) {
	withStarters(t, webVersions())
	approving(t, nil)
	cub, log := carryHub(t, map[string]string{
		"space get cart-base -o json":                   `{"Space":{"Slug":"cart-base","Permissions":{"Manage":{"UserIDs":{"someone":true}}}}}`,
		"unit update --patch --space cart-base --where": "!permission denied",
	})
	var err error
	out := capture(t, func() { err = ApproveCarrying(cub, []string{"starters/web-v2", "--yes"}, "") })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "cart waits for its owner, as you may not change it; they take version 2 with: cub mini upgrade cart") {
		t.Errorf("did not say cart waits for its owner:\n%s", out)
	}
	if !strings.Contains(out, "Staging took it now: shop.") {
		t.Errorf("shop did not take it:\n%s", out)
	}
	commands := logOf(t, log)
	if !strings.Contains(commands, "UnitID != 'c1'") || strings.Contains(commands, "changeorder create --space cart-base") {
		t.Errorf("cart was changed:\n%s", commands)
	}
}

// A carry-on that fails after the approval succeeded never reports the
// approval as failed: it says the version is approved and how to finish.
func TestACarryOnThatFailsAfterTheApprovalSaysTheVersionIsApproved(t *testing.T) {
	withStarters(t, webVersions())
	approving(t, nil)
	cub, _ := carryHub(t, map[string]string{"unit update --patch --space *": "!the hub is busy"})
	var err error
	out := capture(t, func() { err = ApproveCarrying(cub, []string{"starters/web-v2", "--yes"}, "") })
	if err != nil {
		t.Fatalf("a failed carry-on was reported as a failed approval: %v\n%s", err, out)
	}
	for _, want := range []string{"The starter web, version 2, is approved.", "the hub is busy", "cub mini upgrade APP finishes the job"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// --no-carry approves only; an order that is not a starter's is approved as
// before; an approval the hub refused carries nothing; and an approval that
// leaves no newer version, as when the person says no, carries nothing.
func TestApproveWithoutCarrying(t *testing.T) {
	withStarters(t, webVersions())
	for _, c := range []struct {
		name, want string
		args       []string
		err        error
		before     int
	}{
		{"no-carry", "starters/web-v2 --yes", []string{"starters/web-v2", "--no-carry", "--yes"}, nil, 1},
		{"not a starter", "shop-base/fix --yes", []string{"shop-base/fix", "--yes"}, nil, 1},
		{"refused", "starters/web-v2 --yes", []string{"starters/web-v2", "--yes"}, errors.New("ConfigHub did not take your approval"), 1},
		{"declined", "starters/web-v2", []string{"starters/web-v2"}, nil, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			approved := approving(t, c.err)
			before := c.before
			hubVersions = func(cubclient.Client) map[string]int { return map[string]int{"web": before} }
			cub, log := carryHub(t, nil)
			var err error
			out := capture(t, func() { err = ApproveCarrying(cub, c.args, "") })
			if (err != nil) != (c.err != nil) {
				t.Fatalf("error %v, want %v\n%s", err, c.err, out)
			}
			if len(*approved) != 1 || strings.Join((*approved)[0], " ") != c.want {
				t.Errorf("approved %v, want %q", *approved, c.want)
			}
			if strings.Contains(out, "Carrying") || writesIn(logOf(t, log)) != "" {
				t.Errorf("it carried on:\n%s\n%s", out, logOf(t, log))
			}
		})
	}
}
