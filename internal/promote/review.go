package promote

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/terminal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// ReviewOrders shows only the orders named by the handoff and asks for a separate decision on each.
func ReviewOrders(cub string, args []string) error {
	flags := words.NewFlags("review-orders")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	names := flags.Args()
	if len(names) == 0 {
		return fmt.Errorf("name the orders to review: cub mini review-orders SPACE/ORDER [SPACE/ORDER ...]")
	}
	seen := map[string]bool{}
	for _, name := range names {
		base, order, ok := strings.Cut(name, "/")
		if !ok || !slug.MatchString(base) || !slug.MatchString(order) || seen[name] {
			return fmt.Errorf("name each exact change order once as SPACE/ORDER: %q", name)
		}
		seen[name] = true
	}
	if !terminal.Stdin() {
		return fmt.Errorf("open cub mini review-orders in your own terminal to decide")
	}
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	waiting, _, err := gatherWaiting(c)
	if err != nil {
		return err
	}
	fmt.Printf("Review %s. Decide on each separately, or leave it for later.\n", words.Count(len(names), "change order"))
	var orders []waitingOrder
	for _, name := range names {
		found := matchWaiting(waiting, name)
		if len(found) != 1 {
			update, err := ReadWait(c, name, "")
			if err != nil {
				return err
			}
			fmt.Printf("\n%s\n", update.Line)
			continue
		}
		w := found[0]
		w.mask()
		fmt.Println()
		if err := mayReview(c, w); err != nil {
			w.show()
			fmt.Println(err)
			continue
		}
		reviewDisplay(w).show()
		orders = append(orders, w)
	}
	in := bufio.NewReader(os.Stdin)
	for i, w := range orders {
		name := w.base + "/" + w.name
		for {
			fmt.Printf("\nOrder %d of %d: %s\n", i+1, len(orders), name)
			fmt.Print("Leave this order pending [Enter], approve it now [a], or refuse it [r]: ")
			choice, err := in.ReadString('\n')
			if err == io.EOF {
				fmt.Println("\nRemaining orders are still pending.")
				return nil
			}
			if err != nil {
				return err
			}
			switch strings.ToLower(strings.TrimSpace(choice)) {
			case "", "l", "later":
				fmt.Printf("%s is still pending.\n", name)
			case "a", "approve":
				if err := approve(cub, []string{name, "--yes", "--note", "Read and approved with cub mini review-orders"}, &w); err != nil {
					return err
				}
			case "r", "refuse":
				fmt.Print("Reason for refusing (press Enter to leave this order pending): ")
				reason, err := in.ReadString('\n')
				if err == io.EOF || err == nil && strings.TrimSpace(reason) == "" {
					fmt.Printf("%s is still pending.\n", name)
					break
				}
				if err != nil {
					return err
				}
				if err := refuse(cub, []string{name, "--reason", strings.TrimSpace(reason)}, &w); err != nil {
					return err
				}
			default:
				fmt.Println("Press Enter to leave this order pending, enter a to approve, or enter r to refuse.")
				continue
			}
			break
		}
	}
	return nil
}

// A review decision needs the workflow's approver for each destination.
// Leave orders that cannot be previewed or lack a gate to their existing path.
func mayReview(c cubclient.Client, w waitingOrder) error {
	name := w.base + "/" + w.name
	first, _ := w.notRun()
	targets := w.headedFor()
	if w.standing || w.need.kind != "" || w.refused() || w.settled() || w.blocked() || first != "" || !w.known() || len(targets) == 0 {
		return fmt.Errorf("%s cannot be decided in this review. cub mini waiting shows its status", name)
	}
	for i, space := range w.scope {
		if !w.draft(space) && (len(w.changes[i]) == 0 || w.heads[i] == "") {
			return fmt.Errorf("%s has no readable revision preview for %s", name, copyName(space))
		}
	}
	for _, target := range targets {
		workflow, err := approvalWorkflow(c, target)
		if err != nil {
			return err
		}
		if workflow == "" {
			return fmt.Errorf("%s has no approval workflow for %s", name, target)
		}
		ok, err := mayApprove(c, workflow)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("only a named approver for %s can decide %s", copyName(target), name)
		}
	}
	return nil
}

func checkReview(c cubclient.Client, before, now waitingOrder) error {
	if !sameReview(before, now) {
		return fmt.Errorf("%s/%s changed since you read it. Open cub mini review-orders again to decide", before.base, before.name)
	}
	return mayReview(c, now)
}

// Show what the destination would take, including the values it keeps.
// An upload's proposed base values can differ from that preview.
func reviewDisplay(w waitingOrder) waitingOrder {
	w.proposes = nil
	return w
}

func sameReview(before, now waitingOrder) bool {
	if before.id == "" || before.id != now.id || before.description != now.description ||
		!slices.Equal(before.scope, now.scope) || !slices.Equal(before.headedFor(), now.headedFor()) ||
		!slices.Equal(readClaims(before), readClaims(now)) ||
		proposalSourceLine(before.provenance) != proposalSourceLine(now.provenance) {
		return false
	}
	for i := range before.scope {
		if !slices.Equal(before.shown(i), now.shown(i)) || !slices.Equal(before.changes[i], now.changes[i]) {
			return false
		}
	}
	return true
}
