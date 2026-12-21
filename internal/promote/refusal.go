package promote

import (
	"fmt"
	"strings"
)

// FormatApprovalRefusal formats an actionable refusal message ("a refusal that
// says how to ask", plan.md §13) when an agent or non-approver attempts to
// approve or directly mutate a gated production copy. It tells the caller why
// the action was refused and gives the exact command to hand to the owner.
func FormatApprovalRefusal(actor, app, variant, orderID string) string {
	who := strings.TrimSpace(actor)
	if who == "" {
		who = "this key"
	}
	target := strings.TrimSpace(app)
	if v := strings.TrimSpace(variant); v != "" {
		if target != "" {
			target = target + "-" + v
		} else {
			target = v
		}
	}
	if target == "" {
		target = "production"
	}
	order := strings.TrimSpace(orderID)
	cub := personCub()
	if order != "" {
		return fmt.Sprintf(
			"ConfigHub did not take your approval: only a named approver for %s can approve this change, and %s is not one. Nothing was changed. Ask the owner to review and run in their own terminal: %s mini approve %s --note \"<reason>\"",
			target, who, cub, order,
		)
	}
	return fmt.Sprintf(
		"ConfigHub did not take your approval: only a named approver for %s can approve this change, and %s is not one. Nothing was changed. Ask the owner to inspect pending orders with `%s mini waiting` and approve in their own terminal.",
		target, who, cub,
	)
}
