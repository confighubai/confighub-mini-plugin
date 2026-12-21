package promote

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// Waiting is cub mini waiting: the change orders still on their way in the hub
// cub is using, each with the commands that approve and promote it. It is the
// list behind the line the plugin shows at the end of an agent's turn, for
// when the person looks later. It only reads.
func Waiting(cub string, args []string) error {
	flags := words.NewFlags("waiting")
	all := flags.Bool("all", false, "show what waits for every app on this hub, not only the app in this folder")
	commands := flags.Bool("commands", false, "print only the commands that approve and promote each order, as a script, a group to a block")
	cardFlag := flags.Bool("card", false, "print the Decision Inbox as a compact ASCII card")
	resume := flags.String("resume-hint", "", "read the current decision on one exact SPACE/ORDER")
	output := flags.String("o", "", "json: what waits, for a program such as the Slack add-on to show a person, with the digest an approval from Slack names")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	if len(flags.Args()) > 0 {
		return fmt.Errorf("cub mini waiting takes no arguments")
	}
	if *output != "" && *output != "json" {
		return fmt.Errorf("cub mini waiting -o takes json")
	}
	if *cardFlag && (*commands || *resume != "" || *output != "") {
		return fmt.Errorf("--card cannot be combined with --commands, --resume-hint, or -o")
	}
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	if *resume != "" {
		if *all || *commands || *output != "" {
			return fmt.Errorf("--resume-hint reads one named order and cannot be combined with --all, --commands or -o")
		}
		update, err := ReadWait(c, *resume, "")
		if err != nil {
			return err
		}
		fmt.Println(update.Line)
		return nil
	}
	waiting, spaces, err := gatherWaiting(c)
	if err != nil {
		return err
	}
	if *output == "json" {
		if !*all {
			dir, _ := os.Getwd()
			waiting, _ = scopeWaiting(waiting, spaces, dir)
		}
		return writeWaitingJSON(os.Stdout, c, waiting)
	}
	dir, _ := os.Getwd()
	only := ""
	if !*all {
		var say string
		waiting, say = scopeWaiting(waiting, spaces, dir)
		if note, ok := journal.ReadAdoptedNote(dir); ok && strings.HasPrefix(say, "Showing what waits for") || ok && say == "" {
			only = note.Name
		}
		if say != "" && !*commands {
			fmt.Println(say)
		}
	}
	var pendingHandoffs []journal.SandboxHandoff
	if !*commands && dir != "" {
		pendingHandoffs = journal.PendingSandboxHandoffs(dir)
	}
	var unread []string
	var stopped map[string][]string
	if !*commands {
		unread = unreadRules(c, spaces)
		if units, err := rows(c, "unit", "list", "--space", "*", "--where", "LEN(ValidationErrors) > 0"); err == nil {
			stopped = stoppedBy(units)
		}
	}
	var starting []Starting
	if !*commands {
		starting = startingWaiting(c)
		printStartingWaiting(os.Stdout, starting)
	}
	// A copy left behind is looked for in the app this folder holds, or in
	// every app with --all: reading each app on a hub of many would make
	// waiting slow for what it is mostly asked, the changes that wait.
	behindSays := ""
	if !*commands && (only != "" || *all) {
		behindSays = behindIn(c, spaces, only)
	}
	if len(waiting) == 0 {
		if *cardFlag {
			renderWaitingCard(os.Stdout, nil, 0, starting, behindSays, pendingHandoffs...)
			return nil
		}
		if len(unread) == 0 && len(stopped) == 0 && len(starting) == 0 && behindSays == "" && len(pendingHandoffs) == 0 {
			fmt.Println("Nothing is waiting for you.")
		}
		printPendingSandboxHandoffs(os.Stdout, pendingHandoffs)
		fmt.Print(behindSays)
		printRules(os.Stdout, unread, stopped)
		return nil
	}
	defer printRules(os.Stdout, unread, stopped)
	defer fmt.Print(behindSays)
	// An order that names a request is shown alone, with who asked; one that
	// names a request the hub cannot back is refused, and not counted as
	// waiting for the person.
	var plain []waitingOrder
	var asked [][]waitingOrder
	refused := 0
	for _, w := range waiting {
		switch {
		case w.askedID == "":
			plain = append(plain, w)
		default:
			asked = append(asked, []waitingOrder{w})
			if w.refused() {
				refused++
			}
		}
	}
	groups := append(sameChange(plain), asked...)
	// Grouped by what they really change; shown, and kept with an approval,
	// with no credential's value in them.
	for _, g := range groups {
		for i := range g {
			g[i].mask()
		}
	}
	if *commands {
		writeCommands(os.Stdout, groups)
		return nil
	}
	if *cardFlag {
		renderWaitingCard(os.Stdout, groups, refused, starting, behindSays, pendingHandoffs...)
		return nil
	}
	if n := len(waiting) - refused; n > 1 {
		fmt.Println(waitingCount(n, len(groups)-refused))
	}
	if refused > 0 {
		fmt.Printf("%s %s a request the hub's records do not back: refused, and not offered to you.\n", words.Count(refused, "change order"), words.Agree(refused, "names", "name"))
	}
	fmt.Print(approvalOrder(groups))
	for _, g := range groups {
		if len(g) == 1 || g[0].settled() || len(g[0].leftOf(0)) > 0 {
			for _, o := range g {
				o.print()
			}
			continue
		}
		w := g[0]
		if sameScope(g) {
			// Several orders on one app's copy: as many agents each proposing one thing.
			fmt.Printf("%s would make the same change to %s:\n", words.Count(len(g), "proposed change"), spokenCopies(w.headedFor()))
		} else {
			fmt.Printf("%s would make the same change, each to the %s %s of its own app:\n", words.Count(len(g), "proposed change"), strings.Join(w.variants(), " and "), words.Agree(len(w.scope), "copy", "copies"))
		}
		for j := range w.scope {
			for _, l := range w.shown(j) {
				fmt.Printf("    %s\n", w.told(l))
			}
		}
		for _, o := range g {
			fmt.Printf("  %s\n", o.title())
		}
		fmt.Printf("  To approve one, which puts it in %s: "+personCub()+" mini approve NAME. To refuse one: "+personCub()+" mini refuse NAME --reason WHY\n", spokenCopies(w.headedFor()))
		fmt.Printf("  cub mini waiting --commands writes the commands for all of them as a script, keeping what you read here with each approval.\n")
	}
	printPendingSandboxHandoffs(os.Stdout, pendingHandoffs)
	return nil
}

// scopeWaiting keeps the orders for the app a folder holds, named by its
// .confighub-app, since a shared hub lists every app's changes and the one
// just made is lost among them. A folder that holds no app, or whose app this
// hub does not have, keeps them all; the second is said, since the file is what
// is left of an app that was deleted.
func scopeWaiting(waiting []waitingOrder, spaces []map[string]any, dir string) ([]waitingOrder, string) {
	note, ok := journal.ReadAdoptedNote(dir)
	if !ok || note.Name == "" {
		return waiting, ""
	}
	has, component := false, ""
	for _, sp := range spaces {
		if cubclient.String(sp, "Slug") == note.Name+"-base" {
			has, component = true, cubclient.String(sp, "ComponentID")
		}
	}
	// A copy of the app can own an order too, such as the one a provider
	// starter leaves in APP-live: the app's Spaces are those of its Component.
	ours := map[string]bool{note.Name + "-base": true, note.Name + "-file-proposals": true}
	for _, sp := range spaces {
		if component != "" && cubclient.String(sp, "ComponentID") == component {
			ours[cubclient.String(sp, "Slug")] = true
		}
	}
	if !has {
		return waiting, fmt.Sprintf("%s in this folder names %s, which this hub does not have: it was deleted, or this is another hub. Showing every app's changes. If it was deleted, remove the file: rm %s", journal.AdoptedFile, note.Name, filepath.Join(dir, journal.AdoptedFile))
	}
	var kept []waitingOrder
	for _, w := range waiting {
		if ours[w.base] {
			kept = append(kept, w)
		}
	}
	if len(kept) == len(waiting) {
		return kept, ""
	}
	return kept, fmt.Sprintf("Showing what waits for %s, the app in this folder; %s for other apps on this hub: cub mini waiting --all", note.Name, words.Count(len(waiting)-len(kept), "change order"))
}

