package promote

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// Approve is cub mini approve: one change that waits for the person, shown,
// approved with what was shown kept in the approval, and promoted to each
// Space it is headed for. It is made of cub variant approve and cub mini
// promote, so the hub's workflow decides, as it always does: someone it does
// not name is refused, an agent's key among them. The approval is recorded
// where the hub's gate reads it: the order's own Space for an order cub mini
// upload made, and for an order of type Invoke made with cub, the copy its
// earlier stage ran in.
func Approve(cub string, args []string) error {
	return ApproveIn(cub, args, "")
}

// ApproveIn is Approve, told the agent's session it runs in, as the package
// tells it, or "" for a person: only a person at a terminal is offered one
// answer for the same change waiting in several apps.
func ApproveIn(cub string, args []string, session string) error {
	_, err := approveOrder(cub, args, nil, session)
	return err
}

func approve(cub string, args []string, reviewed *waitingOrder) error {
	_, err := approveOrder(cub, args, reviewed, "")
	return err
}

// approveOrder is approve, saying whether an approval of the order was
// recorded: false where the person said no, or nothing was approved.
func approveOrder(cub string, args []string, reviewed *waitingOrder, session string) (approved bool, err error) {
	flags := words.NewFlags("approve")
	note := flags.String("note", "", "why you approve it, kept with the approval")
	yes := flags.Bool("yes", false, "approve without being asked, once you have read what it changes")
	fromSlack := flags.String("from-slack", "", "CHANNEL/TIMESTAMP/DIGEST, as a message in Slack gives it: approve what that message showed, as yourself, and keep where it was given")
	gui := flags.Bool("gui", false, "open (or print) the ConfigHub Web GUI for waiting change orders")
	web := flags.Bool("web", false, "serve a mobile-friendly 1-tap Approval Inbox over localhost or Tailscale")
	bind := flags.String("bind", "127.0.0.1:8787", "listen address for --web (e.g. 127.0.0.1:8787 or Tailscale IP)")
	noOpen := flags.Bool("no-open", false, "print the URL instead of launching a browser for --gui or --web")
	tui := flags.Bool("tui", false, "review waiting change orders interactively ([a]pprove / [r]eject / [g]ui / [s]kip / [q]uit)")
	names, err := parseAround(flags, args)
	if err != nil {
		return approved, err
	}
	var slack *slackRef
	if *fromSlack != "" {
		r, err := parseSlackRef(*fromSlack)
		if err != nil {
			return approved, err
		}
		slack = &r
	}
	c, err := hubClient(cub)
	if err != nil {
		return approved, err
	}
	why := strings.TrimSpace(*note)
	if why == "" {
		why = "Read and approved with cub variant approve"
		if slack != nil {
			why = "Read in Slack and approved"
		}
	}
	if *gui {
		return false, runApproveGUI(os.Stdout, c, names, *noOpen)
	}
	if *web {
		actions := defaultApproveUXActions(cub, c, why)
		return false, runApproveWeb(os.Stdout, c, actions, *bind, *noOpen)
	}
	if *tui {
		actions := defaultApproveUXActions(cub, c, why)
		return false, runApproveTUI(os.Stdin, os.Stdout, actions, why, aTerminal())
	}
	// A copy's starting values are approved as they are, revision and all,
	// before anything else waits on them.
	if reviewed == nil {
		if st, err := startingNamed(c, names); err != nil {
			return approved, err
		} else if st != nil {
			if slack != nil {
				return approved, fmt.Errorf("not approved: an approval from Slack is of a change order, and %s names a copy's starting values; approve those in your terminal: %s mini approve %s", strings.Join(names, " "), personCub(), strings.Join(names, " "))
			}
			return approved, approveStarting(c, *st, why, *yes)
		}
	}
	if len(names) == 0 && reviewed == nil && slack == nil && !*yes && session == "" && aTerminal() {
		if grouped, err := approveGroups(cub, c, why); grouped || err != nil {
			return approved, err
		}
	}
	w, err := chooseWaiting(c, names, "approve")
	if err != nil {
		return approved, err
	}
	w.mask()
	if reviewed != nil {
		if err := checkReview(c, *reviewed, w); err != nil {
			return approved, err
		}
	}
	if slack != nil {
		if err := checkFromSlack(c, w, *slack); err != nil {
			return approved, err
		}
		why = slackNote(why, *slack, w)
	}
	if w.standing {
		fmt.Println(w.title())
		return approved, approveStanding(c, w, why, *yes)
	}
	if reviewed == nil {
		w.show()
	}
	if w.refused() {
		return approved, fmt.Errorf("not approved: %s/%s names request %s, which the hub's records do not back: %s. Nothing was approved or promoted", w.base, w.name, w.askedID, strings.Join(w.asked.problems, "; "))
	}
	if w.fileOrder != nil {
		if err := currentFilePolicy(c, strings.TrimSuffix(w.base, "-file-proposals")); err != nil {
			return approved, err
		}
		for _, space := range w.scope {
			if _, err := fileOrderPreview(c, w.fileOrder, space); err != nil {
				return approved, err
			}
		}
		if err := validateFileOrder(c, w.id, w.base, strings.TrimSuffix(w.base, "-file-proposals")+"-live"); err != nil {
			return approved, err
		}
	}
	if w.need.kind != "" {
		return approved, approveNeed(c, w, why, func() (bool, error) {
			if *yes {
				return true, nil
			}
			return ask(fmt.Sprintf("Approve it, and put it in %s? [y/N] ", strings.Join(w.scope, " and ")))
		})
	}
	if w.settled() || w.blocked() {
		return approved, nil
	}
	if first, then := w.notRun(); first != "" {
		return approved, fmt.Errorf("not approved: %s/%s has not run on %s yet, and %s waits for that. The approval is of what it does there, so nothing is there to approve. To run it there, which you or whoever made it can: %s. Nothing was approved or promoted", w.base, w.name, first, then, w.runFirst(first))
	}
	if w.invoke && !w.known() {
		return approved, fmt.Errorf("not approved: what %s/%s would change could not be read from the hub, and cub mini approve keeps what was read with the approval. Nothing was approved or promoted", w.base, w.name)
	}
	targets := w.headedFor()
	if !*yes {
		startingBefore(c, w)
		ok, err := ask(approveQuestion(targets))
		if err != nil {
			return approved, err
		}
		if !ok {
			fmt.Println("Nothing was approved.")
			return approved, nil
		}
	}
	in := w.approvalSpaces()
	claims := readClaims(w)
	if reviewed != nil {
		claims = readClaims(reviewDisplay(w))
	}
	for _, space := range in {
		approve := []string{"variant", "approve", space, "--change-order", w.base + "/" + w.name, "--note", why}
		for _, cl := range claims {
			approve = append(approve, "--claim", cl)
		}
		if slack != nil {
			for _, cl := range slackClaims(*slack) {
				approve = append(approve, "--claim", cl)
			}
		}
		if _, err := c.Run(approve...); err != nil {
			if strings.Contains(err.Error(), "approval failed") {
				return approved, fmt.Errorf("ConfigHub did not take your approval: only a person named as an approver for %s can approve this change, and %s is not one. Nothing was changed", spokenCopies(targets), c.Context)
			}
			return approved, hubError(err)
		}
	}
	approved = true
	if len(in) == 1 && in[0] == w.base {
		fmt.Printf("Approved %s/%s.\n", w.base, w.name)
	} else {
		// Said, since a person who looks for the approval looks in the
		// order's own Space first.
		fmt.Printf("Approved %s/%s. The approval is recorded in %s, the copy the order has already run in, which is where the hub reads it.\n", w.base, w.name, strings.Join(in, " and "))
	}
	if w.fileOrder == nil {
		// The starting values it showed are approved with it, before
		// anything delivers them.
		if err := coverStarting(c, w, why); err != nil {
			return approved, err
		}
	}
	if w.fileOrder != nil {
		if why := readAgain(c, w.base, w.name); why != "" {
			return approved, fmt.Errorf("%s", why)
		}
		app := strings.TrimSuffix(w.base, "-file-proposals")
		// The proposer's reason goes with the value, as cub mini set's does,
		// so that it is the value's reason in production, and in any copy.
		promote := []string{"variant", "promote", app + "-live", "--change-order", w.base + "/" + w.name, "--protect"}
		if strings.TrimSpace(w.description) != "" {
			promote = append(promote, "--change-desc", strings.TrimSpace(w.description))
		}
		if _, err := c.Run(promote...); err != nil {
			return approved, hubError(err)
		}
		fmt.Printf("Applied the reviewed change to %s-live.\n", app)
		fmt.Printf("Your working files on disk (such as .env) were left unchanged; run `cub mini pull %s --variant live --dir .` if you want to sync them.\n", app)
		return approved, nil
	}
	for _, space := range in {
		// cub mini promote reads again an approval in the order's own Space;
		// one recorded elsewhere is read again here.
		if space == w.base {
			continue
		}
		if why := readAgainIn(c, space, w.base, w.name); why != "" {
			return approved, fmt.Errorf("%s", why)
		}
	}
	for _, sp := range targets {
		if err := promote(cub, []string{sp, "--change-order", w.base + "/" + w.name}, true); err != nil {
			return approved, fmt.Errorf("approved, but %s did not take the change: %w", sp, err)
		}
	}
	return approved, nil
}

