package hub

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

// copyRecord writes the record of what agents changed in this folder's files
// into the hub cub is using, a confighub-mini or a ConfigHub: each file a Component,
// its base the file as it was before the first recorded change, and each
// recorded change a revision of its local variant, described by its reason,
// its request, or how it was changed outside an agent session. Copying again
// writes only the changes recorded since.
func copyRecord(cub string, args []string) error {
	journal.CountFlow("M2")
	flags := words.NewFlags("copy")
	flags.Bool("from-record", true, "copy the record of what agents changed in this folder's files")
	dir := flags.String("dir", "", "the folder (default: the Git repository or folder you are in)")
	space := flags.String("space", "", "local ConfigHub Space to read decisions and locks from (defaults to CONFIGHUB_SPACE if set)")
	dry := flags.Bool("dry-run", false, "say what would be written, and write nothing")
	var only []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		only = append(only, strings.Split(rest[0], ",")...)
		rest = rest[1:]
	}
	restoreSpace, err := journal.WithSpace(*space)
	if err != nil {
		return err
	}
	defer restoreSpace()
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if !*dry && (config == "" || context == "") {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	cwd := *dir
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}
	project := journal.Project(cwd)
	if !*dry {
		if err := journal.NoticeOutside(project); err != nil {
			return err
		}
	}
	files := journal.RecordHistory(project)
	clusterOnly := journal.ClusterOnly(project)
	// What the turns an agent made in the hub with its own key cost goes
	// there with the person's key, beside what they made.
	carryPendingCosts(cubclient.Client{Cub: cub, Config: config, Context: context}, project, *dry)
	if len(files) == 0 && len(clusterOnly) == 0 {
		if len(journal.MCPChanges(project)) == 0 && len(journal.ListLocks(project)) == 0 {
			fmt.Printf("No record of an agent changing configuration in %s.\n", project)
		}
		return nil
	}
	if len(clusterOnly) > 0 {
		fmt.Println("Set on a cluster, and not copied, because no file in this folder describes what they belong to:")
		for _, l := range clusterOnly {
			fmt.Printf("  %s\n", l)
		}
	}
	want := map[string]bool{}
	for _, o := range only {
		want[o] = true
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	for _, f := range files {
		component := componentFor(project, f.File)
		if len(want) > 0 && !want[component] && !want[f.File] {
			continue
		}
		fmt.Printf("%s, as %s:\n", f.File, component)
		if ok, why := journal.Keepable(f.KeepFile); !ok {
			fmt.Printf("  not copied: %s\n", why)
			continue
		}
		through := journal.CopiedThrough(project, context, component)
		var steps []journal.RecordStep
		for _, st := range f.Steps {
			if st.At.After(through) {
				steps = append(steps, st)
			}
		}
		if len(steps) == 0 {
			fmt.Println("  nothing recorded since it was last copied")
			continue
		}
		if *dry {
			if through.IsZero() {
				fmt.Printf("  would make %s-base, the file as it was before the first recorded change, and %s-local\n", component, component)
			}
			for _, st := range steps {
				for _, v := range st.Values {
					fmt.Printf("  would set %s %s → %s: %s\n", v.Path, v.Old, v.New, journal.ChangeDesc(st, v))
				}
				if st.Cost != nil {
					fmt.Printf("  would keep the turn's model use with what it sets: %s\n", st.Cost.Line())
				}
			}
			continue
		}
		_, err := c.Run("space", "get", component+"-local")
		switch {
		case err == nil && through.IsZero():
			fmt.Printf("  not copied: %s is already in this hub, and not from this record; it may have been kept there as the agent worked\n", component)
			continue
		case err != nil:
			// New here, or removed since it was copied: the whole history.
			steps = f.Steps
			masked, why := makeComponent(c, component, f.KeepFile, "As "+f.File+" was before the first recorded change")
			if why != "" {
				fmt.Printf("  not copied: %s\n", why)
				continue
			}
			if len(masked) > 0 {
				fmt.Printf("  copied without its credentials, which a person sets in the hub: %s\n", strings.Join(masked, ", "))
			}
			// Made from this record, though nothing of it is set yet.
			if err := journal.NoteCopied(project, context, component, steps[0].At.Add(-time.Nanosecond)); err != nil {
				return err
			}
		}
		// Copying again starts after the last change written in full; one the
		// hub refused is tried again then.
		set, left, refused := 0, []string{}, false
		var costs []string
		for _, st := range steps {
			// The turn's model use goes with the revisions it made, once a
			// turn, however many values it set.
			var before map[string]int
			if st.Cost != nil {
				before = promote.UnitHeads(c, component+"-local")
			}
			for _, v := range st.Values {
				words, why := journal.SetArgsTo(f.KeepFile, v)
				if why == "" {
					err := promote.Set(cub, append(append([]string{component}, words...), "--variant", "local", "--change-desc", journal.ChangeDesc(st, v)))
					if err != nil {
						why, refused = firstLine(err), true
					}
				}
				if why != "" {
					left = append(left, v.Path+" ("+why+")")
					continue
				}
				set++
			}
			if st.Cost != nil {
				moved := promote.Moved(before, promote.UnitHeads(c, component+"-local"))
				if note, err := promote.AttachCost(c, component+"-local", moved, *st.Cost); err != nil {
					costs = append(costs, err.Error())
				} else if note != "" {
					costs = append(costs, "a turn of session "+st.Session+": "+note)
				}
			}
			if !refused {
				if err := journal.NoteCopied(project, context, component, st.At); err != nil {
					return err
				}
			}
		}
		fmt.Printf("  %s written to %s-local, each with its reason or request\n", words.Count(set, "change"), component)
		if len(left) > 0 {
			fmt.Printf("  not written: %s\n", strings.Join(left, ", "))
		}
		for _, l := range costs {
			fmt.Printf("  model use: %s\n", l)
		}
	}
	return nil
}

