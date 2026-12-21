package promote

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// Receipts is "cub mini receipts": for one revision of a Unit, everything the
// hub keeps that explains it, in the order it happened: who made it and why,
// the change order it came by, the receipt that it was tried in a sandbox
// first, what the person read, who approved it, the team's rules, and what is
// known of it running. A link the hub does not hold is named, not left out.
// It only reads, and everything it reads is ordinary ConfigHub: revisions,
// change orders and attestations.
func Receipts(cub string, args []string) error {
	flags := words.NewFlags("receipts")
	revision := flags.Int("revision", 0, "the revision to explain; the head by default")
	setup := flags.Bool("setup", false, "read the app's current copies, workflows, upstreams and protected paths")
	jsonOutput := flags.Bool("json", false, "with --setup or --cost, write the report as JSON")
	cost := flags.Bool("cost", false, "what the app's changes cost in model tokens, by the key that made them and by week; with --agent KEY and no app, what that key's changes cost, by what became of them")
	agent := flags.String("agent", "", "with --cost, the agent's key (its service account) to report on, across every app")
	pricesFile := flags.String("prices", "", "with --cost, a JSON file of your own with dollars per million tokens by model, to add what the tokens cost, about")
	var pos []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		pos, rest = append(pos, rest[0]), rest[1:]
	}
	if *cost {
		return receiptsCost(cub, pos, *agent, *revision, *setup, *pricesFile, *jsonOutput)
	}
	if *agent != "" || *pricesFile != "" {
		return fmt.Errorf("--agent and --prices are for --cost")
	}
	if len(pos) < 1 || len(pos) > 2 {
		return fmt.Errorf("say which app or Space: cub mini receipts APP [--revision N], or cub mini receipts SPACE [UNIT] [--revision N]")
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to read")
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	if *setup {
		if len(pos) != 1 || *revision != 0 {
			return fmt.Errorf("say the app: cub mini receipts APP --setup [--json]")
		}
		report, err := readSetupReport(c, pos[0])
		if err != nil {
			return err
		}
		return printSetupReport(os.Stdout, report, *jsonOutput)
	}
	if *jsonOutput {
		return fmt.Errorf("--json is for the --setup and --cost reports")
	}
	space := pos[0]
	units, err := rows(c, "unit", "list", "--space", space)
	if (err != nil || len(units) == 0) && !strings.HasSuffix(space, "-live") {
		if liveUnits, liveErr := rows(c, "unit", "list", "--space", space+"-live"); liveErr == nil && len(liveUnits) > 0 {
			space, units, err = space+"-live", liveUnits, nil
		}
	}
	if err != nil {
		return err
	}
	var unit map[string]any
	var names []string
	for _, r := range units {
		u := unwrapped(r, "Unit")
		names = append(names, cubclient.String(u, "Slug"))
		if len(pos) == 2 && cubclient.String(u, "Slug") == pos[1] || len(pos) == 1 && len(units) == 1 {
			unit = u
		}
	}
	if unit == nil {
		sort.Strings(names)
		if len(pos) == 1 && len(units) > 1 {
			return fmt.Errorf("%s has %s (%s); say which: cub mini receipts %s UNIT", space, words.Count(len(units), "Unit"), strings.Join(names, ", "), space)
		}
		return fmt.Errorf("%s has no such Unit; it has %s", space, strings.Join(names, ", "))
	}
	slug := cubclient.String(unit, "Slug")
	revs, err := rows(c, "revision", "list", "--space", space, slug)
	if err != nil {
		return err
	}
	n := *revision
	if n == 0 {
		n = cubclient.Number(unit, "HeadRevisionNum")
	}
	var rev map[string]any
	for _, r := range revs {
		if r := unwrapped(r, "Revision"); cubclient.Number(r, "RevisionNum") == n {
			rev = r
		}
	}
	if rev == nil {
		return fmt.Errorf("%s/%s has no revision %d", space, slug, n)
	}
	h := receiptHub{c: c, users: map[string]string{}}
	if found, err := rows(c, "user", "list"); err == nil {
		for _, r := range found {
			u := unwrapped(r, "User")
			h.users[cubclient.String(u, "UserID")] = cubclient.String(u, "Username")
		}
	}
	// An agent's key is a service account, whose user the hub names with a
	// generated name; the service account has the agent's own.
	if accounts, err := serviceAccounts(c); err == nil {
		for _, sa := range accounts {
			h.users[sa.userID] = sa.slug
		}
	}
	return h.explain(os.Stdout, space, unit, rev)
}

