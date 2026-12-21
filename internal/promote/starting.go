package promote

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// A production copy whose first value came from settings files an agent
// wrote holds starting values, not approved. Arrival adopts a folder with
// nothing waiting, so nothing else would ever ask a person about that first
// value: it would reach production with no approval recorded. The copy's
// Space carries a mark naming the exact revision, who wrote it, and whose
// approval counts, which only the owner can write; an agent's key cannot
// change a production copy's Space. A person approves that exact revision
// with ConfigHub's own approval, an Attestation of it, and every path in
// cub mini that delivers the copy, or hands out a key to read it for
// delivery, reads the mark and the attestations and refuses until then. The
// mark alone does nothing: each of those paths enforces it.
//
// Two ways bring a folder into a hub, and both mark by the one rule,
// AgentWroteStart: arrival, and cub mini adopt, whoever runs it. Adopt leaves
// production a change order the person approves, which shows those values,
// so approving that order approves them too, when it showed that exact
// revision.

const startingKey = "confighub.com/StartingValues"

// StartingValues is the mark.
type StartingValues struct {
	Unit      string   `json:"unit"`
	Revision  int      `json:"revision"`
	WrittenBy string   `json:"writtenBy"`
	Approvers []string `json:"approvers"`
	// Order is BASE/ORDER, the change order adopt left for production, whose
	// approval also approves these values when it shows this revision.
	Order string `json:"order,omitempty"`
}

// Starting is a copy's starting values and whether they are approved.
type Starting struct {
	Space      string
	Mark       StartingValues
	ApprovedBy string // the user ID whose approval counts; empty while it waits
	ApprovedAt string
	// With is what cub mini approve names to approve them: the order adopt
	// left, while it waits, or else the copy.
	With string
}

// StartingSaid is the one line the person is shown where production's first
// value came from files an agent wrote: at the end of the arrival line, and
// in what adopt prints.
const StartingSaid = "An agent wrote production's settings, so nothing delivers them until you approve them: run cub mini waiting."

// AgentWroteStart says whether an agent wrote a file that production's first
// value is made from, and names it, from the plugin's record in each of
// configs. The files are the shared ones, and, unless the turn that brings
// the hub wrote them (newApp), production's own; a production file written
// in that turn waits as a proposal instead. A record that was altered cannot
// say an agent did not write them, so they are taken as an agent's.
func AgentWroteStart(project string, configs []string, newApp bool) (string, bool) {
	return agentWroteStartIn([]string{project}, project, configs, newApp)
}

// agentWroteStartIn is AgentWroteStart for an app in dir, read from the
// record kept for each of records: the folders an agent's session may have
// worked in that hold dir.
func agentWroteStartIn(records []string, dir string, configs []string, newApp bool) (string, bool) {
	files := []string{".env", "app.env"}
	if !newApp {
		files = append(files, ".env.production", ".env.prod")
	}
	saved, had := os.LookupEnv("CUB_CONFIG")
	defer func() {
		if had {
			os.Setenv("CUB_CONFIG", saved)
		} else {
			os.Unsetenv("CUB_CONFIG")
		}
	}()
	var first journal.AgentWrite
	found, altered := false, ""
	for _, cfg := range configs {
		if cfg == "" {
			continue
		}
		os.Setenv("CUB_CONFIG", cfg)
		for _, record := range records {
			if where, bad := journal.RecordAltered(record); bad && altered == "" {
				altered = where
			}
			if w, ok := journal.AgentWroteIn(record, dir, files); ok && (!found || w.At.Before(first.At)) {
				first, found = w, true
			}
		}
	}
	if found {
		return first.Who(), true
	}
	if altered != "" {
		return "an agent, as far as this machine can tell: its record of what agents changed in this folder was altered (" + altered + ")", true
	}
	if newApp {
		// The hook's own event says a file was written in this turn.
		return "an agent, in the session that brought the hub", true
	}
	return "", false
}

