package hub

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

// sendCost keeps the cost of a session's latest turn beside the revisions the
// agent's own cub commands made in a hub during it: the hub of the cub
// configuration and context its commands used. The hook starts it in the
// background at the end of a turn that changed a hub, and it writes what it
// did to the record. A turn that made no revision there sends nothing.
//
// ConfigHub lets a key record an attestation only where it may approve, and
// an agent's key never may. Its revisions are then noted in the record, and a
// person's key keeps the cost with them the next time it copies the record
// to the hub (cub mini to-hub).
func sendCost(project, session string) {
	cost, until, ok := journal.SentCost(project, session)
	if !ok {
		return
	}
	note := func(s string) {
		if err := journal.NoteCostSent(project, session, cost.Key, s); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	cub, err := exec.LookPath("cub")
	if err != nil {
		note("not kept: no cub here")
		return
	}
	config := os.Getenv("CUB_CONFIG")
	if config == "" {
		home, _ := os.UserHomeDir()
		config = filepath.Join(home, ".confighub")
	}
	// The context the agent's own cub commands used: the one named, or the
	// configuration's current one.
	context := os.Getenv("CUB_CONTEXT")
	if context == "" {
		name, _, err := hubForRecord(cub, config, "")
		if err != nil {
			note("not kept: no hub in this cub configuration")
			return
		}
		context = name
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	revs, err := turnRevisions(c, cost, until)
	if err != nil {
		note("not kept: " + err.Error())
		return
	}
	said, pending := attachToRevisions(c, cost, revs)
	if len(pending) > 0 {
		if err := journal.NoteCostPending(project, session, "this key may not record attestations here; a person's key keeps the cost with the next cub mini to-hub", pending); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	if said == "" && len(pending) == 0 {
		said = "nothing to keep it with: the turn made no revision in this hub"
	}
	if said != "" {
		note(said)
	}
}

// turnRevisions are the revisions this key made in the hub during a turn: the
// latest of each Unit, across every Space it can read.
func turnRevisions(c cubclient.Client, cost journal.TurnCost, until time.Time) ([]journal.HubRevision, error) {
	out, err := c.Run("api", "get", "/api/me")
	if err != nil {
		return nil, fmt.Errorf("the hub did not say whose key this is: %s", firstLine(err))
	}
	var me struct{ UserID string }
	if json.Unmarshal(out, &me) != nil || me.UserID == "" {
		return nil, fmt.Errorf("the hub did not say whose key this is")
	}
	where := fmt.Sprintf("UserID = '%s' AND CreatedAt >= '%s' AND CreatedAt <= '%s'", me.UserID,
		cost.Start.UTC().Format(time.RFC3339Nano), until.UTC().Format(time.RFC3339Nano))
	out, err = c.Run("revision", "list", "--where", where, "-o", "json")
	if err != nil {
		return nil, fmt.Errorf("the hub's revisions could not be read: %s", firstLine(err))
	}
	var rows []map[string]any
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, err
	}
	latest := map[string]journal.HubRevision{}
	for _, r := range rows {
		rev, _ := r["Revision"].(map[string]any)
		if rev == nil {
			rev = r
		}
		h := journal.HubRevision{Space: cubclient.String(rev, "SpaceSlug"), Unit: cubclient.String(rev, "UnitSlug"),
			Revision: cubclient.Number(rev, "RevisionNum"), UserID: cubclient.String(rev, "UserID"), Turn: cost.Key, At: cost.Start}
		if h.Space == "" || h.Unit == "" || h.UserID != me.UserID {
			continue
		}
		if k := h.Space + "/" + h.Unit; h.Revision > latest[k].Revision {
			latest[k] = h
		}
	}
	var revs []journal.HubRevision
	for _, h := range latest {
		revs = append(revs, h)
	}
	sort.Slice(revs, func(i, j int) bool { return revs[i].Space+"/"+revs[i].Unit < revs[j].Space+"/"+revs[j].Unit })
	return revs, nil
}

// attachToRevisions keeps a turn's cost with each revision, a Space at a
// time. It returns what it did, and the revisions this key may not keep it
// with.
func attachToRevisions(c cubclient.Client, cost journal.TurnCost, revs []journal.HubRevision) (string, []journal.HubRevision) {
	bySpace := map[string]map[string]int{}
	var spaces []string
	for _, r := range revs {
		if bySpace[r.Space] == nil {
			bySpace[r.Space] = map[string]int{}
			spaces = append(spaces, r.Space)
		}
		bySpace[r.Space][r.Unit] = r.Revision
	}
	var said []string
	var pending []journal.HubRevision
	for _, s := range spaces {
		note, err := promote.AttachCost(c, s, bySpace[s], cost)
		switch {
		case err != nil && strings.Contains(err.Error(), "403"):
			for _, r := range revs {
				if r.Space == s {
					pending = append(pending, r)
				}
			}
		case err != nil:
			said = append(said, s+": "+err.Error())
		case note != "":
			said = append(said, s+": "+note)
		}
	}
	return strings.Join(said, "; "), pending
}

// carryPendingCosts keeps, with a person's key, the cost of each turn whose
// agent's key made revisions in this hub and could not keep it there itself.
// A revision is taken as the turn's only while the hub still says the same
// key made it.
func carryPendingCosts(c cubclient.Client, project string, dry bool) {
	// An agent given a key of its own by cub mini require-approval --agent
	// works with a cub configuration of its own beside the person's, and
	// keeps its record there.
	var agents []string
	if c.Config != "" {
		agents, _ = filepath.Glob(filepath.Clean(c.Config) + "-agent-*")
	}
	for _, p := range journal.PendingCosts(project, agents...) {
		if dry {
			fmt.Printf("A turn of session %s, made in the hub with an agent's key:\n  would keep its model use with %s: %s\n", journalShort(p.Session), revisionsLine(p.Revisions), p.Cost.Line())
			continue
		}
		var still []journal.HubRevision
		var gone []string
		for _, r := range p.Revisions {
			out, err := c.Run("revision", "list", "--space", r.Space, r.Unit, "--where", fmt.Sprintf("RevisionNum = %d", r.Revision), "-o", "json")
			var rows []map[string]any
			if err == nil {
				_ = json.Unmarshal(out, &rows)
			}
			made := ""
			if len(rows) == 1 {
				rev, _ := rows[0]["Revision"].(map[string]any)
				made = cubclient.String(rev, "UserID")
			}
			if made != r.UserID {
				gone = append(gone, fmt.Sprintf("%s/%s revision %d", r.Space, r.Unit, r.Revision))
				continue
			}
			still = append(still, r)
		}
		fmt.Printf("A turn of session %s, made in the hub with an agent's key:\n", journalShort(p.Session))
		if len(gone) > 0 {
			fmt.Printf("  its model use is not kept with %s: the hub no longer has it as that key's\n", strings.Join(gone, ", "))
		}
		said, left := attachToRevisions(c, p.Cost, still)
		if len(left) > 0 {
			fmt.Printf("  its model use is not kept with %s: this key may not record attestations there either\n", revisionsLine(left))
			continue
		}
		if said != "" {
			fmt.Printf("  model use: %s\n", said)
		}
		// Done with every revision there was, gone ones included, so it is
		// not tried again.
		if err := p.Carried(said); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
}

func revisionsLine(revs []journal.HubRevision) string {
	var l []string
	for _, r := range revs {
		l = append(l, fmt.Sprintf("%s/%s revision %d", r.Space, r.Unit, r.Revision))
	}
	if len(l) == 0 {
		return "no revision"
	}
	return strings.Join(l, ", ")
}

func journalShort(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