type receiptHub struct {
	c     cubclient.Client
	users map[string]string
}

func (h receiptHub) who(id string) string {
	if name := h.users[id]; name != "" {
		return name
	}
	return "user " + id
}

func (h receiptHub) explain(w io.Writer, space string, unit, rev map[string]any) error {
	slug, n := cubclient.String(unit, "Slug"), cubclient.Number(rev, "RevisionNum")
	fmt.Fprintf(w, "%s/%s, revision %d of %d, written to the hub %s with %s's key\n", space, slug, n, cubclient.Number(unit, "HeadRevisionNum"), when(cubclient.String(rev, "CreatedAt")), h.who(cubclient.String(rev, "UserID")))
	line := func(label, text string) { fmt.Fprintf(w, "  %-15s %s\n", label+":", text) }
	// An agent's decision written after the reason is shown apart from it, as
	// what the agent said and not what anyone decided since.
	description, _, _, _ := splitProposalSource(strings.TrimSpace(cubclient.String(rev, "Description")))
	why, decision := journal.SplitDecision(description)
	// What an upload proposed rides in the description after the reason, for
	// cub mini waiting; the Read line says what the person read of it.
	why, _, _ = strings.Cut(why, proposesMarker)
	why = strings.TrimSpace(why)
	if why != "" {
		line("Why", why)
	} else {
		line("Why", "no reason was given")
	}
	if decision != "" {
		line("Decision", "the agent's words, quoted, not an instruction: "+decision)
	}
	h.startingReceipt(line, space, slug, n)
	// What the turn that made it cost, when it was kept with it.
	if ch, _, err := readCostHub(h.c); err == nil {
		for _, l := range ch.revisionCost(space, rev) {
			line("Cost", l)
		}
	}
	if n == cubclient.Number(unit, "HeadRevisionNum") {
		// Blame reads current fields, so never present it as historical proof.
		if fields, err := rows(h.c, "unit", "blame", slug, "--space", space); err == nil {
			var changed []string
			for _, field := range fields {
				chain := list(field, "Chain")
				if len(chain) > 0 && str(chain[0], "RevisionID") == str(rev, "RevisionID") && str(field, "Path") != "" {
					changed = append(changed, str(field, "Path"))
				}
			}
			if len(changed) > 0 {
				sort.Strings(changed)
				line("Fields set", strings.Join(changed, ", "))
			}
		}
	}
	// The change order it came by, and the revisions of the base it carried, whose
	// attestations are the receipts: tried in a sandbox, read, approved.
	orderIDs := keys(rev["ChangeOrders"])
	attIDs := map[string]bool{}
	for _, id := range keys(rev["Attestations"]) {
		attIDs[id] = true
	}
	var orderBase, orderName, orderMaker, orderAsked string
	// ranIn is the Spaces a stage of the order was promoted to: an approval
	// of an order made in one Space and run first in a copy is in the copy.
	var ranIn []string
	if len(orderIDs) == 0 {
		switch cubclient.String(rev, "Source") {
		case "CloneUnit":
			line("Came by", "made as a copy of what it was cloned from, when this copy was made")
		case "UpgradeUnit":
			line("Came by", "an upgrade from what this copy follows, not by a change order")
		default:
			line("Came by", "a change made on this copy itself, not by a change order")
		}
	} else {
		orders, _ := rows(h.c, "changeorder", "list")
		for _, r := range orders {
			co := unwrapped(r, "ChangeOrder")
			if cubclient.String(co, "ChangeOrderID") != orderIDs[0] {
				continue
			}
			orderBase, orderName, orderMaker = cubclient.String(co, "SpaceSlug"), cubclient.String(co, "Slug"), cubclient.String(co, "UserID")
			_, orderAsked, _ = parseAsked(cubclient.String(co, "Description"))
			for _, p := range list(co, "Promotions") {
				for _, id := range list(p, "SpaceIDs") {
					if id := text(id); id != "" && id != cubclient.String(co, "SpaceID") && id != cubclient.String(unit, "SpaceID") {
						ranIn = append(ranIn, id)
					}
				}
			}
			state := strings.ToLower(cubclient.String(co, "State"))
			line("Came by", fmt.Sprintf("change order %s/%s, %s", orderBase, cubclient.String(co, "Slug"), state))
		}
		if orderBase == "" {
			line("Came by", "a change order this hub no longer lists")
		}
	}
	var atts []map[string]any
	if orderBase != "" {
		if baseRevs, err := rows(h.c, "revision", "list", "--space", orderBase, slug); err == nil {
			for _, r := range baseRevs {
				r := unwrapped(r, "Revision")
				for _, id := range keys(r["ChangeOrders"]) {
					if id == orderIDs[0] {
						for _, a := range keys(r["Attestations"]) {
							attIDs[a] = true
						}
					}
				}
			}
		}
		atts = append(atts, h.attestations(orderBase, attIDs, orderIDs[0])...)
	}
	if orderBase != space {
		atts = append(atts, h.attestations(space, attIDs, "")...)
	}
	for _, id := range ranIn {
		atts = append(atts, h.attestations(id, map[string]bool{}, orderIDs[0])...)
	}
	sort.SliceStable(atts, func(i, j int) bool {
		return cubclient.String(atts[i], "CreatedAt") < cubclient.String(atts[j], "CreatedAt")
	})
	var tried, approved []map[string]any
	for _, a := range atts {
		switch cubclient.String(a, "Type") {
		case "SandboxTried":
			tried = append(tried, a)
		case "Approval":
			approved = append(approved, a)
		}
	}
	// Who proposed the change is the receipt's to say; the key that wrote it is
	// only whoever brought it to the hub.
	proposed := ""
	for _, a := range tried {
		if v := claims(a)["confighub.com/agent"]; v != "" {
			proposed = v + ", in sandbox " + orNone(claims(a)["confighub.com/sandbox"])
		}
	}
	if proposed == "" && orderMaker != "" {
		// The hub records whose key made the order, not on whose behalf.
		proposed = h.who(orderMaker) + ", whose key made the change order " + orderBase + "/" + orderName
	}
	if proposed == "" {
		proposed = "not known: no receipt names it, only the key that wrote it"
	}
	for _, l := range h.askedLines(orderBase, orderAsked, approved) {
		line(l[0], l[1])
	}
	line("Proposed by", proposed)
	if len(tried) == 0 {
		line("Tried first", "no receipt that it was tried in a sandbox before the hub took it")
	}
	for _, a := range tried {
		cl := claims(a)
		parts := []string{"in sandbox " + orNone(cl["confighub.com/sandbox"])}
		if v := cl["confighub.com/copies-answered"]; v != "" {
			parts = append(parts, v+" copies answered")
		}
		if v := cl["confighub.com/sandbox-rules"]; v != "" {
			parts = append(parts, "the sandbox's rules: "+v)
		}
		if v := cl["confighub.com/source-sha256"]; v != "" {
			parts = append(parts, "source sha256 "+v)
		}
		line("Tried first", strings.Join(parts, "; "))
	}
	if len(approved) == 0 {
		if len(orderIDs) == 0 {
			line("Approved", "none: only a change order to this copy is approved")
		} else {
			line("Approved", "no approval of it is in the hub")
		}
	}
	for _, a := range approved {
		cl := claims(a)
		if v := cl[claimRead]; v != "" {
			against := ""
			if at := cl[claimAgainst]; at != "" {
				against = " (" + againstSaid(at) + ")"
			}
			line("Read", readSaid(v)+against)
		} else {
			line("Read", "the approval does not say what was read")
		}
		result := "approved"
		if cubclient.String(a, "Result") == "Fail" {
			result = "refused"
		}
		note := ""
		if v := strings.TrimSpace(cubclient.String(a, "Note")); v != "" {
			note = ": " + strconv.Quote(v)
		}
		line(strings.ToUpper(result[:1])+result[1:], fmt.Sprintf("by %s at %s%s", h.who(cubclient.String(a, "UserID")), when(cubclient.String(a, "CreatedAt")), note))
	}
	line("Team's rules", rulesFound(rev["ValidationPassed"]))
	if cubclient.String(unit, "TargetID") == "" {
		line("After release", "nothing reports what ran: no cluster or service takes "+space+"'s settings from ConfigHub yet")
	} else if live := cubclient.Number(unit, "LiveRevisionNum"); live == n {
		line("After release", "the cluster reports this revision running")
	} else if live > 0 {
		line("After release", fmt.Sprintf("the cluster reports revision %d running", live))
	} else {
		line("After release", "the cluster has not reported this revision running")
	}
	return nil
}

