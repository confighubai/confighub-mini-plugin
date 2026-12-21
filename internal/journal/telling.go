package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The telling: what the person is told, and nothing else. Three of the four
// things are told here, each a hook's systemMessage at the end of the agent's
// turn, which Claude Code shows the person and does not give the agent:
//
//   - a change is waiting for them: the agent's turn ended with a change
//     proposed to a copy that runs, by a change order not yet approved;
//   - an agent is proposing again what was refused: a change order for a path
//     the hub refused the agent a change to, or whose earlier change order the
//     person gave up on;
//   - what the hub kept for them: a value with its reason, a new version taken
//     with their own values, the copies written out with their reasons, or a
//     copy made into another hub; the first time it does each in a week.
//
// The fourth, that something elsewhere needs a hub it can reach, is said by
// cub mini pull, pull-key and copy at the moment it is true. Everything else
// stays in the record at Stop: a change the person approved, a pull, an agent
// the gate stopped that did not try again. Recognised ConfigHub actions have a
// separate brief activity notice before execution. Each proposal is told once.
// CUB_MINI_TELL=0 turns the lines off.

// A Proposal is a change order an agent made: what it asks to reach which copy.
type Proposal struct {
	Base        string `json:"base"`
	Name        string `json:"name"`
	Space       string `json:"space,omitempty"` // the copy that runs, when the change order names it
	Description string `json:"description,omitempty"`
}

func telling() bool { return os.Getenv("CUB_MINI_TELL") != "0" }

// noteProposal records a change order the agent made as a proposal, with the
// values the turn changed in the base it asks from, each with its reason.
func (s session) noteProposal(c Command, now time.Time) error {
	p := c.Proposal
	component := componentOf(p.Base)
	var values []Value
	at := map[string]int{}
	for _, e := range s.sinceLastPrompt() {
		if e.What != "command" || e.Command == nil || e.Command.Tool != "cub" || !e.Command.Changes || e.Command.Failed || e.Command.LineFailed {
			continue
		}
		if !strings.HasSuffix(e.Command.Target, "Space "+p.Base) {
			continue
		}
		for _, v := range e.Command.Values {
			if i, ok := at[v.Path]; ok {
				values[i].New, values[i].Hidden = v.New, v.Hidden
				if v.Reason != "" {
					values[i].Reason = v.Reason
				}
				continue
			}
			at[v.Path] = len(values)
			values = append(values, v)
		}
	}
	if err := s.add(Entry{At: now, What: "proposal", Text: p.Base + "/" + p.Name, File: component, Kind: p.Space, Values: values, Command: &c}); err != nil {
		return err
	}
	return s.noteCommandWait(c, p, now)
}

var refusalWords = regexp.MustCompile(`(?i)permission denied|HTTP 403|forbidden|requires a ChangeWorkflow|not allowed`)

// refusalIn is the hub's refusal in a command's answer, in the hub's own few
// words and nothing else of the answer, or "" when the answer is no refusal.
func refusalIn(text string) string { return refusalWords.FindString(text) }

// noteRefusal records a change the hub refused the agent.
func (s session) noteRefusal(c Command, why string, now time.Time) error {
	space := spaceOf(c.Target)
	return s.add(Entry{At: now, What: "refused", Text: "the hub refused it: " + why, File: componentOf(space), Kind: space, Values: c.Values, Command: &c})
}

// componentOf is the Component a Space belongs to: api for api-base or
// api-live, and shop-k8s-api for shop-k8s-api-local.
func componentOf(space string) string {
	if c, ok := strings.CutSuffix(space, "-base"); ok {
		return c
	}
	if i := strings.LastIndex(space, "-"); i > 0 {
		return space[:i]
	}
	return space
}

// spaceOf is the Space a cub command's target names, or "".
func spaceOf(target string) string {
	if _, sp, ok := strings.Cut(target, "Space "); ok {
		return sp
	}
	return ""
}

// agentOf is the agent a cub command ran as: its cub context, or "".
func agentOf(target string) string {
	ctx, _, _ := strings.Cut(target, ", ")
	if strings.HasPrefix(ctx, "Space ") || strings.HasPrefix(ctx, "Component ") {
		return ""
	}
	return ctx
}