// approvalOrder says, for a copy that more than one different change waits
// for, which to approve first: the oldest, since a later one was proposed on
// top of it, and approving the later first takes the copy to it and then
// back. Empty when no copy has more than one.
func approvalOrder(groups [][]waitingOrder) string {
	byCopy := map[string][]waitingOrder{}
	var copies []string
	for _, g := range groups {
		if len(g) == 0 || g[0].refused() {
			continue
		}
		w := g[0]
		key := strings.Join(w.headedFor(), ",")
		if key == "" {
			continue
		}
		if _, ok := byCopy[key]; !ok {
			copies = append(copies, key)
		}
		byCopy[key] = append(byCopy[key], w)
	}
	var out strings.Builder
	for _, key := range copies {
		ws := byCopy[key]
		if len(ws) < 2 {
			continue
		}
		sort.SliceStable(ws, func(i, j int) bool { return ws[i].createdAt < ws[j].createdAt })
		var names []string
		for _, w := range ws {
			names = append(names, w.base+"/"+w.name)
		}
		fmt.Fprintf(&out, "For %s, approve them in the order they were made, the oldest first: %s. A later one was proposed on top of the earlier.\n", spokenCopies(strings.Split(key, ",")), strings.Join(names, ", then "))
	}
	return out.String()
}

// waitingCount opens the list when more than one order waits.
func waitingCount(orders, changes int) string {
	return fmt.Sprintf("%s %s for your approval, making %s.", words.Count(orders, "proposed change"), words.Agree(orders, "waits", "wait"), words.Count(changes, "different change"))
}

// hubClient is the hub cub is using, as cub names it to its plugins.
func hubClient(cub string) (cubclient.Client, error) {
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return cubclient.Client{}, fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to read")
	}
	return cubclient.Client{Cub: cub, Config: config, Context: context}, nil
}

// gatherWaiting finds each change order still on its way, with what it would
// change on each Space it is headed for and each Space's revisions now. What
// it would change still holds credentials' values: mask them before showing
// it, or keeping it with an approval. It also gives the Spaces it read.
func gatherWaiting(c cubclient.Client) ([]waitingOrder, []map[string]any, error) {
	orders, err := rows(c, "changeorder", "list")
	if err != nil {
		return nil, nil, err
	}
	slugs := map[string]string{}
	var spaces []map[string]any
	if found, err := rows(c, "space", "list"); err == nil {
		for _, r := range found {
			sp := object(r, "Space")
			if sp == nil {
				sp = r
			}
			slugs[cubclient.String(sp, "SpaceID")] = cubclient.String(sp, "Slug")
			spaces = append(spaces, sp)
		}
	}
	var waiting []waitingOrder
	for _, r := range orders {
		co := object(r, "ChangeOrder")
		if co == nil {
			co = r
		}
		need, isNeed := asNeedOrder(co)
		if strings2(object(co, "Labels"))[needLabel] != "" && !isNeed {
			// Taken or refused: a need order's state is its labels, not the hub's.
			continue
		}
		state := cubclient.String(co, "State")
		standing := !isNeed && state == "Released" && standsAlone(co)
		if standing && approvedIn(c, cubclient.String(co, "SpaceSlug"), cubclient.String(co, "ChangeOrderID")) {
			continue
		}
		if !isNeed && !standing && state != "New" && state != "InProgress" {
			continue
		}
		w := waitingOrder{base: cubclient.String(co, "SpaceSlug"), name: cubclient.String(co, "Slug"), id: cubclient.String(co, "ChangeOrderID"), need: need, standing: standing}
		if str(co, "UpdateType") == "Invoke" && strings.HasSuffix(w.base, "-file-proposals") {
			w.fileOrder = co
		} else if str(co, "UpdateType") == "Invoke" {
			w.invoke, w.startTag, w.ran = true, str(co, "StartTagID"), map[string]bool{}
			for _, p := range list(co, "Promotions") {
				for _, id := range list(p, "SpaceIDs") {
					if slug := slugs[text(id)]; slug != "" {
						w.ran[slug] = true
					}
				}
			}
		}
		described, askedID, askedFrom := parseAsked(cubclient.String(co, "Description"))
		var sourcePresent bool
		var sourceErr error
		described, w.provenance, sourcePresent, sourceErr = splitProposalSource(described)
		w.provenanceInvalid = sourcePresent && sourceErr != nil
		w.description, w.proposes = splitProposes(described)
		w.wrote, w.recorded = splitWrote(described)
		w.askedID, w.askedFrom = askedID, askedFrom
		w.maker, w.createdAt = cubclient.String(co, "UserID"), cubclient.String(co, "CreatedAt")
		if ids, ok := co["InScopeSpaceIDs"].([]any); ok {
			for _, id := range ids {
				if s, ok := id.(string); ok {
					if slug := slugs[s]; slug != "" {
						w.scope = append(w.scope, slug)
					}
				}
			}
		}
		if t, err := time.Parse(time.RFC3339, cubclient.String(co, "CreatedAt")); err == nil {
			w.made = ago(time.Since(t))
		}
		waiting = append(waiting, w)
	}
	noteRefusals(waiting, orders)
	// Each order's preview is a call to the hub; a few at a time keeps a long
	// list quick without crowding a small hub.
	var wg sync.WaitGroup
	at := make(chan struct{}, 8)
	for i := range waiting {
		w := &waiting[i]
		w.changes = make([][]string, len(w.scope))
		w.heads = make([]string, len(w.scope))
		w.gates = make([]string, len(w.scope))
		w.after = make([]string, len(w.scope))
		if w.standing {
			// It changes nothing: what is read is the Space as it stands.
			wg.Add(1)
			go func() {
				defer wg.Done()
				at <- struct{}{}
				w.heads[0] = heads(c, w.base)
				<-at
			}()
			continue
		}
		if w.need.kind != "" {
			// What it would change is the provider's values, not a promotion.
			wg.Add(1)
			go func() {
				defer wg.Done()
				at <- struct{}{}
				needShown(c, w)
				for j, sp := range w.scope {
					w.heads[j] = heads(c, sp)
				}
				<-at
			}()
			continue
		}
		for j, sp := range w.scope {
			wg.Add(1)
			go func() {
				defer wg.Done()
				at <- struct{}{}
				if w.fileOrder != nil {
					lines, err := fileOrderPreview(c, w.fileOrder, sp)
					if err == nil {
						w.changes[j] = lines
					}
				} else {
					w.changes[j], w.gates[j], w.after[j] = shipped(c, w, sp)
				}
				w.heads[j] = heads(c, sp)
				<-at
			}()
		}
	}
	wg.Wait()
	checkWaitingRequests(c, waiting)
	return waiting, spaces, nil
}