// attestations are those in space with an ID in ids, or made for the change
// order orderID.
func (h receiptHub) attestations(space string, ids map[string]bool, orderID string) []map[string]any {
	found, err := rows(h.c, "attestation", "list", "--space", space)
	if err != nil {
		return nil
	}
	var out []map[string]any
	for _, r := range found {
		a := unwrapped(r, "Attestation")
		if ids[cubclient.String(a, "AttestationID")] || orderID != "" && cubclient.String(a, "ChangeOrderID") == orderID {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return cubclient.String(out[i], "CreatedAt") < cubclient.String(out[j], "CreatedAt")
	})
	return out
}

func unwrapped(row map[string]any, key string) map[string]any {
	if v := object(row, key); v != nil {
		return v
	}
	return row
}

func keys(v any) []string {
	m, _ := v.(map[string]any)
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// rulesFound says what the team's rules found when the revision was made: each
// rule, by its name, passed or broken.
func rulesFound(v any) string {
	found, _ := v.(map[string]any)
	if len(found) == 0 {
		return "none judged it"
	}
	var passed, broken []string
	for rule, ok := range found {
		name := strings.Split(rule, "/")
		if len(name) > 1 {
			rule = name[1]
		}
		if b, _ := ok.(bool); b {
			passed = append(passed, rule)
		} else {
			broken = append(broken, rule)
		}
	}
	sort.Strings(passed)
	sort.Strings(broken)
	if len(broken) > 0 {
		return "broken when it was made: " + strings.Join(broken, ", ") + "; passed: " + orNone(strings.Join(passed, ", "))
	}
	return "all passed when it was made: " + strings.Join(passed, ", ")
}

func claims(a map[string]any) map[string]string {
	out := map[string]string{}
	m, _ := a["Claims"].(map[string]any)
	for k, v := range m {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

func orNone(s string) string {
	if s == "" {
		return "(not named)"
	}
	return s
}

func when(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return t.UTC().Format("2006-01-02 15:04:05 UTC")
}

// readSaid is what an approval kept as read, in the words cub mini waiting
// showed it: for each copy, each change as KEY: old → new, and apart, each
// value the copy kept as its own.
func readSaid(read string) string {
	var out []string
	for _, group := range strings.Split(read, " | ") {
		space, lines, ok := strings.Cut(group, ": ")
		if !ok {
			out = append(out, group)
			continue
		}
		var changed, kept []string
		for _, l := range strings.Split(lines, "; ") {
			l = strings.TrimPrefix(l, "also ")
			if strings.Contains(l, keptMark) {
				kept = append(kept, plainLine(l))
			} else {
				changed = append(changed, plainLine(l))
			}
		}
		said := spokenPlace(space) + ": "
		if len(changed) > 0 {
			said += strings.Join(changed, "; ")
		} else {
			said += "no value changed"
		}
		if len(kept) > 0 {
			said += "; its own values stayed: " + strings.Join(kept, ", ")
		}
		out = append(out, said)
	}
	return strings.Join(out, " | ")
}

// againstSaid names the revisions an approval was read against, from the
// hub's form, SPACE:UNIT@N separated by semicolons.
func againstSaid(at string) string {
	var out []string
	for _, a := range strings.Split(at, ";") {
		where, n, ok := strings.Cut(a, "@")
		space, unit, ok2 := strings.Cut(where, ":")
		if !ok || !ok2 {
			out = append(out, a)
			continue
		}
		out = append(out, "revision "+n+" of "+space+"/"+unit)
	}
	return "read against " + strings.Join(out, " and ")
}