var (
	toHubStdinIsTTY = defaultToHubStdinIsTTY
	toHubPromptIO   = defaultToHubPromptChoice
	toHubCloudLogin = defaultToHubCloudLogin
)

func defaultToHubStdinIsTTY() bool {
	return stdinIsTerminal()
}

func defaultToHubPromptChoice(out io.Writer) (string, error) {
	fmt.Fprintln(out, "No ConfigHub Hub is active yet. Where should this Space go?")
	fmt.Fprintln(out, "  [1] Sign in to Cloud Hub (cub auth login — shared Spaces, team locks & HTTP 403 prod gates)")
	fmt.Fprintln(out, "  [2] Start an offline Local Hub on this Mac (cub server local up — solo eval, no SaaS)")
	fmt.Fprintln(out, "  [q] Stay in Zero Hub for now (preview only)")
	fmt.Fprint(out, "Choose [1/2/q]: ")
	var ans string
	if _, err := fmt.Fscanln(os.Stdin, &ans); err != nil {
		fmt.Fprintln(out)
		return "q", nil
	}
	return strings.ToLower(strings.TrimSpace(ans)), nil
}

func defaultToHubCloudLogin(cub, config string) error {
	cmd := exec.Command(cub, "auth", "login")
	cmd.Env = append(os.Environ(), "CUB_CONFIG="+config)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// toHub is cub agent push / cub local to-hub: the record of what agents
// changed in this Space or folder, promoted into Local Hub or Cloud Hub.
// When no Hub is active yet, --local starts Local Hub, --cloud runs
// `cub auth login`, and an interactive terminal offers a 1-choice bridge.
func toHub(args []string) error {
	flags := words.NewAgentFlags("push")
	context := flags.String("context", "", "the cub context of the hub (default: your current one)")
	yes := flags.Bool("yes", false, "write the record; without it, say what would be written")
	wantLocal := flags.Bool("local", false, "if no hub is active, start a free Local Hub (cub server local up)")
	wantCloud := flags.Bool("cloud", false, "if no hub is active, sign in to Cloud Hub (cub auth login)")
	dir := flags.String("dir", "", "the folder (default: the Git repository or folder you are in)")
	space := flags.String("space", "", "local ConfigHub Space to read decisions and locks from (defaults to CONFIGHUB_SPACE if set)")
	counts := flags.Bool("flow-counts", false, "load which days each flow was used on this machine, instead of the record")
	usage := flags.Bool("usage", false, "the old name of --flow-counts, for this release only")
	shareSetup := flags.Bool("share-setup", false, "add teammate plugin offer (.claude/settings.json) and agent instructions (AGENTS.md) to this repository (requires --yes)")
	applyGuards := flags.Bool("apply-guards", false, "also apply promoted field locks as server-side cub unit set-guard rules on an explicit target Space and Unit")
	guardSpace := flags.String("guard-space", "", "target Space for --apply-guards (required with --apply-guards; never inferred)")
	guardUnit := flags.String("guard-unit", "", "target Unit for --apply-guards (required with --apply-guards; never inferred)")
	guardResource := flags.String("guard-resource", "", "target resource inside --guard-unit as RESOURCE_NAME or RESOURCE_TYPE:RESOURCE_NAME (auto-resolved to NoSchema:NoName for AppConfig/* units; required for multi-resource toolchains)")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	if *wantLocal && *wantCloud {
		return fmt.Errorf("choose either --local or --cloud, not both")
	}
	if *wantLocal && os.Getenv("CUB_NO_LOCAL_HUB") == "1" {
		return fmt.Errorf("Local Hub is disabled in this environment (CUB_NO_LOCAL_HUB=1); use Cloud Hub instead (cub agent push --cloud)")
	}
	restoreSpace, err := journal.WithSpace(*space)
	if err != nil {
		return err
	}
	defer restoreSpace()
	if *applyGuards {
		if strings.TrimSpace(*guardSpace) == "" {
			if active := strings.TrimSpace(journal.ActiveSpace()); active != "" {
				*guardSpace = active
			}
		}
		if strings.TrimSpace(*guardSpace) == "" || strings.TrimSpace(*guardUnit) == "" {
			return fmt.Errorf("--apply-guards requires explicit --guard-space <space> (or --space <space>) and --guard-unit <unit>")
		}
	}
	if *shareSetup {
		return shareRepoSetup(*dir, *yes, os.Stdout)
	}
	config, err := personConfig()
	if err != nil {
		return err
	}
	name, server := "", ""
	selfPath, _ := os.Executable()
	cub := findRealCub(selfPath, os.Getenv("PATH"), config)
	if cub == "" {
		if c, lerr := exec.LookPath("cub"); lerr == nil && !sameExecutable(c, selfPath) {
			cub = c
		}
	}
	if cub != "" {
		name, server, err = hubForRecord(cub, config, *context)
	} else {
		err = errNoHubYet
	}
	// Interactive bridge when a human runs `cub agent push` in Zero Hub mode
	// without specifying --local, --cloud, --context, or --yes.
	if err == errNoHubYet && *context == "" && !*wantLocal && !*wantCloud && !*yes && toHubStdinIsTTY() {
		choice, perr := toHubPromptIO(os.Stdout)
		if perr != nil {
			return perr
		}
		switch choice {
		case "1", "cloud":
			*wantCloud = true
			*yes = true
		case "2", "local":
			*wantLocal = true
			*yes = true
		}
	}
	switch {
	case err == errNoHubYet && *context == "" && *wantCloud && !*yes:
		fmt.Println("No hub is active yet. With --cloud --yes, this signs in to Cloud Hub (cub auth login) and promotes what follows:")
		if *counts || *usage {
			fmt.Println("Nothing was written. To sign in and write it: cub agent push --cloud --flow-counts --yes")
			return nil
		}
		rest := []string{"--from-record", "--dry-run"}
		if *dir != "" {
			rest = append(rest, "--dir", *dir)
		}
		if err := copyRecord("", rest); err != nil {
			return err
		}
		if err := mcpToHub("", *dir, "", false); err != nil {
			return err
		}
		if err := locksToHub("", *dir, "", false); err != nil {
			return err
		}
		if *applyGuards {
			if err := applyLockGuards("", *dir, *guardSpace, *guardUnit, *guardResource, false); err != nil {
				return err
			}
		}
		fmt.Println("Nothing was written. To sign in to Cloud Hub and push: cub agent push --cloud --yes")
		return nil
	case err == errNoHubYet && *context == "" && *wantCloud && *yes:
		if cub == "" {
			if _, derr := ensureOpenSourceTools(config, false, false, os.Stdout); derr != nil {
				return fmt.Errorf("Cloud Hub requires the cub CLI (%w): curl -fsSL https://hub.confighub.com/cub/install.sh | sh && cub plugin install confighubai/confighub-mini-plugin", derr)
			}
			cub = findRealCub(selfPath, os.Getenv("PATH"), config)
		}
		if cub == "" {
			return fmt.Errorf("Cloud Hub requires the cub CLI: curl -fsSL https://hub.confighub.com/cub/install.sh | sh && cub plugin install confighubai/confighub-mini-plugin")
		}
		if err := toHubCloudLogin(cub, config); err != nil {
			return fmt.Errorf("Cloud Hub sign-in failed: %w", err)
		}
		if refreshed := findRealCub(selfPath, os.Getenv("PATH"), config); refreshed != "" {
			cub = refreshed
		}
		name, server, err = hubForRecord(cub, config, "")
		if err != nil {
			return fmt.Errorf("signed in to Cloud Hub, but no active context was found: %w", err)
		}
		fmt.Printf("Signed in to Cloud Hub: %s, at %s.\n", name, server)
	case err == errNoHubYet && *context == "" && !*yes:
		// A dry run downloads and starts nothing: it says what --yes would.
		fmt.Println(noHubDrySaid)
		if *counts || *usage {
			fmt.Println("Nothing was written. To start the hub and write it: cub agent push --flow-counts --yes")
			return nil
		}
		rest := []string{"--from-record", "--dry-run"}
		if *dir != "" {
			rest = append(rest, "--dir", *dir)
		}
		if err := copyRecord("", rest); err != nil {
			return err
		}
		if err := mcpToHub("", *dir, "", false); err != nil {
			return err
		}
		if err := locksToHub("", *dir, "", false); err != nil {
			return err
		}
		if *applyGuards {
			if err := applyLockGuards("", *dir, *guardSpace, *guardUnit, *guardResource, false); err != nil {
				return err
			}
		}
		spaceFlag := ""
		if sp := strings.TrimSpace(journal.ActiveSpace()); sp != "" {
			spaceFlag = " --space " + sp
		}
		fmt.Println("Nothing was written. Preview only (Zero Hub).")
		fmt.Printf("Cloud Hub:   cub agent push --cloud%s --yes\n", spaceFlag)
		if spaceFlag != "" {
			fmt.Printf("  (+ server guards: add --apply-guards%s --guard-unit <unit>)\n", spaceFlag)
		} else {
			fmt.Printf("  (+ server guards: add --apply-guards --guard-space <space> --guard-unit <unit>)\n")
		}
		fmt.Printf("Local Hub:   cub agent push --local%s --yes (offline Mac eval, no SaaS)\n", spaceFlag)
		return nil
	case err == errNoHubYet && *context == "":
		if cub, name, err = localHub(config, "to-hub", os.Stdout); err != nil {
			return err
		}
		fmt.Printf("No hub was reachable, so a hub was started on this machine for the record: %s.\n", name)
	case err != nil:
		return err
	default:
		fmt.Printf("The hub your cub is signed in to: %s, at %s.\n", name, server)
	}
	if err := os.Setenv("CUB_CONFIG", config); err != nil {
		return err
	}
	if err := os.Setenv("CUB_CONTEXT", name); err != nil {
		return err
	}
	if *usage {
		fmt.Println("--usage is now --flow-counts, since cub mini changes --usage means tokens; --usage works here this release and not the next.")
		*counts = true
	}
	if *counts {
		return flowCountsToHub(cub, name, *yes)
	}
	rest := []string{"--from-record"}
	if *dir != "" {
		rest = append(rest, "--dir", *dir)
	}
	if !*yes {
		rest = append(rest, "--dry-run")
	}
	if err := copyRecord(cub, rest); err != nil {
		return err
	}
	if err := mcpToHub(cub, *dir, name, *yes); err != nil {
		return err
	}
	if err := locksToHub(cub, *dir, name, *yes); err != nil {
		return err
	}
	if *applyGuards {
		if err := applyLockGuards(cub, *dir, *guardSpace, *guardUnit, *guardResource, *yes); err != nil {
			return err
		}
	}
	if !*yes {
		fmt.Printf("Nothing was written. To write it to %s: cub agent push --yes\n", name)
	}
	return nil
}

// The Space the flow counts of several machines are kept in, each a Unit of
// its own. Hubs loaded before it had this name keep them in oldCountsSpace,
// which is read and never written.
const (
	countsSpace    = "confighub-flow-counts"
	oldCountsSpace = "confighub-usage"
)

// flowCountsToHub loads which days each flow was used into the hub, as a new
// revision each time, so that nothing has to be sent anywhere and the person
// sees all of it first.
func flowCountsToHub(cub, hub string, yes bool) error {
	log := journal.UsageLog()
	if log == "" {
		fmt.Println("There are no flow counts to load yet.")
		return nil
	}
	id, err := journal.UsageID()
	if err != nil {
		return err
	}
	if exec.Command(cub, "unit", "get", "--space", oldCountsSpace, id).Run() == nil {
		fmt.Printf("This hub keeps earlier counts from this machine in the Space %s, as %s; they stay there, and new ones go to %s.\n", oldCountsSpace, id, countsSpace)
	}
	fmt.Printf("This is everything that would be loaded, as %s in the Space %s. A date and a flow, and nothing else:\n\n%s\n", id, countsSpace, log)
	if !yes {
		fmt.Printf("Nothing was written. To write it to %s: cub agent push --flow-counts --yes\n", hub)
		return nil
	}
	if err := saveText(cub, countsSpace, id, log, "Flow counts to "+time.Now().Format("2006-01-02")); err != nil {
		return err
	}
	fmt.Printf("Loaded into %s, as %s in the Space %s.\n", hub, id, countsSpace)
	return nil
}

// saveText keeps text as an ordinary Unit, each save a revision with its reason.
func saveText(cub, space, unit, text, reason string) error {
	file, err := os.CreateTemp("", "unit-*.txt")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.WriteString(text); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	run := func(args ...string) error {
		out, err := exec.Command(cub, args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("cub %s: %s", args[0], strings.TrimSpace(string(out)))
		}
		return nil
	}
	if run("space", "get", space) != nil {
		if err := run("space", "create", space); err != nil {
			return err
		}
	}
	if run("unit", "get", "--space", space, unit) != nil {
		return run("unit", "create", "--space", space, unit, file.Name(), "--toolchain", "AppConfig/Text", "--change-desc", reason)
	}
	return run("unit", "update", "--space", space, unit, file.Name(), "--change-desc", reason)
}

// mcpToHub keeps the MCP calls that changed something as ordinary ConfigHub: a
// Unit for each server, in one Space for the folder, and a revision for each
// call, described by the request behind it. Nothing in the hub is new to it.
func mcpToHub(cub, dir, context string, yes bool) error {
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	project := journal.Project(dir)
	calls := journal.MCPChanges(project)
	if len(calls) == 0 {
		return nil
	}
	space := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(filepath.Base(project)), "-"), "-") + "-mcp-calls"
	sofar := map[string]string{}
	for _, c := range calls {
		sofar[c.Server] += c.At.UTC().Format(time.RFC3339) + " " + c.Line + "\n"
		noted := "mcp:" + c.Server
		if !c.At.After(journal.CopiedThrough(project, context, noted)) {
			continue
		}
		if !yes {
			fmt.Printf("MCP server %s: would keep in the Space %s: %s\n", c.Server, space, c.Line)
			continue
		}
		reason := "An agent's MCP call"
		if c.Asked != "" {
			reason = c.Asked
		}
		if len(reason) > 400 {
			reason = reason[:400]
		}
		reason += " " + journal.AgentNote(c.Model, c.Session, c.At)
		unit := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(c.Server), "-"), "-")
		if err := saveText(cub, space, unit, sofar[c.Server], reason); err != nil {
			return err
		}
		if err := journal.NoteCopied(project, context, noted, c.At); err != nil {
			return err
		}
		fmt.Printf("MCP server %s: kept in the Space %s: %s\n", c.Server, space, c.Line)
	}
	return nil
}

