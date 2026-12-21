package promote

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// What the hub can say about what agents' changes cost, read from the
// ModelUse attestations kept beside their revisions: for one revision, for an
// app by agent key and by week, and for one agent key by what became of what
// it proposed. Each turn is counted once, however many revisions it paid for.
// Tokens are the unit; money only from a file of prices the person keeps.

// A Cost is one turn's cost as the hub holds it beside one revision.
type Cost struct {
	Turn     string           `json:"turn"`
	Session  string           `json:"session"`
	Start    time.Time        `json:"start"`
	Week     string           `json:"week"`
	App      string           `json:"app,omitempty"`
	Space    string           `json:"space"`
	Unit     string           `json:"unit"`
	Revision int              `json:"revision"`
	MadeBy   string           `json:"madeBy"` // the key the revision was made with
	KeptBy   string           `json:"keptBy"` // the key that kept the cost
	State    string           `json:"state"`  // approved, refused, waiting, or made directly
	Order    string           `json:"changeOrder,omitempty"`
	Usage    journal.TurnCost `json:"-"`
	// Problem says why the cost is not counted for this revision.
	Problem string `json:"notCounted,omitempty"`
	// Same is true when another revision carries the same turn, and that one
	// is counted instead.
	Same       bool   `json:"sameTurnCountedElsewhere,omitempty"`
	attestedAt string `json:"-"`
}

// The states of what a change became. A turn is in the first that any of its
// revisions is in.
const (
	stateRefused  = "refused"
	stateWaiting  = "still waiting"
	stateApproved = "approved"
	stateDirect   = "made directly, no approval asked"
)

var stateOrder = []string{stateRefused, stateWaiting, stateApproved, stateDirect}

type costHub struct {
	c        cubclient.Client
	users    map[string]string
	orders   map[string]map[string]any
	spaceApp map[string]string
	// orderState is what the approvals say of each change order.
	orderState map[string]string
}

func readCostHub(c cubclient.Client) (*costHub, []map[string]any, error) {
	h := &costHub{c: c, users: map[string]string{}, orders: map[string]map[string]any{}, spaceApp: map[string]string{}}
	if found, err := rows(c, "user", "list"); err == nil {
		for _, r := range found {
			u := unwrapped(r, "User")
			h.users[cubclient.String(u, "UserID")] = cubclient.String(u, "Username")
		}
	}
	if accounts, err := serviceAccounts(c); err == nil {
		for _, sa := range accounts {
			h.users[sa.userID] = sa.slug
		}
	}
	if found, err := rows(c, "changeorder", "list"); err == nil {
		for _, r := range found {
			co := unwrapped(r, "ChangeOrder")
			h.orders[cubclient.String(co, "ChangeOrderID")] = co
		}
	}
	apps := map[string]string{}
	if found, err := rows(c, "component", "list"); err == nil {
		for _, r := range found {
			co := unwrapped(r, "Component")
			apps[cubclient.String(co, "ComponentID")] = cubclient.String(co, "Slug")
		}
	}
	spaces, err := rows(c, "space", "list")
	if err != nil {
		return nil, nil, err
	}
	var out []map[string]any
	for _, r := range spaces {
		sp := unwrapped(r, "Space")
		h.spaceApp[cubclient.String(sp, "Slug")] = apps[cubclient.String(sp, "ComponentID")]
		out = append(out, sp)
	}
	return h, out, nil
}

func (h *costHub) who(id string) string {
	if id == "" {
		return "(not known)"
	}
	if name := h.users[id]; name != "" {
		return name
	}
	return "user " + id
}