// writeCommands writes, for each group of orders making the same change, the
// change as a comment and the commands that approve and promote each order. It
// is for a person who has read the list: they take out the groups they do not
// approve and run the rest with a note of their own. Nothing is approved by
// writing it, and an order the hub could say nothing about gets a block of its
// own, so it is never approved with others unread.
func writeCommands(w io.Writer, groups [][]waitingOrder) {
	fmt.Fprintln(w, "# Take out the groups you do not approve, then run: NOTE=\"why you approve\" sh FILE")
	fmt.Fprintln(w, ": \"${NOTE:?say why you approve: NOTE=... sh FILE}\"")
	// The script runs in a terminal of the person's own, which may have no
	// cub on its PATH: cub in it is the person's, as every command handed
	// to them is.
	if pc := personCub(); pc != "cub" {
		fmt.Fprintf(w, "cub() { %s \"$@\"; }\n", pc)
	}
	for _, g := range groups {
		fmt.Fprintln(w)
		o := g[0]
		if o.refused() {
			fmt.Fprintf(w, "# %s/%s is refused: it names a request the hub's records do not back. cub mini waiting says why.\n", o.base, o.name)
			continue
		}
		if o.settled() || len(o.leftOf(0)) > 0 {
			// Nothing to approve: what it changes is there already.
			for _, s := range g {
				fmt.Fprintf(w, "# %s/%s cannot be promoted as it is: a later promotion took what it holds, or part of it. cub mini waiting says what is left.\n", s.base, s.name)
			}
			continue
		}
		on := o.variants()
		if o.invoke || o.fileOrder != nil {
			on = o.headedFor()
		}
		fmt.Fprintf(w, "# %s, on %s:\n", words.Count(len(g), "change order"), strings.Join(on, " and "))
		if o.standing {
			for _, l := range o.standingLines() {
				fmt.Fprintf(w, "#   %s\n", l)
			}
		} else if !o.known() {
			fmt.Fprintln(w, "#   what it would change could not be read; read it with cub mini waiting")
		}
		for j, sp := range o.scope {
			if o.draft(sp) {
				continue
			}
			for _, l := range o.shown(j) {
				fmt.Fprintf(w, "#   %s\n", l)
			}
		}
		for _, o := range g {
			if o.need.kind != "" || o.standing {
				// Taken by its Link, not by a promotion: cub mini approve does both halves.
				fmt.Fprintf(w, "cub mini approve %s/%s --yes --note \"$NOTE\"\n", o.base, o.name)
				continue
			}
			if in := o.approvalSpaces(); o.invoke || o.fileOrder != nil || len(in) != 1 || in[0] != o.base {
				// An order of type Invoke is promoted only where it has not
				// run, and one made elsewhere than cub mini upload makes
				// them is approved in another Space than its own: cub mini
				// approve does both halves. cub mini promote finds an order
				// in the base alone, and a file proposal's is not there.
				fmt.Fprintf(w, "cub mini approve %s/%s --yes --note \"$NOTE\"\n", o.base, o.name)
				continue
			}
			line := approveLine(o, `"$NOTE"`)
			for _, sp := range o.scope {
				line += fmt.Sprintf(" && cub mini promote %s --change-order %s/%s", sp, o.base, o.name)
			}
			fmt.Fprintln(w, line)
		}
	}
}

// waitingOrder is one change order on its way, with what it would change on
// each Space it is headed for.
type waitingOrder struct {
	base, name, id, description, made string
	scope                             []string
	changes                           [][]string
	// heads is the revision of each Space in scope as it was read.
	heads     []string
	fileOrder map[string]any
	// proposes is what the upload that made the order asked for, line by
	// line, as the order carries it; nil for an order made some other way.
	proposes []string
	// provenance is an optional snapshot reported by the proposer. It is not
	// independently verified by the hub.
	provenance        *proposalSource
	provenanceInvalid bool
	// wrote is what the upload that made the order wrote at once, with what
	// each value replaced; recorded says the order carries it.
	wrote    []uploadWrite
	recorded bool
	// need is what a need order asks for; its kind is empty for any other.
	need needOrder
	// standing says the order stands alone: it changes no value, and asks
	// for approval of its own Space as it stands (standing.go).
	standing bool
	// invoke says the order is of type Invoke and was made with cub, not by
	// cub mini upload: its function runs in each Space at that Space's
	// stage, where an order of the usual type carries the base's revisions.
	// ran is the Spaces in scope a stage of it has run in, and startTag the
	// tag on the revision each began from.
	invoke   bool
	ran      map[string]bool
	startTag string
	// gates is, for each Space in scope, the Space whose revisions the hub
	// says an approval is wanted on before that Space is promoted; empty
	// where the hub named none.
	gates []string
	// after is, for each Space in scope, the Space an order of type Invoke
	// has to run in first and has not: there is nothing to approve until it
	// has. Empty for every other.
	after []string
	// askedID and askedFrom are the request the order says it was asked by,
	// and the agent it names; asked is what checking it against the hub
	// found. maker and createdAt are whose key made the order, and when.
	askedID, askedFrom string
	asked              *requestVerdict
	maker, createdAt   string
	// refusedBefore is, by change line, where and why an order from the
	// same base that proposed the same value was refused.
	refusedBefore map[string]string
	// refusedSetting is the same by Unit and key alone, with the value that was
	// refused: an order that proposes another value for a setting the person
	// refused a change to is a repeat of that proposal, and is said to be.
	refusedSetting map[string]string
}

// refused says the order names a request the hub's records do not back, so
// it is not offered for approval.
func (w waitingOrder) refused() bool { return w.asked != nil && !w.asked.ok() }

// notRun is the Space the order has to run in before anything of it can be
// approved, and the Space that waits for that; empty when no stage is missing.
func (w waitingOrder) notRun() (first, then string) {
	for j, sp := range w.after {
		if sp != "" && j < len(w.scope) {
			return sp, w.scope[j]
		}
	}
	return "", ""
}

// runFirst is the command that runs the stage notRun names.
func (w waitingOrder) runFirst(first string) string {
	return fmt.Sprintf("cub variant promote %s --change-order %s/%s", first, w.base, w.name)
}