// recordFolders are the folders whose record may say what an agent wrote in
// dir: dir, and each folder above it up to its Git repository's root, as
// given and with links resolved, since a session's record is kept for the
// folder it was started in.
func recordFolders(dir string) (string, []string) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	resolved := abs
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		resolved = r
	}
	inGit := false
	for d := resolved; d != filepath.Dir(d); d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			inGit = true
			break
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, start := range []string{abs, resolved} {
		for d := start; ; d = filepath.Dir(d) {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
			if _, err := os.Stat(filepath.Join(d, ".git")); !inGit || err == nil || d == filepath.Dir(d) {
				break
			}
		}
	}
	return resolved, out
}

// recordConfigs are the cub configurations whose record says what agents
// wrote in a folder: the one in use, the person's, and each agent's that
// cub mini require-approval --agent made beside it.
func recordConfigs(config string) []string {
	if config == "" {
		home, _ := os.UserHomeDir()
		config = filepath.Join(home, ".confighub")
	}
	config = filepath.Clean(config)
	person := config
	if i := strings.LastIndex(config, "-agent-"); i > 0 {
		person = config[:i]
	}
	out := []string{config}
	if person != config {
		out = append(out, person)
	}
	agents, _ := filepath.Glob(person + "-agent-*")
	for _, a := range agents {
		if a != config {
			out = append(out, a)
		}
	}
	return out
}

func (s Starting) Waiting() bool { return s.ApprovedBy == "" }

func (s Starting) with() string {
	if s.With != "" {
		return s.With
	}
	return s.Space
}

// MarkStarting marks the head revision of APP-VARIANT's unit as starting
// values an agent wrote. The people whose approval counts are those the
// copy's approval rule names, read now, by the owner, since the key that
// delivers cannot read the rule.
func MarkStarting(c cubclient.Client, app, variant, unit, writtenBy string) (StartingValues, error) {
	return markStarting(c, app, variant, unit, writtenBy, "")
}

func markStarting(c cubclient.Client, app, variant, unit, writtenBy, order string) (StartingValues, error) {
	space := app + "-" + variant
	m := StartingValues{Unit: unit, WrittenBy: writtenBy, Order: order}
	wf, err := c.Object("ChangeWorkflow", "changeworkflow", "get", app+"-"+variant+"-approval", "--space", "workflows")
	if err != nil {
		return m, fmt.Errorf("%s has no approval rule to mark its starting values against: %w", space, hubError(err))
	}
	seen := map[string]bool{}
	for _, p := range list(wf, "AttestationPrerequisites") {
		if typ := str(p, "Type"); typ != "" && typ != "Approval" {
			continue
		}
		for _, id := range list(p, "FromUserIDs") {
			if id := text(id); id != "" && !seen[id] {
				seen[id] = true
				m.Approvers = append(m.Approvers, id)
			}
		}
	}
	sort.Strings(m.Approvers)
	if len(m.Approvers) == 0 {
		return m, fmt.Errorf("the approval rule for %s names nobody whose approval counts", space)
	}
	u, err := c.Object("Unit", "unit", "get", unit, "--space", space)
	if err != nil {
		return m, hubError(err)
	}
	if m.Revision = cubclient.Number(u, "HeadRevisionNum"); m.Revision < 1 {
		return m, fmt.Errorf("%s/%s has no revision to mark", space, unit)
	}
	body, _ := json.Marshal(m)
	return m, annotate(c, space, map[string]any{startingKey: string(body)})
}

// ReadStarting reads a copy's starting values. It returns nil when the copy
// has none to approve, and an error when it cannot tell, which a delivery
// takes as a refusal.
func ReadStarting(c cubclient.Client, space string) (*Starting, error) {
	sp, err := c.Object("Space", "space", "get", space)
	if err != nil {
		return nil, fmt.Errorf("could not read %s to see whether its starting values are approved: %w", space, hubError(err))
	}
	return readStartingOf(c, space, sp)
}

