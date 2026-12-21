package promote

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// SetupReport is a fresh read, not a cached description of defaults. Workflow
// presence is not itself proof of a human approval or of a deployed service.
type SetupReport struct {
	App              string       `json:"app"`
	WorkflowRequired bool         `json:"workflow_required"`
	AllowedWorkflows []string     `json:"allowed_workflows"`
	Rules            []SetupRule  `json:"rules"`
	Copies           []SetupCopy  `json:"copies"`
	Agents           []SetupAgent `json:"agents"`
	// Starter is set for an app a starter connected.
	Starter *SetupStarter `json:"starter,omitempty"`
	// Plan is the starter's delivery plan, beside what the hub enforces.
	Plan *DeliveryPlan `json:"delivery_plan,omitempty"`
}

// SetupRule is one stage of a workflow the app allows: the copy it is for and
// what a change waits for there, nothing when Waits is empty.
type SetupRule struct {
	Workflow string   `json:"workflow"`
	Space    string   `json:"space"`
	Stage    string   `json:"stage"`
	Waits    []string `json:"waits"`
	Hash     string   `json:"hash,omitempty"`
}

type SetupCopy struct {
	Space          string   `json:"space"`
	Variant        string   `json:"variant"`
	ReleaseTarget  string   `json:"release_target,omitempty"`
	Target         string   `json:"target,omitempty"`
	BehindApproval string   `json:"behind_approval,omitempty"`
	UpstreamUnits  []string `json:"upstream_units"`
	ProtectedPaths []string `json:"protected_paths"`
	// Starting is set for a copy whose first value came from files an agent
	// wrote: that revision, who wrote it, and who approved it, if anyone.
	Starting *SetupStarting `json:"starting_values,omitempty"`
}

type SetupStarting struct {
	Unit       string `json:"unit"`
	Revision   int    `json:"revision"`
	WrittenBy  string `json:"written_by"`
	Approved   bool   `json:"approved"`
	ApprovedBy string `json:"approved_by,omitempty"`
	// ApproveWith is what cub mini approve names to approve them.
	ApproveWith string `json:"approve_with,omitempty"`
}

// SetupAgent is a service account's key and the rights each copy's own
// permissions give it.
type SetupAgent struct {
	Name   string              `json:"name"`
	Rights map[string][]string `json:"rights"`
}

// writesCopy says whether a key's rights on a copy let it change the copy.
func (a SetupAgent) writesCopy(space string) bool { return canWrite(a.Rights[space]) }