// approvalSpaces is where an approval of the order counts: the Spaces the
// hub's gates name. For an order cub mini upload made that is the order's own
// Space, which is also the answer when the hub named none. An order of type
// Invoke made in the base is approved in the copy its earlier stage ran in.
func (w waitingOrder) approvalSpaces() []string {
	var out []string
	seen := map[string]bool{}
	for _, g := range w.gates {
		if g != "" && !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	if len(out) == 0 {
		return []string{w.base}
	}
	return out
}

// headedFor is the Spaces the order still waits for: those in scope, without
// the place it was prepared in.
func (w waitingOrder) headedFor() []string {
	var out []string
	for _, sp := range w.scope {
		if !w.draft(sp) {
			out = append(out, sp)
		}
	}
	return out
}

// proposed says whether the order carries what its upload asked for. Then
// that, and not the hub's preview, is what the order is for: the preview
// reads the base as it stands, which other uploads may have changed since.
func (w waitingOrder) proposed() bool { return len(w.proposes) > 0 }

// alsoCarried is what promoting the order would change on a Space beyond what
// it proposes: what the base took from other uploads before the order was
// made, which the order's end covers. A proposed key the promotion would set
// to another value is named with the value it proposes, so that the person
// knows the proposal would not arrive as it is.
func (w waitingOrder) alsoCarried(j int) []string {
	if !w.proposed() || j >= len(w.changes) {
		return nil
	}
	to := map[string]string{}
	for _, l := range w.proposes {
		k, v := lineKeyValue(l)
		to[k] = v
	}
	var out []string
	for _, l := range w.changes[j] {
		if l == "nothing: it would change no value" {
			continue
		}
		k, v := lineKeyValue(l)
		switch want, ok := to[k]; {
		case ok && want == v:
		case ok:
			out = append(out, fmt.Sprintf("%s, not the %s it proposes", l, want))
		default:
			out = append(out, l)
		}
	}
	return out
}

// lineKeyValue is the key a change line sets and the value it sets it to:
// "app: KEY=a → KEY=b" gives KEY and b; "app: KEY=b added" gives KEY and b;
// "app: PATH a → b" gives PATH and b.
func lineKeyValue(l string) (string, string) {
	_, rest, ok := strings.Cut(l, ": ")
	if !ok {
		return l, ""
	}
	rest = strings.TrimSuffix(strings.TrimSuffix(rest, " added"), " removed")
	last := rest
	if _, after, ok := strings.Cut(rest, " → "); ok {
		last = after
	}
	if k, v, ok := strings.Cut(last, "="); ok && lineKey(last) != "" {
		return strings.TrimSpace(k), strings.TrimSpace(v)
	}
	k, v, _ := strings.Cut(rest, " ")
	if _, after, ok := strings.Cut(v, " → "); ok {
		v = after
	}
	return k, strings.TrimSpace(v)
}

// printChanges says what the order is for on each Space it is headed for:
// what it proposes, and what promoting it would also carry; or, for an order
// that carries no proposal, what the hub says promoting it would change.
func (w waitingOrder) printChanges() {
	if w.need.kind != "" {
		from := "the provider registered for it"
		if w.need.provider != "" {
			from = servicesSpace + "/" + w.need.provider
		}
		for _, sp := range w.scope {
			fmt.Printf("  It proposes for %s, from %s:\n", copyName(sp), from)
			if len(w.proposes) == 0 {
				fmt.Printf("    nothing yet: no provider of %s is registered for %s\n", w.need.kind, sp)
			}
			for _, l := range w.proposes {
				fmt.Printf("    %s\n", l)
			}
		}
		return
	}
	for j, sp := range w.scope {
		if w.draft(sp) {
			continue
		}
		if !w.proposed() {
			if len(w.changes[j]) == 0 {
				if j < len(w.after) && w.after[j] != "" {
					fmt.Printf("  It has to run on %s before %s can take it, so there is nothing to approve yet.\n", w.after[j], copyName(sp))
				} else if w.invoke {
					// Never approved unread: said, with where to read it.
					fmt.Printf("  ConfigHub could not read what it would change in %s. To see what it runs: cub changeorder get %s --space %s -o json\n", copyName(sp), w.name, w.base)
				}
				continue
			}
			changed, kept := splitKept(w.changes[j])
			if len(changed) > 0 {
				fmt.Printf("  Approving it changes %s:\n", copyName(sp))
				for _, l := range changed {
					fmt.Printf("    %s\n", w.told(l))
				}
			} else {
				fmt.Printf("  Approving it changes no value in %s; it only records your approval.\n", copyName(sp))
			}
			w.printKept(sp, kept)
			continue
		}
		fmt.Printf("  It proposes for %s, from the app's files:\n", copyName(sp))
		for _, l := range w.proposes {
			fmt.Printf("    %s\n", w.told(l))
		}
		changed, kept := splitKept(w.alsoCarried(j))
		if len(changed) > 0 {
			fmt.Printf("  Approving it also brings what the shared settings (%s) took from earlier changes:\n", w.base)
			for _, l := range changed {
				fmt.Printf("    %s\n", w.told(l))
			}
		}
		w.printKept(sp, kept)
	}
}

// shown is what the person is shown for a Space, one line a value, as the
// approval keeps it. Nothing is shown for a draft Space, so the approval keeps
// nothing of it.
func (w waitingOrder) shown(j int) []string {
	if j < len(w.scope) && w.draft(w.scope[j]) {
		return nil
	}
	if !w.proposed() {
		if j < len(w.changes) {
			return w.changes[j]
		}
		return nil
	}
	lines := append([]string{}, w.proposes...)
	for _, l := range w.alsoCarried(j) {
		lines = append(lines, "also "+l)
	}
	return lines
}

// draft says a Space is the place a proposal is prepared in, which the person
// neither reads nor approves for: the order is for the copy. It is a file
// proposal's own Space, and for an order of type Invoke made with cub, each
// Space a stage of it has already run in.
func (w waitingOrder) draft(space string) bool {
	return w.fileOrder != nil && space == w.base || w.ran[space]
}

// title is the first line said of an order: which copy it would change, its
// reason, when it was made, and its name, which the commands take.
func (w waitingOrder) title() string {
	where := "a copy"
	if scope := w.headedFor(); len(scope) > 0 {
		where = spokenCopies(scope)
	}
	t := "A change to " + where + " waits for your approval"
	if w.description != "" {
		t += ": " + strings.TrimRight(w.description, ". ")
	}
	t += "."
	if w.made != "" {
		t += " It was made " + w.made + "; its name is " + w.base + "/" + w.name + "."
	} else {
		t += " Its name is " + w.base + "/" + w.name + "."
	}
	return t
}

// printKept says which values a copy keeps as its own, so that approving the
// order does not change them there.
func (w waitingOrder) printKept(space string, kept []string) {
	if len(kept) == 0 {
		return
	}
	fmt.Printf("  %s keeps its own value for these, so approving does not change them there:\n", capital(copyName(space)))
	for _, l := range kept {
		fmt.Printf("    %s\n", w.told(l))
	}
}

// keptMark ends a line of the hub's preview for a value the copy keeps as
// its own, which a promotion leaves as it is.
const keptMark = " stays, kept as this copy's own"

// splitKept parts the lines of what an order changes on a copy into those
// that change a value and those for a value the copy keeps as its own.
func splitKept(lines []string) (changed, kept []string) {
	for _, l := range lines {
		if strings.Contains(l, keptMark) {
			kept = append(kept, l)
		} else {
			changed = append(changed, l)
		}
	}
	return changed, kept
}

// copyName is how a person names a copy: production for an app's live copy,
// staging for its staging copy, and the Space's name for any other.
func copyName(space string) string {
	switch {
	case strings.HasSuffix(space, "-live"):
		return "production"
	case strings.HasSuffix(space, "-staging"):
		return "staging"
	}
	return space
}

// spokenPlace names a copy as copyName does, with the Space's name beside
// it: production (greeter-live).
func spokenPlace(space string) string {
	if n := copyName(space); n != space {
		return n + " (" + space + ")"
	}
	return space
}

// spokenCopies names several copies, as copyName names one.
func spokenCopies(spaces []string) string {
	var n []string
	for _, s := range spaces {
		n = append(n, copyName(s))
	}
	return listWords(n)
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// plainLine is a line of what an order changes, as a person reads it: the
// key, then its old value and its new one, as KEY: old → new. The hub's
// form, which an approval keeps as what was read, is "UNIT: KEY=a → KEY=b",
// "UNIT: KEY=b added", or "UNIT: PATH a → b"; a value a copy keeps as its
// own is "UNIT: KEY=a stays, kept as this copy's own". The Unit is named only
// where it is not the app's one settings file, app.
func plainLine(l string) string {
	if l == "nothing: it would change no value" {
		return "no value would change"
	}
	unit, rest, ok := strings.Cut(l, ": ")
	if !ok {
		return l
	}
	where := ""
	if unit != "app" {
		where = unit + ": "
	}
	note := ""
	if i := strings.Index(rest, ", not the "); i >= 0 && strings.HasSuffix(rest, " it proposes") {
		note = " (not the " + strings.TrimSuffix(rest[i+len(", not the "):], " it proposes") + " this change proposes)"
		rest = rest[:i]
	}
	if strings.HasSuffix(rest, keptMark) {
		return where + strings.TrimSuffix(rest, keptMark) + note
	}
	keyOf := func(s string) (string, string) {
		// KEY=value in a .env file; key = value in TOML and INI.
		if k, v, ok := strings.Cut(s, "="); ok && !strings.Contains(strings.TrimSpace(k), " ") {
			return strings.TrimSpace(k), strings.TrimSpace(v)
		}
		k, v, _ := strings.Cut(s, " ")
		// key: value in YAML, the form a starter's file is kept in.
		return strings.TrimSuffix(k, ":"), v
	}
	switch {
	case strings.Contains(rest, " → "):
		from, to, _ := strings.Cut(rest, " → ")
		k, a := keyOf(from)
		if tk, b := keyOf(to); tk == k {
			to = b
		}
		return where + k + ": " + a + " → " + to + note
	case strings.HasSuffix(rest, " added"):
		k, v := keyOf(strings.TrimSuffix(rest, " added"))
		return where + k + ": (not set) → " + v + note
	case strings.HasSuffix(rest, " removed"):
		k, v := keyOf(strings.TrimSuffix(rest, " removed"))
		return where + k + ": " + v + " → (removed)" + note
	}
	return where + rest + note
}

// maskedChanges is the lines of what an order would change, with a value that
// is, or holds, a credential shown as changed and not by its value.
func maskedChanges(changes [][]string) [][]string {
	out := make([][]string, len(changes))
	for j, lines := range changes {
		out[j] = maskedLines(lines)
	}
	return out
}

func maskedLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = maskedLine(l)
	}
	return out
}

// mask hides credentials' values in what the order shows: the hub's preview
// and what it proposes.
func (w *waitingOrder) mask() {
	w.changes = maskedChanges(w.changes)
	w.proposes = maskedLines(w.proposes)
}

// sameScope says whether every order in a group is headed for the same Spaces.
func sameScope(g []waitingOrder) bool {
	for _, o := range g[1:] {
		if strings.Join(o.scope, ",") != strings.Join(g[0].scope, ",") {
			return false
		}
	}
	return true
}

