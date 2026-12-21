package promote

import (
	"fmt"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// ReadWait reads one named order without selecting from the pending list.
// A completed order says what the hub did. The runtime may be elsewhere.
func ReadWait(c cubclient.Client, order, expectedID string) (journal.WaitUpdate, error) {
	var update journal.WaitUpdate
	base, name, ok := strings.Cut(order, "/")
	if !ok || !slug.MatchString(base) || !slug.MatchString(name) {
		return update, fmt.Errorf("name one change order as SPACE/ORDER")
	}
	co, err := c.Object("ChangeOrder", "changeorder", "get", name, "--space", base)
	if err != nil {
		return update, hubError(err)
	}
	id, state := str(co, "ChangeOrderID"), str(co, "State")
	if id == "" || expectedID != "" && id != expectedID {
		return update, fmt.Errorf("the hub did not confirm the identity of %s", order)
	}
	update.ID = id
	done := func(line string, terminal bool) (journal.WaitUpdate, error) {
		update.Line, update.Terminal = line, terminal
		return update, nil
	}
	switch state {
	case "Aborted":
		reason := strings.Join(strings.Fields(str(co, "AbortedReason")), " ")
		if reason == "" {
			return done(order+" closed; the hub records no reason", true)
		}
		return done(order+" closed: "+reason, true)
	case "Restored", "RestoreReleased":
		return done(order+" was restored in the hub", true)
	}

	h := receiptHub{c: c, users: map[string]string{}}
	spaces := []string{base}
	for _, p := range list(co, "Promotions") {
		for _, raw := range list(p, "SpaceIDs") {
			if space := text(raw); space != "" {
				spaces = append(spaces, space)
			}
		}
	}
	seen := map[string]bool{}
	var approvedBy string
	var at time.Time
	for _, space := range spaces {
		if seen[space] {
			continue
		}
		seen[space] = true
		for _, a := range h.attestations(space, nil, id) {
			stamp, err := time.Parse(time.RFC3339Nano, str(a, "CreatedAt"))
			if err == nil && str(a, "Type") == "Approval" && str(a, "Result") == "Pass" && str(a, "UserID") != "" && stamp.After(at) {
				approvedBy, at = str(a, "UserID"), stamp
			}
		}
	}
	finished := str(co, "Stage") == "Completed" || state == "Released"
	if approvedBy == "" {
		if finished {
			return done(order+" finished in the hub; approval details are unavailable", true)
		}
		return done(order+" is waiting for approval or completion", false)
	}
	if users, err := rows(c, "user", "list"); err == nil {
		for _, raw := range users {
			u := unwrapped(raw, "User")
			if str(u, "UserID") == approvedBy {
				h.users[approvedBy] = str(u, "Username")
				break
			}
		}
	}
	progress := "the order is still in progress"
	if finished {
		progress = "the order finished in the hub"
	}
	return done(fmt.Sprintf("%s approved by %s at %s; %s", order, h.who(approvedBy), when(at.Format(time.RFC3339Nano)), progress), finished)
}