// locksToHub carries local personal field locks (`cub agent lock`) and their
// reasons into the hub as an ordinary ConfigHub Unit (`field-locks`) inside
// `<project>-locks` so graduation from Plugin (Zero Hub mode) to Local or Cloud
// Hub is zero-loss and idempotent.
func locksToHub(cub, dir, context string, yes bool) error {
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	project := journal.Project(dir)
	locks := journal.ListLocks(project)
	prevDigest := ""
	if context != "" {
		prevDigest = journal.LocksSyncedDigest(project, context)
	}
	if len(locks) == 0 && prevDigest == "" {
		return nil
	}

	var doc strings.Builder
	doc.WriteString("# ConfigHub field locks promoted from local plugin (cub local to-hub)\n")
	doc.WriteString("schema_version: 1\n")
	doc.WriteString("project: " + filepath.Base(project) + "\n")
	if len(locks) == 0 {
		doc.WriteString("locks: []\n")
	} else {
		doc.WriteString("locks:\n")
		for _, fl := range locks {
			doc.WriteString("  - key: " + fl.Key + "\n")
			if fl.Reason != "" {
				q, _ := json.Marshal(fl.Reason)
				doc.WriteString("    reason: " + string(q) + "\n")
			}
			if fl.LockedBy != "" {
				q, _ := json.Marshal(fl.LockedBy)
				doc.WriteString("    locked_by: " + string(q) + "\n")
			}
			if !fl.LockedAt.IsZero() {
				doc.WriteString("    locked_at: " + fl.LockedAt.UTC().Format(time.RFC3339) + "\n")
			}
		}
	}
	payload := doc.String()
	sum := sha256.Sum256([]byte(payload))
	digest := hex.EncodeToString(sum[:])
	if prevDigest != "" && prevDigest == digest {
		return nil
	}

	space := strings.TrimSpace(journal.ActiveSpace())
	if space == "" {
		baseSlug := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(filepath.Base(project)), "-"), "-")
		if baseSlug == "" {
			baseSlug = "project"
		}
		space = baseSlug + "-locks"
	}

	var summary []string
	for _, fl := range locks {
		if fl.Reason != "" {
			summary = append(summary, fmt.Sprintf("%s (%s)", fl.Key, fl.Reason))
		} else {
			summary = append(summary, fl.Key)
		}
	}
	if !yes {
		if len(locks) == 0 {
			fmt.Printf("Field locks -> Space %s (dry-run): would clear recorded locks\n", space)
		} else {
			fmt.Printf("Field locks -> Space %s (%s, dry-run; add --apply-guards to enforce server-side):\n", space, words.Count(len(locks), "lock"))
			for _, item := range summary {
				fmt.Printf("  - %s\n", item)
			}
		}
		return nil
	}
	reason := "Sync local field locks: cleared"
	if len(locks) > 0 {
		reason = "Sync local field locks: " + strings.Join(summary, "; ")
		if len(reason) > 400 {
			reason = reason[:400]
		}
	}
	if err := saveText(cub, space, "field-locks", payload, reason); err != nil {
		return err
	}
	if context != "" {
		if err := journal.NoteLocksSynced(project, context, digest); err != nil {
			return err
		}
	}
	if len(locks) == 0 {
		fmt.Printf("Field locks -> Space %s: cleared recorded locks\n", space)
	} else {
		fmt.Printf("Field locks -> Space %s (%s synced):\n", space, words.Count(len(locks), "lock"))
		for _, item := range summary {
			fmt.Printf("  - %s\n", item)
		}
	}
	return nil
}