func maskedLine(l string) string {
	prefix := ""
	if strings.HasPrefix(l, leftPrefix) {
		prefix, l = leftPrefix, strings.TrimPrefix(l, leftPrefix)
	}
	unit, rest, ok := strings.Cut(l, ": ")
	if !ok {
		return prefix + l
	}
	from, to, ok := strings.Cut(rest, " → ")
	if !ok {
		return prefix + l
	}
	var key, old, now string
	if k, v, ok := strings.Cut(from, "="); ok {
		// A line of the file, KEY=VALUE or key = value.
		key, old = strings.TrimSpace(k), strings.TrimSpace(v)
		_, now, _ = strings.Cut(to, "=")
		now = strings.TrimSpace(now)
	} else {
		// A path and its value: PATH FROM → TO.
		key, old, _ = strings.Cut(from, " ")
		now = to
	}
	if !journal.Credential(key, old, now) {
		return prefix + l
	}
	return prefix + unit + ": " + key + " changed; it is a credential, and its value is not shown"
}

// alreadyThere stands for a variant that has, from a later promotion,
// everything an order would change; leftPrefix marks what the base has and
// the variant does not, when the promotion took only part of it.
const (
	alreadyThere = "\x00already there"
	leftPrefix   = "\x00left "
)

// overtaken is what is left of an order a later promotion took part of to
// space: what the base has and the variant does not, Unit by Unit.
func overtaken(c cubclient.Client, base, space string) []string {
	units, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return nil
	}
	var left []string
	for _, r := range units {
		u := cubclient.String(object(r, "Unit"), "Slug")
		if u == "" {
			continue
		}
		d, err := c.Run("unit", "diff", "--space", space, u, "--with-unit", base+"/"+u)
		if err != nil {
			return nil
		}
		for _, l := range diffLines(u, d) {
			left = append(left, leftPrefix+l)
		}
	}
	if len(left) == 0 {
		return []string{alreadyThere}
	}
	return left
}

// leftOf is what is left of an overtaken order on each Space, or nil.
func (w waitingOrder) leftOf(j int) []string {
	var out []string
	for _, l := range w.changes[j] {
		if strings.HasPrefix(l, leftPrefix) {
			out = append(out, strings.TrimPrefix(l, leftPrefix))
		}
	}
	return out
}

func (w waitingOrder) settled() bool {
	for _, c := range w.changes {
		if len(c) != 1 || c[0] != alreadyThere {
			return false
		}
	}
	return len(w.changes) > 0
}

func (w waitingOrder) print() {
	if w.standing {
		w.printStanding()
		return
	}
	fmt.Println(w.title())
	w.printProvenance()
	for _, l := range w.requestLines() {
		fmt.Printf("  %s\n", l)
	}
	if l := w.unaskedLine(); l != "" {
		fmt.Printf("  %s\n", l)
	}
	if w.refused() {
		w.printChanges()
		return
	}
	if w.settled() {
		fmt.Printf("  Nothing is left to approve: %s has this change already, from a later change.\n", spokenCopies(w.scope))
		fmt.Printf("  To close it: cub changeorder update %s --space %s --aborted-reason \"Already on %s\"\n", w.name, w.base, strings.Join(w.scope, " and "))
		return
	}
	for j, sp := range w.scope {
		left := w.leftOf(j)
		if len(left) == 0 {
			continue
		}
		if w.proposed() {
			fmt.Printf("  It proposes for %s, from the app's files:\n", copyName(sp))
			for _, l := range w.proposes {
				fmt.Printf("    %s\n", w.told(l))
			}
		}
		// A later promotion took part of it: the hub will not promote it as it
		// is, and what is left reaches the variant only in an order of its own.
		fmt.Printf("  It cannot be applied as it is: a later change already took some or all of it to %s. What the shared settings (%s) have now and %s does not:\n", copyName(sp), w.base, copyName(sp))
		for _, l := range left {
			fmt.Printf("    %s\n", w.told(l))
		}
		fmt.Printf("  To apply that, make a new change that starts where %s is, then close this one:\n", copyName(sp))
		fmt.Printf("    cub changeorder create --space %s %s-rest --in-scope-space %s --change-workflow workflows/%s-approval --description \"What is left of %s\"\n", w.base, w.name, sp, sp, w.name)
		fmt.Printf("    cub changeorder update %s --space %s --aborted-reason \"Taken on by %s-rest\"\n", w.name, w.base, w.name)
		return
	}
	w.printChanges()
	if w.need.kind != "" {
		fmt.Printf("  To approve it, which puts them in %s: "+personCub()+" mini approve %s/%s\n", spokenCopies(w.scope), w.base, w.name)
		fmt.Printf("  To refuse it: "+personCub()+" mini refuse %s/%s --reason WHY\n", w.base, w.name)
		return
	}
	if first, _ := w.notRun(); first != "" {
		// The approval is of the revision that stage makes, so it comes first.
		fmt.Printf("  To run it there, which you or whoever made it can: %s\n", w.runFirst(first))
	} else if w.invoke && !w.known() {
		// cub mini approve keeps what was read with the approval, and here
		// nothing was; the approval is still the person's to give, with cub.
		fmt.Printf("  cub mini approve does not approve what it could not read. Once you have read it: cub variant approve %s --change-order %s/%s --note WHY, then cub mini promote %s --change-order %s/%s\n",
			strings.Join(w.approvalSpaces(), " "), w.base, w.name, strings.Join(w.headedFor(), " "), w.base, w.name)
	} else {
		fmt.Printf("  To approve it, which puts it in %s: "+personCub()+" mini approve %s/%s\n", spokenCopies(w.headedFor()), w.base, w.name)
	}
	fmt.Printf("  To refuse it: "+personCub()+" mini refuse %s/%s --reason WHY\n", w.base, w.name)
}

// printProvenance reports the source assertion once alongside an order. A
// dirty checkout's commit is explicitly not presented as a snapshot of edits.
func (w waitingOrder) printProvenance() {
	if w.provenanceInvalid {
		fmt.Println("  Proposal source metadata could not be read; it is not verified.")
		return
	}
	if line := proposalSourceLine(w.provenance); line != "" {
		fmt.Printf("  %s\n", line)
	}
}

// known reports whether the hub said what the order would change on each Space;
// an order it could not say that for is never put with others.
func (w waitingOrder) known() bool {
	for j, c := range w.changes {
		if w.invoke && j < len(w.scope) && w.draft(w.scope[j]) {
			continue
		}
		if len(c) == 0 {
			return false
		}
	}
	return true
}

// variants names the Spaces an order is headed for by their variant, such as
// live for app-1-live, when the base is named COMPONENT-base; otherwise by name.
func (w waitingOrder) variants() []string {
	prefix := strings.TrimSuffix(w.base, "-base") + "-"
	var out []string
	for _, sp := range w.scope {
		if v := strings.TrimPrefix(sp, prefix); v != sp && v != "" && strings.HasSuffix(w.base, "-base") {
			out = append(out, v)
		} else {
			out = append(out, sp)
		}
	}
	return out
}

// sameChange puts together the orders that would change the same values, from
// and to the same, on the same variants: many apps each taking one change, or
// many agents each proposing the same thing. A person reads that change once,
// and the orders that differ stand out. The largest group comes first and
// orders keep the hub's order within a group.
func sameChange(waiting []waitingOrder) [][]waitingOrder {
	var keys []string
	groups := map[string][]waitingOrder{}
	for _, w := range waiting {
		key := w.base + "/" + w.name
		if len(w.scope) > 0 && w.known() {
			// Orders that propose the same thing go together only when the
			// hub would also promote the same thing for each.
			parts := []string{strings.Join(w.proposes, "\x00")}
			for j, v := range w.variants() {
				parts = append(parts, v+"\x00"+strings.Join(w.changes[j], "\x00"))
			}
			key = strings.Join(parts, "\x01")
		}
		if _, ok := groups[key]; !ok {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], w)
	}
	out := make([][]waitingOrder, 0, len(keys))
	for _, k := range keys {
		out = append(out, groups[k])
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// ago says how long a duration is, in the largest unit that fits.
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return words.Count(int(d.Minutes()), "minute") + " ago"
	case d < 48*time.Hour:
		return words.Count(int(d.Hours()), "hour") + " ago"
	}
	return words.Count(int(d.Hours()/24), "day") + " ago"
}