func readSetupReport(c cubclient.Client, app string) (SetupReport, error) {
	r := SetupReport{App: app, AllowedWorkflows: []string{}, Rules: []SetupRule{}, Copies: []SetupCopy{}, Agents: []SetupAgent{}}
	comp, err := c.Object("Component", "component", "get", app)
	if err != nil {
		return r, err
	}
	r.WorkflowRequired = requiredOn(c, comp)
	allowed := map[string]bool{}
	for _, id := range list(comp, "AllowedChangeWorkflowIDs") {
		r.AllowedWorkflows = append(r.AllowedWorkflows, text(id))
		allowed[text(id)] = true
	}
	sort.Strings(r.AllowedWorkflows)
	// A rule is read from the workflow itself: which copy its stage is for,
	// and what a change waits for there.
	gate := map[string]string{}
	if workflows, err := rows(c, "changeworkflow", "list", "--space", "*"); err == nil {
		for _, row := range workflows {
			wf := unwrapped(row, "ChangeWorkflow")
			if !allowed[cubclient.String(wf, "ChangeWorkflowID")] {
				continue
			}
			name := cubclient.String(wf, "Slug")
			in := firstOf(cubclient.String(object(row, "Space"), "Slug"), "workflows")
			for _, st := range list(wf, "Stages") {
				rule := SetupRule{Workflow: name, Space: in, Stage: str(st, "Name"), Waits: []string{}, Hash: cubclient.String(wf, "Hash")}
				for _, p := range list(st, "Prerequisites") {
					rule.Waits = append(rule.Waits, text(p))
				}
				if len(rule.Waits) > 0 {
					gate[rule.Stage] = in + "/" + name
				}
				r.Rules = append(r.Rules, rule)
			}
		}
	}
	sort.Slice(r.Rules, func(i, j int) bool {
		return r.Rules[i].Workflow+r.Rules[i].Stage < r.Rules[j].Workflow+r.Rules[j].Stage
	})
	targets := map[string]string{}
	if listed, err := rows(c, "target", "list", "--space", "*"); err == nil {
		for _, row := range listed {
			t := object(row, "Target")
			targets[cubclient.String(t, "TargetID")] = cubclient.String(object(row, "Space"), "Slug") + "/" + cubclient.String(t, "Slug")
		}
	}
	accounts, _ := serviceAccounts(c)
	agents := map[string]*SetupAgent{}
	spaces, err := rows(c, "space", "list")
	if err != nil {
		return r, err
	}
	for _, row := range spaces {
		sp := unwrapped(row, "Space")
		if cubclient.String(sp, "ComponentID") != cubclient.String(comp, "ComponentID") {
			continue
		}
		slug := cubclient.String(sp, "Slug")
		copy := SetupCopy{Space: slug, Variant: str(sp, "Labels", "Variant"), UpstreamUnits: []string{}, ProtectedPaths: []string{}}
		if id := strings.Trim(cubclient.String(sp, "ReleaseTargetID"), "0-"); id != "" {
			copy.ReleaseTarget = cubclient.String(sp, "ReleaseTargetID")
			copy.Target = firstOf(targets[copy.ReleaseTarget], copy.ReleaseTarget)
		}
		copy.BehindApproval = gate[strings.TrimPrefix(slug, app+"-")]
		if st, err := readStartingOf(c, slug, sp); st != nil {
			copy.Starting = &SetupStarting{Unit: st.Mark.Unit, Revision: st.Mark.Revision, WrittenBy: st.Mark.WrittenBy, Approved: err == nil && !st.Waiting(), ApprovedBy: st.ApprovedBy, ApproveWith: st.with()}
		}
		for _, sa := range accounts {
			if held := heldOn(sp, sa.userID); len(held) > 0 {
				if agents[sa.slug] == nil {
					agents[sa.slug] = &SetupAgent{Name: sa.slug, Rights: map[string][]string{}}
				}
				agents[sa.slug].Rights[slug] = held
			}
		}
		units, err := rows(c, "unit", "list", "--space", slug)
		if err != nil {
			return r, err
		}
		for _, row := range units {
			u := unwrapped(row, "Unit")
			unit := cubclient.String(u, "Slug")
			if id := cubclient.String(u, "UpstreamUnitID"); id != "" {
				copy.UpstreamUnits = append(copy.UpstreamUnits, unit+" <- "+id)
			}
			blame, err := rows(c, "unit", "blame", unit, "--space", slug)
			if err != nil {
				return r, err
			}
			for _, field := range blame {
				if isBlameMapProtected(field) {
					resource := cubclient.String(field, "ResourceType") + "/" + cubclient.String(field, "ResourceName")
					copy.ProtectedPaths = append(copy.ProtectedPaths, unit+":"+resource+":"+cubclient.String(field, "Path"))
				}
			}
		}
		sort.Strings(copy.UpstreamUnits)
		sort.Strings(copy.ProtectedPaths)
		r.Copies = append(r.Copies, copy)
	}
	sort.Slice(r.Copies, func(i, j int) bool { return r.Copies[i].Space < r.Copies[j].Space })
	for _, a := range agents {
		r.Agents = append(r.Agents, *a)
	}
	sort.Slice(r.Agents, func(i, j int) bool { return r.Agents[i].Name < r.Agents[j].Name })
	if len(r.Copies) == 0 {
		return r, fmt.Errorf("%s has no configuration copies", app)
	}
	r.Starter = readStarterSetup(c, app, comp, r.Copies)
	r.Plan = readPlan(c, r, comp)
	return r, nil
}