const (
	promotedGuardKey     = "Hold"
	maxGuardValueLen     = 128
	defaultGuardValue    = "Owner"
)

// sanitizeGuardValue converts a human-readable lock reason into a Hub-legal
// PathAnnotations guard value matching ^[-_.A-Za-z0-9]*$ (max 128 chars).
func sanitizeGuardValue(reason string) string {
	s := strings.TrimSpace(reason)
	if s == "" {
		return defaultGuardValue
	}
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return defaultGuardValue
	}
	if len(out) > maxGuardValueLen {
		out = strings.TrimRight(out[:maxGuardValueLen], "-")
		if out == "" {
			return defaultGuardValue
		}
	}
	return out
}

// buildGuardSpec builds a valid `cub unit set-guard --guard` expression of the
// form RESOURCE_TYPE:RESOURCE_NAME:PATH=KEY=VALUE.
func buildGuardSpec(resourceSpec, unit, path, reason string) (expr, resType, resName, guardKey, guardVal string, err error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", "", "", "", "", fmt.Errorf("guard path must not be empty")
	}
	resourceSpec = strings.TrimSpace(resourceSpec)
	if resourceSpec == "" {
		resName = strings.TrimSpace(unit)
	} else if strings.Contains(resourceSpec, ":") {
		resType, resName, _ = strings.Cut(resourceSpec, ":")
		resType = strings.TrimSpace(resType)
		resName = strings.TrimSpace(resName)
	} else {
		resName = resourceSpec
	}
	if resName == "" {
		return "", "", "", "", "", fmt.Errorf("guard resource name must not be empty (pass --guard-resource or --guard-unit)")
	}
	guardKey = promotedGuardKey
	guardVal = sanitizeGuardValue(reason)
	expr = fmt.Sprintf("%s:%s:%s=%s=%s", resType, resName, path, guardKey, guardVal)
	return expr, resType, resName, guardKey, guardVal, nil
}

