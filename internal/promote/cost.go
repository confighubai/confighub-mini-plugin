package promote

import (
	"fmt"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// What a change cost is kept in the hub beside the revision the change made,
// as a ConfigHub attestation of type ModelUse: the hub records who made it and
// when, never changes it afterwards, and lists it with the revision, so the
// cost cannot later be moved to another change. It holds figures and model
// names only. A turn that changed several values or files is one cost: each
// attestation names its turn, and whoever adds them up counts each turn once.

// CostType is the type a turn's model use is kept under in a hub.
const CostType = "ModelUse"

// claimUnit and claimRevision say which revision the cost was attached to,
// for whoever reads the attestation without its revision.
const (
	claimUnit     = "confighub.com/unit"
	claimRevision = "confighub.com/revision"
)

// UnitHeads are the head revision of each Unit in a Space.
func UnitHeads(c cubclient.Client, space string) map[string]int {
	heads := map[string]int{}
	units, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return heads
	}
	for _, r := range units {
		u := unwrapped(r, "Unit")
		heads[cubclient.String(u, "Slug")] = cubclient.Number(u, "HeadRevisionNum")
	}
	return heads
}

// Moved are the Units whose head is later than before, with their head now.
func Moved(before, after map[string]int) map[string]int {
	out := map[string]int{}
	for u, n := range after {
		if n > before[u] {
			out[u] = n
		}
	}
	return out
}

// AttachCost keeps a turn's cost in the hub beside the revision it made in
// each Unit given, by the key that wrote them. A Unit that already has this
// turn's cost, because the change was kept twice, is left as it is. It says
// what it did, for the record.
func AttachCost(c cubclient.Client, space string, revisions map[string]int, cost journal.TurnCost) (string, error) {
	if len(revisions) == 0 {
		return "", nil
	}
	have := map[string]bool{}
	if found, err := rows(c, "attestation", "list", "--space", space); err == nil {
		for _, r := range found {
			a := unwrapped(r, "Attestation")
			if cubclient.String(a, "Type") == CostType && claims(a)[journal.ClaimTurn] == cost.Key {
				have[claims(a)[claimUnit]] = true
			}
		}
	}
	var units []string
	for u := range revisions {
		units = append(units, u)
	}
	sort.Strings(units)
	var done, already []string
	for _, u := range units {
		if have[u] {
			already = append(already, u)
			continue
		}
		args := []string{"attestation", "create", "--space", space, "--where", "Slug = '" + strings.ReplaceAll(u, "'", "''") + "'",
			"--revision", fmt.Sprint(revisions[u]), "--type", CostType,
			"--note", "Model use of the agent's turn that made this change: " + cost.Line(), "--quiet"}
		cl := cost.Claims()
		cl[claimUnit], cl[claimRevision] = u, fmt.Sprint(revisions[u])
		var names []string
		for k := range cl {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			args = append(args, "--claim", k+"="+cl[k])
		}
		if _, err := c.Run(args...); err != nil {
			return strings.Join(done, ", "), fmt.Errorf("the cost of the turn was not kept with %s/%s: %s", space, u, strings.TrimSpace(err.Error()))
		}
		done = append(done, fmt.Sprintf("%s revision %d", u, revisions[u]))
	}
	note := ""
	if len(done) > 0 {
		note = "its cost kept with " + strings.Join(done, ", ")
	}
	if len(already) > 0 {
		if note != "" {
			note += "; "
		}
		note += "its cost already with " + strings.Join(already, ", ")
	}
	return note, nil
}
