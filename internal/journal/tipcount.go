package journal

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"
)

// The tips are counted on this machine, to learn which moment leads people to
// install confighub mini: how often each came up, how often its line was
// shown, and when confighub mini was installed. The count stays here; nothing
// is sent anywhere. cub mini changes --tips prints it.

type tipCount struct {
	Moments   map[string]*momentCount `json:"moments"`
	Installed time.Time               `json:"installed,omitempty"`
	Via       string                  `json:"via,omitempty"`       // how: cub mini get, or cub mini install
	After     string                  `json:"after,omitempty"`     // the moment last shown before it
	AfterSeen time.Time               `json:"afterSeen,omitempty"` // when that was shown
	Flows     map[string]*flowCount   `json:"flows,omitempty"`     // each flow started here, by its ID in docs/flows
}

type flowCount struct {
	Count int       `json:"count"`
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
}

// countingFlows says whether flows are counted: always, on this machine
// only, unless turned off.
func countingFlows() bool {
	if os.Getenv("CUB_MINI_COUNT") == "0" {
		return false
	}
	if os.Getenv("CUB_MINI_COUNT") == "1" {
		return true
	}
	return !TeamMode()
}

// CountFlow notes, on this machine only, that a flow was started: one of the
// flows described in docs/flows, by its ID. Nothing is sent anywhere.
func CountFlow(id string) {
	if !countingFlows() {
		return
	}
	c := readTipCount()
	if c.Flows == nil {
		c.Flows = map[string]*flowCount{}
	}
	f := c.Flows[id]
	now := time.Now()
	logUsage(id, now)
	if f == nil {
		f = &flowCount{First: now}
		c.Flows[id] = f
	}
	f.Count++
	f.Last = now
	writeTipCount(c)
}

// The usage log says which flows were used on which days, one line each, so that
// coming back can be seen, not only how often. It holds a date and a flow's ID
// and nothing else, and stays here until the person loads it into a hub.
func usageLogPath() string { return filepath.Join(Dir(), "usage.log") }

func logUsage(id string, now time.Time) {
	line := now.Format("2006-01-02") + " " + id + "\n"
	if b, err := os.ReadFile(usageLogPath()); err == nil && bytes.Contains(b, []byte(line)) {
		return
	}
	_ = os.MkdirAll(Dir(), 0o700)
	f, err := os.OpenFile(usageLogPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line)
}

// UsageLog is the log as it stands.
func UsageLog() string {
	b, _ := os.ReadFile(usageLogPath())
	return string(b)
}

// UsageID names this machine's log in a hub. It is random, and says nothing
// about the machine or the person.
func UsageID() (string, error) {
	file := filepath.Join(Dir(), "usage-id")
	if b, err := os.ReadFile(file); err == nil && len(bytes.TrimSpace(b)) > 0 {
		return string(bytes.TrimSpace(b)), nil
	}
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	id := "usage-" + hex.EncodeToString(raw)
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return "", err
	}
	return id, os.WriteFile(file, []byte(id+"\n"), 0o600)
}

// flowNames are what each counted flow is, as the person would know it.
var flowNames = map[string]string{
	"P8":  "what your settings files allow: /confighub:permissions",
	"P9":  "told when permissions or instructions changed",
	"P10": "agents stopped: cub mini halt",
	"P11": "an MCP call checked: /confighub:checks",
	"M9":  "what an agent's key reaches: cub mini reach",
	"P1":  "what an agent changed: /confighub:changes",
	"P2":  "why a value is set: /confighub:why",
	"P3":  "an agent told before it undid a change",
	"P4":  "what a repository deploys: /confighub:inventory",
	"P5":  "the pull-request review",
	"P6":  "the record checked: --verify",
	"M1":  "confighub mini installed",
	"M2":  "the record copied into a hub",
	"M3":  "a later version taken, your values kept",
	"M5":  "an agent set to propose, you to approve",
	"M6":  "a service's files pulled from the hub",
	"M8":  "told of a change waiting, or a refusal repeated",
	"C1":  "connected to an organization's ConfigHub",
	"C4":  "a change offered up, or an offer taken",
	"U1":  "a turn signed with an agent's own identity",
	"U2":  "an agent's rights taken away",
	"U3":  "model use looked at: --usage",
}

type momentCount struct {
	CameUp    int       `json:"cameUp"`
	Shown     int       `json:"shown"`
	LastShown time.Time `json:"lastShown,omitempty"`
}

func tipCountPath() string { return filepath.Join(Dir(), "tip-count.json") }

