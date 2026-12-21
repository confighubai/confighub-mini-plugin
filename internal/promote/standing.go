package promote

import (
	"fmt"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// An order that stands alone is one a starter opens in production's own
// Space, with that Space as the only one in scope: it changes no value, and
// asks the person to approve production as it stands before anything delivers
// it. The hub marks it Released at once, as it has nothing to promote, and it
// waits until an approval of it is recorded in that Space.

// standsAlone says an order's own Space is the only one in its scope.
func standsAlone(co map[string]any) bool {
	ids := list(co, "InScopeSpaceIDs")
	return len(ids) == 1 && text(ids[0]) != "" && text(ids[0]) == str(co, "SpaceID")
}

// approvedIn says an approval of the order is recorded in the Space, and
// stands.
func approvedIn(c cubclient.Client, space, orderID string) bool {
	found, err := rows(c, "attestation", "list", "--space", space)
	if err != nil {
		// Unread, it is shown as waiting: a person can approve it again,
		// and nothing reaches production that way.
		return false
	}
	for _, r := range found {
		a := object(r, "Attestation")
		if a == nil {
			a = r
		}
		if cubclient.String(a, "Type") == "Approval" && cubclient.String(a, "ChangeOrderID") == orderID &&
			strings.EqualFold(cubclient.String(a, "Result"), "Pass") && cubclient.String(a, "RevokedAt") == "" {
			return true
		}
	}
	return false
}

// standingLines say what approving an order that stands alone does.
func (w waitingOrder) standingLines() []string {
	at := ""
	if len(w.heads) > 0 {
		at = revisionsSaid(w.heads[0])
	}
	line := fmt.Sprintf("It changes no setting. Once you approve it, %s can be delivered as it is now", copyName(w.base))
	if at != "" {
		line += ": " + at
	}
	return []string{line + "."}
}

// revisionsSaid says "revision 4 of app" for a Space's heads, as heads gives them.
func revisionsSaid(head string) string {
	_, units, ok := strings.Cut(head, ":")
	if !ok || units == "" {
		return ""
	}
	var said []string
	for _, u := range strings.Split(units, ",") {
		if slug, rev, ok := strings.Cut(u, "@"); ok {
			said = append(said, "revision "+rev+" of "+slug)
		}
	}
	sort.Strings(said)
	return strings.Join(said, ", ")
}

// printStanding is cub mini waiting's entry for an order that stands alone.
func (w waitingOrder) printStanding() {
	fmt.Println(w.title())
	for _, l := range w.standingLines() {
		fmt.Printf("  %s\n", l)
	}
	fmt.Printf("  To approve it: "+personCub()+" mini approve %s/%s\n", w.base, w.name)
}

// approveStanding records the person's approval of an order that stands
// alone, in its own Space, with what they read. There is nothing to promote.
func approveStanding(c cubclient.Client, w waitingOrder, why string, yes bool) error {
	for _, l := range w.standingLines() {
		fmt.Printf("  %s\n", l)
	}
	if !yes {
		ok, err := ask(fmt.Sprintf("Approve %s as it is now? [y/N] ", copyName(w.base)))
		if err != nil {
			return err
		}
		if !ok {
			fmt.Println("Nothing was approved.")
			return nil
		}
	}
	approve := []string{"variant", "approve", w.base, "--change-order", w.base + "/" + w.name, "--note", why}
	for _, cl := range readClaims(w) {
		approve = append(approve, "--claim", cl)
	}
	if _, err := c.Run(approve...); err != nil {
		if strings.Contains(err.Error(), "approval failed") {
			return fmt.Errorf("the hub did not take your approval: only someone its workflow for %s names may approve, and %s is not one of them. Nothing was approved", w.base, c.Context)
		}
		return hubError(err)
	}
	fmt.Printf("Approved %s/%s. %s can now be delivered as it was when you read it.\n", w.base, w.name, capital(copyName(w.base)))
	return coverStarting(c, w, why)
}
