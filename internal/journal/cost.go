package journal

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// What a change cost goes with the change into a hub: the model use of the
// turn that made it, kept as figures a hub can hold beside the revision. A
// turn is one cost however many values it changed, so each carries the key of
// its turn, and whoever adds them up counts each key once.

// A TurnCost is the model use of one turn: from the person's request to the
// end of the agent's answer.
type TurnCost struct {
	// Key names the turn: its session and when its request was made.
	Key     string
	Session string
	Start   time.Time
	// Seconds from the request to the last time its calls were counted.
	Seconds int64
	Usage
}

// The claims a cost is kept under in a hub, beside the revisions the turn
// made. Each holds a figure or a model's name, nothing else.
const (
	ClaimTurn       = "confighub.com/turn"
	ClaimSession    = "confighub.com/agent-session"
	ClaimClient     = "confighub.com/client"
	ClaimModels     = "confighub.com/models"
	ClaimCalls      = "confighub.com/calls"
	ClaimTokensIn   = "confighub.com/tokens-in"
	ClaimCacheRead  = "confighub.com/tokens-in-cache-read"
	ClaimCacheWrite = "confighub.com/tokens-in-cache-write"
	ClaimTokensOut  = "confighub.com/tokens-out"
	ClaimSeconds    = "confighub.com/seconds"
	ClaimSubCalls   = "confighub.com/subagent-calls"
	ClaimSubIn      = "confighub.com/subagent-tokens-in"
	ClaimSubOut     = "confighub.com/subagent-tokens-out"
	ClaimSubModels  = "confighub.com/subagent-models"
	ClaimRefused    = "confighub.com/lines-not-counted"
)

// turnKey names a turn by its session and when its request was made, to the
// nanosecond: two sessions that share an ID still have turns of their own.
func turnKey(session string, start time.Time) string {
	return session + "@" + start.UTC().Format(time.RFC3339Nano)
}

// turnCostAt is the cost of the turn of a session's record that a change made
// at a time belongs to: from the latest request before it to the next. It is
// nil when the turn's model use was not kept.
func turnCostAt(session string, es []Entry, at time.Time) *TurnCost {
	var start time.Time
	for _, e := range es {
		if e.What == "prompt" && !e.At.After(at) {
			start = e.At
		}
	}
	if start.IsZero() {
		return nil
	}
	c := TurnCost{Key: turnKey(session, start), Session: session, Start: start}
	for _, e := range es {
		if e.At.After(start) && e.What == "prompt" {
			break
		}
		if e.What == "usage" && e.Usage != nil && e.At.After(start) {
			c.addUp(*e.Usage)
			c.Seconds = int64(e.At.Sub(start).Round(time.Second) / time.Second)
		}
	}
	if c.Calls == 0 && c.Sub == nil {
		return nil
	}
	return &c
}

// CostOf is the cost of the turn of a session that made a change at a time,
// when model use is kept and the turn's was.
func CostOf(project, session string, at time.Time) *TurnCost {
	if !keepingUsage() {
		return nil
	}
	return turnCostAt(session, session0(project, session).entries(), at)
}

// KeepingUsage says whether model use is kept and carried: always, unless
// CUB_MINI_USAGE=0 turns it off.
func KeepingUsage() bool { return keepingUsage() }

// Claims are the turn's cost as claims a hub keeps: figures and models only.
func (c TurnCost) Claims() map[string]string {
	m := map[string]string{
		ClaimTurn:       c.Key,
		ClaimSession:    short(c.Session),
		ClaimClient:     "claude-code",
		ClaimModels:     strings.Join(c.Models, ","),
		ClaimCalls:      fmt.Sprint(c.Calls),
		ClaimTokensIn:   fmt.Sprint(c.in()),
		ClaimCacheRead:  fmt.Sprint(c.CacheRead),
		ClaimCacheWrite: fmt.Sprint(c.CacheWrite),
		ClaimTokensOut:  fmt.Sprint(c.Output),
		ClaimSeconds:    fmt.Sprint(c.Seconds),
	}
	if c.Sub != nil {
		m[ClaimSubCalls] = fmt.Sprint(c.Sub.Calls)
		m[ClaimSubIn] = fmt.Sprint(c.Sub.in())
		m[ClaimSubOut] = fmt.Sprint(c.Sub.Output)
		if len(c.Sub.Models) > 0 {
			m[ClaimSubModels] = strings.Join(c.Sub.Models, ",")
		}
	}
	if c.Refused > 0 {
		m[ClaimRefused] = fmt.Sprint(c.Refused)
	}
	if m[ClaimModels] == "" {
		delete(m, ClaimModels)
	}
	return m
}