// shipped is what promoting a change order would change on space, value by
// value, and the Space the hub says an approval is wanted in before it can be,
// if it names one. A change order carries the base as it was when it was made,
// so the base as it is now can say something else: a value set back since, or
// one refused and still there. Once the order is approved the hub's own
// preview says it; before that, the hub names the revision of each unit the
// order covers, and that revision is compared with what space runs now. The
// revision is in the Space the hub's gate names: the order's own for one cub
// mini upload made, and the copy an earlier stage ran in for any other.
func shipped(c cubclient.Client, w *waitingOrder, space string) (lines []string, gate, after string) {
	if w.id == "" {
		return nil, "", ""
	}
	if w.invoke && w.ran[space] {
		// It has run here; what waits is for the Spaces after it.
		return nil, "", ""
	}
	base := w.base
	body, _ := json.Marshal(map[string]any{"DryRun": true, "Squash": true, "WhereSpace": "Slug = '" + space + "'", "ChangeOrderID": w.id})
	out, err := c.Input(body, "api", "POST", "promote", "--query", "include=Diff", "--data", "-")
	if err == nil {
		stage, err := decodePreview(space, out)
		if err != nil {
			// A later promotion took what it holds to the variant already:
			// when the variant and the base now agree, nothing of it is left.
			if mergedPast.Match(out) {
				return overtaken(c, base, space), "", ""
			}
			return nil, "", ""
		}
		if _, _, _, ok := alreadyMergedOrder(out); ok {
			return overtaken(c, base, space), "", ""
		}
		for _, u := range stage.Units {
			current := settingsNow(c, space, u.Unit)
			for _, ch := range u.Changes {
				from := ch.From
				if v, ok := current[ch.Path]; ok {
					// The hub reports a change from the value the order's
					// function replaced in the base. What the person needs is
					// what this copy holds, which may be its own.
					if v == strings.TrimSpace(ch.To) {
						continue
					}
					from = v
				} else if current != nil && settingKey.MatchString(ch.Path) {
					from = ""
				}
				lines = append(lines, fmt.Sprintf("%s: %s %s → %s", u.Unit, ch.Path, orEmpty(from), orEmpty(ch.To)))
			}
		}
		if len(lines) == 0 {
			lines = []string{"nothing: it would change no value"}
		}
		return lines, "", ""
	}
	// A later promotion took what it holds to the variant, or part of it; the
	// hub says so in the error, or in the answer.
	if mergedPast.MatchString(err.Error()) || mergedPast.Match(out) {
		return overtaken(c, base, space), "", ""
	}
	if first := stageNotRun(out); w.invoke && first != "" {
		return nil, "", first
	}
	covered := coveredRevisions(out)
	for _, ur := range covered {
		from := base
		if ur.space != "" {
			from, gate = ur.space, ur.space
		}
		if w.invoke {
			ls, ok := invoked(c, from, space, ur.unit, ur.rev, w.startTag)
			if !ok {
				// Not read: better said than guessed from another revision.
				return nil, gate, ""
			}
			lines = append(lines, ls...)
			continue
		}
		if ls, ok := manifestChanges(c, from, space, ur.unit, ur.rev); ok {
			lines = append(lines, ls...)
			continue
		}
		d, err := c.Run("unit", "diff", "--space", space, ur.unit, "--with-unit", from+"/"+ur.unit, "--to", fmt.Sprint(ur.rev))
		if err != nil {
			continue
		}
		unit, _ := c.Object("Unit", "unit", "get", "--space", space, ur.unit)
		dotenv := cubclient.String(unit, "ToolchainType") == "AppConfig/Env"
		lines = append(lines, kept(parseDiffLines(ur.unit, d, dotenv), ur.unit, protectedKeys(c, space, ur.unit))...)
	}
	if w.invoke && len(covered) > 0 && len(lines) == 0 {
		lines = []string{"nothing: it would change no value"}
	}
	return lines, gate, ""
}

// stageNotRun is the Space the hub says a change order has not been promoted
// to yet, when that is what keeps it from the Space after: an earlier stage
// that has not run. Empty when the hub's answer names none.
func stageNotRun(answer []byte) string {
	i := bytes.IndexByte(answer, '{')
	if i < 0 {
		return ""
	}
	var r struct {
		Stages []struct {
			Gates []struct {
				Prerequisite, SpaceSlug, Reason string
				Satisfied                       bool
			}
		}
	}
	if json.NewDecoder(bytes.NewReader(answer[i:])).Decode(&r) != nil {
		return ""
	}
	for _, s := range r.Stages {
		for _, g := range s.Gates {
			if !g.Satisfied && g.Prerequisite == "Promoted" && g.Reason == "NotPromoted" {
				return g.SpaceSlug
			}
		}
	}
	return ""
}

// invoked is what an order of type Invoke would change in a Unit of space,
// read from the Space an earlier stage of it ran in. The order's function
// runs again in space, so what it sets there is what it set in ran: the
// values that differ between ran's revision before the stage and rev, the
// one after. Each is shown from what space holds now. Another difference
// between the two Spaces is not the order's, and is left out; a value the
// copy keeps as its own is not shown as staying, since a function sets it
// whoever keeps it. It is false when the hub could not say what ran.
func invoked(c cubclient.Client, ran, space, unit string, rev int, startTag string) ([]string, bool) {
	start := rev - 1
	if startTag != "" {
		if revisions, err := rows(c, "revision", "list", unit, "--space", ran, "--tag", startTag); err == nil {
			for _, r := range revisions {
				if n := cubclient.Number(unwrapped(r, "Revision"), "RevisionNum"); n > 0 && n < rev {
					start = n
				}
			}
		}
	}
	if start < 1 {
		return nil, false
	}
	did, err := c.Run("unit", "diff", "--space", ran, unit, "--from", fmt.Sprint(start), "--to", fmt.Sprint(rev))
	if err != nil {
		return nil, false
	}
	set := map[string]bool{}
	for _, l := range diffLines(unit, did) {
		k, _ := lineKeyValue(l)
		set[k] = true
	}
	across, err := c.Run("unit", "diff", "--space", space, unit, "--with-unit", ran+"/"+unit, "--to", fmt.Sprint(rev))
	if err != nil {
		return nil, false
	}
	var lines []string
	for _, l := range diffLines(unit, across) {
		if k, _ := lineKeyValue(l); set[k] {
			lines = append(lines, l)
		}
	}
	return lines, true
}

var settingKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)

// nested finds a line under a section, or indented under a key.
var nested = regexp.MustCompile(`(?m)^(\s*\[[^\]]+\]\s*$|[ \t]+[^\s#])`)

var settingLine = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_.-]*)\s*(?:=|: )\s*(.*?)\s*$`)

// settingsNow is what a settings Unit of space holds now, by key, or nil when
// the Unit cannot be read or holds manifests, whose values the hub names by
// resource and path.
func settingsNow(c cubclient.Client, space, unit string) map[string]string {
	out, err := c.Run("unit", "data", "--space", space, unit)
	if err != nil {
		return nil
	}
	if docs, err := documents(out); err == nil && len(docs) > 0 && docs[0]["kind"] != nil {
		return nil
	}
	// Only a file of one key a line is read: in JSON, under a section, or
	// nested, a key on its own line is not the path the hub names, and a
	// copy read as holding nothing would show each value it has as none.
	// Then the hub's own preview value stands.
	if t := strings.TrimSpace(string(out)); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") || nested.MatchString(string(out)) {
		return nil
	}
	now := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		if m := settingLine.FindStringSubmatch(l); m != nil && !strings.HasPrefix(strings.TrimSpace(l), "#") {
			now[m[1]] = strings.Trim(m[2], `"'`)
		}
	}
	return now
}

// protectedKeys are the settings a Unit keeps as its own, by key: a promotion
// leaves them as they are. Only a setting named by one key is matched to its
// line; a path deeper in a resource is not.
// manifestChanges is shipped's account of a Unit that holds manifests, field
// by field, as an upload of a Kustomize app proposes them: what the base's
// revision has that the copy does not, by Kind/name/path, and each field the
// copy keeps as its own named so. A line diff of manifests names a field by
// its last key only, which says neither the resource nor, for a field the copy
// keeps, that the promotion keeps it. It is false for a Unit that holds no
// manifests, such as a settings file.
func manifestChanges(c cubclient.Client, base, space, unit string, rev int) ([]string, bool) {
	now, err := c.Run("unit", "data", "--space", space, unit)
	if err != nil {
		return nil, false
	}
	nowDocs, err := documents(now)
	if err != nil || len(nowDocs) == 0 || nowDocs[0]["kind"] == nil {
		return nil, false
	}
	then, err := c.Run("revision", "data", "--space", base, unit, fmt.Sprint(rev))
	if err != nil {
		return nil, false
	}
	thenDocs, err := documents(then)
	if err != nil {
		return nil, false
	}
	return fieldChanges(unit, manifestFields(nowDocs), manifestFields(thenDocs), protectedFields(c, space, unit)), true
}