func readTipCount() tipCount {
	c := tipCount{Moments: map[string]*momentCount{}}
	if b, err := os.ReadFile(tipCountPath()); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if c.Moments == nil {
		c.Moments = map[string]*momentCount{}
	}
	return c
}

func writeTipCount(c tipCount) {
	b, err := json.Marshal(c)
	if err != nil {
		return
	}
	_ = os.MkdirAll(Dir(), 0o700)
	tmp := tipCountPath() + "." + strconv.Itoa(os.Getpid())
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, tipCountPath())
	}
}

// countTip notes that a moment came up, and whether its line was shown.
func countTip(kind string, shown bool, now time.Time) {
	c := readTipCount()
	m := c.Moments[kind]
	if m == nil {
		m = &momentCount{}
		c.Moments[kind] = m
	}
	m.CameUp++
	if shown {
		m.Shown++
		m.LastShown = now
	}
	writeTipCount(c)
}

// NoteInstalled notes, once, that confighub mini was installed on this
// machine, and which tip was last shown before it.
func NoteInstalled(via string) {
	CountFlow("M1")
	c := readTipCount()
	if !c.Installed.IsZero() {
		return
	}
	c.Installed, c.Via = time.Now(), via
	for kind, m := range c.Moments {
		if !m.LastShown.IsZero() && m.LastShown.After(c.AfterSeen) {
			c.After, c.AfterSeen = kind, m.LastShown
		}
	}
	writeTipCount(c)
}

var momentNames = map[string]string{
	"disagreed":    "two changes disagreed on a cluster",
	"replaced":     "a value set for a reason, replaced in a file",
	"cluster-only": "a value on the cluster that a file sets otherwise",
	"helm-set":     "a value set with helm --set, in no values file",
	"app-settings": "an app's settings file, in a folder no hub holds",
	"production":   "production changed, with nobody asked",
	"day2":         "an adopted app's settings changed on this machine",
	"app-like":     "a second app's settings file, like an app a hub holds",
	"shared":       "a file several environments read, changed",
	"mini-behind":  "confighub mini older than the plugin's",
}

// TipCounts prints the count, for cub mini changes --tips.
func TipCounts(w io.Writer) {
	c := readTipCount()
	fmt.Fprintln(w, "The lines about confighub mini, counted on this machine only; nothing is sent anywhere.")
	if len(c.Moments) == 0 {
		fmt.Fprintln(w, "None has come up yet.")
	} else {
		var kinds []string
		for k := range c.Moments {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		fmt.Fprintf(w, "  %-50s %8s %6s  %s\n", "moment", "came up", "shown", "last shown")
		for _, k := range kinds {
			m, name := c.Moments[k], momentNames[k]
			if name == "" {
				name = k
			}
			last := "-"
			if !m.LastShown.IsZero() {
				last = m.LastShown.Local().Format("2 January 15:04")
			}
			fmt.Fprintf(w, "  %-50s %8d %6d  %s\n", name, m.CameUp, m.Shown, last)
		}
	}
	switch {
	case c.Installed.IsZero():
		fmt.Fprintln(w, "confighub mini has not been installed on this machine since the count began.")
	case c.After == "":
		fmt.Fprintf(w, "confighub mini was installed %s, with %s, before any line was shown.\n", c.Installed.Local().Format("2 January 15:04"), c.Via)
	default:
		name := momentNames[c.After]
		if name == "" {
			name = c.After
		}
		fmt.Fprintf(w, "confighub mini was installed %s, with %s, %s after the line for \"%s\" was last shown.\n",
			c.Installed.Local().Format("2 January 15:04"), c.Via, c.Installed.Sub(c.AfterSeen).Round(time.Minute), name)
	}
	fmt.Fprintln(w)
	if !countingFlows() {
		fmt.Fprintln(w, "Flows are not counted: CUB_MINI_COUNT=0.")
		return
	}
	if len(c.Flows) == 0 {
		fmt.Fprintln(w, "No flow has been started on this machine since the count began.")
		return
	}
	fmt.Fprintln(w, "How often each flow was started on this machine:")
	var ids []string
	for id := range c.Flows {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	fmt.Fprintf(w, "  %-4s %-50s %6s  %s\n", "flow", "", "times", "last")
	for _, id := range ids {
		f, name := c.Flows[id], flowNames[id]
		if name == "" {
			name = id
		}
		fmt.Fprintf(w, "  %-4s %-50s %6d  %s\n", id, name, f.Count, f.Last.Local().Format("2 January 15:04"))
	}
}
