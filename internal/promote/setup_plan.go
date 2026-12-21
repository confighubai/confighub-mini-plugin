package promote

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// The delivery plan is what a starter wires, said as one plan: in what order
// the app's copies take a change, who approves production, which key reads
// it, and what delivers it. It is data in the starter's manifest (its wires),
// kept in the hub with each version of the starter, and the setup report
// shows it beside what the hub enforces now, line by line.

// PlanLine is one part of the plan: what the starter declares, what the hub
// enforces, and whether they agree.
type PlanLine struct {
	Part     string `json:"part"`
	Declared string `json:"declared"`
	Enforced string `json:"enforced"`
	Holds    bool   `json:"holds"`
}

// DeliveryPlan is the plan for one app, and where it was read from.
type DeliveryPlan struct {
	From  string     `json:"from"`
	Lines []PlanLine `json:"lines"`
}

// connectedManifest is the manifest of the version that connected an app, or
// that it last took: the hub's revision when the Component names one, or
// the file of that name in CUB_MINI_STARTERS.
func connectedManifest(c cubclient.Client, comp map[string]any, name string) *starter.Manifest {
	annotations, _ := comp["Annotations"].(map[string]any)
	if src := text(annotations[starter.SourceAnnotation]); src != "" {
		space, rest, _ := strings.Cut(src, "/")
		unit, rev, _ := strings.Cut(rest, "@")
		if _, err := strconv.Atoi(rev); err == nil {
			if data, err := c.Run("revision", "data", unit, rev, "--space", space); err == nil {
				if m, err := starter.Parse(src, data); err == nil {
					return m
				}
			}
		}
	}
	if folder := os.Getenv(startersSetting); folder != "" {
		if m, err := starter.Load(filepath.Join(folder, name+".yaml")); err == nil {
			return m
		}
	}
	return nil
}

// readPlan is the plan the starter declares for the app, with what the hub
// enforces for each part.
func readPlan(c cubclient.Client, r SetupReport, comp map[string]any) *DeliveryPlan {
	if r.Starter == nil {
		return nil
	}
	m := connectedManifest(c, comp, r.Starter.Name)
	if m == nil {
		return nil
	}
	app := r.App
	p := &DeliveryPlan{From: m.Where()}
	copies := map[string]SetupCopy{}
	for _, cp := range r.Copies {
		copies[cp.Space] = cp
	}
	// The order: the base, then staging at once, then live only once
	// approved. Every starter declares it (wires.approval: live).
	staging, live := copies[app+"-staging"], copies[app+"-live"]
	liveWaits := false
	for _, rule := range r.Rules {
		if live.BehindApproval != "" && rule.Space+"/"+rule.Workflow == live.BehindApproval && rule.Stage == "live" && containsString(rule.Waits, "approval") {
			liveWaits = true
		}
	}
	enforced := fmt.Sprintf("%s waits for %s; %s waits for %s", app+"-staging", firstOf(staging.BehindApproval, "nothing"), app+"-live", firstOf(live.BehindApproval, "nothing"))
	if starter.Planted("plan-order") {
		liveWaits = true
	}
	p.Lines = append(p.Lines, PlanLine{Part: "order", Declared: fmt.Sprintf("%s-base, then %s-staging at once, then %s-live only once approved", app, app, app),
		Enforced: enforced, Holds: staging.BehindApproval == "" && live.BehindApproval != "" && liveWaits})
	// Who approves: the people the live workflow names, and no key.
	approvers, keys := liveApprovers(c, app), map[string]bool{}
	for _, a := range r.Agents {
		keys[a.Name] = true
	}
	agentApproves := false
	for _, a := range approvers {
		if keys[a] {
			agentApproves = true
		}
	}
	p.Lines = append(p.Lines, PlanLine{Part: "approves", Declared: "the owner, a person; no agent's key",
		Enforced: firstOf(strings.Join(approvers, ", "), "nobody named"), Holds: len(approvers) > 0 && !agentApproves})
	// Which key reads live for delivery.
	if m.Wires.Reader == "live" {
		reader := app + "-delivery"
		rights, found := []string{}, false
		writes := false
		for _, a := range r.Agents {
			if a.Name == reader {
				found = true
				for space, rs := range a.Rights {
					rights = append(rights, space+": "+strings.Join(rs, ","))
					if canWrite(rs) || space != app+"-live" {
						writes = true
					}
				}
			}
		}
		sort.Strings(rights)
		p.Lines = append(p.Lines, PlanLine{Part: "reads", Declared: fmt.Sprintf("the key %s reads %s and nothing else", reader, app+"-live"),
			Enforced: firstOf(strings.Join(rights, "; "), "no such key"), Holds: found && !writes})
	}
	// What delivers it: the hub objects that wire it, not a note kept beside
	// them.
	o := deliveryObjects{}
	for _, a := range r.Agents {
		if a.Name == app+"-delivery" {
			o.ReaderKey = true
		}
		if d := m.Wires.Delivery.Controller; d != "" && strings.HasPrefix(a.Name, d+"-") {
			o.Attached = append(o.Attached, a.Name)
		}
	}
	if out, err := c.Run("changeorder", "get", "connect", "--space", app+"-live", "-o", "json"); err == nil && len(out) > 0 {
		o.ConnectOrder = true
	}
	p.Lines = append(p.Lines, deliversLine(m, o))
	return p
}