// fieldChanges are the lines for what a promotion from the base's fields
// would change in a copy's: each field it would set, add or take out, and
// each the copy keeps as its own, which it would not.
func fieldChanges(unit string, copy, base map[string]ownField, protected map[string]bool) []string {
	keys := map[string]bool{}
	for k := range copy {
		keys[k] = true
	}
	for k := range base {
		keys[k] = true
	}
	var lines []string
	for _, k := range sortedSet(keys) {
		c, inCopy := copy[k]
		b, inBase := base[k]
		cv, bv := fmt.Sprint(c.Value), fmt.Sprint(b.Value)
		switch {
		case inCopy && inBase && cv == bv:
		case protected[k] && inCopy:
			lines = append(lines, fmt.Sprintf("%s: %s %s stays, kept as this copy's own", unit, k, cv))
		case protected[k]:
		case !inCopy:
			lines = append(lines, fmt.Sprintf("%s: %s %s added", unit, k, bv))
		case !inBase:
			lines = append(lines, fmt.Sprintf("%s: %s %s removed", unit, k, cv))
		default:
			lines = append(lines, fmt.Sprintf("%s: %s %s → %s", unit, k, cv, bv))
		}
	}
	if len(lines) == 0 {
		lines = []string{"nothing: it would change no value"}
	}
	return lines
}

// protectedFields are the fields a copy keeps as its own, named as
// manifestFields names them: Kind/name/path, and namespace when every
// resource keeps its namespace.
func protectedFields(c cubclient.Client, space, unit string) map[string]bool {
	entries, resourceCount, err := unitProtectedEntries(c, "", space, "", unit, nil)
	if err != nil {
		return nil
	}
	keys := map[string]bool{}
	namespaced := 0
	for _, e := range entries {
		kind := e.ResourceType[strings.LastIndex(e.ResourceType, "/")+1:]
		if e.Path == "metadata.namespace" {
			namespaced++
		}
		keys[kind+"/"+e.ResourceNameWithoutScope+"/"+e.Path] = true
	}
	if namespaced > 0 && namespaced == resourceCount {
		keys[namespaceField] = true
	}
	return keys
}

func protectedKeys(c cubclient.Client, space, unit string) map[string]bool {
	entries, _, err := unitProtectedEntries(c, "", space, "", unit, nil)
	if err != nil {
		return nil
	}
	keys := map[string]bool{}
	for _, e := range entries {
		if e.Path != "" && !strings.Contains(e.Path, ".") {
			keys[e.Path] = true
		}
	}
	return keys
}

// kept says, for each line that would change a value the copy keeps as its own,
// that the value stays: the promotion does not change it, so showing a change
// there would tell the person something that will not happen.
func kept(lines []string, unit string, protected map[string]bool) []string {
	if len(protected) == 0 {
		return lines
	}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		rest := strings.TrimPrefix(l, unit+": ")
		if !protected[lineKey(rest)] {
			out = append(out, l)
			continue
		}
		was := rest
		for _, cut := range []string{" → ", " removed", " added"} {
			if i := strings.Index(rest, cut); i >= 0 {
				was = rest[:i]
				break
			}
		}
		if strings.HasSuffix(rest, " added") {
			continue
		}
		out = append(out, fmt.Sprintf("%s: %s stays, kept as this copy's own", unit, was))
	}
	return out
}

type unitRevision struct {
	unit string
	rev  int
	// space is the Space the revision is in, as the hub's gate names it;
	// empty when it named none.
	space string
}

// coveredRevisions are the unit revisions a change order covers, as the hub
// names them in the gates of a promotion it refused for want of approval.
func coveredRevisions(answer []byte) []unitRevision {
	i := bytes.IndexByte(answer, '{')
	if i < 0 {
		return nil
	}
	var r struct {
		Stages []struct {
			Gates []struct {
				SpaceSlug   string
				Attestation struct {
					Unsatisfied []struct {
						UnitSlug    string
						RevisionNum int
					}
				}
			}
		}
	}
	if json.NewDecoder(bytes.NewReader(answer[i:])).Decode(&r) != nil {
		return nil
	}
	var out []unitRevision
	seen := map[string]bool{}
	for _, s := range r.Stages {
		for _, g := range s.Gates {
			for _, u := range g.Attestation.Unsatisfied {
				if k := fmt.Sprintf("%s/%s@%d", g.SpaceSlug, u.UnitSlug, u.RevisionNum); u.UnitSlug != "" && !seen[k] {
					seen[k] = true
					out = append(out, unitRevision{u.UnitSlug, u.RevisionNum, g.SpaceSlug})
				}
			}
		}
	}
	return out
}

var (
	colour   = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	diffLine = regexp.MustCompile(`^\s*\d+: ([-+])(.*)$`) // the mark is the one column after the number; "- name: x" further in is YAML
)

// diffLines reads cub unit diff's output as one line a value. A run of removed
// lines and the run of added lines after it are values changed from one to the
// other, paired by their key where a line has one, such as REPLICAS in
// REPLICAS=2, since a setting can move within its file; by position otherwise.
func diffLines(unit string, out []byte) []string {
	return parseDiffLines(unit, out, false)
}

func parseDiffLines(unit string, out []byte, dotenv bool) []string {
	var lines, removed, added []string
	flush := func() {
		used := make([]bool, len(added))
		for _, r := range removed {
			match := -1
			if k := lineKey(r); k != "" {
				for j, a := range added {
					if !used[j] && lineKey(a) == k {
						match = j
						break
					}
				}
			} else {
				for j, a := range added {
					if !used[j] && lineKey(a) == "" {
						match = j
						break
					}
				}
			}
			if match < 0 {
				lines = append(lines, fmt.Sprintf("%s: %s removed", unit, r))
				continue
			}
			used[match] = true
			lines = append(lines, fmt.Sprintf("%s: %s → %s", unit, r, added[match]))
		}
		for j, a := range added {
			if !used[j] {
				lines = append(lines, fmt.Sprintf("%s: %s added", unit, a))
			}
		}
		removed, added = nil, nil
	}
	for _, l := range strings.Split(colour.ReplaceAllString(string(out), ""), "\n") {
		m := diffLine.FindStringSubmatch(l)
		if m == nil {
			flush()
			continue
		}
		text := strings.TrimSpace(m[2])
		if strings.HasPrefix(text, "configHub.") {
			continue
		}
		if dotenv {
			text = envDiffSetting(text)
		}
		if m[1] == "-" {
			if len(added) > 0 {
				flush()
			}
			removed = append(removed, text)
			continue
		}
		added = append(added, text)
	}
	flush()
	return lines
}

// envDiffSetting removes serialization quotes from an Env toolchain diff.
// The proposal uses the value itself. Keep escapes that could break a line
// or alter the terminal when rendered.
func envDiffSetting(line string) string {
	key, raw, ok := strings.Cut(line, "=")
	if !ok || !settingKey.MatchString(strings.TrimSpace(key)) {
		return line
	}
	raw = strings.TrimSpace(raw)
	if len(raw) < 2 {
		return line
	}
	var value string
	switch {
	case raw[0] == '"' && raw[len(raw)-1] == '"':
		var err error
		value, err = strconv.Unquote(raw)
		if err != nil {
			return line
		}
	case raw[0] == '\'' && raw[len(raw)-1] == '\'' && !strings.Contains(raw[1:len(raw)-1], "'"):
		value = raw[1 : len(raw)-1]
	default:
		return line
	}
	if value != strings.TrimSpace(value) || strings.Contains(value, " → ") ||
		strings.HasSuffix(value, " added") || strings.HasSuffix(value, " removed") ||
		strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return line
	}
	return key + "=" + value
}