// Refuse is cub mini refuse: one change that waits, closed with the person's
// reason, so that it is never promoted and the agent that asked can read why.
func Refuse(cub string, args []string) error {
	return refuse(cub, args, nil)
}

func refuse(cub string, args []string, reviewed *waitingOrder) error {
	flags := words.NewFlags("refuse")
	reason := flags.String("reason", "", "why you refuse it, which the agent that asked can read")
	descAlias := flags.String("change-desc", "", "")
	names, err := parseAround(flags, args)
	if err != nil {
		return err
	}
	if err := applyReasonAlias(reason, descAlias, "--reason", "--change-desc"); err != nil {
		return err
	}
	if strings.TrimSpace(*reason) == "" {
		return fmt.Errorf("say why with --reason: the agent that asked reads it")
	}
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	w, err := chooseWaiting(c, names, "refuse")
	if err != nil {
		return err
	}
	if reviewed != nil {
		w.mask()
		if err := checkReview(c, *reviewed, w); err != nil {
			return err
		}
	}
	if _, err := c.Run("changeorder", "update", w.name, "--space", w.base, "--aborted-reason", *reason); err != nil {
		return hubError(err)
	}
	// Left for the plugin, so that the next agent here that finds the
	// refused value where production would take it is told the reason, even
	// where its own key cannot read the hub's refusals.
	var noted *journal.Refusal
	if r, ok := refusalOf(w.base, w.name, *reason, time.Now(), w.scope, w.refusable(), w.fileOrder != nil); ok && r.Production {
		if err := journal.NoteRefusal(r); err == nil {
			noted = &r
		}
	}
	fmt.Print(refusedSaid(w, *reason, noted))
	return nil
}

