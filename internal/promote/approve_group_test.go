package promote

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// fleetOrder is the order a change carried to several apps leaves in one
// app's base, headed for its production copy.
func fleetOrder(app, change string) waitingOrder {
	return waitingOrder{base: app + "-base", name: "fleet-1731590000", id: app + "-order", description: "Raise the pool for the sale",
		scope: []string{app + "-live"}, changes: [][]string{{change}}, heads: []string{app + "-live:app@3"}}
}

// approveWithNothingNamed runs cub mini approve with args against the orders
// given, at a terminal or not, in session, with answers typed one a line.
// refuse names an app whose approval the hub does not take. It returns what
// was printed, the error, and each approval asked of the hub, with whether
// it was given the order as shown and --yes.
func approveWithNothingNamed(t *testing.T, orders []waitingOrder, terminal bool, session, answers, refuse string, args ...string) (said string, err error, approvals []string) {
	t.Helper()
	cub, _ := fakeCub(t)
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "owner")
	r, w, perr := os.Pipe()
	if perr != nil {
		t.Fatal(perr)
	}
	fmt.Fprint(w, answers)
	w.Close()
	wasIn, wasTerminal, wasWaiting, wasOne := os.Stdin, aTerminal, waitingNow, approveOne
	os.Stdin, aTerminal = r, func() bool { return terminal }
	waitingNow = func(cubclient.Client) ([]waitingOrder, []map[string]any, error) {
		return append([]waitingOrder(nil), orders...), nil, nil
	}
	approveOne = func(_ string, args []string, reviewed *waitingOrder, _ string) (bool, error) {
		yes := false
		for _, a := range args {
			yes = yes || a == "--yes"
		}
		approvals = append(approvals, fmt.Sprintf("%s shown=%t yes=%t", args[0], reviewed != nil && reviewed.base+"/"+reviewed.name == args[0], yes))
		if reviewed != nil && strings.HasPrefix(args[0], refuse+"-base/") {
			return false, fmt.Errorf("ConfigHub did not take your approval: only a person named as an approver for production can approve this change, and owner is not one. Nothing was changed")
		}
		fmt.Printf("Approved %s.\n", args[0])
		return true, nil
	}
	defer func() { os.Stdin, aTerminal, waitingNow, approveOne = wasIn, wasTerminal, wasWaiting, wasOne }()
	said = capture(t, func() { err = ApproveIn(cub, args, session) })
	return said, err, approvals
}

var fleet = []waitingOrder{
	fleetOrder("shop", "app: POOL=5 → POOL=20"),
	fleetOrder("notes", "app: POOL=5 → POOL=20"),
	fleetOrder("cart", "app: POOL=5 → POOL=20"),
}

// One change waiting in three apps is shown once, with the apps, and "all"
// approves each app's order by itself, through cub mini approve with the
// order as it was shown; one the hub refuses is said, and the rest go on.
func TestOneAnswerForTheSameChangeInSeveralApps(t *testing.T) {
	said, err, approvals := approveWithNothingNamed(t, fleet, true, "", "a\n", "notes")
	t.Logf("$ cub mini approve\n%s", said)
	if strings.Count(said, "POOL: 5 → 20") != 1 {
		t.Errorf("the change is not shown once:\n%s", said)
	}
	for _, want := range []string{
		"The same change waits for your approval in 3 apps: shop, notes, cart. Raise the pool for the sale.",
		"Approve it for all 3 apps [a], choose app by app [c], or none [N]? ",
		"Approved shop-base/fleet-1731590000.", "Approved cart-base/fleet-1731590000.",
		"notes was not approved: ConfigHub did not take your approval",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("does not say %q:\n%s", want, said)
		}
	}
	want := "shop-base/fleet-1731590000 shown=true yes=true\nnotes-base/fleet-1731590000 shown=true yes=true\ncart-base/fleet-1731590000 shown=true yes=true"
	if got := strings.Join(approvals, "\n"); got != want {
		t.Errorf("approvals:\n%s\nnot\n%s", got, want)
	}
	if err == nil || !strings.Contains(err.Error(), "1 of the apps did not take the approval") {
		t.Errorf("the refusal is not in the result: %v", err)
	}
}

// "choose" asks for each app as cub mini approve does; "none" approves
// nothing.
func TestChooseOrNoneForTheSameChangeInSeveralApps(t *testing.T) {
	_, err, approvals := approveWithNothingNamed(t, fleet, true, "", "c\n", "")
	if err != nil || strings.Join(approvals, "\n") != "shop-base/fleet-1731590000 shown=true yes=false\nnotes-base/fleet-1731590000 shown=true yes=false\ncart-base/fleet-1731590000 shown=true yes=false" {
		t.Errorf("choose: %v\n%s", err, strings.Join(approvals, "\n"))
	}
	said, err, approvals := approveWithNothingNamed(t, fleet, true, "", "\n", "")
	if err != nil || len(approvals) != 0 || !strings.Contains(said, "Nothing was approved.") {
		t.Errorf("none: %v, %q\n%s", err, approvals, said)
	}
}

// Orders whose changes differ are not put together: the person names one,
// as before. An order outside a group is listed to name after the group.
func TestDifferentChangesAreNotGrouped(t *testing.T) {
	differ := []waitingOrder{fleetOrder("shop", "app: POOL=5 → POOL=20"), fleetOrder("notes", "app: POOL=5 → POOL=30")}
	said, err, approvals := approveWithNothingNamed(t, differ, true, "", "a\n", "")
	if len(approvals) != 0 || strings.Contains(said, "[a]") || err == nil || !strings.Contains(err.Error(), "2 change orders wait; name one:") {
		t.Errorf("differing changes were grouped: %v, %q\n%s", err, approvals, said)
	}
	mixed := append(append([]waitingOrder(nil), fleet[:2]...), fleetOrder("cart", "app: POOL=5 → POOL=30"))
	_, err, approvals = approveWithNothingNamed(t, mixed, true, "", "a\n", "")
	if len(approvals) != 2 || err == nil || !strings.Contains(err.Error(), "1 other change orders wait; name one:\n  cub mini approve cart-base/fleet-1731590000") {
		t.Errorf("mixed: %v, %q", err, approvals)
	}
}

// With --yes, with no terminal, or in an agent's session, nothing is grouped:
// a script names what it approves, as before.
func TestNoGroupWithYesOrWithoutAPerson(t *testing.T) {
	for name, c := range map[string]struct {
		terminal bool
		session  string
		args     []string
	}{
		"--yes":           {true, "", []string{"--yes"}},
		"no terminal":     {false, "", nil},
		"agent's session": {true, "Claude Code", nil},
	} {
		t.Run(name, func(t *testing.T) {
			said, err, approvals := approveWithNothingNamed(t, fleet, c.terminal, c.session, "a\n", "", c.args...)
			if len(approvals) != 0 || strings.Contains(said, "[a]") || err == nil || !strings.Contains(err.Error(), "3 change orders wait; name one:") {
				t.Errorf("%v, %q\n%s", err, approvals, said)
			}
		})
	}
}