// CostFromClaims reads a cost back from a hub's claims. A hub's claims can be
// written by anyone with the right to, so each figure is checked as the
// transcript's are, and a cost that cannot be true is refused, with why.
func CostFromClaims(cl map[string]string) (TurnCost, string) {
	var c TurnCost
	c.Key = cl[ClaimTurn]
	if c.Key == "" {
		return c, "it names no turn"
	}
	session, at, ok := strings.Cut(c.Key, "@")
	start, err := time.Parse(time.RFC3339Nano, at)
	if !ok || session == "" || err != nil {
		return c, "its turn is not named as a session and a time"
	}
	c.Session, c.Start = session, start
	num := func(k string, max int64) (int64, string) {
		v, ok := cl[k]
		if !ok {
			return 0, ""
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 || n > max {
			return 0, fmt.Sprintf("%s is %q, which no turn uses", strings.TrimPrefix(k, "confighub.com/"), v)
		}
		return n, ""
	}
	// A turn has at most a few thousand calls; the bounds are a hundred
	// times what a day of calls could use.
	const calls, tokens = 1_000_000, 1_000_000_000_000
	var why string
	figures := []struct {
		k   string
		max int64
		to  *int64
	}{{ClaimTokensIn, tokens, nil}, {ClaimCacheRead, tokens, &c.CacheRead}, {ClaimCacheWrite, tokens, &c.CacheWrite},
		{ClaimTokensOut, tokens, &c.Output}, {ClaimSeconds, 10 * 365 * 24 * 3600, &c.Seconds}}
	var in int64
	for _, f := range figures {
		n, w := num(f.k, f.max)
		if w != "" && why == "" {
			why = w
		}
		if f.to != nil {
			*f.to = n
		} else {
			in = n
		}
	}
	n, w := num(ClaimCalls, calls)
	if w != "" && why == "" {
		why = w
	}
	c.Calls = int(n)
	if c.CacheRead+c.CacheWrite > in {
		if why == "" {
			why = "it says more tokens came from the cache than came in"
		}
	}
	c.Input = in - c.CacheRead - c.CacheWrite
	if _, has := cl[ClaimSubCalls]; has {
		sc, w1 := num(ClaimSubCalls, calls)
		si, w2 := num(ClaimSubIn, tokens)
		so, w3 := num(ClaimSubOut, tokens)
		for _, w := range []string{w1, w2, w3} {
			if w != "" && why == "" {
				why = w
			}
		}
		c.Sub = &Usage{Calls: int(sc), Input: si, Output: so}
		for _, m := range strings.Split(cl[ClaimSubModels], ",") {
			if m = cleanModel(m); m != "" {
				c.Sub.Models = append(c.Sub.Models, m)
			}
		}
	}
	r, _ := num(ClaimRefused, calls)
	c.Refused = int(r)
	for _, m := range strings.Split(cl[ClaimModels], ",") {
		if m = cleanModel(m); m != "" {
			c.Models = append(c.Models, m)
		}
	}
	return c, why
}

// TokensIn is every input token of the turn, its subagents' included.
func (c TurnCost) TokensIn() int64 {
	n := c.in()
	if c.Sub != nil {
		n += c.Sub.in()
	}
	return n
}

// TokensOut is every output token of the turn, its subagents' included.
func (c TurnCost) TokensOut() int64 {
	n := c.Output
	if c.Sub != nil {
		n += c.Sub.Output
	}
	return n
}

// AllCalls is every call of the turn, its subagents' included.
func (c TurnCost) AllCalls() int {
	n := c.Calls
	if c.Sub != nil {
		n += c.Sub.Calls
	}
	return n
}

// Line says what the turn cost, as the record says it.
func (c TurnCost) Line() string { return usageLine(c.Usage) }

// Thousands writes a count with commas.
func Thousands(n int64) string { return thousands(n) }

// SentCost is the latest turn of a session in which the agent's own cub
// commands changed a hub and whose cost has not been sent yet, with its cost
// and the end of the window its revisions were made in: a few seconds after
// its calls were last counted, or the next request, if that came first. It is
// false when no such turn is waiting, or model use is not kept.
func SentCost(project, session string) (TurnCost, time.Time, bool) {
	if !keepingUsage() {
		return TurnCost{}, time.Time{}, false
	}
	es := session0(project, session).entries()
	type turn struct {
		start, end, next time.Time
		sent             bool
	}
	var turns []*turn
	done := map[string]bool{}
	for _, e := range es {
		var t *turn
		if len(turns) > 0 {
			t = turns[len(turns)-1]
		}
		switch {
		case e.What == "prompt":
			if t != nil {
				t.next = e.At
			}
			turns = append(turns, &turn{start: e.At})
		case t == nil:
		case e.What == "usage":
			t.end = e.At
		case e.What == "command" && e.Command != nil:
			c := e.Command
			t.sent = t.sent || c.Tool == "cub" && c.Changes && !c.Failed && !c.LineFailed
		case e.What == "cost-sent" || e.What == "cost-pending":
			done[e.Turn] = true
		}
	}
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		if !t.sent || t.end.IsZero() || done[turnKey(session, t.start)] {
			continue
		}
		c := turnCostAt(session, es, t.end)
		if c == nil {
			return TurnCost{}, time.Time{}, false
		}
		until := t.end.Add(5 * time.Second)
		if !t.next.IsZero() && t.next.Before(until) {
			until = t.next
		}
		return *c, until, true
	}
	return TurnCost{}, time.Time{}, false
}

