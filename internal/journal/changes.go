package journal

import (
	"context"
	"flag"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A turn is one request to the agent and what came of it.
type turn struct {
	asked   string
	outside string // how its changes were made, when outside an agent session
	files   []string
	byFile  map[string]*fileChange
	looked  []Command
	changed []Command
	said    string
	subSaid []string
	agents  map[string]bool
	at      time.Time // when it first changed a file
}

// A sessionRecord is one session's record, by its ID.
type sessionRecord struct {
	id      string
	entries []Entry
}

// fromRepository marks a session read from the records in the repository.
const fromRepository = ", from the repository"

// records are a folder's sessions, oldest first: from this machine when it has
// them, and from the repository otherwise, since a reviewer's checkout has only
// the repository's.
func records(project string, repoOnly bool) []sessionRecord {
	var list []sessionRecord
	here := map[string]bool{}
	if !repoOnly {
		for _, dir := range projectJournalDirs(project) {
			for _, s := range sessionsIn(dir) {
				base := filepath.Base(s)
				if here[base] {
					continue
				}
				// Only what the session's signatures cover: see signedEntries.
				shown, _ := signedEntries(s)
				list = append(list, sessionRecord{base, shown})
				here[base] = true
			}
		}
		// Include live sessions from sibling git worktrees of the same repo
		// so parallel swarm workers share config history before commit.
		for _, wt := range siblingWorktrees(project) {
			wtLabel := fromWorktree + filepath.Base(wt)
			for _, wtDir := range worktreeJournalDirs(wt) {
				for _, s := range sessionsIn(wtDir) {
					base := filepath.Base(s)
					if here[base] {
						continue
					}
					shown, _ := signedEntries(s)
					if len(shown) == 0 {
						continue
					}
					list = append(list, sessionRecord{base + wtLabel, shown})
					here[base] = true
				}
			}
		}
	}
	for _, r := range RepoRecords(project) {
		if !here[r.Session] {
			list = append(list, sessionRecord{r.Session + fromRepository, r.entries()})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return first(list[i].entries).Before(first(list[j].entries)) })
	return list
}

type fileChange struct {
	kind   string
	values []Value
	whole  bool
	reason string // for the whole file, when asked for by file
	kept   string // what keeping it in the hub did
}

// Changes prints what agents changed in a folder's configuration, and why.
func Changes(args []string, w io.Writer) error {
	flags := words.NewFlags("changes")
	dir := flags.String("dir", "", "the folder (default: the Git repository or folder you are in)")
	space := flags.String("space", "", "scope lookup to a named ConfigHub Space (defaults to CONFIGHUB_SPACE if set)")
	sessionID := flags.String("session", "", "one session, by its ID or the start of it")
	all := flags.Bool("all", false, "every session kept for the folder, oldest first")
	markdown := flags.Bool("markdown", false, "Markdown, for a pull request's description")
	forget := flags.Bool("forget", false, "remove the folder's record")
	repoOnly := flags.Bool("repo", false, "the records kept in the repository, as anyone with a checkout reads them")
	tipsFlag := flags.Bool("tips", false, "how often each line about confighub mini came up and was shown on this machine, and when it was installed; counted here only")
	hubSuggestions := flags.String("hub-suggestions", "", "on or off: remember whether to offer a hub in this project, start one for it, or send it edits to its settings files; recording continues")
	// Listed here so that --help names the setting; cub mini handles it
	// before this is reached, as it prepares the person's own profile.
	arrival := flags.String("arrival", "", "on or off, with --dir: whether a hub may start by itself for this project and take edits to its settings files; off until you say yes at setup, and this turns it off or on for this folder")
	arrivalFetch := flags.String("arrival-fetch", "", "on or off, with --arrival on: whether arrival may download confighub mini (experiment)")
	signingKeyFlag := flags.Bool("signing-key", false, "print this machine's public signing key, as PEM, for cosign and other tools to check the records with")
	usage := flags.Bool("usage", false, "the model calls and tokens of each session kept for the folder, latest first, and the total")
	usageJSON := flags.Bool("json", false, "with --usage, the same as JSON")
	mode := flags.String("mode", "text", "output format: text (default), envelope (bounded structured JSON for agents), or k8s-annotations (Kubernetes metadata.annotations YAML carrying recorded reasons)")
	limit := flags.Int("limit", 0, "maximum change records to include in --mode envelope output (default: 50 under an agent harness, unlimited otherwise)")
	pricesFile := flags.String("prices", "", "with --usage, a JSON file of your own with dollars per million tokens by model, to add what the tokens cost, about")
	verify := flags.Bool("verify", false, "check that each record of this folder, on this machine and in the repository, is signed and unchanged since")
	summary := flags.Bool("summary", false, "every value agents changed in the folder, one line a change, latest first, with the request behind it")
	why := flags.String("why", "", "every recorded change to one value, by its name or the end of it, such as replicas or LOG_LEVEL, and why")
	cardFlag := flags.Bool("card", false, "render --why or --summary as a compact ASCII card and tree")
	vercel := flags.String("vercel", "", "with --why, read the linked Vercel project's current production, preview or development settings through its CLI")
	exportMD := flags.String("export-md", "", "write a secret-redacted Markdown diff card to PATH (or - for stdout)")
	exportHTML := flags.String("export-html", "", "write a secret-redacted single-file HTML diff card to PATH (or - for stdout)")
	noFooter := flags.Bool("no-footer", false, "with --export-md or --export-html, omit the attribution footer")
	uploadDiff := flags.String("upload-diff", "", "upload a secret-redacted diff card to a ConfigHub auth/diff server URL (docs/auth-contract.md)")
	ttlSeconds := flags.Int("ttl", 86400, "with --upload-diff, link TTL in seconds (300 to 604800)")
	// Allow bare `--export-md` (no path) to default cleanly to stdout ("-").
	normalized := make([]string, 0, len(args)+1)
	for i := 0; i < len(args); i++ {
		normalized = append(normalized, args[i])
		if args[i] == "--export-md" && (i+1 >= len(args) || (args[i+1] != "-" && strings.HasPrefix(args[i+1], "-"))) {
			normalized = append(normalized, "-")
		}
	}
	if err := words.Parse(flags, normalized); err != nil {
		return err
	}
	restoreSpace, err := WithSpace(*space)
	if err != nil {
		return err
	}
	defer restoreSpace()
	if *exportMD == "-" && *exportHTML == "-" {
		return fmt.Errorf("--export-md and --export-html cannot both write to -")
	}
	if (*exportMD != "" || *exportHTML != "" || *uploadDiff != "") && (*forget || *tipsFlag || *signingKeyFlag || *usage || *verify || *vercel != "" || *mode != "text" || *summary || *cardFlag) {
		return fmt.Errorf("--export-md, --export-html, and --upload-diff work with --dir, --session, --all, --why, and --repo only")
	}
	if *arrival != "" || *arrivalFetch != "" {
		return fmt.Errorf("--arrival is a person's setting, handled by cub mini changes --arrival on|off --dir PROJECT")
	}
	if *vercel != "" {
		if *why == "" || (*vercel != "production" && *vercel != "preview" && *vercel != "development") {
			return fmt.Errorf("use --why VALUE --vercel production (or preview or development)")
		}
		conflict := flags.NArg() > 0
		flags.Visit(func(f *flag.Flag) {
			if f.Name != "dir" && f.Name != "why" && f.Name != "vercel" {
				conflict = true
			}
		})
		if conflict {
			return fmt.Errorf("--vercel works with --why and --dir only")
		}
	}
	cwd := *dir
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}
	project := Project(cwd)
	hubPreferenceSet := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "hub-suggestions" {
			hubPreferenceSet = true
		}
	})
	if hubPreferenceSet {
		if *hubSuggestions != "on" && *hubSuggestions != "off" {
			return fmt.Errorf("--hub-suggestions must be on or off")
		}
		conflict := flags.NArg() > 0
		flags.Visit(func(f *flag.Flag) {
			if f.Name != "dir" && f.Name != "hub-suggestions" {
				conflict = true
			}
		})
		if conflict {
			return fmt.Errorf("--hub-suggestions works with --dir only")
		}
		line, err := setHubSuggestions(project, *hubSuggestions == "off")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, line)
		return err
	}
	var live *vercelSnapshot
	if *vercel != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var err error
		live, err = readVercel(ctx, cwd, project, *vercel)
		if err != nil {
			return err
		}
	}
	// A folder the plugin has not worked in yet still has its earlier
	// sessions, in Claude Code's own history.
	if !*forget {
		if _, err := backfill(project, "", time.Now()); err != nil {
			logError(err)
		}
	}
	root := filepath.Join(Dir(), key(project))
	if *forget {
		if err := os.RemoveAll(root); err != nil {
			return err
		}
		for _, legacy := range projectJournalDirs(project) {
			if legacy == root {
				continue
			}
			if err := os.RemoveAll(legacy); err != nil {
				return err
			}
		}
		fmt.Fprintf(w, "Removed the record of what agents changed in %s.\n", project)
		return nil
	}
	if *tipsFlag {
		TipCounts(w)
		return nil
	}
	if *signingKeyFlag {
		pem, err := PublicKeyPEM()
		if err != nil {
			return err
		}
		_, err = w.Write(pem)
		return err
	}
	if (*usageJSON || *pricesFile != "") && !*usage {
		return fmt.Errorf("--json and --prices are for --usage")
	}
	if *mode != "text" && *mode != "envelope" && *mode != "k8s-annotations" {
		return fmt.Errorf("--mode must be text, envelope, or k8s-annotations")
	}
	if *limit < 0 {
		return fmt.Errorf("--limit must be 0 or greater")
	}
	if *usage {
		CountFlow("U3")
		p, err := ReadPrices(*pricesFile)
		if err != nil {
			return err
		}
		return UsageReport(project, w, p, *pricesFile, *usageJSON)
	}
	if *verify {
		CountFlow("P6")
		if !Verify(project, w) {
			return fmt.Errorf("a record did not pass the check: see the lines marked NOT")
		}
		return nil
	}
	if !*markdown && !*repoOnly && *why == "" && *exportMD == "" && *exportHTML == "" && *uploadDiff == "" {
		CountFlow("P1")
	}
	list := records(project, *repoOnly)
	if *exportMD != "" || *exportHTML != "" || *uploadDiff != "" {
		if *why != "" {
			CountFlow("P2")
		}
		if *sessionID != "" {
			var keep []sessionRecord
			for _, s := range list {
				if strings.HasPrefix(s.id, *sessionID) {
					keep = append(keep, s)
				}
			}
			list = keep
		} else if !*all {
			// Default exports to the latest session that changed or ran something
			// instead of dumping 30 days of unrelated local history into a PR.
			var latest []sessionRecord
			for i := len(list) - 1; i >= 0; i-- {
				if busy(list[i].entries) {
					latest = list[i : i+1]
					break
				}
			}
			list = latest
		}
		return writeDiffExports(w, project, *why, list, *exportMD, *exportHTML, *uploadDiff, *ttlSeconds, *noFooter)
	}
	if *mode == "envelope" || *mode == "k8s-annotations" {
		if *why != "" {
			CountFlow("P2")
		}
		var sets [][]Entry
		var ids []string
		for _, s := range list {
			sets, ids = append(sets, s.entries), append(ids, s.id)
		}
		if *mode == "k8s-annotations" {
			return writeK8sAnnotations(w, *why, ids, sets)
		}
		return writeChangesEnvelope(w, os.Stderr, project, *why, ids, sets, *limit, AgentHarnessDetected())
	}
	if !*repoOnly {
		writeLeftOut(w, project, *markdown)
	}
	if *why == "" && !*summary {
		o := localOrigin(project)
		if *repoOnly || o == nil {
			o = nil
			for _, r := range RepoRecords(project) {
				if r.Origin != nil && (o == nil || r.Origin.At.Before(o.At)) {
					o = r.Origin
				}
			}
		}
		writeOrigin(w, o, *markdown)
		writeSelectedSources(w, project, *markdown, *repoOnly)
	}
	if *why != "" {
		CountFlow("P2")
		var sets [][]Entry
		var ids []string
		for _, s := range list {
			sets, ids = append(sets, s.entries), append(ids, s.id)
		}
		if *cardFlag {
			whyValueCard(w, project, *why, ids, sets)
		} else {
			whyValue(w, project, *why, ids, sets)
		}
		if live != nil {
			live.write(w, *why)
		}
		return nil
	}
	if *summary {
		var sets [][]Entry
		var ids []string
		for _, s := range list {
			sets, ids = append(sets, s.entries), append(ids, s.id)
		}
		if *cardFlag {
			summarizeCard(w, ids, sets)
		} else {
			summarize(w, ids, sets)
		}
		return nil
	}
	if *sessionID != "" {
		var keep []sessionRecord
		for _, s := range list {
			if strings.HasPrefix(s.id, *sessionID) {
				keep = append(keep, s)
			}
		}
		list = keep
	} else if !*all {
		// The latest session that changed or ran something.
		var latest []sessionRecord
		for i := len(list) - 1; i >= 0; i-- {
			if busy(list[i].entries) {
				latest = list[i : i+1]
				break
			}
		}
		list = latest
	}
	if len(list) == 0 {
		fmt.Fprintf(w, "No record of an agent changing configuration in %s.\n", project)
		fmt.Fprintln(w, "Hooks wired via 'cub agent setup' record edits automatically across Claude Code, Codex CLI, and Antigravity (see 'cub agent --help').")
		return nil
	}
	for i, s := range list {
		if i > 0 {
			fmt.Fprintln(w)
		}
		write(w, s.id, s.entries, *markdown)
	}
	return nil
}