// printSetupReport says what is set up in five parts. Each part has what the
// hub holds now, why that default was chosen, and the plain cub command that
// changes it.
func printSetupReport(w io.Writer, r SetupReport, jsonOutput bool) error {
	if jsonOutput {
		return json.NewEncoder(w).Encode(r)
	}
	fmt.Fprintf(w, "ConfigHub setup for %s, read from the hub now. Each part says why that default was chosen and the plain cub command that changes it.\n", r.App)

	var copies, gated, open []string
	for _, cp := range r.Copies {
		copies = append(copies, fmt.Sprintf("%s (%s)", cp.Space, firstOf(cp.Variant, "no variant label")))
		if cp.BehindApproval != "" {
			gated = append(gated, cp.Space)
		} else {
			open = append(open, cp.Space)
		}
	}
	fmt.Fprintf(w, "  Copies: %s.\n", strings.Join(copies, ", "))
	fmt.Fprintln(w, "    Why: a change is made once in the base, and each environment keeps its own values, so staging can take a change before production does.")
	fmt.Fprintf(w, "    Change it: cub variant create NAME %s-base\n", r.App)

	fmt.Fprint(w, "  Approval: ")
	said := false
	for _, cp := range r.Copies {
		if cp.BehindApproval == "" {
			continue
		}
		var waits []string
		for _, rule := range r.Rules {
			if rule.Space+"/"+rule.Workflow == cp.BehindApproval && strings.TrimPrefix(cp.Space, r.App+"-") == rule.Stage {
				waits = rule.Waits
			}
		}
		if said {
			fmt.Fprint(w, " ")
		}
		fmt.Fprintf(w, "%s takes a change only by a change order under %s, which waits for: %s.", cp.Space, cp.BehindApproval, firstOf(strings.Join(waits, ", "), "nothing"))
		said = true
	}
	switch {
	case !said && r.WorkflowRequired:
		fmt.Fprint(w, "every copy takes a change by a change order, and none waits for an approval.")
	case !said:
		fmt.Fprint(w, "no copy waits for an approval.")
	}
	if len(open) > 0 && said {
		verb := "waits"
		if len(open) > 1 {
			verb = "wait"
		}
		fmt.Fprintf(w, " %s %s for nothing.", listed(open), verb)
	}
	fmt.Fprint(w, " Who may approve is in the workflow itself.")
	for _, cp := range r.Copies {
		switch st := cp.Starting; {
		case st == nil:
		case st.Approved:
			fmt.Fprintf(w, " %s's starting values, revision %d of %s, written by %s, were approved by %s.", cp.Space, st.Revision, st.Unit, st.WrittenBy, st.ApprovedBy)
		default:
			fmt.Fprintf(w, " %s holds starting values, not approved: revision %d of %s, written by %s; it is not delivered until a person approves that exact revision ("+personCub()+" mini approve %s).", cp.Space, st.Revision, st.Unit, st.WrittenBy, firstOf(st.ApproveWith, cp.Space))
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "    Why: production changes only when a person has read the change and said yes, whoever or whatever wrote it.")
	rule, in := "WORKFLOW", "workflows"
	if len(gated) > 0 {
		for _, cp := range r.Copies {
			if cp.BehindApproval != "" {
				in, rule, _ = strings.Cut(cp.BehindApproval, "/")
				break
			}
		}
	}
	fmt.Fprintf(w, "    Change it: cub changeworkflow update --space %s %s --stage-prerequisites STAGE=PREREQUISITE (cub changeworkflow get --space %s %s shows it)\n", in, rule, in, rule)

	fmt.Fprint(w, "  Agent keys: ")
	if len(r.Agents) == 0 {
		fmt.Fprint(w, "none yet. An agent that works under your own sign-in can approve as you.")
	}
	for i, a := range r.Agents {
		var changes, reads, breaks []string
		for _, cp := range r.Copies {
			switch {
			case a.writesCopy(cp.Space) && cp.BehindApproval != "":
				breaks = append(breaks, cp.Space)
			case a.writesCopy(cp.Space):
				changes = append(changes, cp.Space)
			case len(a.Rights[cp.Space]) > 0:
				reads = append(reads, cp.Space)
			}
		}
		if i > 0 {
			fmt.Fprint(w, " ")
		}
		fmt.Fprintf(w, "%s may change %s", a.Name, firstOf(listed(changes), "no copy"))
		if len(reads) > 0 {
			fmt.Fprintf(w, "; it reads %s and cannot write it", listed(reads))
		}
		fmt.Fprint(w, ".")
		if len(breaks) > 0 {
			fmt.Fprintf(w, " %s can write %s, which is behind an approval: the approval does not hold against that key.", a.Name, listed(breaks))
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "    Why: an agent with a key of its own can change staging and ask for production, and cannot write or approve a production change itself.")
	fmt.Fprintf(w, "    Change it: cub space update SPACE --permission RIGHT:USER_ID (cub serviceaccount list names each key's USER_ID)\n")

	fmt.Fprint(w, "  Own values:")
	for _, cp := range r.Copies {
		fmt.Fprintf(w, " %s keeps %s as its own", cp.Space, words.Count(len(cp.ProtectedPaths), "value"))
		if len(cp.ProtectedPaths) > 0 {
			fmt.Fprintf(w, " (%s)", strings.Join(cp.ProtectedPaths, ", "))
		}
		fmt.Fprint(w, ".")
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "    Why: a value a copy sets for itself is protected, so a later change to the base does not overwrite it.")
	fmt.Fprintln(w, "    Change it: cub function set --space SPACE --unit UNIT --toolchain TOOLCHAIN --protect --change-desc WHY -- set-string-path TYPE PATH VALUE")

	fmt.Fprint(w, "  Delivery:")
	delivered := false
	for _, cp := range r.Copies {
		if cp.Target != "" {
			fmt.Fprintf(w, " %s is delivered to %s by the hub.", cp.Space, cp.Target)
			delivered = true
		} else {
			fmt.Fprintf(w, " %s is delivered to no cluster by the hub.", cp.Space)
		}
	}
	fmt.Fprintln(w)
	if delivered {
		fmt.Fprintln(w, "    Why: a cluster that pulls a copy from the hub runs what was released for that copy, so what is approved is what is deployed; a copy with no target changes nothing that runs.")
	} else {
		fmt.Fprintln(w, "    Why: attaching changes nothing that runs. A copy is delivered to a cluster only when a person moves delivery to the hub (cub mini deploy-from-hub).")
	}
	fmt.Fprintln(w, "    Change it: cub space update SPACE --patch --release-target TARGET_SPACE/TARGET (or - for none)")
	printStarterSetup(w, r.App, r.Starter)
	printPlan(w, r.Plan)
	fmt.Fprintln(w, "  This report says what the hub holds. It does not show that a service runs, or that an approved revision is deployed.")
	return nil
}

// listed joins names as a sentence does: a, b and c.
func listed(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func reportSetupAfterAction(w io.Writer, c cubclient.Client, app string) {
	report, err := readSetupReport(c, app)
	if err != nil {
		fmt.Fprintf(w, "ConfigHub: the action completed, but its setup report could not be read. Try cub mini receipts %s --setup.\n", app)
		return
	}
	_ = printSetupReport(w, report, false)
}
