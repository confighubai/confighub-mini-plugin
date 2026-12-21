package promote

import (
	"encoding/json"
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// Program names the test helper in its help.
const Program = "native-promotion-acceptance update --app APP.json"

const help = `Test tooling, not a product command. Each step is a cub command a person can run.
Take a provider update into this app's environments and keep each one's choices.
  review            Show what every environment would take and what it keeps. Writes nothing.
  rollout [REASON]  Review, then roll out exactly that review, one environment at a time.
                    --approved HASH rolls out only if the review still has that hash.
  ui                The same review with one Roll out button (--listen 127.0.0.1:5195).
  snapshot NAME REASON --to-config DIR --to-context CONTEXT
                    Save a private copy of the app's configuration, adopted provider
                    baseline and recorded reasons in another hub of yours. A copy only:
                    it does not synchronize, deliver or move authority.
  handback DIR      Copy each environment's released configuration to your own registry and
                    write the Argo Applications and readable configuration into DIR for your
                    Git. Afterwards the hub is not needed to run or change the app.
The hub does the merge and enforces the reviewed plan. When the provider named
the change with a ChangeOrder, the hub records progress on it. A stopped rollout
is continued by running the same command again.
`

// Command is a test helper that strings the cub commands of an update together.
func Command(args []string) error {
	flags := words.NewFlags("update")
	file := flags.String("app", "", "app description")
	order := flags.String("change-order", "", "provider change to take; default is the newest open one")
	approved := flags.String("approved", "", "roll out only this reviewed hash")
	listen := flags.String("listen", "127.0.0.1:5195", "address for ui")
	toConfig := flags.String("to-config", "", "snapshot: your own cub credential directory for the hub that receives the copy")
	toContext := flags.String("to-context", "", "snapshot: the named cub context of that hub")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	rest := flags.Args()
	if len(rest) == 0 || rest[0] == "help" {
		fmt.Print("Usage: " + Program + " COMMAND\n" + help)
		return nil
	}
	// Flags may also follow the command. Without this, "rollout --approved HASH"
	// would take the flag as the reason and never check the hash.
	command := rest[0]
	if err := words.Parse(flags, rest[1:]); err != nil {
		return err
	}
	rest = append([]string{command}, flags.Args()...)
	for _, arg := range rest[1:] {
		if strings.HasPrefix(arg, "-") {
			return fmt.Errorf("put %s before any reason or directory", arg)
		}
	}
	if limit := map[string]int{"review": 1, "rollout": 2, "ui": 1, "handback": 2, "snapshot": 3}[command]; limit > 0 && len(rest) > limit {
		return fmt.Errorf("unexpected argument %q; see help", rest[limit])
	}
	if *file == "" {
		return fmt.Errorf("--app APP.json is required")
	}
	a, err := Load(*file)
	if err != nil {
		return err
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	switch rest[0] {
	case "review":
		r, err := a.Review(*order)
		if err != nil {
			return err
		}
		return out.Encode(map[string]any{"review": r, "hash": r.Hash(), "pending": r.Pending()})
	case "rollout":
		r, err := a.Review(*order)
		if err != nil {
			return err
		}
		if *approved != "" && *approved != r.Hash() {
			return fmt.Errorf("the review changed since it was approved; review again")
		}
		reason := r.Description
		if len(rest) > 1 {
			reason = rest[1]
		}
		if reason == "" {
			reason = "Take the provider update; keep each environment's choices"
		}
		results, err := a.RollOut(r, r.Hash(), reason, func(phase string) { fmt.Fprintln(os.Stderr, phase) })
		_ = out.Encode(map[string]any{"review": r, "hash": r.Hash(), "results": results, "completed": err == nil})
		return err
	case "snapshot":
		if len(rest) != 3 || *toConfig == "" || *toContext == "" {
			return fmt.Errorf("snapshot NAME REASON --to-config DIR --to-context CONTEXT")
		}
		copied, err := a.Snapshot(cubclient.Client{Cub: a.Cub, Config: *toConfig, Context: *toContext}, rest[1], rest[2])
		_ = out.Encode(map[string]any{"copied": copied, "completed": err == nil})
		return err
	case "handback":
		if len(rest) != 2 {
			return fmt.Errorf("handback DIR")
		}
		if a.Target == nil {
			return fmt.Errorf("handback needs --app APP.json, which says where your registry and cluster are")
		}
		handed, err := a.HandBack(rest[1])
		_ = out.Encode(map[string]any{"handedBack": handed, "completed": err == nil})
		return err
	case "ui":
		return a.Serve(*listen, *order)
	}
	return fmt.Errorf("unknown command %q; see help", rest[0])
}

// FromSpaces describes an app from the hub's own records: the named
// environments, and the Space the first one was made from.
func FromSpaces(cub string, stages []string) (App, error) {
	a := App{Format: Format, Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: os.Getenv("CUB_CONTEXT"), Stages: stages}
	if a.Config == "" || a.Context == "" {
		return a, fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	for i := range a.Stages {
		a.Stages[i] = strings.TrimSpace(a.Stages[i])
	}
	c := a.hub()
	space, err := c.Object("Space", "space", "get", a.Stages[0])
	if err != nil {
		return a, err
	}
	annotations, _ := space["Annotations"].(map[string]any)
	upstream, _ := annotations["UpstreamSpaceID"].(string)
	if upstream == "" {
		return a, fmt.Errorf("%s was not made from another Space, so there is nothing to take an update from", a.Stages[0])
	}
	base, err := c.Object("Space", "space", "get", upstream)
	if err != nil {
		return a, err
	}
	a.Base = cubclient.String(base, "Slug")
	a.Name = a.Base
	// Every Space is previewed before any is changed. A Space made from another
	// in the same list would be previewed against that Space as it is now, and
	// then found to have nothing to take, so a chain is promoted one link at a time.
	ids := map[string]string{cubclient.String(space, "SpaceID"): a.Stages[0]}
	for _, name := range a.Stages[1:] {
		sp, err := c.Object("Space", "space", "get", name)
		if err != nil {
			return a, err
		}
		up, _ := object(sp, "Annotations")["UpstreamSpaceID"].(string)
		if from, ok := ids[up]; ok {
			return a, fmt.Errorf("%s is made from %s, which this command also updates, so what %s would take cannot be shown yet. Promote %s first, then %s", name, from, name, from, name)
		}
		ids[cubclient.String(sp, "SpaceID")] = name
	}
	return a, a.Validate()
}

func printReview(r Review, hint string) {
	fmt.Printf("%s, from %s\n", strings.Join(spacesOf(r), ", "), r.App)
	if r.ChangeOrder != "" {
		fmt.Printf("Change: %s (%s) %s\n", r.ChangeOrder, r.State, r.Description)
	}
	for _, s := range r.Stages {
		fmt.Printf("\n%s\n", s.Space)
		if s.Action == "Unchanged" {
			fmt.Println("  Already up to date.")
			continue
		}
		printStage(s)
	}
	if !r.Pending() {
		fmt.Println("\nNothing to take.")
		return
	}
	fmt.Printf("\nNothing has been changed. To take exactly this:\n  %s\n", hint)
	if r.Losing() {
		fmt.Println("It loses the values marked \"you lose\": the update takes out what holds them. Promoting refuses until\nyou add --drop-kept to say that is meant; set them again afterwards with cub mini set if they still apply.")
	}
}

// isStarterSpace says a Space is where starters are kept, which no VM or
// cluster takes settings from.
func isStarterSpace(space string) bool { return strings.HasPrefix(space, "starters-") }

func printResults(r Review, results []StageResult, completed, approving bool) {
	unchecked := false
	for _, s := range results {
		state := "already up to date"
		if s.Promoted {
			state = "updated"
		}
		line := fmt.Sprintf("%s: %s, release %d published", s.Space, state, s.Release.ReleaseNum)
		if s.Unpublished && (approving || isStarterSpace(s.Space)) {
			// Approval reports the update. Starter Spaces also have no runtime.
			line = fmt.Sprintf("%s: %s", s.Space, state)
		} else if s.Unpublished {
			line = fmt.Sprintf("%s: %s. No cluster or service takes its settings from ConfigHub yet", s.Space, state)
		}
		switch {
		case s.Running != nil:
			line += ", checked running"
		case s.Reported != "":
			line += ", running (" + s.Reported + ")"
		case !s.Unpublished:
			unchecked = true
		}
		fmt.Println(line)
	}
	// Without a report, the runtime is unknown. A VM may already be pulling
	// on its read-only key, even though no cluster release target is set.
	// The app is named by its base, as in notes-base.
	app := strings.TrimSuffix(r.App, "-base")
	if completed && r.ChangeOrder != "" && len(results) > 0 {
		space := results[len(results)-1].Space
		if approving {
			fmt.Printf("To see the approval and what was reviewed: cub mini receipts %s\n", space)
		} else {
			fmt.Printf("To see who asked for this change, who approved it and what they read: cub mini receipts %s\n", space)
		}
	}
	for _, s := range results {
		if !approving && completed && s.Unpublished && s.Running == nil && s.Reported == "" && app != "" && strings.HasPrefix(s.Space, app+"-") && !isStarterSpace(s.Space) {
			variant := strings.TrimPrefix(s.Space, app+"-")
			fmt.Printf("ConfigHub is not told whether a service runs %s's settings. To have a service on another machine, such as a VM, take them: cub mini pull-key %s-%s %s --variant %s, which prints what to run there. For a cluster on this machine: cub cluster up --space %s.\n", s.Space, app, variant, app, variant, s.Space)
			break
		}
	}
	if completed && unchecked {
		// Without cluster details nothing waited for delivery, so say so plainly.
		fmt.Println("Promoted and published. Nothing reports delivery to this hub for these Spaces, so whether they are running the update was not checked, and a later Space did not wait for an earlier one.")
	} else if completed && r.Losing() {
		fmt.Println("Done. The values the preview listed as lost are gone; every other protected value was kept.")
	} else if completed {
		fmt.Println("Done. Each copy kept its own values.")
	} else {
		fmt.Println("Stopped before finishing. Spaces not listed above were not completed; run the same command again to continue.")
	}
}

func spacesOf(r Review) []string {
	out := []string{}
	for _, s := range r.Stages {
		out = append(out, s.Space)
	}
	return out
}

// Mini is "cub mini promote". It takes the same flags as "cub variant promote"
// where they mean the same thing, and adds only what that command lacks: several
// Spaces in order, the values in the preview, and publishing each Release.
func Mini(cub string, args []string) error {
	return promote(cub, args, false)
}

func promote(cub string, args []string, approving bool) error {
	flags := words.NewFlags("promote")
	dry := flags.Bool("dry-run", false, "preview what each Space would take and keep; change nothing")
	expected := flags.String("expected-plan", "", "the Plan a --dry-run printed; nothing is written if the promotion would now differ")
	order := flags.String("change-order", "", "change order to promote; default is the newest open one")
	reason := flags.String("change-desc", "", "change description recorded on what the promotion writes")
	output := flags.String("o", "", "json for structured output")
	file := flags.String("app", "", "")
	dropKept := flags.Bool("drop-kept", false, "take an update that removes values kept here, losing them")
	// Taken as cub mini approve takes it, and changing nothing: promote never
	// asks before it runs, so there is nothing for --yes to answer.
	flags.Bool("yes", false, "changes nothing: promote does not ask before it promotes. --dry-run shows what it would do first")
	var spaces []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		spaces = append(spaces, strings.Split(rest[0], ",")...)
		rest = rest[1:]
	}
	var a App
	var err error
	switch {
	case *file != "":
		a, err = Load(*file)
	case len(spaces) > 0:
		a, err = FromSpaces(cub, spaces)
	default:
		err = fmt.Errorf("name the Space to promote, or several in the order to promote them")
	}
	if err != nil {
		return err
	}
	if *order == "" && len(a.Stages) == 1 {
		// A copy behind an approval is never promoted here: what it lags the
		// base by is proposed, as a change order the person approves.
		if wf, err := approvalWorkflow(a.hub(), a.Stages[0]); err == nil && wf != "" {
			return promoteGated(a.hub(), strings.TrimSuffix(a.Base, "-base"), a.Stages[0], strings.TrimSpace(*reason), *dry)
		}
	}
	if *order == "" && len(a.Stages) == 1 && a.ownOrder(a.Stages[0]) {
		// The Component takes changes only by change order, for an approval
		// elsewhere; a variant with no approval of its own still takes the base.
		if *dry {
			fmt.Printf("%s takes changes only by change order. Without --dry-run, this makes one for it, under a workflow that waits for nothing, and promotes it.\n", a.Stages[0])
			return nil
		}
		made, workflow, err := a.orderFor(a.Stages[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "%s takes changes only by change order: made %s/%s, under workflows/%s, which waits for nothing.\n", a.Stages[0], a.Base, made, workflow)
		*order = made
	}
	r, err := a.Review(*order)
	if err != nil {
		return err
	}
	// One Plan per Space, in order. Each is the Plan "cub variant promote
	// SPACE --squash --dry-run" returns, so nothing here is a value of our own.
	plans := []string{}
	for _, s := range r.Stages {
		plans = append(plans, s.Plan)
	}
	plan := strings.Join(plans, ",")
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	if *dry {
		if *output == "json" {
			return out.Encode(map[string]any{"DryRun": true, "Plan": plan, "Pending": r.Pending(), "Review": r})
		}
		printReview(r, fmt.Sprintf("cub mini promote %s --expected-plan %s --change-desc \"REASON\"", strings.Join(a.Stages, " "), plan))
		return nil
	}
	if *expected != "" && *expected != plan {
		return fmt.Errorf("the promotion no longer matches the plan that was previewed; preview it again")
	}
	if r.Losing() && !*dropKept {
		var lost []string
		for _, s := range r.Stages {
			for _, u := range s.Units {
				for _, k := range u.Lost {
					lost = append(lost, fmt.Sprintf("%s %s = %s", s.Space, Named(k.Resource, k.Path), k.Yours))
				}
			}
		}
		return fmt.Errorf("nothing was changed: the update takes out what holds values kept here, and the hub would not keep them (%s). See them with --dry-run; to take it anyway, add --drop-kept", strings.Join(lost, "; "))
	}
	if r.ChangeOrder != "" {
		// What the approver read must still be what the promotion would change.
		if why := readAgain(a.hub(), a.Base, r.ChangeOrder); why != "" {
			return fmt.Errorf("%s", why)
		}
	}
	if *reason == "" {
		*reason = r.Description
	}
	if *reason == "" {
		*reason = "Promote from upstream; keep each Space's protected values"
	}
	results, err := a.RollOut(r, r.Hash(), *reason, func(phase string) { fmt.Fprintln(os.Stderr, phase) })
	if *output == "json" {
		_ = out.Encode(map[string]any{"Plan": plan, "Results": results, "Completed": err == nil})
		return err
	}
	printResults(r, results, err == nil, approving)
	return err
}

// shown lays out a value of several lines under the first, and leaves out the
// comments the hub carries as fields of their own.
func shown(v string) string {
	var lines []string
	for _, l := range strings.Split(v, "\n") {
		if !strings.Contains(l, "$comment$") {
			lines = append(lines, l)
		}
	}
	// A value the size of a CRD's schema says nothing at this length. All of it
	// is in the --dry-run --o json output.
	if len(lines) > longValue {
		lines = append(lines[:longValue-1:longValue-1], fmt.Sprintf("(and %d more lines)", len(lines)-longValue+1))
	}
	return strings.Join(lines, "\n"+strings.Repeat(" ", 49))
}

// longValue is how many lines of a value are shown.
const longValue = 6

// printStage prints what one Space would take and what it would keep.
func printStage(s StageReview) {
	unchanged := 0
	for _, u := range s.Units {
		for _, ch := range u.Changes {
			// A comment in the file is carried as a field of its own. It is not
			// a value anyone decides on.
			if strings.Contains(ch.Path, "$comment$") {
				continue
			}
			switch {
			case journal.Credential(ch.Path, ch.From, ch.To):
				// Its value is not shown, as the record keeps none.
				fmt.Printf("  changes    %-34s a credential; its value is not shown\n", Named(ch.Resource, ch.Path))
			case ch.From == "":
				fmt.Printf("  new        %-34s %s\n", Named(ch.Resource, ch.Path), shown(ch.To))
			case ch.To == "":
				fmt.Printf("  removed    %-34s was %s\n", Named(ch.Resource, ch.Path), shown(ch.From))
			default:
				fmt.Printf("  changes    %-34s %s → %s\n", Named(ch.Resource, ch.Path), shown(ch.From), shown(ch.To))
			}
		}
		for _, k := range u.Kept {
			// The reason beside a kept value is kept with it, and said there.
			if strings.Contains(k.Path, "$comment$") {
				continue
			}
			offered := "offered: " + k.Offered
			if k.OfferedRemoved {
				offered = "the update removes it"
			}
			if k.Removed {
				fmt.Printf("  you keep   %-34s removed here   (%s)\n", Named(k.Resource, k.Path), offered)
			} else {
				fmt.Printf("  you keep   %-34s yours: %s   (%s)\n", Named(k.Resource, k.Path), k.Yours, offered)
			}
		}
		for _, k := range u.Lost {
			fmt.Printf("  you lose   %-34s yours: %s   (the update removes what holds it, and the hub does not keep it)\n", Named(k.Resource, k.Path), k.Yours)
			if k.Reason != "" {
				fmt.Printf("             kept because: %s\n", k.Reason)
			}
			if k.MovedTo != "" {
				fmt.Printf("             the update moves it to the Unit %s: set it again there with cub mini set ... --unit %s\n", k.MovedTo, k.MovedTo)
			}
		}
		if len(u.Changes)+len(u.Kept) > 0 {
			continue
		}
		// A component split into one Unit per resource has many Units an update does not touch.
		if u.Action == "Unchanged" {
			unchanged++
			continue
		}
		fmt.Printf("  %s: %s\n", u.Unit, u.Action)
	}
	if unchanged > 0 {
		fmt.Printf("  %s unchanged\n", words.Count(unchanged, "other Unit"))
	}
	for _, line := range inShort(s) {
		fmt.Println(line)
	}
}

// inShort is what a person needs in order to decide on a later version with
// many changes: a chart's can run to thousands of lines, and what is kept would
// otherwise scroll away. It comes last, beside the question. A short list needs
// none.
func inShort(s StageReview) []string {
	listed, counted, units := 0, 0, 0
	var images, kept, lost []string
	for _, u := range s.Units {
		changed := false
		for _, ch := range u.Changes {
			if strings.Contains(ch.Path, "$comment$") {
				continue
			}
			listed += 1 + strings.Count(shown(ch.From), "\n") + strings.Count(shown(ch.To), "\n")
			counted++
			changed = true
			if (ch.Path == "image" || strings.HasSuffix(ch.Path, ".image")) && ch.From != "" && ch.To != "" {
				images = append(images, fmt.Sprintf("    %s → %s", ch.From, ch.To))
			}
		}
		if changed {
			units++
		}
		for _, k := range u.Kept {
			if strings.Contains(k.Path, "$comment$") {
				continue
			}
			listed++
			counted++
			switch {
			case k.Removed:
				kept = append(kept, fmt.Sprintf("    %s: removed here", Named(k.Resource, k.Path)))
			case k.OfferedRemoved:
				kept = append(kept, fmt.Sprintf("    %s: %s (the update removes it)", Named(k.Resource, k.Path), k.Yours))
			default:
				kept = append(kept, fmt.Sprintf("    %s: %s (offered: %s)", Named(k.Resource, k.Path), k.Yours, firstLine(k.Offered)))
			}
		}
		for _, k := range u.Lost {
			listed++
			counted++
			lost = append(lost, fmt.Sprintf("    %s: %s", Named(k.Resource, k.Path), k.Yours))
		}
	}
	if listed < shortList {
		return nil
	}
	lines := []string{"", fmt.Sprintf("  In short: %s changing in %s.", words.Count(counted, "value"), words.Count(units, "Unit"))}
	if len(images) > 0 {
		lines = append(lines, "  Images:")
		lines = append(lines, images...)
	}
	if len(kept) > 0 {
		lines = append(lines, "  Yours, kept:")
		lines = append(lines, kept...)
	}
	if len(lost) > 0 {
		lines = append(lines, "  Yours, lost:")
		lines = append(lines, lost...)
	}
	return lines
}

// shortList is how many lines of a list fit on a screen without a summary.
const shortList = 20

func firstLine(v string) string {
	line, _, _ := strings.Cut(v, "\n")
	return line
}