var keyed = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_.-]*)\s*(=|: )`)

// lineKey is the name a settings line sets, REPLICAS in REPLICAS=2 or port in
// "port: 80", or nothing for a line that names none.
func lineKey(text string) string {
	if m := keyed.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

func orEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(none)"
	}
	return s
}

// unreadRules names the Spaces that do not yet apply every rule they select. A
// Space lists the Triggers its WhereTrigger selects when the Space itself is
// written, so a Trigger added to or taken out of another Space reaches it only
// when it is refreshed; until then its Units are judged by the rules as they
// were. A Trigger changed in place keeps its ID, and is not seen here.
func unreadRules(c cubclient.Client, spaces []map[string]any) []string {
	selects := map[string][]string{}
	var out []string
	// A key that is not shown the Space the rules are in reads none of them,
	// and no error. That is not the rules being gone, so nothing is said.
	restricted := -1
	shownNone := func() bool {
		if restricted < 0 {
			restricted = 0
			var me map[string]any
			if raw, err := c.Run("api", "GET", "me"); err == nil && json.Unmarshal(raw, &me) == nil && strings.HasSuffix(str(me, "Username"), "@serviceaccount.confighub.dev") {
				restricted = 1
			}
		}
		return restricted == 1
	}
	for _, sp := range spaces {
		where := cubclient.String(sp, "WhereTrigger")
		if where == "" || sp["TriggerFilterID"] != nil {
			continue
		}
		want, ok := selects[where]
		if !ok {
			found, err := rows(c, "trigger", "list", "--space", "*", "--where", where)
			if err != nil {
				// What it selects could not be read: say nothing rather than guess.
				selects[where] = nil
				continue
			}
			want = []string{}
			for _, r := range found {
				tr := object(r, "Trigger")
				if tr == nil {
					tr = r
				}
				want = append(want, cubclient.String(tr, "TriggerID"))
			}
			selects[where] = want
		}
		if want == nil {
			continue
		}
		var has []string
		if ids, ok := sp["TriggerIDs"].([]any); ok {
			for _, id := range ids {
				if s, ok := id.(string); ok {
					has = append(has, s)
				}
			}
		}
		if len(want) == 0 && len(has) > 0 && shownNone() {
			continue
		}
		if !sameSet(want, has) {
			out = append(out, cubclient.String(sp, "Slug"))
		}
	}
	sort.Strings(out)
	return out
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	in := map[string]bool{}
	for _, s := range a {
		in[s] = true
	}
	for _, s := range b {
		if !in[s] {
			return false
		}
	}
	return true
}

// stoppedBy groups the Units the rules stop by the rule that stops them, each
// rule with the Spaces it stops a Unit in.
func stoppedBy(units []map[string]any) map[string][]string {
	out := map[string][]string{}
	for _, r := range units {
		u, sp := object(r, "Unit"), object(r, "Space")
		if u == nil {
			continue
		}
		where := cubclient.String(sp, "Slug")
		if where == "" {
			where = cubclient.String(u, "SpaceID")
		}
		if name := cubclient.String(u, "Slug"); name != "" && name != "app" {
			where += "/" + name
		}
		gates, _ := u["ValidationErrors"].(map[string]any)
		for rule := range gates {
			out[rule] = append(out[rule], where)
		}
	}
	for rule := range out {
		sort.Strings(out[rule])
	}
	return out
}

// printRules says which Spaces have not read a rule added or taken away since,
// with the command that has them read it, and which Units the rules stop.
func printRules(w io.Writer, unread []string, stopped map[string][]string) {
	if len(unread) > 0 {
		fmt.Fprintf(w, "%s %s not read a rule added or taken away since, and %s still judged by the rules as they were:\n",
			words.Count(len(unread), "Space"), words.Agree(len(unread), "has", "have"), words.Agree(len(unread), "is", "are"))
		// The command reads them all, so a long list is cut short.
		names := unread
		if len(names) > 12 {
			names = append(names[:12:12], fmt.Sprintf("and %d more", len(unread)-12))
		}
		fmt.Fprintf(w, "  %s\n", strings.Join(names, ", "))
		fmt.Fprintf(w, "  to apply the rules as they are now: cub space update --patch --where \"Slug LIKE '%%'\" --refresh-triggers\n")
	}
	if len(stopped) == 0 {
		return
	}
	rules := make([]string, 0, len(stopped))
	for rule := range stopped {
		rules = append(rules, rule)
	}
	sort.Strings(rules)
	fmt.Fprintf(w, "Stopped by the rules: each keeps what it last released, and releases nothing new until it is changed to fit.\n")
	for _, rule := range rules {
		fmt.Fprintf(w, "  %s, on %s: %s\n", rule, words.Count(len(stopped[rule]), "variant"), strings.Join(stopped[rule], ", "))
	}
	fmt.Fprintf(w, "  %s\n", policyRemediationHint)
}

// noteRefusals gives each order waiting the values a refused order from the
// same base proposed, with where and why it was refused. Refusing an order
// leaves its change in the base, so a later order from it carries the value
// to the variant too; it is then named as refused before, never as new. Only
// an order that says what it proposes, as cub mini upload makes them, or a
// file proposal, whose parameters are its settings, can be matched.
func noteRefusals(waiting []waitingOrder, orders []map[string]any) {
	notes, at := map[string]map[string]string{}, map[string]string{}
	settings, settingAt := map[string]map[string]string{}, map[string]string{}
	for _, r := range orders {
		co := object(r, "ChangeOrder")
		if co == nil {
			co = r
		}
		reason := cubclient.String(co, "AbortedReason")
		if cubclient.String(co, "State") != "Aborted" || strings.TrimSpace(reason) == "" {
			continue
		}
		base, updated := cubclient.String(co, "SpaceSlug"), cubclient.String(co, "UpdatedAt")
		for _, l := range refusedLines(co) {
			key := base + "\x00" + refusedKey(l)
			if updated >= at[key] {
				at[key] = updated
				if notes[base] == nil {
					notes[base] = map[string]string{}
				}
				notes[base][refusedKey(l)] = fmt.Sprintf("refused before, in %s/%s: %s", base, cubclient.String(co, "Slug"), oneLine(reason))
			}
			if strings.HasSuffix(l, " removed") {
				// A removal is not a value proposed again.
				continue
			}
			k, v := lineKeyValue(l)
			unit, _, _ := strings.Cut(strings.TrimPrefix(l, "also "), ": ")
			// Two refused orders can propose different values for one
			// setting, so the latest refusal is chosen by the setting, not
			// by the value.
			setting := base + "\x00" + unit + "\x00" + k
			if updated < settingAt[setting] {
				continue
			}
			settingAt[setting] = updated
			if settings[base] == nil {
				settings[base] = map[string]string{}
			}
			settings[base][unit+"\x00"+k] = fmt.Sprintf("you refused a change to %s before, to %s, in %s/%s: %s", k, orEmpty(v), base, cubclient.String(co, "Slug"), oneLine(reason))
		}
	}
	for i := range waiting {
		waiting[i].refusedBefore = notes[waiting[i].base]
		waiting[i].refusedSetting = settings[waiting[i].base]
	}
}

// refusedKey is what a change line does, to match it with a refused one: the
// Unit, the key, the value it ends with, and whether it removes it.
func refusedKey(l string) string {
	l = strings.TrimPrefix(l, "also ")
	unit, _, _ := strings.Cut(l, ": ")
	k, v := lineKeyValue(l)
	return unit + "\x00" + k + "\x00" + v + "\x00" + fmt.Sprint(strings.HasSuffix(l, " removed"))
}

// oneLine is text a person wrote, such as a reason, on one line, with nothing
// in it that a terminal would take as a command.
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)), " ")
}

// told is a change line as the person reads it: with where and why the same
// value was refused before, when it was.
func (w waitingOrder) told(l string) string {
	if n, ok := w.refusedBefore[refusedKey(l)]; ok {
		return plainLine(l) + " (" + n + ")"
	}
	unit, _, _ := strings.Cut(strings.TrimPrefix(l, "also "), ": ")
	if k, _ := lineKeyValue(l); k != "" && !strings.HasSuffix(l, " removed") {
		if n, ok := w.refusedSetting[unit+"\x00"+k]; ok {
			return plainLine(l) + " (" + n + ")"
		}
	}
	return plainLine(l)
}
