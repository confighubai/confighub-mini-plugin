package promote

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// An approval given from Slack. A message in the thread where the work was
// asked for shows what waits, and its Approve button hands the person who
// may approve one command, cub mini approve ORDER --from-slack REF, to run
// under her own sign-in. The hub records the approval as hers, as it records
// any; nothing in Slack can record one for her. REF names the message and a
// digest of what it showed, so that an approval of something that changed
// since she read it is refused, and the approval keeps where it was given.

// slackRef is a message in Slack: its channel, its timestamp, and the digest
// of what it showed.
type slackRef struct{ channel, ts, digest string }

var slackRefForm = regexp.MustCompile(`^([A-Z0-9]{2,32})/([0-9]{9,12}\.[0-9]{1,8})/([0-9a-f]{12})$`)

func parseSlackRef(s string) (slackRef, error) {
	m := slackRefForm.FindStringSubmatch(s)
	if m == nil {
		return slackRef{}, fmt.Errorf("--from-slack takes the reference the message in Slack gave, CHANNEL/TIMESTAMP/DIGEST, such as C0PLAT/1731590000.000100/9f3c1a2b3c4d; %q is not one", s)
	}
	return slackRef{m[1], m[2], m[3]}, nil
}

// shownDigest is twelve hex digits of what cub mini approve keeps of what was
// read: the order, what it would change, and the revision of each copy it is
// headed for when it was read.
func shownDigest(w waitingOrder) string {
	sum := sha256.Sum256([]byte(strings.Join(readClaims(w), "\n")))
	return hex.EncodeToString(sum[:])[:12]
}

// shownText is what the order shows, as one line, as an approval keeps it.
func shownText(w waitingOrder) string {
	var read []string
	for j, sp := range w.scope {
		if lines := w.shown(j); len(lines) > 0 {
			var told []string
			for _, l := range lines {
				told = append(told, w.told(l))
			}
			read = append(read, copyName(sp)+": "+strings.Join(told, "; "))
		}
	}
	return strings.Join(read, " | ")
}

// slackNote is the approval's note: the person's own words, then where it was
// given and what the message showed.
func slackNote(why string, r slackRef, w waitingOrder) string {
	shown := shownText(w)
	if len(shown) > maxRead {
		shown = shown[:maxRead] + "…"
	}
	return fmt.Sprintf("%s. Given from Slack, after the message %s in channel %s, which showed: %s",
		strings.TrimRight(why, ". "), r.ts, r.channel, shown)
}

const (
	claimGivenFrom   = "confighub.com/given-from"
	claimShownDigest = "confighub.com/shown-digest"
)

func slackClaims(r slackRef) []string {
	return []string{claimGivenFrom + "=slack:" + r.channel + "/" + r.ts, claimShownDigest + "=" + r.digest}
}

// people names the hub's users: a person by user name, an agent's service
// account by its own name.
type people struct {
	names  map[string]string
	agents map[string]bool
}

func hubPeople(c cubclient.Client) people {
	p := people{names: map[string]string{}, agents: map[string]bool{}}
	if found, err := rows(c, "user", "list"); err == nil {
		for _, r := range found {
			u := unwrapped(r, "User")
			p.names[cubclient.String(u, "UserID")] = cubclient.String(u, "Username")
		}
	}
	if accounts, err := serviceAccounts(c); err == nil {
		for _, sa := range accounts {
			p.names[sa.userID], p.agents[sa.userID] = sa.slug, true
		}
	}
	return p
}

func (p people) name(id string) string {
	if n := p.names[id]; n != "" {
		return n
	}
	return id
}

// approverIDs is who the workflow in front of a copy takes an approval from;
// none when the copy is behind no approval.
func approverIDs(c cubclient.Client, space string) []string {
	workflow, err := approvalWorkflow(c, space)
	if err != nil || workflow == "" {
		return nil
	}
	wf, err := c.Object("ChangeWorkflow", "changeworkflow", "get", "--space", "workflows", workflow)
	if err != nil {
		return nil
	}
	var ids []string
	prereqs, _ := wf["AttestationPrerequisites"].([]any)
	for _, e := range prereqs {
		p, _ := e.(map[string]any)
		if cubclient.String(p, "Name") != "approval" {
			continue
		}
		from, _ := p["FromUserIDs"].([]any)
		for _, id := range from {
			if s, ok := id.(string); ok {
				ids = append(ids, s)
			}
		}
	}
	return ids
}

// waitingJSON is one change that waits, for a program to show a person.
type waitingJSON struct {
	Order       string   `json:"order"`
	For         []string `json:"for"`
	Reason      string   `json:"reason,omitempty"`
	MadeBy      string   `json:"made_by,omitempty"`
	MadeByAgent bool     `json:"made_by_agent"`
	Made        string   `json:"made,omitempty"`
	Shows       []string `json:"shows"`
	Approvers   []string `json:"approvers"`
	Digest      string   `json:"digest"`
	Approvable  bool     `json:"approvable"`
}