// refusable is what an order proposed, as a refusal keeps it: an upload's
// own lines, or a file proposal's settings. An order made with plain cub has
// neither.
func (w waitingOrder) refusable() []string {
	if w.fileOrder != nil {
		return refusedLines(w.fileOrder)
	}
	return w.proposes
}

// parseAround reads flags before and after the names, as people type them:
// cub mini approve api-live --yes.
func parseAround(flags *flag.FlagSet, args []string) ([]string, error) {
	var names []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return nil, err
		}
		if rest = flags.Args(); len(rest) == 0 {
			return names, nil
		}
		names = append(names, rest[0])
		rest = rest[1:]
	}
}

// chooseWaiting picks the one change that waits which the person named: by
// BASE/ORDER, by a Space it is headed for, by its base, or by the app's name;
// with nothing named, the only one there is.
func chooseWaiting(c cubclient.Client, names []string, verb string) (waitingOrder, error) {
	if len(names) > 1 {
		return waitingOrder{}, fmt.Errorf("cub mini %s takes one change order, as the app's name, BASE/ORDER, or the Space it is for", verb)
	}
	waiting, _, err := waitingNow(c)
	if err != nil {
		return waitingOrder{}, err
	}
	name := ""
	if len(names) == 1 {
		name = names[0]
	}
	return pickWaiting(waiting, name, verb)
}

