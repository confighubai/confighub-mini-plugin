package promote

import (
	"fmt"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// What a person read before approving travels with the approval, as claims on
// the attestation cub variant approve records: the change order, what cub mini
// waiting showed it would change, and the revision of each Space it is headed
// for at that moment. A change order's own revisions are fixed when it is made,
// so what was read stops being true only if a Space it is headed for changes
// before the promotion; cub mini promote then refuses, and says to read it again.
const (
	claimOrder   = "confighub.com/change-order"
	claimRead    = "confighub.com/read"
	claimAgainst = "confighub.com/read-against"
	// maxRead keeps a claim a reader can take in; what was read in full is in
	// the change order itself.
	maxRead = 900
)

// heads names the head revision of each Unit in space, as "space:unit@rev,...".
func heads(c cubclient.Client, space string) string {
	units, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return ""
	}
	var parts []string
	for _, r := range units {
		u := object(r, "Unit")
		parts = append(parts, fmt.Sprintf("%s@%d", cubclient.String(u, "Slug"), cubclient.Number(u, "HeadRevisionNum")))
	}
	sort.Strings(parts)
	return space + ":" + strings.Join(parts, ",")
}

// readClaims are the claims of what w showed, for its approval.
func readClaims(w waitingOrder) []string {
	var read []string
	for j, sp := range w.scope {
		if lines := w.shown(j); len(lines) > 0 {
			read = append(read, sp+": "+strings.Join(lines, "; "))
		}
	}
	text := strings.Join(read, " | ")
	if len(text) > maxRead {
		text = text[:maxRead] + "…"
	}
	claims := []string{claimOrder + "=" + w.base + "/" + w.name}
	if text != "" {
		claims = append(claims, claimRead+"="+text)
	}
	if against := strings.Join(w.heads, ";"); against != "" {
		claims = append(claims, claimAgainst+"="+against)
	}
	return append(claims, requestClaims(w)...)
}

// approveLine is the command that approves w, keeping what was read with it.
func approveLine(w waitingOrder, note string) string {
	line := fmt.Sprintf("cub variant approve %s --change-order %s/%s --note %s", w.base, w.base, w.name, note)
	for _, cl := range readClaims(w) {
		line += " --claim " + shellQuote(cl)
	}
	return line
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// readAgain says why base/order should be read again before it is promoted: the
// newest approval of it that says what was read was read against Spaces that
// have changed since. It says nothing when no approval says what was read.
func readAgain(c cubclient.Client, base, order string) string {
	return readAgainIn(c, base, base, order)
}

// readAgainIn is readAgain for an approval of base/order recorded in space:
// the copy an earlier stage of the order ran in, when that is where the hub
// reads it.
func readAgainIn(c cubclient.Client, space, base, order string) string {
	found, err := rows(c, "attestation", "list", "--space", space)
	if err != nil {
		return ""
	}
	return changedSince(readAgainst(found, base, order), func(space string) string { return heads(c, space) })
}

// readAgainst is what the newest approval of base/order among attestations says
// it was read against, or nothing. The hub lists each under Attestation; a bare
// row is read the same way.
func readAgainst(attestations []map[string]any, base, order string) string {
	newest, against := "", ""
	for _, r := range attestations {
		a := object(r, "Attestation")
		if a == nil {
			a = r
		}
		claims, _ := a["Claims"].(map[string]any)
		if cubclient.String(a, "Type") != "Approval" || claims == nil || claims[claimOrder] != base+"/"+order {
			continue
		}
		at, _ := claims[claimAgainst].(string)
		if created := cubclient.String(a, "CreatedAt"); at != "" && created > newest {
			newest, against = created, at
		}
	}
	return against
}

// changedSince names the Spaces in against, as readClaims writes it, whose
// revisions now differ, and what to do; nothing when none does.
func changedSince(against string, now func(space string) string) string {
	if against == "" {
		return ""
	}
	var changed []string
	for _, was := range strings.Split(against, ";") {
		space, _, ok := strings.Cut(was, ":")
		if ok && now(space) != was {
			changed = append(changed, space)
		}
	}
	if len(changed) == 0 {
		return ""
	}
	return fmt.Sprintf("%s changed after this was read and approved, so what it would change is not what was read. Nothing was promoted. Read it again with cub mini waiting, and approve what it would change now.", strings.Join(changed, " and "))
}