func waitingEntry(w waitingOrder, who people, approvers map[string][]string) waitingJSON {
	e := waitingJSON{Order: w.base + "/" + w.name, For: w.headedFor(), MadeBy: who.name(w.maker), MadeByAgent: who.agents[w.maker],
		Made: w.createdAt, Shows: []string{}, Approvers: []string{}, Digest: shownDigest(w)}
	if w.maker == "" {
		e.MadeBy = ""
	}
	reason, _, _ := strings.Cut(strings.TrimSpace(w.description), "\n")
	e.Reason = oneLine(reason)
	for j, sp := range w.scope {
		for _, l := range w.shown(j) {
			line := w.told(l)
			if len(w.scope) > 1 {
				line = sp + ": " + line
			}
			e.Shows = append(e.Shows, line)
		}
	}
	seen := map[string]bool{}
	for _, sp := range e.For {
		for _, id := range approvers[sp] {
			if n := who.name(id); !seen[n] {
				seen[n] = true
				e.Approvers = append(e.Approvers, n)
			}
		}
	}
	sort.Strings(e.Approvers)
	first, _ := w.notRun()
	e.Approvable = !w.standing && w.need.kind == "" && !w.refused() && !w.settled() && first == "" && (!w.invoke || w.known()) && len(e.Shows) > 0
	return e
}

// writeWaitingJSON writes what waits as JSON: the contract a program reads.
func writeWaitingJSON(out io.Writer, c cubclient.Client, waiting []waitingOrder) error {
	who := hubPeople(c)
	approvers := map[string][]string{}
	entries := []waitingJSON{}
	for _, w := range waiting {
		w.mask()
		for _, sp := range w.headedFor() {
			if _, ok := approvers[sp]; !ok {
				approvers[sp] = approverIDs(c, sp)
			}
		}
		entries = append(entries, waitingEntry(w, who, approvers))
	}
	b, err := json.MarshalIndent(map[string]any{"contract": "confighub.waiting/v1", "waiting": entries}, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, string(b))
	return err
}

// mayApproveFromSlack says whether the person signed in is one the
// workflow of each copy w is headed for names, and if not, who is.
func mayApproveFromSlack(c cubclient.Client, w waitingOrder) (ok bool, may []string, copy string, me string, err error) {
	who := hubPeople(c)
	for _, sp := range w.headedFor() {
		workflow, err := approvalWorkflow(c, sp)
		if err != nil || workflow == "" {
			continue
		}
		yes, err := mayApprove(c, workflow)
		if err != nil {
			return false, nil, "", "", err
		}
		if !yes {
			for _, id := range approverIDs(c, sp) {
				may = append(may, who.name(id))
			}
			return false, may, copyName(sp), whoAmI(c, who), nil
		}
	}
	return true, nil, "", "", nil
}

// whoAmI is the name of the one cub is signed in as.
func whoAmI(c cubclient.Client, who people) string {
	me, err := c.Run("context", "get", "-o", "json")
	if err != nil {
		return c.Context
	}
	var ctx struct {
		Coordinate struct {
			User string `json:"user"`
		} `json:"coordinate"`
	}
	if json.Unmarshal(me, &ctx) != nil || ctx.Coordinate.User == "" {
		return c.Context
	}
	for id, n := range who.names {
		if n == ctx.Coordinate.User || strings.TrimSuffix(ctx.Coordinate.User, "@serviceaccount.confighub.dev") == id {
			return who.name(id)
		}
	}
	return ctx.Coordinate.User
}

// checkFromSlack refuses an approval from Slack, before anything is recorded,
// when the message showed something other than what waits now, or when the
// person signed in is not one the copy's workflow names.
func checkFromSlack(c cubclient.Client, w waitingOrder, r slackRef) error {
	if err := fromSlackRefusal(w, r, true, nil, "", ""); err != nil {
		return err
	}
	ok, may, copy, me, err := mayApproveFromSlack(c, w)
	if err != nil {
		return err
	}
	return fromSlackRefusal(w, r, ok, may, copy, me)
}

// fromSlackRefusal is why an approval from Slack is refused, or nil: an order
// it cannot be given for, a message that showed something else, or a person
// the workflow does not name, with who may.
func fromSlackRefusal(w waitingOrder, r slackRef, mayApprove bool, may []string, copy, me string) error {
	if w.standing || w.need.kind != "" || w.fileOrder != nil {
		return fmt.Errorf("not approved: an approval from Slack is of a change order that changes values, and %s/%s is not one; approve it in your terminal: %s mini approve %s/%s", w.base, w.name, personCub(), w.base, w.name)
	}
	if now := shownDigest(w); now != r.digest {
		return fmt.Errorf("not approved: what waits in %s/%s changed since the message in Slack (%s in channel %s) showed it, so that message approves nothing. What waits now is shown by: %s mini waiting. The Slack add-on posts a new message for it. Nothing was approved or promoted", w.base, w.name, r.ts, r.channel, personCub())
	}
	if !mayApprove {
		who := "only the people its workflow names"
		if len(may) > 0 {
			who = "only " + strings.Join(may, " or ")
		}
		return fmt.Errorf("not approved: %s may approve a change to %s, and you, signed in as %s, are not one of them. Nothing was approved or promoted", who, copy, me)
	}
	return nil
}