// NoteCostSent records what carrying a turn's cost to the hub did.
func NoteCostSent(project, session, turn, note string) error {
	return session0(project, session).add(Entry{At: time.Now(), What: "cost-sent", Turn: turn, Text: note})
}

// A HubRevision is a revision an agent's key made in a hub during a turn.
type HubRevision struct {
	Space    string    `json:"space"`
	Unit     string    `json:"unit"`
	Revision int       `json:"revision"`
	UserID   string    `json:"userID"` // the key that made it
	Turn     string    `json:"turn"`   // the turn's key
	At       time.Time `json:"at"`     // when the turn started
}

// NoteCostPending records revisions whose turn's cost the agent's key could
// not keep in the hub, for a person's key to keep there later.
func NoteCostPending(project, session, why string, revs []HubRevision) error {
	turn := ""
	if len(revs) > 0 {
		turn = revs[0].Turn
	}
	return session0(project, session).add(Entry{At: time.Now(), What: "cost-pending", Turn: turn, Text: why, Revisions: revs})
}

// A PendingCost is a turn's cost waiting for a person's key to keep it beside
// the revisions an agent's key made with it.
type PendingCost struct {
	Session   string
	Cost      TurnCost
	Revisions []HubRevision
	dir       string // the session's record
}

// Carried records that a person's key kept the turn's cost with the
// revisions, or that it never will, so it is not tried again.
func (p PendingCost) Carried(note string) error {
	return session{dir: p.dir}.add(Entry{At: time.Now(), What: "cost-carried", Text: note, Revisions: p.Revisions})
}

// PendingCosts are the turns of a folder's sessions whose cost is waiting for
// a person's key, each once, oldest first: in this machine's record, and in
// the records of the agents' own configurations given, where an agent with a
// key of its own keeps its record.
func PendingCosts(project string, agentConfigs ...string) []PendingCost {
	if !keepingUsage() {
		return nil
	}
	roots := []string{filepath.Join(Dir(), key(project))}
	for _, c := range agentConfigs {
		roots = append(roots, filepath.Join(c, "agent-changes", key(project)))
	}
	var out []PendingCost
	for _, root := range roots {
		for _, dir := range sessionsIn(root) {
			es, _ := signedEntries(dir)
			out = append(out, pendingIn(filepath.Base(dir), dir, es)...)
		}
	}
	return out
}

func pendingIn(id, dir string, es []Entry) []PendingCost {
	pending := map[string][]HubRevision{}
	var order []string
	for _, e := range es {
		for _, rv := range e.Revisions {
			switch e.What {
			case "cost-pending":
				if _, ok := pending[rv.Turn]; !ok {
					order = append(order, rv.Turn)
				}
				pending[rv.Turn] = append(pending[rv.Turn], rv)
			case "cost-carried":
				delete(pending, rv.Turn)
			}
		}
	}
	var out []PendingCost
	for _, k := range order {
		revs, ok := pending[k]
		if !ok || len(revs) == 0 {
			continue
		}
		delete(pending, k)
		if c := turnCostAt(id, es, revs[0].At); c != nil && c.Key == k {
			out = append(out, PendingCost{Session: id, Cost: *c, Revisions: revs, dir: dir})
		}
	}
	return out
}

// sendCostIfSent starts carrying the turn's cost to the hub its agent's own
// commands changed, in the background, so that the agent does not wait for
// the hub. Nothing is printed and nothing is asked.
func (s session) sendCostIfSent() error {
	if _, _, ok := SentCost(s.project, filepath.Base(s.dir)); !ok {
		return nil
	}
	return sendCostLater(s.project, filepath.Base(s.dir))
}

// sendCostLater starts the background work. A test binary is not the
// plugin's program and cannot do it, so in tests it is a test's to replace.
var sendCostLater = func(project, session string) error {
	if testing.Testing() {
		return nil
	}
	return startLater(project, session, "cost")
}