func readStartingOf(c cubclient.Client, space string, sp map[string]any) (*Starting, error) {
	raw := str(sp, "Annotations", startingKey)
	if raw == "" {
		return nil, nil
	}
	st := &Starting{Space: space, With: space}
	if err := json.Unmarshal([]byte(raw), &st.Mark); err != nil || st.Mark.Unit == "" || st.Mark.Revision < 1 {
		// A mark that cannot be read is never taken as approved.
		st.Mark = StartingValues{Unit: firstOf(st.Mark.Unit, "app"), Revision: st.Mark.Revision, WrittenBy: "an agent (the mark could not be read)"}
		return st, nil
	}
	revs, err := rows(c, "revision", "list", "--space", space, st.Mark.Unit)
	if err != nil {
		return st, fmt.Errorf("could not read %s's revisions to see whether its starting values are approved: %w", space, hubError(err))
	}
	atts, err := rows(c, "attestation", "list", "--space", space)
	if err != nil {
		return st, fmt.Errorf("could not read %s's approvals: %w", space, hubError(err))
	}
	st.ApprovedBy, st.ApprovedAt = startingApproval(st.Mark, revs, atts, time.Now())
	if base, name, ok := strings.Cut(st.Mark.Order, "/"); ok && st.Waiting() {
		// Named only while it waits; a key that cannot read it is told the copy.
		if co, err := c.Object("ChangeOrder", "changeorder", "get", name, "--space", base); err == nil {
			if state := cubclient.String(co, "State"); state == "New" || state == "InProgress" {
				st.With = st.Mark.Order
			}
		}
	}
	return st, nil
}

// startingApproval is the approval that counts for the marked revision: an
// Approval that passed, recorded about that revision of that unit by one of
// the people the mark names, not withdrawn and not expired.
func startingApproval(m StartingValues, revs, atts []map[string]any, now time.Time) (by, at string) {
	about := map[string]bool{}
	for _, r := range revs {
		r := unwrapped(r, "Revision")
		if cubclient.Number(r, "RevisionNum") == m.Revision {
			for _, id := range keys(r["Attestations"]) {
				about[id] = true
			}
		}
	}
	approver := map[string]bool{}
	for _, id := range m.Approvers {
		approver[id] = true
	}
	withdrawn := map[string]bool{}
	for _, a := range atts {
		if id := cubclient.String(unwrapped(a, "Attestation"), "RevokedAttestationID"); id != "" {
			withdrawn[id] = true
		}
	}
	for _, a := range atts {
		a := unwrapped(a, "Attestation")
		id := cubclient.String(a, "AttestationID")
		if !about[id] || withdrawn[id] || cubclient.String(a, "RevokedAttestationID") != "" {
			continue
		}
		if cubclient.String(a, "Type") != "Approval" || cubclient.String(a, "Result") != "Pass" || !approver[cubclient.String(a, "UserID")] {
			continue
		}
		if until := cubclient.String(a, "ExpiresAt"); until != "" {
			if t, err := time.Parse(time.RFC3339Nano, until); err == nil && !t.After(now) {
				continue
			}
		}
		return cubclient.String(a, "UserID"), cubclient.String(a, "CreatedAt")
	}
	return "", ""
}

// Refusal is what a delivery says while the starting values wait. stopped
// says what did not happen, such as "not pulled".
func (s Starting) Refusal(stopped string) error {
	return fmt.Errorf("%s: %s holds starting values, not approved (revision %d of %s, written by %s). Its first delivery waits until a person approves that exact revision, in a terminal: "+personCub()+" mini approve %s", stopped, s.Space, s.Mark.Revision, s.Mark.Unit, s.Mark.WrittenBy, s.with())
}

// MayDeliver is the one check every delivery path makes: nil when the copy
// has no starting values waiting. Where it cannot tell, it refuses.
func MayDeliver(c cubclient.Client, space, stopped string) error {
	st, err := ReadStarting(c, space)
	return startingVerdict(st, err, stopped)
}

func mayDeliverOf(c cubclient.Client, space string, sp map[string]any, stopped string) error {
	st, err := readStartingOf(c, space, sp)
	return startingVerdict(st, err, stopped)
}

func startingVerdict(st *Starting, err error, stopped string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", stopped, err)
	}
	if st != nil && st.Waiting() {
		return st.Refusal(stopped)
	}
	return nil
}

// startingWaiting lists every copy whose starting values wait, for cub mini
// waiting.
func startingWaiting(c cubclient.Client) []Starting {
	spaces, err := rows(c, "space", "list")
	if err != nil {
		return nil
	}
	var out []Starting
	for _, r := range spaces {
		sp := unwrapped(r, "Space")
		if str(sp, "Annotations", startingKey) == "" {
			continue
		}
		slug := cubclient.String(sp, "Slug")
		st, _ := readStartingOf(c, slug, sp)
		if st != nil && st.Waiting() {
			out = append(out, *st)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Space < out[j].Space })
	return out
}

