package promote

import (
	"fmt"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// An agent's key may change a copy at once only while the copy waits for no
// approval. Which copies wait is not fixed when the key is made: a copy can be
// put behind an approval later, so the rights are taken away whenever that
// happens, not only computed once when the key is made.

// proposeOnly are the rights a key keeps on a copy that takes changes only once
// approved: reading it, and naming it as where a change order is headed, which
// ConfigHub v0.10 requires of whoever asks. None of them writes the copy.
var proposeOnly = []string{"View", "ViewChildren", "Use", "UseChildren"}

// writes are the rights on a copy that let a key change it with no approval,
// as the hub names them.
var writes = map[string]bool{"Edit": true, "EditChildren": true, "Manage": true, "ManageChildren": true, "CreateChildren": true, "Delete": true, "DeleteChildren": true}

// AgentGrants are the cub commands that give an agent's key, who, the rights
// cub mini require-approval COMPONENT --variant VARIANT --agent gives it, and
// the copies besides the base it may change at once. It changes the base, and
// each copy that waits for no approval at this moment, such as staging; it
// reads the variant and names it in its change orders; it uses the workflows.
// A copy put behind an approval later loses the key's right to change it then
// (AgentsProposeOnly).
func AgentGrants(c cubclient.Client, component, variant, who string) ([][]string, []string, error) {
	base, gated := component+"-base", component+"-"+variant
	grants := [][]string{
		{"component", "update", component, "--permission", "View:" + who},
		// The base: what it changes, and the change orders that ask for it.
		{"space", "update", base, "--permission", "View:" + who, "--permission", "ViewChildren:" + who, "--permission", "Edit:" + who, "--permission", "EditChildren:" + who},
		// The variant: read, never written. Use lets a change order name it as
		// where the change is headed, which ConfigHub v0.10 requires; it does
		// not let the agent write it, approve or promote.
		proposer(gated, who),
		// The workflow: used by its change orders, and read, so that it can
		// see whose approval counts.
		{"space", "update", "workflows", "--permission", "View:" + who, "--permission", "ViewChildren:" + who, "--permission", "UseChildren:" + who},
	}
	// Each copy that takes a change at once, such as staging: read and
	// changed, as the base is. A copy behind an approval of its own, and the
	// secrets Spaces, which belong to no Component, are not among them.
	open, err := OpenCopies(c, component)
	if err != nil {
		return nil, nil, err
	}
	var also []string
	for _, s := range open {
		if s == gated || s == base {
			continue
		}
		also = append(also, s)
		grants = append(grants, []string{"space", "update", s, "--permission", "View:" + who, "--permission", "ViewChildren:" + who, "--permission", "Edit:" + who, "--permission", "EditChildren:" + who})
	}
	grants = append(grants, fileProposalGrants(c, component, who)...)
	return grants, also, nil
}

// proposer is the grant of the rights a key keeps on a copy behind approval.
func proposer(space, who string) []string {
	cmd := []string{"space", "update", space}
	for _, a := range proposeOnly {
		cmd = append(cmd, "--permission", a+":"+who)
	}
	return cmd
}

type serviceAccount struct{ slug, userID string }

func serviceAccounts(c cubclient.Client) ([]serviceAccount, error) {
	listed, err := rows(c, "serviceaccount", "list")
	if err != nil {
		return nil, err
	}
	var out []serviceAccount
	for _, r := range listed {
		sa := object(r, "ServiceAccount")
		if sa == nil {
			sa = r
		}
		if slug, id := cubclient.String(sa, "Slug"), cubclient.String(sa, "UserID"); slug != "" && id != "" {
			out = append(out, serviceAccount{slug, id})
		}
	}
	return out, nil
}

// heldOn lists the rights a Space's own permissions give one user, sorted.
func heldOn(space map[string]any, userID string) []string {
	perms, _ := space["Permissions"].(map[string]any)
	var out []string
	for action, v := range perms {
		entry, _ := v.(map[string]any)
		ids, _ := entry["UserIDs"].(map[string]any)
		if ids[userID] == true {
			out = append(out, action)
		}
	}
	sort.Strings(out)
	return out
}

func canWrite(held []string) bool {
	for _, a := range held {
		if writes[a] {
			return true
		}
	}
	return false
}

// AgentsProposeOnly is what putting a copy behind an approval does to the keys
// of service accounts: none may write it any more. Each key's rights on it past
// reading it and naming it in a change order are taken away, whenever the key
// was made: an agent's key made while the copy waited for nothing was given
// the right to change it then. Each agent of the Component, a key that may
// change its base, that could change the copy keeps reading it and may ask for
// it, so that its upload proposes a change there. It returns a line for
// each key it changed, and one for each agent saying what it may change now,
// asked of the hub after the change, so that the person sees it.
func AgentsProposeOnly(c cubclient.Client, component, space string) ([]string, error) {
	sas, err := serviceAccounts(c)
	if err != nil {
		return nil, fmt.Errorf("%s is behind an approval, but which agents' keys may write it could not be read, so none was changed: %v", space, err)
	}
	if len(sas) == 0 {
		return nil, nil
	}
	base := component + "-base"
	sp, err := c.Object("Space", "space", "get", space)
	if err != nil {
		return nil, hubError(err)
	}
	bsp, _ := c.Object("Space", "space", "get", base)
	var lines []string
	for _, sa := range sas {
		var drop []string
		for _, a := range heldOn(sp, sa.userID) {
			if !contains(proposeOnly, a) {
				drop = append(drop, a)
			}
		}
		agent := canWrite(heldOn(bsp, sa.userID))
		if len(drop) == 0 && !agent {
			continue
		}
		if len(drop) > 0 {
			// It keeps reading the copy, and may now name it in a change
			// order, so that it asks for what it could write before.
			who := "serviceaccount:" + sa.slug
			cmd := proposer(space, who)
			for _, a := range drop {
				cmd = append(cmd, "--permission=-"+a+":"+who)
			}
			if _, err := c.Run(cmd...); err != nil {
				return lines, fmt.Errorf("the key %s may still change %s with no approval: taking its right away failed: %v", sa.slug, space, hubError(err))
			}
		}
		if canWrite(drop) {
			lines = append(lines, fmt.Sprintf("The key %s could change %s with no approval; it no longer can.", sa.slug, space))
		}
		if agent {
			lines = append(lines, AgentMayChange(c, component, sa.userID, sa.slug))
		}
	}
	return lines, nil
}

// AgentMayChange says which of a Component's Spaces an agent's key may change,
// as the hub holds its rights now, and which copies behind an approval it may
// ask for, by a change order a person approves. A copy behind an approval that it may still
// change is named so, since that is a way past the approval.
func AgentMayChange(c cubclient.Client, component, userID, agent string) string {
	variants, err := descendantSpaces(c, component)
	if err != nil {
		return fmt.Sprintf("Which of %s's copies the agent %s may change could not be read: %v", component, agent, err)
	}
	var changes, asks, past []string
	base := component + "-base"
	if sp, err := c.Object("Space", "space", "get", base); err == nil {
		variants = append([]cubclient.Object{sp}, variants...)
	}
	review := copyApprovalReader(c)
	for _, sp := range variants {
		s := cubclient.String(sp, "Slug")
		wf := ""
		if s != base {
			wf, err = review(s, sp)
			if err != nil {
				return fmt.Sprintf("Which of %s's copies the agent %s may change could not be read: %v", component, agent, err)
			}
		}
		held := heldOn(sp, userID)
		switch write := canWrite(held); {
		case write && wf != "":
			past = append(past, s)
		case write:
			changes = append(changes, s)
		case wf != "" && contains(held, "Use"):
			asks = append(asks, s)
		}
	}
	line := fmt.Sprintf("The agent %s may change %s at once", agent, orNothing(changes))
	if len(asks) > 0 {
		line += fmt.Sprintf("; %s only by a change order that a person approves", strings.Join(asks, " and "))
	}
	line += "."
	for _, s := range past {
		line += "\n" + pastLine(s, fmt.Sprintf("cub mini require-approval %s --variant %s", component, strings.TrimPrefix(s, component+"-")))
	}
	return line
}

// pastLine says that a key may write a copy that waits for an approval, and
// how to take that away.
func pastLine(space, fix string) string {
	return fmt.Sprintf("It can change %s with no approval, though %s waits for one: %s takes that away.", space, space, fix)
}

// PastLines are the lines cub mini reach adds for the Spaces a key may change:
// one for each that waits for an approval, asked with the person's sign-in,
// which reads every workflow.
func PastLines(person cubclient.Client, spaces []string) []string {
	var out []string
	for _, s := range spaces {
		if fix := PastApproval(person, s); fix != "" {
			out = append(out, pastLine(s, fix))
		}
	}
	return out
}

func orNothing(list []string) string {
	if len(list) == 0 {
		return "nothing"
	}
	return strings.Join(list, " and ")
}

// PastApproval is, for a Space that waits for an approval, the command that
// puts it behind one again, which takes away a key's right to write it; it is
// "" for a Space that waits for none, or that belongs to no Component.
func PastApproval(c cubclient.Client, space string) string {
	if wf, err := approvalWorkflow(c, space); err != nil || wf == "" {
		return ""
	}
	sp, err := c.Object("Space", "space", "get", space)
	if err != nil {
		return ""
	}
	comp, err := c.Object("Component", "component", "get", cubclient.String(sp, "ComponentID"))
	if err != nil {
		return ""
	}
	component := cubclient.String(comp, "Slug")
	return fmt.Sprintf("cub mini require-approval %s --variant %s", component, strings.TrimPrefix(space, component+"-"))
}

// keepLinksFromUpdating turns off each Link of a copy that updates it by
// itself from a provider, when the copy goes behind an approval: one made
// while it waited for nothing would otherwise write a provider's later change
// into it with no approval. It says what it turned off.
func keepLinksFromUpdating(c cubclient.Client, space string) []string {
	var lines []string
	for _, kind := range kindNames() {
		if keepFromUpdating(c, space, kind) {
			lines = append(lines, fmt.Sprintf("%s's Link to its %s provider no longer updates it by itself: a provider's change waits for an approval, as any change to %s.", space, kind, space))
		}
	}
	return lines
}
