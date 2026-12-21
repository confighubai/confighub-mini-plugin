package hub

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

type setupApproval struct {
	starting string
	orders   []string
	unread   bool
	live     string // the copy that waits, which names the one order for it
}

// readSetupApproval gives the owner the command for starting values before
// offering any subsequent proposals. The hub may hold them without an order.
func readSetupApproval(c cubclient.Client, component, live string) setupApproval {
	starting, err := promote.ReadStarting(c, live)
	if err != nil {
		return setupApproval{unread: true, live: live}
	}
	if starting != nil && starting.Waiting() {
		return setupApproval{starting: starting.With, live: live}
	}
	return setupApproval{orders: waitingFor(c, component), live: live}
}

// personSaid is the last thing require-approval --agent prints, written to be
// passed on as it is: first what the person gained, in one sentence, then the
// one thing to do, if a change already waits for them, as one short command.
// It comes last because agents read the end of a command's output. Simulated
// persons who read the earlier ending, three sentences of what changed and a
// command by the package's full path with CUB_CONFIG before it, found it in
// their way nine times in ten; they named the long command, and what they had
// to do, before anything they had gained. dir is the folder whose Claude Code
// sessions now run as the agent, or "" when none was set up; cub is cub as the
// person runs it in their own terminal.
func personSaid(dir, cub string, approval setupApproval) string {
	var b strings.Builder
	b.WriteString("\nTell the person this, in these words:\n")
	if dir != "" {
		fmt.Fprintf(&b, "  Production can no longer change without your yes: agents working in %s change staging at once, and production waits for you.\n", homePath(dir))
	} else {
		b.WriteString("  Production can no longer change without your yes: an agent's change reaches staging at once, and production waits for you.\n")
	}
	waiting := approval.orders
	// One order for the copy is named by the copy, which reads as what it is
	// and is short; several are each named by their own.
	one := func(order string) string {
		if approval.live != "" {
			return approval.live
		}
		return order
	}
	switch {
	case approval.unread:
		fmt.Fprintf(&b, "  To see whether anything waits for you, run this in a terminal of your own:\n    %s changeorder list\n", cub)
	case approval.starting != "":
		fmt.Fprintf(&b, "  One thing to do now: approve production's starting settings. In a terminal of your own, run this; it shows them and asks before it changes anything:\n    %s variant approve --change-order %s\n", cub, approval.starting)
	case len(waiting) == 0:
		b.WriteString("  Nothing waits for you now. When a change to production does, you will be given the one command that approves it.\n")
	case len(waiting) == 1 && strings.HasSuffix(waiting[0], "/adopt"):
		fmt.Fprintf(&b, "  One thing to do now: approve production's starting settings. In a terminal of your own, run this; it shows them and asks before it changes anything:\n    %s variant approve --change-order %s\n", cub, one(waiting[0]))
	case len(waiting) == 1:
		fmt.Fprintf(&b, "  One thing to do now: a change to production waits for you. In a terminal of your own, run this; it shows the change and asks before it changes anything:\n    %s variant approve --change-order %s\n", cub, one(waiting[0]))
	default:
		fmt.Fprintf(&b, "  %d changes to production wait for you. In a terminal of your own, run this to see them, with the command that approves each:\n    %s changeorder list\n", len(waiting), cub)
	}
	return b.String()
}

// waitingFor is each change order in an app's base that still waits for a
// person, as BASE/ORDER: adopt's, and any an agent made since.
func waitingFor(c cubclient.Client, component string) []string {
	base := component + "-base"
	out, err := c.Run("changeorder", "list", "--space", base, "-o", "json")
	if err != nil {
		return nil
	}
	var rows []map[string]any
	if json.Unmarshal(out, &rows) != nil {
		return nil
	}
	var waiting []string
	for _, r := range rows {
		co, _ := r["ChangeOrder"].(map[string]any)
		if co == nil {
			co = r
		}
		if state := cubclient.String(co, "State"); state == "New" || state == "InProgress" {
			if slug := cubclient.String(co, "Slug"); slug != "" {
				waiting = append(waiting, base+"/"+slug)
			}
		}
	}
	return waiting
}