// checkProposals asks the hub what became of the proposals not yet closed, in
// this and earlier sessions of this folder: one the person gave up on is a
// refusal, and one taken is closed. Nothing is asked when none is open, or
// when cub is not on the path.
func (s session) checkProposals(now time.Time) {
	closed := map[string]bool{}
	var open []Entry
	for _, r := range records(s.project, false) {
		for _, e := range r.entries {
			switch e.What {
			case "closed":
				closed[e.Text] = true
			case "proposal":
				open = append(open, e)
			}
		}
	}
	cub := ""
	for _, p := range open {
		if closed[p.Text] {
			continue
		}
		if cub == "" {
			path, err := exec.LookPath("cub")
			if err != nil {
				return
			}
			cub = path
		}
		base, name, _ := strings.Cut(p.Text, "/")
		out, err := exec.Command(cub, "changeorder", "get", name, "--space", base, "-o", "json").Output()
		if err != nil {
			continue
		}
		var raw map[string]any
		if json.Unmarshal(out, &raw) != nil {
			continue
		}
		co := raw
		if nested, ok := raw["ChangeOrder"].(map[string]any); ok {
			co = nested
		}
		state, _ := co["State"].(string)
		switch state {
		case "", "New", "InProgress":
			continue
		case "Aborted":
			text := "you gave up " + p.Text
			if reason, _ := co["AbortedReason"].(string); strings.TrimSpace(reason) != "" {
				text += ": " + strings.TrimSpace(reason)
			}
			_ = s.add(Entry{At: now, What: "refused", Text: text, File: p.File, Kind: p.Kind, Values: p.Values, Command: p.Command})
		}
		closed[p.Text] = true
		_ = s.add(Entry{At: now, What: "closed", Text: p.Text, Kind: state})
	}
}

// closedProposals is every proposal closed in this folder's records.
func (s session) closedProposals() map[string]bool {
	closed := map[string]bool{}
	for _, r := range records(s.project, false) {
		for _, e := range r.entries {
			if e.What == "closed" {
				closed[e.Text] = true
			}
		}
	}
	return closed
}

// repeats is the refusal a proposal repeats: an earlier refusal of a change to
// one of the same paths of the same Component, by the hub or by the person
// giving an earlier change order up; or nil.
func (s session) repeats(p Entry) *Entry {
	var found *Entry
	for _, r := range records(s.project, false) {
		for i := range r.entries {
			e := r.entries[i]
			if e.What != "refused" || e.File != p.File || e.Text == "you gave up "+p.Text || strings.HasPrefix(e.Text, "you gave up "+p.Text+":") {
				continue
			}
			if strings.HasPrefix(e.Text, "the hub refused") && !e.At.Before(p.At) {
				continue
			}
			for _, pv := range p.Values {
				for _, rv := range e.Values {
					if pv.Path == rv.Path && (found == nil || e.At.After(found.At)) {
						found = &e
					}
				}
			}
		}
	}
	return found
}

