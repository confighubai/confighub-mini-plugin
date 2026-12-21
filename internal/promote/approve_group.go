package promote

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// approveGroups is cub mini approve with nothing named, at a person's
// terminal, where one change waits in several apps, as a change carried to
// a fleet leaves an order in each app's base. Each such change is shown once,
// with the apps it waits for, and one question answers it: all, app by app,
// or none. Each order is still approved by itself, through its own app's
// change workflow, and only once it is read again unchanged from what was
// shown. grouped is false where no change waits in more than one app, which
// leaves the person to name one, as before.
func approveGroups(cub string, c cubclient.Client, why string) (grouped bool, err error) {
	waiting, _, err := waitingNow(c)
	if err != nil || len(waiting) < 2 {
		return false, err
	}
	var groups [][]waitingOrder
	var rest []waitingOrder
	for _, g := range sameChange(waiting) {
		if len(g) > 1 && groupable(g) {
			groups = append(groups, g)
		} else {
			rest = append(rest, g...)
		}
	}
	if len(groups) == 0 {
		return false, nil
	}
	in := bufio.NewReader(os.Stdin)
	failed := 0
	for i, g := range groups {
		if i > 0 {
			fmt.Println()
		}
		failed += approveGroup(cub, g, why, in)
	}
	if len(rest) > 0 {
		var b strings.Builder
		for _, w := range rest {
			fmt.Fprintf(&b, "\n  %s mini approve %s/%s", personCub(), w.base, w.name)
		}
		return true, fmt.Errorf("%d other change orders wait; name one:%s", len(rest), b.String())
	}
	if failed > 0 {
		return true, fmt.Errorf("%d of the apps did not take the approval, each named above", failed)
	}
	return true, nil
}

// groupable says each order of a group can be shown once for all: an order
// that changes values and waits for a person's approval, read whole.
func groupable(g []waitingOrder) bool {
	for _, w := range g {
		first, _ := w.notRun()
		if w.standing || w.need.kind != "" || w.fileOrder != nil || w.refused() || w.settled() || w.blocked() ||
			first != "" || !w.known() || len(w.headedFor()) == 0 {
			return false
		}
	}
	return true
}

// approveGroup shows one change that waits in several apps once, asks one
// question, and approves each order as the answer says. It returns how many
// orders the person approved that the hub did not take.
func approveGroup(cub string, g []waitingOrder, why string, in *bufio.Reader) int {
	var apps []string
	for i := range g {
		g[i].mask()
		apps = append(apps, groupApp(g[i]))
	}
	one := approveOne
	if one == nil {
		one = approveOrder
	}
	first := g[0]
	fmt.Printf("The same change waits for your approval in %d apps: %s.", len(g), strings.Join(apps, ", "))
	if d := strings.TrimSpace(first.description); d != "" {
		fmt.Printf(" %s.", strings.TrimRight(strings.SplitN(d, "\n", 2)[0], ". "))
	}
	fmt.Println()
	reviewDisplay(first).printChanges()
	fmt.Println("  Each app has its own change order, approved by itself:")
	for i, w := range g {
		fmt.Printf("    %s: %s/%s\n", apps[i], w.base, w.name)
	}
	fmt.Printf("Approve it for all %d apps [a], choose app by app [c], or none [N]? ", len(g))
	answer, _ := in.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "a", "all":
		failed := 0
		for i := range g {
			w := g[i]
			fmt.Printf("%s:\n", apps[i])
			if _, err := one(cub, []string{w.base + "/" + w.name, "--yes", "--note", why}, &w, ""); err != nil {
				fmt.Printf("  %s was not approved: %v\n", apps[i], err)
				failed++
			}
		}
		return failed
	case "c", "choose":
		failed := 0
		for i := range g {
			w := g[i]
			fmt.Printf("%s, %s/%s:\n", apps[i], w.base, w.name)
			if _, err := one(cub, []string{w.base + "/" + w.name, "--note", why}, &w, ""); err != nil {
				fmt.Printf("  %s was not approved: %v\n", apps[i], err)
				failed++
			}
		}
		return failed
	}
	fmt.Println("Nothing was approved.")
	return 0
}

// waitingNow is what waits, as cub mini waiting reads it.
var waitingNow = gatherWaiting

// approveOne approves one order of a group, as cub mini approve does with
// the order as it was shown; approveOrder where nil.
var approveOne func(cub string, args []string, reviewed *waitingOrder, session string) (bool, error)

// groupApp is the app an order waits for: its base without -base, or else the
// first copy it is headed for.
func groupApp(w waitingOrder) string {
	if app := appOf(w.base); app != "" {
		return app
	}
	if to := w.headedFor(); len(to) > 0 {
		return strings.TrimSuffix(to[0], "-live")
	}
	return w.base
}