func isGuardPermissionDenied(output string) bool {
	lower := strings.ToLower(output)
	return strings.Contains(lower, "403") ||
		strings.Contains(lower, "forbidden") ||
		strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "not authorized") ||
		strings.Contains(lower, "access denied")
}

// verifyUnitGuard reads the Unit back from the Hub (`cub unit get ... -o json`)
// and confirms PathAnnotations contains guardKey=guardVal at path on resName.
func verifyUnitGuard(cub, space, unit, resType, resName, path, guardKey, guardVal string) error {
	out, err := exec.Command(cub, "unit", "get", unit, "--space", space, "-o", "json").CombinedOutput()
	if err != nil {
		return fmt.Errorf("read-back verification failed for %s/%s: %s", space, unit, strings.TrimSpace(string(out)))
	}
	var payload struct {
		Unit struct {
			PathAnnotations []struct {
				Resource struct {
					ResourceType             string `json:"ResourceType"`
					ResourceName             string `json:"ResourceName"`
					ResourceNameWithoutScope string `json:"ResourceNameWithoutScope"`
				} `json:"Resource"`
				PathAnnotationMap map[string]map[string]map[string]string `json:"PathAnnotationMap"`
				Aliases           map[string]any                          `json:"Aliases"`
			} `json:"PathAnnotations"`
		} `json:"Unit"`
		PathAnnotations []struct {
			Resource struct {
				ResourceType             string `json:"ResourceType"`
				ResourceName             string `json:"ResourceName"`
				ResourceNameWithoutScope string `json:"ResourceNameWithoutScope"`
			} `json:"Resource"`
			PathAnnotationMap map[string]map[string]map[string]string `json:"PathAnnotationMap"`
			Aliases           map[string]any                          `json:"Aliases"`
		} `json:"PathAnnotations"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		return fmt.Errorf("read-back verification could not parse unit JSON for %s/%s: %w", space, unit, err)
	}
	entries := payload.Unit.PathAnnotations
	if len(entries) == 0 {
		entries = payload.PathAnnotations
	}
	for _, entry := range entries {
		nameMatches := entry.Resource.ResourceName == resName ||
			entry.Resource.ResourceNameWithoutScope == resName ||
			strings.HasSuffix(entry.Resource.ResourceName, "/"+resName)
		if !nameMatches && entry.Aliases != nil {
			_, nameMatches = entry.Aliases[resName]
		}
		if !nameMatches {
			continue
		}
		if resType != "" && entry.Resource.ResourceType != "" && entry.Resource.ResourceType != resType {
			continue
		}
		annos, ok := entry.PathAnnotationMap[path]
		if !ok {
			continue
		}
		if annos["Guard"][guardKey] == guardVal || annos["GuardInherited"][guardKey] == guardVal {
			return nil
		}
	}
	return fmt.Errorf("read-back verification did not find guard %s=%s at %s:%s:%s on %s/%s", guardKey, guardVal, resType, resName, path, space, unit)
}

// resolveGuardResource returns an unambiguous RESOURCE_TYPE:RESOURCE_NAME (or
// RESOURCE_NAME) for a guard target. When --guard-resource is omitted, it reads
// the Unit's ToolchainType from the Hub: AppConfig/* units have one canonical
// resource (NoSchema:NoName); multi-resource toolchains such as Kubernetes/YAML
// fail closed and require an explicit --guard-resource.
func resolveGuardResource(cub, space, unit, resourceSpec string, yes bool) (string, error) {
	if s := strings.TrimSpace(resourceSpec); s != "" {
		return s, nil
	}
	if cub == "" {
		if yes {
			return "", fmt.Errorf("--apply-guards requires cub to inspect %s/%s before writing", space, unit)
		}
		return "NoSchema:NoName", nil
	}
	out, err := exec.Command(cub, "unit", "get", unit, "--space", space, "-o", "json").CombinedOutput()
	if err != nil {
		outStr := strings.TrimSpace(string(out))
		if isGuardPermissionDenied(outStr) {
			return "", fmt.Errorf("permission denied reading %s/%s before applying guard: %s", space, unit, outStr)
		}
		if yes {
			return "", fmt.Errorf("could not inspect target unit %s/%s before applying guard: %s", space, unit, outStr)
		}
		return "NoSchema:NoName", nil
	}
	var payload struct {
		Unit struct {
			ToolchainType string `json:"ToolchainType"`
			Data          string `json:"Data"`
		} `json:"Unit"`
		ToolchainType string `json:"ToolchainType"`
		Data          string `json:"Data"`
	}
	if json.Unmarshal(out, &payload) == nil {
		tc := strings.TrimSpace(payload.Unit.ToolchainType)
		if tc == "" {
			tc = strings.TrimSpace(payload.ToolchainType)
		}
		rawData := strings.TrimSpace(payload.Unit.Data)
		if rawData == "" {
			rawData = strings.TrimSpace(payload.Data)
		}
		if tc != "" {
			if strings.HasPrefix(tc, "AppConfig/") {
				if rawData != "" {
					if decoded, err := base64.StdEncoding.DecodeString(rawData); err == nil && len(decoded) > 0 {
						return appConfigResourceSpec(tc, decoded), nil
					}
				}
				if dataOut, err := exec.Command(cub, "unit", "data", unit, "--space", space).Output(); err == nil && len(dataOut) > 0 {
					return appConfigResourceSpec(tc, dataOut), nil
				}
				return "NoSchema:NoName", nil
			}
			return "", fmt.Errorf("unit %s/%s uses toolchain %s; pass --guard-resource RESOURCE_TYPE:RESOURCE_NAME (for example apps/v1/Deployment:default/api) so the guarded resource is unambiguous", space, unit, tc)
		}
	}
	return "NoSchema:NoName", nil
}

// appConfigResourceSpec resolves the canonical RESOURCE_TYPE:RESOURCE_NAME for
// an AppConfig/* Unit. By default that is NoSchema:NoName, or
// <configSchema>:<configName> when the file carries a configHub metadata block
// (as in Jesper's AppConfig/YAML pattern or Units stamped by cub variant upload).
func appConfigResourceSpec(toolchain string, raw []byte) string {
	schema, name := "NoSchema", "NoName"
	if len(raw) == 0 {
		return schema + ":" + name
	}
	ext := ".yaml"
	switch toolchain {
	case "AppConfig/Env":
		ext = ".env"
	case "AppConfig/Properties":
		ext = ".properties"
	case "AppConfig/TOML":
		ext = ".toml"
	case "AppConfig/INI":
		ext = ".ini"
	case "AppConfig/JSON":
		ext = ".json"
	}
	if vals, ok := journal.Flat("config"+ext, raw); ok {
		if s := strings.TrimSpace(vals["configHub.configSchema"]); s != "" {
			schema = s
		}
		if n := strings.TrimSpace(vals["configHub.configName"]); n != "" {
			name = n
		}
	}
	return schema + ":" + name
}

// applyLockGuards materializes local personal field locks (`cub agent lock`) as
// server-side `cub unit set-guard` rules on an explicitly named hub Space/Unit
// and verifies every applied guard through read-back.
func applyLockGuards(cub, dir, space, unit, resourceSpec string, yes bool) error {
	space = strings.TrimSpace(space)
	unit = strings.TrimSpace(unit)
	if space == "" || unit == "" {
		return fmt.Errorf("--apply-guards requires explicit --guard-space <space> and --guard-unit <unit> (never inferred)")
	}
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	project := journal.Project(dir)
	locks := journal.ListLocks(project)
	if len(locks) == 0 {
		return nil
	}
	baseSlug := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(filepath.Base(project)), "-"), "-")
	if baseSlug == "" {
		baseSlug = "project"
	}
	resolvedResource, err := resolveGuardResource(cub, space, unit, resourceSpec, yes)
	if err != nil {
		if isGuardPermissionDenied(err.Error()) {
			fmt.Printf("Guard (permission denied): cannot access %s/%s — locks remain recorded-only in %s-locks/field-locks\n", space, unit, baseSlug)
		}
		return err
	}
	for _, fl := range locks {
		guardExpr, resType, resName, guardKey, guardVal, err := buildGuardSpec(resolvedResource, unit, fl.Key, fl.Reason)
		if err != nil {
			return err
		}
		resDisplay := resName
		if resType != "" {
			resDisplay = resType + ":" + resName
		}
		if !yes {
			fmt.Printf("Guard (preview, confirm with --yes): target=%s/%s resource=%s path=%s guard=%s=%s\n",
				space, unit, resDisplay, fl.Key, guardKey, guardVal)
			fmt.Printf("Guard: would run cub unit set-guard %s --space %s --guard %q\n", unit, space, guardExpr)
			continue
		}
		changeDesc := fmt.Sprintf("Promote local field lock for %s", fl.Key)
		if fl.Reason != "" {
			changeDesc += ": " + fl.Reason
		}
		if len(changeDesc) > 400 {
			changeDesc = changeDesc[:400]
		}
		out, err := exec.Command(cub, "unit", "set-guard", unit, "--space", space, "--guard", guardExpr, "--change-desc", changeDesc).CombinedOutput()
		if err != nil {
			outStr := strings.TrimSpace(string(out))
			if isGuardPermissionDenied(outStr) {
				fmt.Printf("Guard (permission denied): %s on %s/%s (resource=%s, path=%s) — lock remains recorded-only in %s-locks/field-locks\n",
					guardExpr, space, unit, resDisplay, fl.Key, baseSlug)
				return fmt.Errorf("permission denied applying guard on %s/%s (%s): %s", space, unit, fl.Key, outStr)
			}
			return fmt.Errorf("cub unit set-guard %s (%s): %s", unit, fl.Key, outStr)
		}
		if err := verifyUnitGuard(cub, space, unit, resType, resName, fl.Key, guardKey, guardVal); err != nil {
			return err
		}
		fmt.Printf("Guard (verified): %q active on %s/%s (resource=%s, path=%s)\n", guardExpr, space, unit, resDisplay, fl.Key)
	}
	return nil
}

const noHubYet = "Your cub is not signed in to a hub yet. For Cloud Hub, sign in with `cub auth login`. For a free Local Hub on this laptop, run `cub server local up` or `cub agent push --local --yes`."

// errNoHubYet is hubForRecord's answer when cub names no hub at all.
var errNoHubYet = errors.New(noHubYet)

// noHubDrySaid opens `cub agent push` dry-run output when no hub is active yet.
const noHubDrySaid = "No hub is active yet (Zero Hub preview). Promote to Cloud Hub or Local Hub:"

// hubForRecord is the context to copy the record into, and its hub's address:
// the one named, or the current one in config.
func hubForRecord(cub, config, named string) (string, string, error) {
	run := func(args ...string) ([]byte, error) {
		c := exec.Command(cub, args...)
		for _, v := range os.Environ() {
			if !strings.HasPrefix(v, "CUB_CONTEXT=") && !strings.HasPrefix(v, "CUB_CONFIG=") {
				c.Env = append(c.Env, v)
			}
		}
		c.Env = append(c.Env, "CUB_CONFIG="+config)
		return c.Output()
	}
	args := []string{"context", "get", "-o", "json"}
	if named != "" {
		args = append([]string{"--context", named}, args...)
	}
	out, err := run(args...)
	if err != nil {
		if named != "" {
			return "", "", fmt.Errorf("cub has no context %q; cub context list shows those it has", named)
		}
		return "", "", errNoHubYet
	}
	var c M
	if json.Unmarshal(out, &c) != nil || str(c["name"]) == "" {
		return "", "", errNoHubYet
	}
	// The context cub makes by itself on first run names no hub of the
	// person's choosing, signed in to nothing.
	if named == "" && strings.HasPrefix(str(object(c["metadata"])["description"]), "Default context created by cub") && str(object(c["coordinate"])["user"]) == "" {
		return "", "", errNoHubYet
	}
	server := str(object(c["coordinate"])["serverURL"])
	if server == "" {
		return "", "", errNoHubYet
	}
	return str(c["name"]), server, nil
}