func printStartingWaiting(w io.Writer, waiting []Starting) {
	for _, s := range waiting {
		fmt.Fprintf(w, "%s holds starting values, not approved: revision %d of %s, written by %s. It is not delivered until a person approves that exact revision:\n  "+personCub()+" mini approve %s\n", s.Space, s.Mark.Revision, s.Mark.Unit, s.Mark.WrittenBy, s.with())
	}
}

// approveStarting is cub mini approve SPACE for a copy whose starting values
// wait: the values shown, the person asked, and that exact revision approved
// with ConfigHub's own approval, keeping what was read in it.
func approveStarting(c cubclient.Client, st Starting, note string, yes bool) error {
	if err := aPerson(c, "approve"); err != nil {
		return err
	}
	data, err := c.Run("revision", "data", st.Mark.Unit, fmt.Sprint(st.Mark.Revision), "--space", st.Space)
	if err != nil {
		return hubError(err)
	}
	var values []string
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(k, "configHub.") {
			if secretSetting(k, v) {
				v = "(a credential's value, not shown)"
			}
			values = append(values, k+"="+v)
		}
	}
	fmt.Printf("%s holds starting values, not approved: revision %d of %s, written by %s.\n", st.Space, st.Mark.Revision, st.Mark.Unit, st.Mark.WrittenBy)
	for _, v := range values {
		fmt.Printf("  %s\n", v)
	}
	if !yes {
		ok, err := ask(fmt.Sprintf("Approve revision %d as %s's starting values, so that it may be delivered? [y/N] ", st.Mark.Revision, st.Space))
		if err != nil {
			return err
		}
		if !ok {
			fmt.Println("Nothing was approved.")
			return nil
		}
	}
	if err := attestStarting(c, st, note, fmt.Sprintf("the starting values of revision %d: %s", st.Mark.Revision, strings.Join(values, ", "))); err != nil {
		return err
	}
	fmt.Printf("Approved revision %d of %s/%s, its starting values. It may now be delivered.\n", st.Mark.Revision, st.Space, st.Mark.Unit)
	return nil
}

// attestStarting records the person's approval of st's exact revision, with
// what they read, and checks that it counts.
func attestStarting(c cubclient.Client, st Starting, note, read string) error {
	if len(read) > 900 {
		read = read[:900] + "…"
	}
	if _, err := c.Run("attestation", "create", "--space", st.Space, "--type", "Approval", "--revision", fmt.Sprint(st.Mark.Revision),
		"--where", "Slug = '"+st.Mark.Unit+"'", "--note", note,
		"--claim", startingKey+"="+fmt.Sprint(st.Mark.Revision), "--claim", claimRead+"="+read, "--claim", claimAgainst+"="+fmt.Sprintf("%s/%s revision %d", st.Space, st.Mark.Unit, st.Mark.Revision)); err != nil {
		return fmt.Errorf("the hub did not take your approval of %s's starting values: %w. Nothing was approved", st.Space, hubError(err))
	}
	again, err := ReadStarting(c, st.Space)
	if err != nil {
		return err
	}
	if again == nil || again.Waiting() {
		return fmt.Errorf("the hub kept the approval, but it does not count: only the people the approval rule for %s named when the values arrived may approve them. %s is not delivered", st.Space, st.Space)
	}
	return nil
}

// startingShown are the copies in w's scope whose starting values w's
// approval may approve: those adopt marked, where w is the order adopt left,
// or another order from the same app's base that an agent made in its place.
// Which revision w showed is checked when it is approved.
func startingShown(c cubclient.Client, w waitingOrder) []int {
	var out []int
	for j, space := range w.scope {
		st, err := ReadStarting(c, space)
		if err != nil || st == nil || !st.Waiting() || st.Mark.Order == "" {
			continue
		}
		if base, _, _ := strings.Cut(st.Mark.Order, "/"); base == w.base {
			out = append(out, j)
		}
	}
	return out
}