// tell writes the turn's line for the person, if a proposal was made that
// has not been told: that it waits, or that it repeats a refusal.
func (s session) tell(now time.Time, out io.Writer, last ...string) error {
	if !telling() {
		return nil
	}
	entries := s.entries()
	told := map[string]bool{}
	for _, e := range entries {
		if e.What == "told" {
			told[e.Text] = true
		}
	}
	var pending []Entry
	for _, e := range entries {
		if e.What == "proposal" && !told[e.Text] {
			pending = append(pending, e)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	s.checkProposals(now)
	closed := s.closedProposals()
	var lines []string
	for _, p := range pending {
		if err := s.add(Entry{At: now, What: "told", Text: p.Text}); err != nil {
			return err
		}
		if closed[p.Text] {
			continue
		}
		carries := s.alsoCarries(p)
		if r := s.repeats(p); r != nil {
			lines = append(lines, againLine(p, *r)+carries)
			continue
		}
		// The agent's own answer already named the change and the command
		// that approves it: when the plugin has nothing to warn of, the line
		// says only what the person has, since a second copy of the command
		// is one more thing to read, which persons counted as in their way.
		// A warning is never left out for what the agent wrote: naming the
		// command does not say what else approving carries.
		if _, name, _ := strings.Cut(p.Text, "/"); carries == "" && len(last) > 0 && name != "" && strings.Contains(last[0], name) && (strings.Contains(last[0], "variant approve") || strings.Contains(last[0], "inbox approve") || strings.Contains(last[0], "mini approve")) {
			lines = append(lines, "ConfigHub plugin: "+spokenSpace(p.Kind)+" did not change; it waits for your yes.")
			continue
		}
		lines = append(lines, s.waitingLine(p, carries))
	}
	if len(lines) == 0 {
		return nil
	}
	CountFlow("M8")
	return json.NewEncoder(out).Encode(map[string]string{"systemMessage": strings.Join(lines, "\n")})
}

func (s session) waitingLine(p Entry, carries string) string {
	from := s.fromHub(p)
	var what []string
	for _, v := range p.Values {
		switch {
		case v.Hidden:
			what = append(what, v.Path+" (a credential)")
		case from[v.Path] != "" && from[v.Path] != v.New:
			what = append(what, fmt.Sprintf("%s from %s to %s", v.Path, from[v.Path], show(v.New)))
		default:
			what = append(what, fmt.Sprintf("%s to %s", v.Path, show(v.New)))
		}
	}
	space := p.Kind
	if space == "" {
		space = "SPACE"
	}
	change := p.File
	if len(what) > 0 {
		change += " " + strings.Join(what, ", ")
	} else {
		change += " (what it changes: cub mini promote " + space + " --change-order " + p.Text + " --dry-run)"
	}
	// What the person has first: the copy did not change, and will not
	// without them. Simulated persons read "waits for your approval" and two
	// commands as work handed to them, before anything they had gained.
	line := strings.ToUpper(spokenSpace(p.Kind)[:1]) + spokenSpace(p.Kind)[1:] + " did not change: it waits for your yes. The change: " + change + "."
	reason, who := "", "The agent"
	if p.Command != nil {
		if p.Command.Proposal != nil {
			reason = p.Command.Proposal.Description
		}
		if a := agentOf(p.Command.Target); a != "" {
			who = "The agent " + a
		}
	}
	for _, v := range p.Values {
		if reason == "" && v.Reason != "" {
			reason = v.Reason
		}
	}
	if reason != "" {
		line += fmt.Sprintf(" %s's reason: %q.", who, strings.TrimRight(clipLine(wholeLine(reason), 160), ".;: "))
	}
	cub := PersonCub(os.Getenv("CUB_CONFIG"))
	return line + carries + fmt.Sprintf(" To see it and approve it, in a terminal of your own: %s variant approve --change-order %s (it shows the change and asks first).", cub, p.Text) + s.keyOffer(p)
}

// keyOffer is the one offer the telling makes: when the agent that proposed
// for production did so with the person's own sign-in, which could approve
// it too, a key of its own that can only propose. It is the moment that
// shows what the key is for, and it is made once, under the offer rules.
func (s session) keyOffer(p Entry) string {
	ctx := ""
	if p.Command != nil {
		ctx = agentOf(p.Command.Target)
	}
	if onAgentKey(ctx) || !strings.HasSuffix(p.Kind, "-live") || !offerOnce(s.project, time.Now()) {
		return ""
	}
	return fmt.Sprintf(" Your agent did this with your own sign-in, so it could also have approved it; `cub mini require-approval %s --variant live --agent NAME` gives your agents a key that can only propose.", p.File)
}

var (
	// What cub mini upload and cub mini set print when production, or another
	// copy behind approval, is to take a change only once a person approves it.
	uploadOrder  = regexp.MustCompile(`(?:(?:mini|inbox) approve|variant approve --change-order) ([A-Za-z0-9._-]+-base)/([A-Za-z0-9._-]+)`)
	uploadCopy   = regexp.MustCompile(`\(([A-Za-z0-9._-]+)\) keeps its current settings`)
	uploadWord   = regexp.MustCompile(`(?m)^(Staging|Production|[A-Za-z0-9._-]+) keeps its current settings`)
	uploadReason = regexp.MustCompile(`(?m)with the reason: (.+)$`)
	uploadValue  = regexp.MustCompile(`(?m)^\s+([A-Za-z0-9_.\[\]-]+): (.*?) → (.*)$`)
	proposing    = regexp.MustCompile(`\bmini\s+(upload|set)\b`)
	// The sentence an upload or a set ends with when a copy waits for the
	// person, as the hub prints it, at the start of a line: what a script or
	// an app that runs cub shows of it, where its command cannot be read.
	uploadWaits = regexp.MustCompile(`(?m)^\S.* keeps its current settings until you approve this change\. To see the change and approve it:$`)
)

// uploadProposal is the change order that cub mini upload or cub mini set
// made for a copy behind approval, read from what it printed, with the
// values and the reason it printed; or nil. They make the change order
// themselves, so no cub changeorder create shows it, and the end of the turn
// said nothing of a change that waited.
func uploadProposal(command, answer string) (*Proposal, []Value) {
	if !proposing.MatchString(command) && !(runsHub(command) && uploadWaits.MatchString(answer)) {
		return nil, nil
	}
	m := uploadOrder.FindStringSubmatch(answer)
	if m == nil {
		return nil, nil
	}
	p := &Proposal{Base: m[1], Name: m[2]}
	// The copy that waits, as the upload names it: Staging or Production
	// for the copies adopt makes, else the Space by its name; a name in
	// brackets after the word is the Space's.
	switch c, w := uploadCopy.FindStringSubmatch(answer), uploadWord.FindStringSubmatch(answer); {
	case c != nil:
		p.Space = c[1]
	case w != nil && w[1] == "Staging":
		p.Space = componentOf(m[1]) + "-staging"
	case w != nil && w[1] == "Production":
		p.Space = componentOf(m[1]) + "-live"
	case w != nil:
		p.Space = w[1]
	default:
		p.Space = componentOf(m[1]) + "-live"
	}
	if r := uploadReason.FindStringSubmatch(answer); r != nil {
		p.Description = strings.TrimSpace(r[1])
	}
	var values []Value
	seen := map[string]bool{}
	for _, v := range uploadValue.FindAllStringSubmatch(answer, -1) {
		// An upload says a value once for each copy it reaches.
		if seen[v[1]] {
			continue
		}
		seen[v[1]] = true
		old := strings.TrimSpace(v[2])
		if old == "(not set)" {
			old = ""
		}
		values = append(values, Value{Path: v[1], Old: old, New: strings.TrimSpace(v[3]), Reason: p.Description})
	}
	return p, values
}

// noteUploadProposal records the change order an upload made as a proposal,
// with the values it printed.
func (s session) noteUploadProposal(c Command, p *Proposal, values []Value, now time.Time) error {
	// What an upload printed is the hub's word, not a file the session
	// changed, so it is cleaned here as the commands and files are: a value
	// that is or holds a credential is kept only as changed, and the reason
	// loses any credential written in it.
	p.Description = s.clean(p.Description)
	for i, v := range values {
		if Credential(v.Path, v.Old, v.New) || strings.HasPrefix(v.Old, credential) || strings.HasPrefix(v.New, credential) {
			values[i] = Value{Path: v.Path, Hidden: true}
		}
		values[i].Reason = p.Description
	}
	c.Proposal = p
	if err := s.add(Entry{At: now, What: "proposal", Text: p.Base + "/" + p.Name, File: componentOf(p.Base), Kind: p.Space, Values: values, Command: &c}); err != nil {
		return err
	}
	return s.noteCommandWait(c, p, now)
}

// spokenSpace names the copy a change order is for as a person does:
// production (APP-live), staging (APP-staging), or the Space's name.
func spokenSpace(space string) string {
	switch {
	case space == "":
		return "a copy"
	case strings.HasSuffix(space, "-live"):
		return "production (" + space + ")"
	case strings.HasSuffix(space, "-staging"):
		return "staging (" + space + ")"
	}
	return space
}

func againLine(p, r Entry) string {
	who := "An agent"
	if p.Command != nil {
		if a := agentOf(p.Command.Target); a != "" {
			who = "The agent " + a
		}
	}
	var paths []string
	for _, pv := range p.Values {
		for _, rv := range r.Values {
			if pv.Path == rv.Path {
				if pv.Hidden {
					paths = append(paths, pv.Path)
				} else {
					paths = append(paths, pv.Path+" to "+show(pv.New))
				}
			}
		}
	}
	return fmt.Sprintf("%s is proposing again what was refused: %s %s, as change order %s. The refusal it repeats: %s.", who, p.File, strings.Join(paths, ", "), p.Text, strings.TrimRight(clipLine(wholeLine(r.Text), 200), ".;: "))
}

// settingsExt is the file a Unit of each settings toolchain is read as, for
// the value a path has in the copy that runs.
var settingsExt = map[string]string{"AppConfig/Env": ".env", "AppConfig/TOML": ".toml", "AppConfig/INI": ".ini", "AppConfig/Properties": ".properties", "AppConfig/JSON": ".json", "AppConfig/YAML": ".yaml", "Kubernetes/YAML": ".yaml"}

// fromHub is what the copy that runs has now for each path a proposal changes,
// read from the hub when cub is on the path and the copy has a few Units; else
// nothing, and the line says only what is proposed.
func (s session) fromHub(p Entry) map[string]string {
	out := map[string]string{}
	if p.Kind == "" || len(p.Values) == 0 {
		return out
	}
	cub, err := exec.LookPath("cub")
	if err != nil {
		return out
	}
	raw, err := exec.Command(cub, "unit", "list", "--space", p.Kind, "-o", "json").Output()
	if err != nil {
		return out
	}
	var units []map[string]any
	if json.Unmarshal(raw, &units) != nil || len(units) > 8 {
		return out
	}
	for _, r := range units {
		u := r
		if n, ok := r["Unit"].(map[string]any); ok {
			u = n
		}
		slug, _ := u["Slug"].(string)
		tc, _ := u["ToolchainType"].(string)
		ext, ok := settingsExt[tc]
		if !ok {
			continue
		}
		data, err := exec.Command(cub, "unit", "data", slug, "--space", p.Kind).Output()
		if err != nil {
			continue
		}
		var flat map[string]string
		switch ext {
		case ".json", ".yaml":
			flat, _ = Flat(slug+ext, data)
		default:
			flat, _ = flatLines(data)
		}
		for _, v := range p.Values {
			if old, ok := flat[v.Path]; ok && !v.Hidden {
				out[v.Path] = old
			}
		}
	}
	return out
}

// orderMade says whether the hub's answer reports change order name made.
func orderMade(name, answer string) bool {
	return name != "" && strings.Contains(answer, "Successfully created changeorder "+name+" (")
}

var (
	diffColour  = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	diffChange  = regexp.MustCompile(`^\s*\d+: ([-+])(.*)$`) // the mark is the one column after the number; "- name: x" further in is YAML
	diffSetting = regexp.MustCompile(`^\s*(?:- )?([^=:#\s]+)\s*[:=]\s*(.*?)\s*(?:#.*)?$`)
)

// alsoCarries says what the proposal would take to the copy that runs beyond
// the values its turn set: the base can still hold a value set earlier, or one
// the person refused, and the line must not understate what they approve. It
// reads the hub, so it says nothing when cub is not on the path.
func (s session) alsoCarries(p Entry) string {
	base, _, _ := strings.Cut(p.Text, "/")
	if p.Kind == "" {
		return ""
	}
	cub, err := exec.LookPath("cub")
	if err != nil {
		return ""
	}
	raw, err := exec.Command(cub, "unit", "list", "--space", p.Kind, "-o", "json").Output()
	if err != nil {
		return ""
	}
	var units []map[string]any
	if json.Unmarshal(raw, &units) != nil || len(units) > 8 {
		return ""
	}
	var extra []string
	for _, r := range units {
		u := r
		if n, ok := r["Unit"].(map[string]any); ok {
			u = n
		}
		slug, _ := u["Slug"].(string)
		out, err := exec.Command(cub, "unit", "diff", "--space", p.Kind, slug, "--with-unit", base+"/"+slug).Output()
		if err != nil {
			continue
		}
		for _, c := range settingChanges(out) {
			if setThisTurn(p, c.key) {
				continue
			}
			text := s.clean(c.String())
			if why := s.refusedOf(c.key, p); why != "" {
				text += " (refused: " + strings.TrimRight(clipLine(wholeLine(why), 120), ".;: ") + ")"
			}
			extra = append(extra, text)
		}
	}
	if len(extra) == 0 {
		return ""
	}
	if len(extra) > 5 {
		extra = append(extra[:5], fmt.Sprintf("and %d more", len(extra)-5))
	}
	lead := "The shared settings also differ from " + strings.SplitN(spokenSpace(p.Kind), " (", 2)[0] + " in values this request did not set: "
	if len(p.Values) == 0 {
		lead = "The shared settings differ from " + strings.SplitN(spokenSpace(p.Kind), " (", 2)[0] + " in: "
	}
	return " " + lead + strings.Join(extra, ", ") + "."
}

type settingChange struct{ key, from, to string }

func (c settingChange) String() string {
	switch {
	case Secret(c.key):
		return c.key + " (a credential)"
	case c.from == "":
		return c.key + " set to " + show(c.to)
	case c.to == "":
		return c.key + " removed"
	}
	return c.key + " from " + show(c.from) + " to " + show(c.to)
}

// settingChanges reads cub unit diff's output as one change a setting.
func settingChanges(out []byte) []settingChange {
	var order []string
	byKey := map[string]*settingChange{}
	for _, l := range strings.Split(diffColour.ReplaceAllString(string(out), ""), "\n") {
		m := diffChange.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		kv := diffSetting.FindStringSubmatch(m[2])
		if kv == nil || strings.HasPrefix(kv[1], "configHub") {
			continue
		}
		c := byKey[kv[1]]
		if c == nil {
			c = &settingChange{key: kv[1]}
			byKey[kv[1]] = c
			order = append(order, kv[1])
		}
		if m[1] == "-" {
			c.from = kv[2]
		} else {
			c.to = kv[2]
		}
	}
	var changes []settingChange
	for _, k := range order {
		changes = append(changes, *byKey[k])
	}
	return changes
}

func lastSegment(path string) string { return lastKey(path) }

func setThisTurn(p Entry, key string) bool {
	for _, v := range p.Values {
		if lastSegment(v.Path) == key {
			return true
		}
	}
	return false
}

// refusedOf is the refusal on record for a setting of the proposal's Component.
func (s session) refusedOf(key string, p Entry) string {
	why := ""
	var at time.Time
	for _, r := range records(s.project, false) {
		for _, e := range r.entries {
			if e.What != "refused" || e.File != p.File || e.At.Before(at) {
				continue
			}
			for _, v := range e.Values {
				if lastSegment(v.Path) == key {
					why, at = e.Text, e.At
				}
			}
		}
	}
	return why
}

// onAgentKey says the session, or the cub context a command named, is an
// agent's key that require-approval --agent made: a configuration named
// CONFIG-agent-NAME, or one beside the person's for that context.
func onAgentKey(context string) bool {
	config := os.Getenv("CUB_CONFIG")
	if strings.Contains(filepath.Base(filepath.Clean(config)), "-agent-") {
		return true
	}
	if context == "" {
		return false
	}
	if config == "" {
		home, _ := os.UserHomeDir()
		config = filepath.Join(home, ".confighub")
	}
	return exists(filepath.Clean(config) + "-agent-" + context)
}

// What the hub kept. A story's moment is most often that the hub kept
// something for the person: a value with its reason, a new version taken
// with their own values kept, the copies written out with their reasons, or
// a copy made into another hub. The hub says so in one sentence when it does
// it, which the agent reads and the person does not see; the end of the turn
// tells the person in one line. It is said only on a turn in which the hub
// kept something, once, and never instead of a change waiting for them.
//
// Each is read from what the hub printed, which reaches the agent through an
// app or a wrapper that runs cub, and from the cub command itself, for when
// the agent hid what it printed. A sentence quoted in a page the agent reads
// is indented, and a line that only reads a file is not read at all.

var (
	hubSaved   = regexp.MustCompile(`(?m)^Saved in (\S+), with the reason: (.+?)\. A later version of what \S+ is made from will not overwrite this value\.$`)
	hubHas     = regexp.MustCompile(`(?m)^(\S+) already has (.+?)\. A later version of what \S+ is made from will not overwrite this value now\.$`)
	hubHasWhy  = regexp.MustCompile(`(?m)^Reason recorded beside the value: (.+)$`)
	hubUpdate  = regexp.MustCompile(`(?m)^\s+[~+-] \[(Update|Add|Delete)\] (\S+)\n\s+(.*)$`)
	hubTook    = regexp.MustCompile(`(?m)^Done\. Each copy kept its own values\.$`)
	hubUpdated = regexp.MustCompile(`(?m)^(\S+): updated\b`)
	hubYouKeep = regexp.MustCompile(`(?m)^\s+you keep\s+(.+?)\s{2,}yours: (.+?)\s+\(offered`)
	hubWrote   = regexp.MustCompile(`(?m)^Wrote .+ to (\S+), with the list in CHANGES\.md\.`)
	hubCopied  = regexp.MustCompile(`(?m)^Copied .+ from (\S+) in \S+\.`)
	// cub mini upload, of a copy behind approval: the shared settings it
	// changed, with the reason, and each value below it, indented.
	hubChanged  = regexp.MustCompile(`(?m)^Changed the shared settings \((\S+)\), with the reason: (.+)\n((?:  \S.*\n?)*)`)
	hubChange   = regexp.MustCompile(`(?m)^  (\S+): (.*?) → (.*)$`)
	fileReaders = map[string]bool{"cat": true, "head": true, "tail": true, "less": true, "more": true, "grep": true, "sed": true, "awk": true, "jq": true, "yq": true, "bat": true}
)

// runsHub says a shell line runs cub, or a program of the folder's that may
// run it: what it printed can be the hub's own words.
func runsHub(line string) bool {
	for _, part := range commandsOf(withoutHeredocs(line)) {
		words := unwrap(shellWords(strings.TrimSpace(part)))
		if len(words) == 0 {
			continue
		}
		name := filepath.Base(words[0])
		if name == "cub" || (strings.Contains(words[0], "/") && !fileReaders[name]) {
			return true
		}
	}
	return false
}

// keptIn is what the hub said it kept, in what a line printed.
func keptIn(line, answer string) []Entry {
	if !runsHub(line) {
		return nil
	}
	var out []Entry
	last := 0
	for _, m := range hubSaved.FindAllStringSubmatchIndex(answer, -1) {
		e := Entry{What: "kept", Kind: "saved", Text: answer[m[2]:m[3]]}
		for _, u := range hubUpdate.FindAllStringSubmatch(answer[last:m[0]], -1) {
			v := Value{Path: u[2], New: strings.TrimSpace(u[3]), Reason: answer[m[4]:m[5]]}
			switch u[1] {
			case "Update":
				v.Old, v.New, _ = strings.Cut(v.New, " → ")
			case "Delete":
				v.New = "taken out"
			}
			e.Values = append(e.Values, v)
		}
		if len(e.Values) == 0 {
			e.Values = []Value{{Reason: answer[m[4]:m[5]]}}
		}
		out, last = append(out, e), m[1]
	}
	for _, m := range hubHas.FindAllStringSubmatch(answer, -1) {
		e := Entry{What: "kept", Kind: "saved", Text: m[1]}
		why := ""
		if w := hubHasWhy.FindStringSubmatch(answer); w != nil {
			why = strings.TrimSpace(w[1])
		}
		for _, kv := range strings.Split(m[2], ", ") {
			if k, v, ok := strings.Cut(kv, "="); ok {
				e.Values = append(e.Values, Value{Path: k, New: v, Reason: why})
			}
		}
		out = append(out, e)
	}
	for _, m := range hubYouKeep.FindAllStringSubmatch(answer, -1) {
		out = append(out, Entry{What: "kept", Kind: "keeps", Values: []Value{{Path: strings.TrimSpace(m[1]), New: strings.Trim(strings.TrimSpace(m[2]), `"`)}}})
	}
	if hubTook.MatchString(answer) {
		e := Entry{What: "kept", Kind: "took"}
		for _, u := range hubUpdated.FindAllStringSubmatch(answer, -1) {
			e.Values = append(e.Values, Value{Path: u[1]})
		}
		out = append(out, e)
	}
	for _, m := range hubWrote.FindAllStringSubmatch(answer, -1) {
		out = append(out, Entry{What: "kept", Kind: "wrote", Text: m[1]})
	}
	for _, m := range hubCopied.FindAllStringSubmatch(answer, -1) {
		out = append(out, Entry{What: "kept", Kind: "copied", Text: m[1], File: contextOf(line)})
	}
	for _, m := range hubChanged.FindAllStringSubmatch(answer, -1) {
		e := Entry{What: "kept", Kind: "saved", Text: m[1]}
		for _, v := range hubChange.FindAllStringSubmatch(m[3], -1) {
			old := strings.TrimSpace(v[2])
			if old == "(not set)" {
				old = ""
			}
			e.Values = append(e.Values, Value{Path: v[1], Old: old, New: strings.TrimSpace(v[3]), Reason: strings.TrimSpace(m[2])})
		}
		if len(e.Values) == 0 {
			e.Values = []Value{{Reason: strings.TrimSpace(m[2])}}
		}
		out = append(out, e)
	}
	return out
}

// keptBy is what a cub command that worked asks the hub to keep, read from
// its arguments: what the turn tells when the agent hid what it printed.
func keptBy(c Command, line string) []Entry {
	if c.Tool != "cub" || !c.Changes || c.Failed || c.LineFailed || c.Via != "" {
		return nil
	}
	words := withoutRedirects(shellWords(c.Command))
	if len(words) < 2 {
		return nil
	}
	p := parseArgs(words[1:], keptTakes)
	if len(p.plain) < 2 || p.plain[0] != "mini" {
		return nil
	}
	switch p.plain[1] {
	case "set":
		if len(c.Values) > 0 {
			return []Entry{{What: "kept", Kind: "saved", Text: spaceOf(c.Target), Values: c.Values}}
		}
	case "promote":
		// Taking a change order is the person's approval taking effect,
		// not a new version.
		if p.flag("change-order") != "" {
			return nil
		}
		e := Entry{What: "kept", Kind: "took"}
		for _, sp := range p.plain[2:] {
			e.Values = append(e.Values, Value{Path: sp})
		}
		return []Entry{e}
	case "copy":
		if dir := p.flag("to-dir"); dir != "" {
			return []Entry{{What: "kept", Kind: "wrote", Text: dir}}
		}
		from := p.flag("from-context")
		if from == "" {
			from = filepath.Base(p.flag("from-file"))
		}
		if from != "" && from != "." && !strings.HasPrefix(from, "$") {
			e := Entry{What: "kept", Kind: "copied", Text: from, File: contextOf(line)}
			if len(p.plain) > 2 && !strings.HasPrefix(p.plain[2], "$") {
				e.Values = []Value{{Path: p.plain[2]}}
			}
			return []Entry{e}
		}
	}
	return nil
}

// keptTakes are the flags of cub mini set, promote and copy that take a
// value, so that the value is not read as the Component's name.
var keptTakes = func() map[string]bool {
	m := map[string]bool{"to-dir": true, "from-context": true, "from-file": true, "to-file": true, "to-oci": true, "from-oci": true,
		"where-space": true, "source-name": true, "name": true, "target": true, "from-git": true, "check-git": true, "since": true, "change-order": true}
	for k := range cubTakes {
		m[k] = true
	}
	return m
}()

// contextOf is the cub context a line names for the hub it writes to:
// CUB_CONTEXT=NAME before cub, or --context NAME; or "".
func contextOf(line string) string {
	for _, part := range commandsOf(withoutHeredocs(line)) {
		words := shellWords(strings.TrimSpace(part))
		for _, w := range words {
			if v, ok := strings.CutPrefix(w, "CUB_CONTEXT="); ok && v != "" && !strings.HasPrefix(v, "$") {
				return v
			}
		}
		if v := flagValue(words, "--context"); v != "" && !strings.HasPrefix(v, "$") {
			return v
		}
	}
	return ""
}

// noteKept records what the hub kept in a shell line, from what it printed
// and from the cub commands in it.
func (s session) noteKept(line, answer string, commands []Command, failed bool, now time.Time) error {
	kept := keptIn(line, answer)
	// A line that failed may have failed at any of its commands; only the
	// hub's own words say what it kept.
	for _, c := range commands {
		if !failed {
			kept = append(kept, keptBy(c, line)...)
		}
	}
	for _, e := range kept {
		e.At = now
		e.Text = s.clean(e.Text)
		for i, v := range e.Values {
			// What it replaced is checked too: an upload says the old value,
			// such as a connection address with its password in it.
			if v.Hidden || Credential(v.Path, v.Old, v.New) || strings.HasPrefix(v.Old, credential) || strings.HasPrefix(v.New, credential) {
				e.Values[i] = Value{Path: v.Path, Hidden: true, Reason: v.Reason}
			}
			e.Values[i].Reason = s.clean(e.Values[i].Reason)
		}
		if err := s.add(e); err != nil {
			return err
		}
	}
	return nil
}

// keptLine writes the turn's line of what the hub kept, if it kept anything.
func (s session) keptLine(now time.Time, out io.Writer) error {
	if !telling() {
		return nil
	}
	var kept []Entry
	for _, e := range s.sinceLastPrompt() {
		switch {
		case e.What == "told" && e.Text == "kept":
			return nil
		case e.What == "kept":
			kept = append(kept, e)
		}
	}
	kind, line := keptSentence(kept)
	if line == "" {
		return nil
	}
	// The line shows what the hub does for the person the first time it
	// does it; said again on every such turn it is a footer, which persons
	// counted as in their way. So each kind is said once a week a folder,
	// and a day of ordinary work after that says nothing.
	shown := readTips(s.project)
	if last, ok := shown["kept-"+kind]; ok && now.Sub(last) < tipEvery {
		return nil
	}
	shown["kept-"+kind] = now
	writeTips(s.project, shown)
	if err := s.add(Entry{At: now, What: "told", Text: "kept"}); err != nil {
		return err
	}
	CountFlow("M8")
	return json.NewEncoder(out).Encode(map[string]string{"systemMessage": "ConfigHub plugin: " + line})
}

// keptSentence says what the hub kept in a turn, in one line: values kept
// with their reasons, or a new version taken with them, first; else the
// copies written out; else a copy made into another hub.
func keptSentence(kept []Entry) (kind, line string) {
	var places, took, dirs, values, keeps []string
	var copied *Entry
	seen := map[string]bool{}
	once := func(list *[]string, kind, v string) {
		if v != "" && !seen[kind+"\x00"+v] {
			seen[kind+"\x00"+v] = true
			*list = append(*list, v)
		}
	}
	// A change the hub kept without naming its value counts as one, unless
	// the command named the values kept in the same copy.
	named := map[string]bool{}
	for _, e := range kept {
		for _, v := range e.Values {
			if e.Kind == "saved" && v.Path != "" {
				named[e.Text] = true
			}
		}
	}
	changes := 0
	for i, e := range kept {
		switch e.Kind {
		case "saved":
			once(&places, "place", e.Text)
			for _, v := range e.Values {
				switch {
				case v.Path == "" && !named[e.Text]:
					changes++
				case v.Path == "":
				case v.Hidden:
					once(&values, "value", shortPath(v.Path)+" (a credential)")
				default:
					once(&values, "value", shortPath(v.Path)+" "+show(v.New))
				}
			}
		case "keeps":
			for _, v := range e.Values {
				once(&keeps, "keeps", v.Path+" "+v.New)
			}
		case "took":
			took = append(took, "")
			for _, v := range e.Values {
				once(&places, "place", v.Path)
			}
		case "wrote":
			once(&dirs, "dir", strings.TrimSuffix(e.Text, "/")+"/")
		case "copied":
			if copied == nil {
				copied = &kept[i]
			}
		}
	}
	what := listed(values)
	n := len(values) + changes
	switch {
	case len(values) > 3:
		what = strings.Join(values[:3], ", ") + fmt.Sprintf(" and %d more", len(values)-3)
	case len(values) == 0 && changes == 1:
		what = "your change"
	case len(values) == 0 && changes > 1:
		what = fmt.Sprintf("your %d changes", changes)
	}
	where := listed(places)
	files := ""
	if len(dirs) > 0 {
		files = " Files with the reasons are in " + listed(dirs) + "."
	}
	switch {
	case len(took) > 0 && n > 0:
		reason := "with its reason"
		if n > 1 {
			reason = "each with its reason"
		}
		return "took", fmt.Sprintf("%s took the new version and kept %s, %s.%s", orCopy(where), what, reason, files)
	case len(took) > 0 && len(keeps) > 0:
		return "took", fmt.Sprintf("%s took the new version and kept %s.%s", orCopy(where), listed(keeps), files)
	case len(took) > 0:
		return "took", fmt.Sprintf("%s took the new version and kept its own values.%s", orCopy(where), files)
	case n == 1:
		return "saved", fmt.Sprintf("kept %s in %s, with its reason, so a later version will not overwrite it.%s", what, orCopy(where), files)
	case n > 1:
		return "saved", fmt.Sprintf("kept %s in %s, each with its reason, so a later version will not overwrite them.%s", what, orCopy(where), files)
	case len(dirs) > 0:
		return "wrote", listed(dirs) + "CHANGES.md lists what each copy changed, with the reason where one was given; nothing in the hub changed."
	case copied != nil:
		name, to := "the app", ""
		for _, e := range kept {
			if e.Kind == "copied" && len(e.Values) > 0 {
				name = e.Values[0].Path
			}
		}
		for _, e := range kept {
			if e.Kind == "copied" && e.File != "" {
				to = " to " + e.File
			}
		}
		return "copied", fmt.Sprintf("copied %s from %s%s, with the reasons kept beside its values; nothing on %s changed.", name, copied.Text, to, copied.Text)
	}
	return "", ""
}

// orCopy is a copy's name, or "the copy" when the hub did not name it.
func orCopy(where string) string {
	if where == "" {
		return "the copy"
	}
	return where
}