// liveApprovers are the people whose approval the live workflow counts.
func liveApprovers(c cubclient.Client, app string) []string {
	wf, err := c.Object("ChangeWorkflow", "changeworkflow", "get", "--space", "workflows", app+"-live-approval")
	if err != nil {
		return nil
	}
	names := map[string]string{}
	if users, err := rows(c, "user", "list"); err == nil {
		for _, u := range users {
			u = object(u, "User")
			n := cubclient.String(u, "Username")
			if strings.Contains(n, "@serviceaccount.") {
				n = strings.TrimSuffix(cubclient.String(u, "DisplayName"), " (Service Account)")
			}
			names[cubclient.String(u, "UserID")] = n
		}
	}
	var out []string
	for _, p := range list(wf, "AttestationPrerequisites") {
		pm, _ := p.(map[string]any)
		if text(pm["Name"]) != "approval" {
			continue
		}
		for _, id := range list(pm, "FromUserIDs") {
			out = append(out, firstOf(names[text(id)], text(id)))
		}
	}
	sort.Strings(out)
	return out
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// printPlan is the delivery plan part of the setup report.
func printPlan(w io.Writer, p *DeliveryPlan) {
	if p == nil {
		return
	}
	fmt.Fprintf(w, "  Delivery plan, from %s, beside what the hub enforces now:\n", p.From)
	for _, l := range p.Lines {
		state := "holds"
		if !l.Holds {
			state = "DIFFERS"
		}
		fmt.Fprintf(w, "    %s: %s. The hub: %s. %s.\n", l.Part, l.Declared, l.Enforced, state)
	}
	fmt.Fprintln(w, "    Why: the plan is part of the starter, kept and approved with each version of it; the hub's own workflows and keys are what enforce it, so the two are shown together.")
}

// deliveryObjects are the objects in the hub that wire what delivers an app.
type deliveryObjects struct {
	// ReaderKey is the key an add-on reads the approved copy with.
	ReaderKey bool
	// ConnectOrder is the order that waits for the owner before anything is
	// delivered.
	ConnectOrder bool
	// Attached are the accounts of the cluster's GitOps controller.
	Attached []string
}

// deliversLine checks the starter's declared delivery against the hub's
// objects. A starter that declares none holds where nothing is wired. An
// add-on runs where the person runs it, so the hub has no Target to check:
// what it holds is the reader key and the order. A controller is checked
// by the account its attachment made.
func deliversLine(m *starter.Manifest, o deliveryObjects) PlanLine {
	if starter.Planted("delivers-from-note") {
		return PlanLine{Part: "delivers", Declared: "a note", Enforced: "a note", Holds: true}
	}
	d := m.Wires.Delivery
	switch {
	case d.Addon != "":
		var parts []string
		parts = append(parts, ternary(o.ReaderKey, "the reader key exists", "no reader key"))
		parts = append(parts, ternary(o.ConnectOrder, "the order connect exists", "no order connect"))
		return PlanLine{Part: "delivers", Declared: "add-on " + d.Addon + " to " + d.Target,
			Enforced: strings.Join(parts, "; ") + "; the hub has no Target for an add-on, which runs where you run it",
			Holds:    o.ReaderKey && o.ConnectOrder}
	case d.Controller != "":
		enforced := "no " + d.Controller + " cluster is attached in the hub"
		if len(o.Attached) > 0 {
			enforced = "attached: " + strings.Join(o.Attached, ", ")
		}
		return PlanLine{Part: "delivers", Declared: "controller " + d.Controller, Enforced: enforced, Holds: len(o.Attached) > 0}
	}
	enforced := "nothing is wired"
	holds := !o.ConnectOrder
	if o.ConnectOrder {
		enforced = "an order connect waits, though the starter wires no delivery"
	}
	return PlanLine{Part: "delivers", Declared: "left to the person: no delivery is wired", Enforced: enforced, Holds: holds}
}

func ternary(c bool, a, b string) string {
	if c {
		return a
	}
	return b
}