// pickWaiting is chooseWaiting's choice among the orders that wait.
func pickWaiting(waiting []waitingOrder, name, verb string) (waitingOrder, error) {
	found := matchWaiting(waiting, name)
	switch {
	case len(waiting) == 0:
		return waitingOrder{}, fmt.Errorf("nothing is waiting for you")
	case len(found) == 1:
		return found[0], nil
	case len(found) == 0:
		return waitingOrder{}, fmt.Errorf("nothing waiting is for %s; cub mini waiting lists what is", name)
	}
	var b strings.Builder
	for _, w := range found {
		fmt.Fprintf(&b, "\n  cub mini %s %s/%s", verb, w.base, w.name)
	}
	what := "change orders wait"
	if name != "" {
		what += " for " + name
	}
	return waitingOrder{}, fmt.Errorf("%d %s; name one:%s", len(found), what, b.String())
}

// matchWaiting is the change orders that name picks: BASE/ORDER, a Space one is
// headed for, or its base; every one when name is empty. A name that picks
// none of those is taken as an app's: the orders from its base, or headed for
// its production copy. A Space's name comes first, so that a Space and an app
// that share a name pick what they did before apps could be named.
func matchWaiting(waiting []waitingOrder, name string) []waitingOrder {
	if name == "" {
		return waiting
	}
	var found []waitingOrder
	for _, w := range waiting {
		if w.base+"/"+w.name == name || w.base == name {
			found = append(found, w)
			continue
		}
		for _, sp := range w.scope {
			if sp == name {
				found = append(found, w)
				break
			}
		}
	}
	if len(found) > 0 || strings.Contains(name, "/") {
		return found
	}
	for _, w := range waiting {
		if w.forApp(name) {
			found = append(found, w)
		}
	}
	return found
}

// forApp says w waits for the app named app: it comes from one of the app's
// own Spaces (APP-base, APP-live for a delivery order, APP-file-proposals), or
// is headed for its production copy.
func (w waitingOrder) forApp(app string) bool {
	for _, own := range []string{"-base", "-live", "-file-proposals"} {
		if w.base == app+own {
			return true
		}
	}
	for _, sp := range w.scope {
		if sp == app+"-live" {
			return true
		}
	}
	return false
}

// show prints what w would change, as cub mini waiting does, without the
// commands.
func (w waitingOrder) show() {
	fmt.Println(w.title())
	w.printProvenance()
	for _, l := range w.requestLines() {
		fmt.Printf("  %s\n", l)
	}
	if l := w.unaskedLine(); l != "" {
		fmt.Printf("  %s\n", l)
	}
	if w.settled() {
		fmt.Printf("  Nothing is left to approve: %s has this change already. To close it: "+personCub()+" mini refuse %s/%s --reason \"Already there\"\n", spokenCopies(w.scope), w.base, w.name)
		return
	}
	if w.blocked() {
		fmt.Println("  It cannot be applied as it is: a later change already took part of it. cub mini waiting says what is left, and how to apply that.")
		return
	}
	w.printChanges()
}

// blocked says a later promotion took part of what w holds, so the hub will not
// promote it as it is.
func (w waitingOrder) blocked() bool {
	for j := range w.scope {
		if len(w.leftOf(j)) > 0 {
			return true
		}
	}
	return false
}

// approveQuestion is what cub mini approve asks before it approves an order.
func approveQuestion(targets []string) string {
	return fmt.Sprintf("Approve it, and put it in %s now? [y/N] ", spokenCopies(targets))
}

// noAnswer is ask's error when the terminal closed before anyone answered.
type noAnswer struct{}

func (noAnswer) Error() string {
	return "nothing was approved: nobody answered. Once you have read the above, run the command again with --yes"
}

// ask asks the person, at a terminal, and refuses to guess when there is none.
func ask(question string) (bool, error) {
	if !aTerminal() {
		if os.Getenv("CLAUDECODE") != "" || os.Getenv("CLAUDE_CODE_ENTRYPOINT") != "" || strings.Contains(os.Getenv("CUB_CONFIG"), "agent-arrival") {
			return false, fmt.Errorf("nothing was approved: production approval is person-only. Give the approve command above to the owner to run in their own terminal")
		}
		return false, fmt.Errorf("nothing was approved: there is no terminal here to ask you. Once you have read the above, run the command again with --yes")
	}
	fmt.Print(question)
	answer, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && strings.TrimSpace(answer) == "" {
		// Nothing came: a terminal closed before anyone answered, and
		// nobody is there to say yes.
		fmt.Println()
		return false, noAnswer{}
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes", nil
}