// revisionIn is unit's revision in what heads read of a Space, or 0.
func revisionIn(heads, unit string) int {
	_, units, _ := strings.Cut(heads, ":")
	for _, u := range strings.Split(units, ",") {
		if slug, n, ok := strings.Cut(u, "@"); ok && slug == unit {
			var r int
			fmt.Sscan(n, &r)
			return r
		}
	}
	return 0
}

// startingBefore is said before the person is asked to approve w, where it
// shows a copy's starting values: approving w approves them too.
func startingBefore(c cubclient.Client, w waitingOrder) {
	for _, j := range startingShown(c, w) {
		st, err := ReadStarting(c, w.scope[j])
		if err != nil || st == nil {
			continue
		}
		fmt.Printf("  %s holds starting values, not approved: revision %d of %s, written by %s. Approving this approves them too.\n", st.Space, st.Mark.Revision, st.Mark.Unit, st.Mark.WrittenBy)
	}
}

// coverStarting is the approval of w, by a person, also recorded for the
// starting values it showed: only where what was shown, and what the copy
// holds now, are the exact revision marked. Otherwise it says the values are
// not covered, and what approves them.
func coverStarting(c cubclient.Client, w waitingOrder, note string) error {
	for _, j := range startingShown(c, w) {
		st, err := ReadStarting(c, w.scope[j])
		if err != nil {
			return err
		}
		if st == nil || !st.Waiting() {
			continue
		}
		shown, now := revisionIn(w.heads[j], st.Mark.Unit), revisionIn(heads(c, st.Space), st.Mark.Unit)
		if shown != st.Mark.Revision || now != st.Mark.Revision {
			fmt.Printf("This approval does not cover %s's starting values: they are revision %d of %s, and %s holds revision %d now, which this approval did not show. They are not delivered until a person approves them: "+personCub()+" mini approve %s\n", st.Space, st.Mark.Revision, st.Mark.Unit, st.Space, now, st.Space)
			continue
		}
		if err := aPerson(c, "approve"); err != nil {
			return err
		}
		read := fmt.Sprintf("the starting values of revision %d, as %s/%s showed them: %s", st.Mark.Revision, w.base, w.name, strings.Join(w.shown(j), "; "))
		if err := attestStarting(c, *st, note, read); err != nil {
			return err
		}
		fmt.Printf("Approved revision %d of %s/%s too, its starting values, as shown above.\n", st.Mark.Revision, st.Space, st.Mark.Unit)
	}
	return nil
}

// startingNamed is the copy cub mini approve names, when its starting values
// wait; with nothing named, the only such copy, if nothing else waits.
func startingNamed(c cubclient.Client, names []string) (*Starting, error) {
	if len(names) == 1 {
		if strings.Contains(names[0], "/") {
			return nil, nil
		}
		if _, err := c.Object("Space", "space", "get", names[0]); err != nil {
			return nil, nil
		}
		st, err := ReadStarting(c, names[0])
		if err != nil || st == nil || !st.Waiting() {
			return nil, err
		}
		return st, nil
	}
	if len(names) == 0 {
		if waiting := startingWaiting(c); len(waiting) == 1 {
			if orders, _, err := gatherWaiting(c); err == nil && len(orders) == 0 {
				return &waiting[0], nil
			}
		}
	}
	return nil, nil
}

// startingReceipt is the receipt's line for a copy's starting values: what
// they are, who wrote them, and who approved which revision.
func (h receiptHub) startingReceipt(line func(string, string), space, unit string, n int) {
	st, err := ReadStarting(h.c, space)
	if err != nil {
		line("Starting", "whether this copy's starting values are approved could not be read: "+err.Error())
		return
	}
	if st == nil || st.Mark.Unit != unit {
		return
	}
	which := ""
	if n != st.Mark.Revision {
		which = fmt.Sprintf("revision %d: ", st.Mark.Revision)
	}
	if st.Waiting() {
		line("Starting", fmt.Sprintf("%sstarting values, not approved, written by %s. A person approves that exact revision before its first delivery: "+personCub()+" mini approve %s", which, st.Mark.WrittenBy, st.with()))
		return
	}
	line("Starting", fmt.Sprintf("starting values written by %s; revision %d approved by %s at %s", st.Mark.WrittenBy, st.Mark.Revision, h.who(st.ApprovedBy), when(st.ApprovedAt)))
}