func first(es []Entry) time.Time {
	if len(es) == 0 {
		return time.Time{}
	}
	return es[0].At
}

func sessionsIn(root string) []string {
	list, _ := os.ReadDir(root)
	type s struct {
		path string
		at   time.Time
	}
	var out []s
	for _, d := range list {
		if !d.IsDir() {
			continue
		}
		p := filepath.Join(root, d.Name())
		es := readEntries(filepath.Join(p, "entries.jsonl"))
		if len(es) == 0 {
			continue
		}
		out = append(out, s{p, es[0].At})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	paths := make([]string, len(out))
	for i, x := range out {
		paths[i] = x.path
	}
	return paths
}

func busy(es []Entry) bool {
	for _, e := range es {
		if e.What == "change" || e.What == "command" {
			return true
		}
	}
	return false
}

// maxTalk is how many requests that changed nothing a change's request takes in.
const maxTalk = 2

// turns groups a session's record by request. Within a turn, a value changed
// twice shows once, from where it started to where it ended.
func turns(es []Entry) []*turn {
	var out []*turn
	cur := func() *turn {
		if len(out) == 0 {
			out = append(out, &turn{byFile: map[string]*fileChange{}, agents: map[string]bool{}})
		}
		return out[len(out)-1]
	}
	for _, e := range es {
		switch e.What {
		case "prompt":
			out = append(out, &turn{asked: e.Text, byFile: map[string]*fileChange{}, agents: map[string]bool{}})
		case "change":
			// A change made outside the session is a turn of its own, before
			// the request it was noticed at.
			if e.Outside != "" {
				if len(out) == 0 || out[len(out)-1].outside != e.Outside || out[len(out)-1].asked != "" {
					out = append(out, &turn{outside: e.Outside, byFile: map[string]*fileChange{}, agents: map[string]bool{}})
				}
			} else if len(out) > 0 && out[len(out)-1].outside != "" {
				out = append(out, &turn{byFile: map[string]*fileChange{}, agents: map[string]bool{}})
			}
			t := cur()
			if t.at.IsZero() {
				t.at = e.At
			}
			fc := t.byFile[e.File]
			if fc == nil {
				fc = &fileChange{kind: e.Kind}
				t.byFile[e.File] = fc
				t.files = append(t.files, e.File)
			}
			fc.whole = fc.whole || e.Whole
			fc.values = merge(fc.values, e.Values)
			if e.Agent != "" {
				t.agents[e.Agent] = true
			}
		case "command":
			t := cur()
			if e.Command.Changes {
				t.changed = append(t.changed, *e.Command)
			} else {
				t.looked = append(t.looked, *e.Command)
			}
			if e.Agent != "" {
				t.agents[e.Agent] = true
			}
		case "reason":
			t := cur()
			for _, v := range e.Values {
				if fc := t.byFile[e.File]; fc != nil {
					if v.Path == "" {
						fc.reason = v.Reason
						continue
					}
					for i := range fc.values {
						if fc.values[i].Path == v.Path {
							fc.values[i].Reason = v.Reason
						}
					}
				}
			}
		case "decision":
			t := cur()
			if fc := t.byFile[e.File]; fc != nil {
				for _, v := range e.Values {
					for i := range fc.values {
						if fc.values[i].Path == v.Path {
							fc.values[i].Chose, fc.values[i].Weighed = v.Chose, v.Weighed
						}
					}
				}
			}
		case "said":
			t := cur()
			if e.Agent != "" {
				t.subSaid = append(t.subSaid, e.Agent+": "+e.Text)
			} else {
				t.said = e.Text
			}
		}
	}
	// Keeping in the hub runs after its turn, perhaps into the next; what it
	// did belongs to the latest turn that changed the file.
	for _, e := range es {
		if e.What != "kept" || e.File == "" {
			continue
		}
		for i := len(out) - 1; i >= 0; i-- {
			if fc := out[i].byFile[e.File]; fc != nil && !e.At.Before(firstAt(es, out[i])) {
				fc.kept = e.Text
				break
			}
		}
	}
	// A change's request takes in the requests just before it that changed
	// nothing. Someone who talks a change through and then says "go with 8"
	// gave the reason in the talk, and "go with 8" alone tells the next agent
	// nothing it can weigh.
	var kept []*turn
	var talk []string
	for _, t := range out {
		for _, f := range t.files {
			fc := t.byFile[f]
			if len(fc.values) == 0 && !fc.whole {
				delete(t.byFile, f)
			}
		}
		changed := len(t.byFile) > 0 || len(t.changed) > 0
		switch {
		case t.outside != "" || t.asked == "":
		case !changed:
			talk = append(talk, t.asked)
			if len(talk) > maxTalk {
				talk = talk[len(talk)-maxTalk:]
			}
		case len(talk) > 0:
			t.asked = strings.Join(append(talk, t.asked), " Then: ")
			talk = nil
		}
		if changed || len(t.looked) > 0 {
			kept = append(kept, t)
		}
	}
	return kept
}

func firstAt(es []Entry, t *turn) (at time.Time) {
	for _, e := range es {
		if e.What == "change" && t.byFile[e.File] != nil {
			return e.At
		}
	}
	return
}

func merge(have, more []Value) []Value {
	at := map[string]int{}
	for i, v := range have {
		at[v.Path] = i
	}
	for _, v := range more {
		if i, ok := at[v.Path]; ok {
			have[i].New = v.New
			have[i].Hidden = have[i].Hidden || v.Hidden
			if v.Reason != "" {
				have[i].Reason = v.Reason
			}
			continue
		}
		at[v.Path] = len(have)
		have = append(have, v)
	}
	var out []Value
	for _, v := range have {
		if v.Old != v.New || v.Hidden {
			out = append(out, v)
		}
	}
	return out
}

func write(w io.Writer, id string, es []Entry, md bool) {
	model := ""
	for _, e := range es {
		if e.What == "model" {
			model = e.Text
		}
	}
	ts := turns(es)
	head := fmt.Sprintf("What an agent changed, session %s", short(id))
	if model != "" {
		head += ", " + model
	}
	if len(es) > 0 {
		from, to := es[0].At.Local().Format("2 January 15:04"), es[len(es)-1].At.Local().Format("15:04")
		if strings.HasSuffix(from, " "+to) {
			head += ", " + from
		} else {
			head += fmt.Sprintf(", %s to %s", from, to)
		}
	}
	if md {
		fmt.Fprintf(w, "### %s\n", head)
	} else {
		fmt.Fprintln(w, head)
	}
	used := usageLine(sessionUsage(es))
	defer func() {
		if used == "" {
			return
		}
		if md {
			fmt.Fprintf(w, "\n*Model use: %s.*\n", used)
		} else {
			fmt.Fprintf(w, "\n  Model use: %s.\n", used)
		}
	}()
	if len(ts) == 0 {
		fmt.Fprintln(w, "Nothing in its configuration was changed or looked at.")
		return
	}
	for _, t := range ts {
		if t.asked != "" || t.outside != "" || md {
			fmt.Fprintln(w)
		}
		if t.outside != "" {
			if md {
				fmt.Fprintf(w, "**Changed outside an agent session** (%s):\n\n", t.outside)
			} else {
				fmt.Fprintf(w, "Changed outside an agent session (%s):\n", t.outside)
			}
		}
		if t.asked != "" {
			if md {
				fmt.Fprintf(w, "**Asked:** %s\n\n", oneLine(t.asked))
			} else {
				fmt.Fprintf(w, "Asked: %s\n", oneLine(t.asked))
			}
		}
		for _, f := range t.files {
			fc, ok := t.byFile[f]
			if !ok {
				continue
			}
			if md {
				fmt.Fprintf(w, "`%s` (%s)\n\n", f, fc.kind)
			} else {
				fmt.Fprintf(w, "\n  %s (%s)\n", f, fc.kind)
			}
			if fc.whole && len(fc.values) == 0 {
				if md {
					fmt.Fprint(w, "Changed; not read as values.\n\n")
				} else {
					fmt.Fprintln(w, "    changed; not read as values")
				}
				continue
			}
			why := fc.reason != ""
			for _, v := range fc.values {
				why = why || v.Reason != ""
			}
			if fc.reason != "" {
				if md {
					fmt.Fprintf(w, "Why: %s\n\n", fc.reason)
				} else {
					fmt.Fprintf(w, "    why: %s\n", fc.reason)
				}
			}
			if md && why {
				fmt.Fprint(w, "| Value | Was | Now | Why |\n|---|---|---|---|\n")
			} else if md {
				fmt.Fprint(w, "| Value | Was | Now |\n|---|---|---|\n")
			}
			for _, v := range fc.values {
				was, now := show(v.Old), show(v.New)
				if v.Hidden {
					was, now = "not recorded", "changed; it looks like a credential"
				}
				switch {
				case md && why:
					fmt.Fprintf(w, "| `%s` | %s | %s | %s |\n", v.Path, was, now, cell(v.Reason))
				case md:
					fmt.Fprintf(w, "| `%s` | %s | %s |\n", v.Path, was, now)
				case v.Hidden:
					fmt.Fprintf(w, "    %-44s changed; it looks like a credential, so its values are not recorded\n", v.Path)
				default:
					fmt.Fprintf(w, "    %-44s %s → %s\n", v.Path, was, now)
				}
				if !md && v.Reason != "" {
					fmt.Fprintf(w, "      why: %s\n", v.Reason)
				}
			}
			if fc.kept != "" {
				if md {
					fmt.Fprintf(w, "\n%s.\n", upper(fc.kept))
				} else {
					fmt.Fprintf(w, "    %s\n", fc.kept)
				}
			}
			if md {
				fmt.Fprintln(w)
			}
		}
		commands := func(title string, cs []Command) {
			if len(cs) == 0 {
				return
			}
			if md {
				fmt.Fprintf(w, "**%s**\n\n", title)
			} else {
				fmt.Fprintf(w, "\n  %s\n", title)
			}
			for _, c := range cs {
				where := ""
				if c.Target != "" {
					where = " (" + c.Target + ")"
				}
				if c.Failed {
					where += ", failed"
				} else if c.LineFailed {
					where += ", in a line that failed"
				}
				if c.Via != "" {
					where += ", in " + c.Via
				}
				if md {
					fmt.Fprintf(w, "- `%s`%s\n", c.Command, where)
				} else {
					fmt.Fprintf(w, "    %s%s\n", c.Command, where)
				}
				for _, v := range c.Values {
					if c.Failed {
						break
					}
					if md {
						fmt.Fprintf(w, "    - `%s` %s\n", v.Path, setTo(v))
					} else {
						fmt.Fprintf(w, "      %-42s %s\n", v.Path, setTo(v))
					}
				}
			}
			if md {
				fmt.Fprintln(w)
			}
		}
		commands("Changed directly, not in a file:", t.changed)
		commands("Looked at:", t.looked)
		if len(t.agents) > 0 {
			var names []string
			for a := range t.agents {
				names = append(names, a)
			}
			sort.Strings(names)
			line := "Some of it was done by " + strings.Join(names, ", ") + "."
			if md {
				fmt.Fprintf(w, "%s\n\n", line)
			} else {
				fmt.Fprintf(w, "\n  %s\n", line)
			}
		}
		for _, s := range t.subSaid {
			if md {
				fmt.Fprintf(w, "**A subagent said**, %s\n\n", oneLine(s))
			} else {
				fmt.Fprintf(w, "\n  A subagent said, %s\n", oneLine(s))
			}
		}
		if said := firstWords(t.said); said != "" {
			if md {
				fmt.Fprintf(w, "**The agent said:**\n\n> %s\n", strings.ReplaceAll(said, "\n", "\n> "))
			} else {
				fmt.Fprintf(w, "\n  The agent said: %s\n", indent(said))
			}
		}
	}
}

func upper(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// cell makes text safe inside a Markdown table cell.
func cell(s string) string { return strings.ReplaceAll(oneLine(s), "|", "\\|") }

func show(v string) string {
	if v == "" {
		return "(none)"
	}
	return v
}

func short(id string) string {
	id, from, _ := strings.Cut(id, ", ")
	switch {
	case len(id) >= 36 && id[8] == '-' && id[14] == '7':
		// A time-ordered ID, as Codex gives its sessions, begins with the
		// time: sessions minutes apart share their first eight characters.
		// The first thirteen hold the time to the millisecond.
		id = id[:13]
	case len(id) > 8:
		id = id[:8]
	}
	if from != "" {
		return id + ", " + from
	}
	return id
}

// wholeLine is a text on one line, uncut: why a value was set may be decided
// by the last words of a long request.
func wholeLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// firstSentence is as much of a request as fits in n characters, cut at the
// end of a sentence: a request cut at a count of characters stops
// mid-sentence, and a request cut at its first sentence loses the reason,
// which people give in the second ("Build a booking page. The room fits 20
// mats, so limit it to 20.").
// FirstSentence is the request as a reason is kept: its opening sentences, up
// to n letters, never cut mid-sentence where a sentence fits.
func FirstSentence(s string, n int) string { return firstSentence(s, n) }

func firstSentence(s string, n int) string {
	s = wholeLine(s)
	if len([]rune(s)) <= n {
		return s
	}
	end := 0
	for i := 0; i+1 < len(s); i++ {
		if (s[i] == '.' || s[i] == '?' || s[i] == '!') && s[i+1] == ' ' {
			if len([]rune(s[:i+1])) > n {
				break
			}
			end = i + 1
		}
	}
	if end == 0 {
		return clipLine(s, n)
	}
	return s[:end]
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 300 {
		return string(r[:300]) + " …"
	}
	return s
}

// firstWords is the start of what the agent said: its first paragraph, cut at
// 300 characters. A long answer's advice would otherwise bury what changed.
func firstWords(s string) string {
	s = strings.TrimSpace(s)
	first, _, more := strings.Cut(s, "\n\n")
	first = strings.TrimSpace(first)
	if r := []rune(first); len(r) > 300 {
		return string(r[:300]) + " …"
	}
	if more {
		return first + " …"
	}
	return first
}

func indent(s string) string { return strings.ReplaceAll(s, "\n", "\n  ") }

// whyValue prints every recorded change to the values a name stands for,
// oldest first, with the reason given or the request it was made for, and
// what each value is now.
func whyValue(w io.Writer, project, name string, ids []string, sets [][]Entry) {
	fits := func(path string) bool { return path == name || fitsPath(name, path) }
	order, byValue := valueHistory(ids, sets, func(_, path string) bool { return fits(path) })
	// A value set on a cluster may since have been set again from another
	// folder: its commands are read too, labeled with where they ran.
	clusterIDs, clusterSets := append([]string(nil), ids...), append([][]Entry(nil), sets...)
	for _, r := range clusterRecords(project) {
		clusterIDs, clusterSets = append(clusterIDs, r.id), append(clusterSets, r.entries)
	}
	byCommand, byCommandValue := commandHistory(clusterIDs, clusterSets, fits)
	if len(order) == 0 && len(byCommand) == 0 && strings.TrimSpace(name) != "" {
		needle := strings.ToLower(strings.TrimSpace(name))
		loose := func(path string) bool { return strings.Contains(strings.ToLower(path), needle) }
		order, byValue = valueHistory(ids, sets, func(_, path string) bool { return loose(path) })
		byCommand, byCommandValue = commandHistory(clusterIDs, clusterSets, loose)
	}
	if len(order) == 0 && len(byCommand) == 0 {
		locks := ListLocks(project)
		for _, fl := range locks {
			if strings.EqualFold(fl.Key, name) {
				if fl.Reason != "" {
					fmt.Fprintf(w, "%s is locked in %s: %s\n", fl.Key, filepath.Base(project), fl.Reason)
				} else {
					fmt.Fprintf(w, "%s is locked in %s (no reason recorded yet — update with: cub agent lock %s --reason \"...\").\n", fl.Key, filepath.Base(project), fl.Key)
				}
				return
			}
		}
		fmt.Fprintf(w, "No recorded change to %s in %s.\n", name, filepath.Base(project))
		if len(locks) > 0 {
			var sample []string
			for i, fl := range locks {
				if i >= 3 {
					break
				}
				sample = append(sample, fl.Key)
			}
			fmt.Fprintf(w, "Locked keys here: %s (run 'cub agent card' to inspect).\n", strings.Join(sample, ", "))
		} else {
			fmt.Fprintln(w, "Run 'cub agent card' to check status or 'cub agent lock <KEY> --reason \"...\"' to record a constraint.")
		}
		return
	}
	inFiles := map[string]bool{}
	for _, key := range order {
		_, path, _ := strings.Cut(key, "\x00")
		inFiles[path] = true
	}
	n := 0
	commandGroups := func() {
		// Values set only by commands, such as kubectl scale on a resource
		// no file of this folder holds. Those a file holds are shown with the
		// file's, as changed directly on a cluster.
		for _, key := range byCommand {
			where, path, _ := strings.Cut(key, "\x00")
			if inFiles[path] {
				continue
			}
			if n > 0 {
				fmt.Fprintln(w)
			}
			n++
			if where != "" {
				where = " on " + where
			}
			fmt.Fprintf(w, "%s, set by a command%s, not in a file\n", path, where)
			for _, h := range byCommandValue[key] {
				fmt.Fprintf(w, "  %s  %-22s session %s\n", h.at.Local().Format("2 January 15:04"), setTo(Value{New: h.new, Hidden: h.hidden}), h.session)
				switch {
				case h.why != "":
					fmt.Fprintf(w, "      why: %s\n", h.why)
				case h.asked != "":
					fmt.Fprintf(w, "      asked: %s\n", wholeLine(h.asked))
				}
				fmt.Fprintf(w, "      %s\n", h.command)
			}
		}
	}
	for _, key := range order {
		if n > 0 {
			fmt.Fprintln(w)
		}
		n++
		file, path, _ := strings.Cut(key, "\x00")
		now := "not read"
		if data, err := os.ReadFile(filepath.Join(project, file)); err == nil {
			if values, ok := Flat(file, data); ok {
				now = show(values[path])
				if Credential(path, values[path]) {
					now = "not shown; it looks like a credential"
				}
			}
		}
		fmt.Fprintf(w, "%s, in %s: %s in the file now\n", path, file, now)
		for _, h := range byValue[key] {
			change := show(h.old) + " → " + show(h.new)
			if h.hidden {
				change = "changed; it looks like a credential"
			}
			fmt.Fprintf(w, "  %s  %-22s session %s\n", h.at.Local().Format("2 January 15:04"), change, h.session)
			switch {
			case h.outside != "":
				fmt.Fprintf(w, "      outside an agent session: %s\n", h.outside)
			case h.why != "":
				fmt.Fprintf(w, "      why: %s\n", h.why)
			case h.asked != "":
				fmt.Fprintf(w, "      asked: %s\n", wholeLine(h.asked))
			default:
				fmt.Fprintln(w, "      no reason recorded")
			}
			for _, line := range decisionLines(h.chose, h.weighed) {
				fmt.Fprintf(w, "      %s\n", line)
			}
		}
		// A file says what was meant; a cluster may since have been changed
		// directly. Such changes to the same resource are shown with the file's.
		if direct := directTo(path, clusterIDs, clusterSets); len(direct) > 0 {
			fmt.Fprintln(w, "  changed directly on a cluster, not in the file:")
			for _, d := range direct {
				set := ""
				for _, v := range d.command.Values {
					if v.Path == path {
						set = ", " + setTo(v)
					}
				}
				fmt.Fprintf(w, "  %s  %s (%s)%s  session %s\n", d.at.Local().Format("2 January 15:04"), d.command.Command, d.command.Target, set, d.session)
			}
		}
	}
	commandGroups()
	if severalSetIt(byValue, byCommandValue) {
		if line := hubLine(false); line != "" {
			fmt.Fprintf(w, "\n%s\n", line)
		}
	}
}

// setTo says what a command set a value to; what it was before is not known.
func setTo(v Value) string {
	switch {
	case v.Hidden:
		return "changed; it looks like a credential"
	case v.Unknown:
		return "set; the value was not on the command line"
	case v.New == "":
		return "removed"
	}
	return "set to " + v.New
}

// A commandHit is one value one command set.
type commandHit struct {
	why            string
	at             time.Time
	session        string
	new            string
	hidden         bool
	asked, command string
}

// commandHistory collects the values commands set that match picks, by where
// the command went and the value (joined by a zero byte), in the order first
// set, each value's oldest first, with the request each was run for.
func commandHistory(ids []string, sets [][]Entry, match func(path string) bool) ([]string, map[string][]commandHit) {
	byValue := map[string][]commandHit{}
	var order []string
	for i, es := range sets {
		asked := ""
		for _, e := range es {
			switch {
			case e.What == "prompt":
				asked = e.Text
			case e.What == "reason" && e.File == onTheCluster:
				for _, v := range e.Values {
					key := ""
					for _, k := range order {
						if strings.HasSuffix(k, "\x00"+v.Path) {
							key = k
						}
					}
					if hits := byValue[key]; len(hits) > 0 && hits[len(hits)-1].session == short(ids[i]) {
						hits[len(hits)-1].why = v.Reason
					}
				}
			case e.What == "command" && e.Command != nil && e.Command.Changes && !e.Command.Failed:
				for _, v := range e.Command.Values {
					if !match(v.Path) {
						continue
					}
					key := e.Command.Target + "\x00" + v.Path
					if _, seen := byValue[key]; !seen {
						order = append(order, key)
					}
					byValue[key] = append(byValue[key], commandHit{at: e.At, session: short(ids[i]), new: v.New, hidden: v.Hidden, asked: asked, command: e.Command.Command})
				}
			}
		}
	}
	for _, hits := range byValue {
		sort.SliceStable(hits, func(i, j int) bool { return hits[i].at.Before(hits[j].at) })
	}
	return order, byValue
}

// A hit is one recorded change to one value.
type hit struct {
	at         time.Time
	session    string
	old, new   string
	hidden     bool
	why, asked string
	outside    string
	// What the agent said about the value in the turn that changed it.
	chose, weighed string
}

// valueHistory collects every recorded change to the values match picks, by
// file and value (joined by a zero byte) in the order first changed, each
// value's changes oldest first.
func valueHistory(ids []string, sets [][]Entry, match func(file, path string) bool) ([]string, map[string][]hit) {
	byValue := map[string][]hit{}
	var order []string
	for i, es := range sets {
		for _, t := range turns(es) {
			for _, f := range t.files {
				fc := t.byFile[f]
				if fc == nil {
					continue
				}
				for _, v := range fc.values {
					if !match(f, v.Path) {
						continue
					}
					key := f + "\x00" + v.Path
					if _, seen := byValue[key]; !seen {
						order = append(order, key)
					}
					byValue[key] = append(byValue[key], hit{t.at, short(ids[i]), v.Old, v.New, v.Hidden, v.Reason, t.asked, t.outside, v.Chose, v.Weighed})
				}
			}
		}
	}
	for _, hits := range byValue {
		sort.SliceStable(hits, func(i, j int) bool { return hits[i].at.Before(hits[j].at) })
	}
	return order, byValue
}

type directChange struct {
	at      time.Time
	command Command
	session string
	asked   string
}

// kindNames are the names kubectl takes for each kind, short ones included.
var kindNames = map[string]string{
	"Deployment": "deployments?|deploy", "StatefulSet": "statefulsets?|sts", "DaemonSet": "daemonsets?|ds",
	"ConfigMap": "configmaps?|cm", "Secret": "secrets?", "Service": "services?|svc", "Job": "jobs?", "CronJob": "cronjobs?|cj",
	"Ingress": "ingress(es)?|ing", "HorizontalPodAutoscaler": "horizontalpodautoscalers?|hpa",
	// NVKE's, as nvkectl names them.
	"NodePool": "nodepools?", "Cluster": "clusters?",
}

// directTo lists the commands that changed, directly on a cluster, the
// resource a value's path names, as Deployment/api/ for kubectl scale deploy/api.
func directTo(path string, ids []string, sets [][]Entry) []directChange {
	parts := strings.SplitN(path, "/", 3)
	if len(parts) == 3 && parts[0] == "Release" {
		return releaseChanges(parts[1], path, ids, sets)
	}
	if serviceKinds[parts[0]] != "" {
		return serviceChanges(path, ids, sets)
	}
	if len(parts) < 3 || kindNames[parts[0]] == "" {
		return nil
	}
	// A node pool is named within its cluster, as CLUSTER:POOL, and nvkectl
	// names the cluster with --cluster.
	name, cluster := parts[1], ""
	if c, p, ok := strings.Cut(name, ":"); ok && parts[0] == "NodePool" {
		name, cluster = p, c
	}
	names := regexp.MustCompile(`(?i)(^|\s)(` + kindNames[parts[0]] + `)(/|\s+)` + regexp.QuoteMeta(name) + `(\s|$)`)
	inCluster := func(cmd string) bool {
		return cluster == "" || regexp.MustCompile(`(^|\s)(--cluster[= ]|-c\s+)`+regexp.QuoteMeta(cluster)+`(\s|$)`).MatchString(cmd)
	}
	var out []directChange
	for i, es := range sets {
		asked := ""
		for _, e := range es {
			if e.What == "prompt" {
				asked = e.Text
			}
			// A curl to NVKE's API names the object by its ID; its values,
			// named by the object's name, say which it changed.
			if e.What == "command" && e.Command != nil && e.Command.Changes && !e.Command.Failed && (names.MatchString(e.Command.Command) && inCluster(e.Command.Command) || valuesOn(*e.Command, parts[0]+"/"+parts[1]+"/")) && setsOrMay(*e.Command, path) {
				out = append(out, directChange{e.At, *e.Command, short(ids[i]), asked})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}

// releaseChanges lists the helm commands that changed a release: those that
// set its values, and its install, upgrade, rollback and uninstall.
func releaseChanges(release, path string, ids []string, sets [][]Entry) []directChange {
	var out []directChange
	for i, es := range sets {
		asked := ""
		for _, e := range es {
			if e.What == "prompt" {
				asked = e.Text
			}
			if e.What != "command" || e.Command == nil || e.Command.Tool != "helm" || !e.Command.Changes || e.Command.Failed {
				continue
			}
			if helmRelease(e.Command.Command, "install", "upgrade", "rollback", "uninstall") == release && setsOrMay(*e.Command, path) {
				out = append(out, directChange{e.At, *e.Command, short(ids[i]), asked})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}

// setsOrMay says whether a command sets a value, or may have: one whose values
// are known and do not include it, such as kubectl set env when the value is
// the replicas, did not set it. A path ending in /x stands for any value of
// its resource.
func setsOrMay(c Command, path string) bool {
	if len(c.Values) == 0 {
		return true
	}
	resource, any := strings.CutSuffix(path, "/x")
	for _, v := range c.Values {
		if v.Path == path || (any && strings.HasPrefix(v.Path, resource+"/")) {
			return true
		}
	}
	return false
}

// clusterRecords are other folders' sessions that changed something on a
// cluster, each with only its requests, its commands and the reasons given for
// them, and labeled with the folder it ran in. A cluster is shared by every
// folder that reaches it, so a value set on it from one folder may since have
// been set again from another.
// clusterChangedElsewhere says whether a session in another folder changed a
// cluster, which this folder's sessions may reach too. A folder recorded before
// the index existed may have, so it counts.
func clusterChangedElsewhere(project string) bool {
	own := map[string]bool{}
	for _, k := range projectJournalKeys(project) {
		own[k] = true
	}
	dirs, _ := os.ReadDir(Dir())
	for _, d := range dirs {
		if !d.IsDir() || own[d.Name()] {
			continue
		}
		index, err := os.ReadFile(filepath.Join(Dir(), d.Name(), indexName))
		if err != nil || strings.Contains(string(index), onCluster+"\n") {
			return true
		}
	}
	return false
}

func clusterRecords(project string) []sessionRecord {
	own := map[string]bool{}
	for _, k := range projectJournalKeys(project) {
		own[k] = true
	}
	dirs, _ := os.ReadDir(Dir())
	var out []sessionRecord
	for _, d := range dirs {
		if !d.IsDir() || own[d.Name()] {
			continue
		}
		folder := filepath.Join(Dir(), d.Name())
		// The folder's index says whether any of its sessions changed a cluster;
		// a folder recorded before the index existed is read to find out.
		if index, err := os.ReadFile(filepath.Join(folder, indexName)); err == nil && !strings.Contains(string(index), onCluster+"\n") {
			continue
		}
		for _, sdir := range sessionsIn(folder) {
			var kept []Entry
			changed := false
			for _, e := range readEntries(filepath.Join(sdir, "entries.jsonl")) {
				switch {
				case e.What == "prompt", e.What == "reason" && e.File == onTheCluster:
					kept = append(kept, e)
				case e.What == "command" && e.Command != nil && e.Command.Changes:
					kept = append(kept, e)
					changed = true
				}
			}
			if changed {
				out = append(out, sessionRecord{filepath.Base(sdir) + anotherFolder + d.Name(), kept})
			}
		}
	}
	return out
}

// summarize is the folder's story for a person who asks what their agents
// changed: each value changed, grouped by file, the file and the value changed
// last first, and under each value its changes, each with the request behind
// it. What the agents said and what the turns cost are left to the session
// view; a value's whole record is /cub:why.
func summarize(w io.Writer, ids []string, sets [][]Entry) {
	order, byValue := latestFirst(ids, sets)
	if len(order) == 0 {
		fmt.Fprintln(w, "No change to configuration is recorded in this folder yet. Each value an agent changes is recorded here, with your request.")
		return
	}
	sessions := map[string]bool{}
	for _, k := range order {
		for _, h := range byValue[k] {
			sessions[h.session] = true
		}
	}
	fmt.Fprintf(w, "What agents changed in this folder, latest first: %s in %s.\n", words.Count(len(order), "value"), words.Count(len(sessions), "session"))
	file := ""
	for _, k := range order {
		f, _, _ := strings.Cut(k, "\x00")
		if f != file {
			file = f
			fmt.Fprintf(w, "\n%s\n", f)
		}
		for _, line := range valueBlock(k, byValue[k]) {
			fmt.Fprintln(w, line)
		}
	}
	fmt.Fprintln(w, "\nEvery change to one value, in full: /cub:why NAME, such as /cub:why "+shortPath(func() string { _, p, _ := strings.Cut(order[0], "\x00"); return p }())+".")
}

// latestFirst is every recorded change to every value, as the summary orders
// them: by file, the file and the value changed last first, each value's keys
// kept together under its file.
func latestFirst(ids []string, sets [][]Entry) ([]string, map[string][]hit) {
	order, byValue := latestValues(ids, sets)
	var files []string
	byFile := map[string][]string{}
	for _, k := range order {
		f, _, _ := strings.Cut(k, "\x00")
		if byFile[f] == nil {
			files = append(files, f)
		}
		byFile[f] = append(byFile[f], k)
	}
	order = order[:0]
	for _, f := range files {
		order = append(order, byFile[f]...)
	}
	return order, byValue
}

// latestValues orders settings by the time of their last recorded change.
func latestValues(ids []string, sets [][]Entry) ([]string, map[string][]hit) {
	order, byValue := valueHistory(ids, sets, func(string, string) bool { return true })
	// Values set by commands, on a cluster or in a service, under where they
	// were set: a value set in Vercel is as much the agents' work as one in
	// a file, and was missing from the summary.
	corder, cvalues := commandHistory(ids, sets, func(string) bool { return true })
	for _, k := range corder {
		var hs []hit
		for _, c := range cvalues[k] {
			hs = append(hs, hit{at: c.at, session: c.session, new: c.new, hidden: c.hidden, why: c.why, asked: c.asked})
		}
		byValue[k] = hs
		order = append(order, k)
	}
	latest := func(k string) time.Time { h := byValue[k]; return h[len(h)-1].at }
	sort.SliceStable(order, func(i, j int) bool { return latest(order[i]).After(latest(order[j])) })
	return order, byValue
}

// valueBlock is one value's lines in the summary: its chain of values, then
// each change, latest first, with the request behind it. A credential's values
// are never in them.
func valueBlock(key string, hits []hit) []string {
	_, path, _ := strings.Cut(key, "\x00")
	chain := show(hits[0].old)
	for _, h := range hits {
		chain += " → " + show(h.new)
	}
	if hits[len(hits)-1].hidden {
		chain = "changed; it looks like a credential"
	}
	lines := []string{fmt.Sprintf("  %s  %s", path, chain)}
	for i := len(hits) - 1; i >= 0; i-- {
		h := hits[i]
		to := show(h.new)
		if h.hidden {
			to = "(hidden)"
		}
		lines = append(lines, fmt.Sprintf("    %s  → %s  %s", h.at.Local().Format("2 Jan 15:04"), to, h.explanation()))
	}
	return lines
}

func (h hit) explanation() string {
	switch {
	case h.outside != "":
		return "changed outside an agent session"
	case h.why != "":
		return "why: " + clipLine(wholeLine(h.why), 110)
	case h.asked != "":
		return "asked: " + strconv.Quote(firstSentence(h.asked, 200))
	}
	return ""
}