// spaceCosts reads the costs kept in one Space, each with the revision it is
// kept beside and what became of that revision.
func (h *costHub) spaceCosts(space string) ([]Cost, error) {
	atts, err := rows(h.c, "attestation", "list", "--space", space)
	if err != nil {
		return nil, err
	}
	byID := map[string]map[string]any{}
	revoked := map[string]bool{}
	var costIDs []string
	for _, r := range atts {
		a := unwrapped(r, "Attestation")
		id := cubclient.String(a, "AttestationID")
		byID[id] = a
		if rv := cubclient.String(a, "RevokedAttestationID"); rv != "" {
			revoked[rv] = true
		}
		// A withdrawal names the cost it withdraws and is not one itself.
		if cubclient.String(a, "Type") == CostType && cubclient.String(a, "RevokedAttestationID") == "" {
			costIDs = append(costIDs, id)
		}
	}
	if len(costIDs) == 0 {
		return nil, nil
	}
	// Every revision of every Unit: listed without a Unit, a Space gives
	// only the latest of each.
	units, err := rows(h.c, "unit", "list", "--space", space)
	if err != nil {
		return nil, err
	}
	var revs []map[string]any
	for _, u := range units {
		found, err := rows(h.c, "revision", "list", "--space", space, cubclient.String(unwrapped(u, "Unit"), "Slug"))
		if err != nil {
			return nil, err
		}
		revs = append(revs, found...)
	}
	type revInfo struct {
		rev   map[string]any
		order []string
	}
	covering := map[string]revInfo{} // an attestation's ID, to the revision it covers
	approvals := map[string][]map[string]any{}
	var all []map[string]any
	for _, r := range revs {
		rev := unwrapped(r, "Revision")
		all = append(all, rev)
		for _, id := range keys(rev["Attestations"]) {
			covering[id] = revInfo{rev: rev, order: keys(rev["ChangeOrders"])}
			if a := byID[id]; a != nil && cubclient.String(a, "Type") == "Approval" && !revoked[id] {
				approvals[cubclient.String(rev, "UnitID")] = append(approvals[cubclient.String(rev, "UnitID")], map[string]any{"num": cubclient.Number(rev, "RevisionNum"), "a": a})
			}
		}
	}
	var out []Cost
	for _, id := range costIDs {
		a := byID[id]
		cost, why := journal.CostFromClaims(claims(a))
		c := Cost{Turn: cost.Key, Session: cost.Session, Start: cost.Start, Week: week(cost.Start), App: h.spaceApp[space], Space: space,
			KeptBy: h.who(cubclient.String(a, "UserID")), Usage: cost, attestedAt: cubclient.String(a, "CreatedAt")}
		ri, covered := covering[id]
		if covered {
			c.Unit, c.Revision = cubclient.String(ri.rev, "UnitSlug"), cubclient.Number(ri.rev, "RevisionNum")
			c.MadeBy = h.who(cubclient.String(ri.rev, "UserID"))
		} else {
			c.Unit = claims(a)[claimUnit]
			fmt.Sscan(claims(a)[claimRevision], &c.Revision)
		}
		switch {
		case why != "":
			c.Problem = "its figures cannot be true: " + why
		case revoked[id]:
			c.Problem = "it was withdrawn"
		case !covered:
			// The revision was removed with its Unit; the turn was paid for all
			// the same, and is counted, with whose key is no longer known.
			c.MadeBy, c.State = "(revision removed)", stateDirect
		}
		if c.Problem != "" || !covered {
			out = append(out, c)
			continue
		}
		rev := ri.rev
		if c.Problem = wrongRevision(rev, cost, c.attestedAt); c.Problem != "" {
			out = append(out, c)
			continue
		}
		// A revision in the base is carried by every change order made
		// until one is released, so it can be in several: it was approved if
		// any approved it, still waits if any is open, and was refused only
		// if every one was.
		c.State = stateDirect
		best := -1
		for _, o := range ri.order {
			co := h.orders[o]
			st := stateWaiting
			switch {
			case h.orderState[o] == stateApproved, strings.EqualFold(cubclient.String(co, "State"), "Released"):
				st = stateApproved
			case strings.TrimSpace(cubclient.String(co, "AbortedReason")) != "", h.orderState[o] == stateRefused:
				st = stateRefused
			}
			if r := map[string]int{stateRefused: 1, stateWaiting: 2, stateApproved: 3}[st]; r > best {
				best, c.State, c.Order = r, st, o
				if co != nil {
					c.Order = cubclient.String(co, "SpaceSlug") + "/" + cubclient.String(co, "Slug")
				}
			}
		}
		if c.State == stateDirect {
			// An approval of this revision, or a later one of its Unit, approves it.
			for _, ap := range approvals[cubclient.String(rev, "UnitID")] {
				if ap["num"].(int) >= c.Revision {
					if cubclient.String(ap["a"].(map[string]any), "Result") == "Fail" {
						c.State = stateRefused
					} else {
						c.State = stateApproved
					}
				}
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// orderStates are what the approvals recorded for each change order say,
// wherever they were recorded: refused when one refused it, approved when one
// approved it. They are read once, from every Space.
func (h *costHub) orderStates(spaces []map[string]any) {
	h.orderState = map[string]string{}
	for _, sp := range spaces {
		atts, err := rows(h.c, "attestation", "list", "--space", cubclient.String(sp, "Slug"))
		if err != nil {
			continue
		}
		revoked := map[string]bool{}
		for _, r := range atts {
			if rv := cubclient.String(unwrapped(r, "Attestation"), "RevokedAttestationID"); rv != "" {
				revoked[rv] = true
			}
		}
		for _, r := range atts {
			a := unwrapped(r, "Attestation")
			o := cubclient.String(a, "ChangeOrderID")
			if cubclient.String(a, "Type") != "Approval" || o == "" || revoked[cubclient.String(a, "AttestationID")] {
				continue
			}
			if cubclient.String(a, "Result") == "Fail" {
				h.orderState[o] = stateRefused
			} else if h.orderState[o] == "" {
				h.orderState[o] = stateApproved
			}
		}
	}
}

// wrongRevision says why a cost cannot belong to the revision it is kept
// with: one made before the turn started, or after the cost was kept, or
// one a different session made, or a copy being made, which no turn does.
func wrongRevision(rev map[string]any, cost journal.TurnCost, attestedAt string) string {
	made, _ := time.Parse(time.RFC3339Nano, cubclient.String(rev, "CreatedAt"))
	kept, _ := time.Parse(time.RFC3339Nano, attestedAt)
	desc := cubclient.String(rev, "Description")
	switch {
	case cubclient.String(rev, "Source") == "CloneUnit":
		return "it is kept with a revision that made a copy, which no agent's turn does"
	case !made.IsZero() && made.Before(cost.Start.Add(-time.Second)):
		return fmt.Sprintf("it is kept with revision %d, made before the turn started", cubclient.Number(rev, "RevisionNum"))
	case !made.IsZero() && !kept.IsZero() && made.After(kept.Add(time.Second)):
		return fmt.Sprintf("it is kept with revision %d, made after the cost was kept", cubclient.Number(rev, "RevisionNum"))
	case strings.Contains(desc, "(agent session ") && cost.Session != "" && !strings.Contains(desc, "(agent session "+shortID(cost.Session)):
		return fmt.Sprintf("it is kept with revision %d, which another session made", cubclient.Number(rev, "RevisionNum"))
	}
	return ""
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// week names the week a turn started in by its Monday.
func week(t time.Time) string {
	t = t.UTC()
	d := (int(t.Weekday()) + 6) % 7
	return t.AddDate(0, 0, -d).Format("2006-01-02")
}

// counted are the costs counted, each turn once: the first kept, of those
// that can be counted. Every other is marked with why.
func counted(costs []Cost) []Cost {
	sort.SliceStable(costs, func(i, j int) bool { return costs[i].attestedAt < costs[j].attestedAt })
	seen := map[string]int{}
	var out []Cost
	for i := range costs {
		if costs[i].Problem != "" {
			continue
		}
		if j, ok := seen[costs[i].Turn]; ok {
			costs[i].Same = true
			// The turn is in the first state any of its revisions is in.
			if rank(costs[i].State) < rank(out[j].State) {
				out[j].State = costs[i].State
			}
			continue
		}
		seen[costs[i].Turn] = len(out)
		out = append(out, costs[i])
	}
	return out
}

func rank(state string) int {
	for i, s := range stateOrder {
		if s == state {
			return i
		}
	}
	return len(stateOrder)
}

// A costRow is one line of a table: turns, calls and tokens.
type costRow struct {
	Name      string  `json:"name"`
	Turns     int     `json:"turns"`
	Calls     int     `json:"calls"`
	TokensIn  int64   `json:"tokensIn"`
	CacheRead int64   `json:"tokensInFromCache"`
	TokensOut int64   `json:"tokensOut"`
	Dollars   float64 `json:"aboutDollars,omitempty"`
	Unpriced  int     `json:"turnsNotPriced,omitempty"`
}

func (r *costRow) add(c Cost, p prices) {
	r.Turns++
	r.Calls += c.Usage.AllCalls()
	r.TokensIn += c.Usage.TokensIn()
	r.CacheRead += c.Usage.CacheRead
	r.TokensOut += c.Usage.TokensOut()
	if p != nil {
		if d, ok := p.Of(c.Usage); ok {
			r.Dollars += d
		} else {
			r.Unpriced++
		}
	}
}

func (r costRow) tokens() int64 { return r.TokensIn + r.TokensOut }

// rowsBy adds up the costs by a name, largest first.
func rowsBy(costs []Cost, name func(Cost) string, p prices) []costRow {
	by := map[string]*costRow{}
	var out []*costRow
	for _, c := range costs {
		n := name(c)
		if by[n] == nil {
			by[n] = &costRow{Name: n}
			out = append(out, by[n])
		}
		by[n].add(c, p)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].tokens() > out[j].tokens() })
	var rows []costRow
	for _, r := range out {
		rows = append(rows, *r)
	}
	return rows
}

func total(costs []Cost, p prices) costRow {
	t := costRow{Name: "In all"}
	for _, c := range costs {
		t.add(c, p)
	}
	return t
}

// writeTable writes rows as a table a terminal shows.
func writeTable(w io.Writer, first string, rows []costRow, all costRow, p prices) {
	head := []string{first, "Turns", "Calls", "Tokens in", "From cache", "Tokens out"}
	if p != nil {
		head = append(head, "About $")
	}
	cells := [][]string{head}
	line := func(r costRow) []string {
		l := []string{r.Name, fmt.Sprint(r.Turns), journal.Thousands(int64(r.Calls)), journal.Thousands(r.TokensIn), journal.Thousands(r.CacheRead), journal.Thousands(r.TokensOut)}
		if p != nil {
			d := fmt.Sprintf("%.2f", r.Dollars)
			if r.Unpriced > 0 {
				d += fmt.Sprintf(" (%d not priced)", r.Unpriced)
			}
			l = append(l, d)
		}
		return l
	}
	for _, r := range rows {
		cells = append(cells, line(r))
	}
	cells = append(cells, line(all))
	widths := make([]int, len(head))
	for _, row := range cells {
		for i, c := range row {
			widths[i] = max(widths[i], len([]rune(c)))
		}
	}
	for n, row := range cells {
		var b strings.Builder
		for i, c := range row {
			pad := strings.Repeat(" ", widths[i]-len([]rune(c)))
			if i == 0 {
				b.WriteString("  " + c + pad)
			} else {
				b.WriteString("  " + pad + c)
			}
		}
		if n == len(cells)-1 {
			fmt.Fprintln(w, "  "+strings.Repeat("-", len(strings.TrimRight(b.String(), " "))-2))
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
}

// notCounted writes the costs the hub holds and that are not counted, each
// with why.
func notCounted(w io.Writer, costs []Cost) {
	var lines []string
	for _, c := range costs {
		switch {
		case c.Problem != "":
			lines = append(lines, fmt.Sprintf("  %s/%s revision %d, kept by %s: %s", c.Space, c.Unit, c.Revision, c.KeptBy, c.Problem))
		case c.Same:
			lines = append(lines, fmt.Sprintf("  %s/%s revision %d: the same turn as a revision counted above, so counted once", c.Space, c.Unit, c.Revision))
		}
	}
	if len(lines) > 0 {
		fmt.Fprintln(w, "\nKept in the hub and not counted again:")
		for _, l := range lines {
			fmt.Fprintln(w, l)
		}
	}
}

// AppCost is cub mini receipts APP --cost: what the app's changes cost, by
// agent key and by week, largest first.
func appCost(w io.Writer, h *costHub, spaces []map[string]any, app string, p prices, pricesFile string, asJSON bool) error {
	var all []Cost
	found := false
	for _, sp := range spaces {
		slug := cubclient.String(sp, "Slug")
		if h.spaceApp[slug] != app {
			continue
		}
		found = true
		cs, err := h.spaceCosts(slug)
		if err != nil {
			return err
		}
		all = append(all, cs...)
	}
	if !found {
		return fmt.Errorf("the hub has no app %s: an app is a Component, as cub component list shows", app)
	}
	use := counted(all)
	byKey := rowsBy(use, func(c Cost) string { return c.MadeBy }, p)
	byWeek := rowsBy(use, func(c Cost) string { return "week of " + c.Week }, p)
	sort.SliceStable(byWeek, func(i, j int) bool { return byWeek[i].tokens() > byWeek[j].tokens() })
	if asJSON {
		return writeJSON(w, map[string]any{"app": app, "unit": "tokens", "byAgentKey": byKey, "byWeek": byWeek, "total": total(use, p), "costs": all, "prices": pricesFile})
	}
	if len(all) == 0 {
		fmt.Fprintf(w, "No cost is kept with %s's changes in this hub. A change brings its turn's model use when it comes from an agent's record (cub mini to-hub) or is kept as the agent works.\n", app)
		return nil
	}
	fmt.Fprintf(w, "What %s's changes cost, in tokens, each turn once, largest first\n\n", app)
	writeTable(w, "By the key that made them", byKey, total(use, p), p)
	fmt.Fprintln(w)
	writeTable(w, "By week", byWeek, total(use, p), p)
	notCounted(w, all)
	priceNote(w, p, pricesFile)
	return nil
}

// agentCost is cub mini receipts --cost --agent KEY: what one key's changes
// cost, by what became of them.
func agentCost(w io.Writer, h *costHub, spaces []map[string]any, key string, p prices, pricesFile string, asJSON bool) error {
	var all []Cost
	for _, sp := range spaces {
		cs, err := h.spaceCosts(cubclient.String(sp, "Slug"))
		if err != nil {
			return err
		}
		for _, c := range cs {
			if c.MadeBy == key {
				all = append(all, c)
			}
		}
	}
	use := counted(all)
	byState := rowsBy(use, func(c Cost) string { return c.State }, p)
	sort.SliceStable(byState, func(i, j int) bool { return byState[i].tokens() > byState[j].tokens() })
	byApp := rowsBy(use, func(c Cost) string { return orNone(c.App) }, p)
	t := total(use, p)
	var nowhere costRow
	for _, r := range byState {
		if r.Name == stateRefused || r.Name == stateWaiting {
			nowhere.Turns += r.Turns
			nowhere.TokensIn += r.TokensIn
			nowhere.TokensOut += r.TokensOut
		}
	}
	if asJSON {
		return writeJSON(w, map[string]any{"agentKey": key, "unit": "tokens", "byOutcome": byState, "byApp": byApp, "total": t,
			"refusedOrWaitingTokens": nowhere.tokens(), "costs": all, "prices": pricesFile})
	}
	if len(all) == 0 {
		fmt.Fprintf(w, "No cost is kept in this hub with a change made with the key %s.\n", key)
		return nil
	}
	fmt.Fprintf(w, "What the changes made with the key %s cost, in tokens, each turn once, by what became of them\n\n", key)
	writeTable(w, "What became of them", byState, t, p)
	if t.tokens() > 0 {
		fmt.Fprintf(w, "\nRefused or still waiting: %s of %s tokens (%d%%), in %d of %d turns.\n", journal.Thousands(nowhere.tokens()), journal.Thousands(t.tokens()),
			int(100*nowhere.tokens()/t.tokens()), nowhere.Turns, t.Turns)
	}
	notCounted(w, all)
	priceNote(w, p, pricesFile)
	return nil
}

// revisionCost is the line receipts gives one revision: what the turn that
// made it cost, and what else it paid for.
func (h *costHub) revisionCost(space string, rev map[string]any) []string {
	cs, err := h.spaceCosts(space)
	if err != nil {
		return []string{"not read: " + err.Error()}
	}
	var lines []string
	for _, c := range cs {
		if c.Unit != cubclient.String(rev, "UnitSlug") || c.Revision != cubclient.Number(rev, "RevisionNum") {
			continue
		}
		if c.Problem != "" {
			lines = append(lines, "kept with it by "+c.KeptBy+", and not counted: "+c.Problem)
			continue
		}
		l := c.Usage.Line()
		if c.Usage.Seconds > 0 {
			l += fmt.Sprintf("; %s", time.Duration(c.Usage.Seconds)*time.Second)
		}
		l += fmt.Sprintf(". The whole turn that made it: agent session %s, asked %s; kept by %s", shortID(c.Session), c.Start.UTC().Format("2006-01-02 15:04:05 UTC"), c.KeptBy)
		lines = append(lines, l)
	}
	if len(lines) == 0 {
		return []string{"none recorded"}
	}
	return lines
}

func writeJSON(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// prices are dollars per million tokens, by model, from a file the person
// keeps. None are built in, and none are fetched.
type prices = journal.Prices

func readPrices(path string) (prices, error) { return journal.ReadPrices(path) }

func priceNote(w io.Writer, p prices, file string) {
	if p != nil {
		fmt.Fprintf(w, "\nDollars are about what the tokens cost at the prices in %s, which you keep; a turn whose model it does not price is not priced.\n", file)
	}
}

// receiptsCost answers cub mini receipts APP --cost and --cost --agent KEY.
func receiptsCost(cub string, pos []string, agent string, revision int, setup bool, pricesFile string, asJSON bool) error {
	if setup || revision != 0 {
		return fmt.Errorf("--cost is a report of its own: cub mini receipts APP --cost, or cub mini receipts --cost --agent KEY; one revision's cost is in cub mini receipts SPACE UNIT --revision N")
	}
	if agent == "" && len(pos) != 1 || agent != "" && len(pos) != 0 {
		return fmt.Errorf("say which app, or which agent's key: cub mini receipts APP --cost, or cub mini receipts --cost --agent KEY")
	}
	p, err := readPrices(pricesFile)
	if err != nil {
		return err
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to read")
	}
	h, spaces, err := readCostHub(cubclient.Client{Cub: cub, Config: config, Context: context})
	if err != nil {
		return err
	}
	h.orderStates(spaces)
	if agent != "" {
		return agentCost(os.Stdout, h, spaces, agent, p, pricesFile, asJSON)
	}
	return appCost(os.Stdout, h, spaces, pos[0], p, pricesFile, asJSON)
}
