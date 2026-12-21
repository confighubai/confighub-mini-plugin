package promote

import (
	"encoding/json"
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// RequireApproval is "cub mini require-approval COMPONENT --variant V": from
// now on a change reaches the variant only by a change order, under a
// ChangeWorkflow whose one stage, the variant, is gated on an approval from the
// people named, by default the person running it. It is ConfigHub's own
// approval: an Attestation of the exact revisions of the change, recorded with
// who, when and why, that a later change is not covered by; an identity without
// the right to approve, such as an agent's key, cannot give it, and the people
// named are the only ones it counts from.
func RequireApproval(cub string, args []string, agentNamed bool) error {
	return requireApproval(cub, args, approvalSetup{agentNamed: agentNamed})
}

type approvalSetup struct {
	agentNamed         bool
	deferCopyWorkflows bool
	releaseApproval    bool
	// hub is the hub to set it up in, when it is not the one CUB_CONFIG and
	// CUB_CONTEXT name, such as the hub cub mini copy writes to.
	hub *cubclient.Client
	// copied leaves out what a person is told when they ask for the approval
	// themself: the commands that use it, and how to give an agent a key.
	copied bool
}

func requireApproval(cub string, args []string, setup approvalSetup) error {
	if setup.hub == nil {
		journal.CountFlow("M5")
	}
	flags := words.NewFlags("require-approval")
	variant := flags.String("variant", "", "the variant a change may reach only once approved (required)")
	dry := flags.Bool("dry-run", false, "say what would be set up, and change nothing")
	fileProposals := flags.Bool("file-proposals", false, "prepare native draft and approval stages for production env-file proposals (experiment)")
	afterCheck := flags.Bool("after-check", false, "also wait for a passing cub mini check of a copy already running the change, such as staging")
	var from many
	flags.Var(&from, "from", "a person whose approval counts, by user name or ID (repeatable; default: you)")
	var positional []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		rest = rest[1:]
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if setup.hub != nil {
		config, context = setup.hub.Config, setup.hub.Context
	}
	switch {
	case config == "" || context == "":
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	case len(positional) != 1 || *variant == "":
		return fmt.Errorf("name the Component and the variant: cub mini require-approval COMPONENT --variant VARIANT")
	}
	component := positional[0]
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	if setup.hub != nil {
		c = *setup.hub
	}
	base, space := component+"-base", component+"-"+*variant
	for _, s := range []string{base, space} {
		if _, err := c.Run("space", "get", s); err != nil {
			return fmt.Errorf("there is no Space %s; require-approval is for a Component's variant made from its base", s)
		}
	}
	// Whose approval counts: the people named, or the person running this.
	users, err := rows(c, "user", "list")
	if err != nil {
		return err
	}
	byName := map[string]string{}
	for _, r := range users {
		u := object(r, "User")
		if u == nil {
			u = r
		}
		id := cubclient.String(u, "UserID")
		byName[id] = id
		for _, k := range []string{"Username", "Email", "DisplayName"} {
			if n := cubclient.String(u, k); n != "" {
				byName[n] = id
			}
		}
	}
	if len(from) == 0 {
		me, err := c.Run("context", "get", "-o", "json")
		if err != nil {
			return hubError(err)
		}
		var ctx struct {
			Coordinate struct {
				User string `json:"user"`
			} `json:"coordinate"`
		}
		_ = json.Unmarshal(me, &ctx)
		user := ctx.Coordinate.User
		from = many{user}
	}
	var ids []string
	for _, f := range from {
		id, ok := byName[f]
		if !ok {
			return fmt.Errorf("there is no user %q in this hub; cub user list lists them", f)
		}
		ids = append(ids, id)
	}
	workflow := component + "-" + *variant + "-approval"
	// What was set up is said once it is set up: a write the hub refuses must
	// not follow a line saying it worked.
	said := func() {
		fmt.Println(gatedSaid(space, from, workflow))
		if *afterCheck {
			fmt.Printf("  And only once a check of a copy already running it has passed: cub mini check %s --change-order %s/NAME --url URL\n", component, base)
		}
	}
	if *dry {
		said := gatedSaid(space, from, workflow)
		fmt.Printf("Dry run: after the real command, %s%s\n", strings.ToLower(said[:1]), said[1:])
		if *afterCheck {
			fmt.Printf("  And only once a check of a copy already running it has passed: cub mini check %s --change-order %s/NAME --url URL\n", component, base)
		}
		fmt.Println("Nothing was changed.")
		return nil
	}
	prereq := approvalPrerequisites(space, ids)
	stage := *variant + "=approval"
	if *afterCheck {
		// A check counts from the same people as an approval: the one who runs
		// cub mini check records it as themself.
		prereq = append(prereq, "--attestation-prerequisite", "checked", "--attestation-prerequisite-type", "checked="+checkType,
			"--attestation-prerequisite-from-users", "checked="+strings.Join(ids, ";"), "--attestation-prerequisite-allow-authors", "checked=true",
			"--attestation-prerequisite-description", "checked=a check passed on a copy already running the change, before it reaches "+space)
		stage += ";checked"
	}
	createWorkflow := append(append([]string{"changeworkflow", "create", "--space", "workflows", workflow, "--allow-exists", "--stage", *variant}, prereq...),
		"--stage-prerequisites", stage)
	if setup.releaseApproval {
		// The starter's first cutover publishes the copy as it already is.
		// It needs a release gate even when no promotion changes its values.
		createWorkflow = append(createWorkflow, "--stage-release-prerequisites", *variant+"=approval")
	}
	steps := [][]string{
		{"space", "update", "--patch", space, "--label", "Stage=" + *variant},
		createWorkflow,
	}
	if *afterCheck {
		// Made earlier without the check, the workflow is changed to have it. A
		// change order made before keeps the workflow it was made under.
		steps = append(steps, append(append([]string{"changeworkflow", "update", "--space", "workflows", workflow}, prereq...), "--stage-prerequisites", stage))
	}
	if _, err := c.Run("space", "get", "workflows"); err != nil {
		// Made with --allow-exists: several run at once each find it missing.
		steps = append([][]string{{"space", "create", "workflows", "--allow-exists"}}, steps...)
	}
	for _, s := range steps {
		if _, err := c.Run(s...); err != nil {
			return hubError(err)
		}
	}
	if setup.releaseApproval {
		wf, err := c.Object("ChangeWorkflow", "changeworkflow", "get", "--space", "workflows", workflow)
		if err != nil {
			return hubError(err)
		}
		if !hasReleaseApproval(wf, *variant) {
			return fmt.Errorf("workflows/%s does not require approval to publish %s", workflow, space)
		}
	}
	// The workflows the Component already allows stay allowed, except a way
	// into this variant that waits for nothing: one made for it while it
	// needed no approval would otherwise still take a change order past this
	// one. cub adds what the flag names, and stops allowing what it names
	// with a leading "-".
	allowed := []string{"workflows/" + workflow}
	if comp, err := c.Object("Component", "component", "get", component); err == nil {
		if list, ok := comp["AllowedChangeWorkflowIDs"].([]any); ok {
			for _, v := range list {
				s, ok := v.(string)
				if !ok || s == "" {
					continue
				}
				if open := openWayInto(c, s, *variant); open != "" && open != workflow {
					fmt.Printf("workflows/%s, which took a change to %s with no approval, is no longer allowed for %s.\n", open, space, component)
					allowed = append(allowed, "-"+s)
					continue
				}
				allowed = append(allowed, s)
			}
		}
	}
	if err := requireWorkflow(c, component, allowed); err != nil {
		return err
	}
	said()
	// What could write the copy with no approval until now no longer can: an
	// agent's key given the right while the copy waited for nothing, and a
	// provider's Link that updated it by itself.
	closed, err := AgentsProposeOnly(c, component, space)
	for _, l := range append(closed, keepLinksFromUpdating(c, space)...) {
		fmt.Println(l)
	}
	if err != nil {
		return err
	}
	// The Component now takes changes only by change order, so each of its other
	// copies, such as staging, gets a way that waits for nothing, and still takes
	// the base by promotion. A copy made later gets one at its first promotion.
	if !setup.deferCopyWorkflows {
		prepareCopyWorkflows(c, component, base, space)
	}
	if !setup.copied {
		fmt.Print(approvalCommands(base, component, workflow, space))
	}
	_, fileReview, _ := fileNames(component)
	existingFileReview, e := c.Object("ChangeWorkflow", "changeworkflow", "get", fileReview, "--space", "workflows")
	if *fileProposals || (e == nil && str(existingFileReview, "Annotations", filePolicySource) != "") {
		if *variant != "live" {
			return fmt.Errorf("file proposals currently require the live copy")
		}
		if err := PrepareFileProposals(c, component); err != nil {
			return err
		}
	}
	if !setup.agentNamed && !setup.copied {
		fmt.Printf(`
An agent signed in as you can approve, since you can: the gate holds against an
agent only when it has a key of its own. To give one a key, with only the rights
it needs, and keep yours out of its sessions:
  cub mini require-approval %s --variant %s --agent NAME
`, component, *variant)
	}
	return nil
}

func hasReleaseApproval(wf map[string]any, variant string) bool {
	for _, stage := range list(wf, "Stages") {
		if str(stage, "Name") != variant {
			continue
		}
		for _, prerequisite := range list(stage, "ReleasePrerequisites") {
			if text(prerequisite) == "approval" {
				return true
			}
		}
	}
	return false
}

func prepareCopyWorkflows(c cubclient.Client, component, base, gated string) {
	if comp, err := c.Object("Component", "component", "get", component); err == nil {
		spaces, _ := rows(c, "space", "list", "--where", "ComponentID = '"+cubclient.String(comp, "ComponentID")+"'")
		for _, r := range spaces {
			s := object(r, "Space")
			if s == nil {
				s = r
			}
			if slug := cubclient.String(s, "Slug"); slug != base && slug != gated {
				if wf, err := wayFor(c, slug); err == nil {
					fmt.Println(openSaid(slug, wf))
				}
			}
		}
	}
}

// openWayInto names a workflow, by its ID or slug, when it has a stage for the
// variant that waits for nothing, or is "": one that cannot be read is kept,
// as it may be another team's.
func openWayInto(c cubclient.Client, id, variant string) string {
	wf, err := c.Object("ChangeWorkflow", "changeworkflow", "get", "--space", "workflows", strings.TrimPrefix(id, "workflows/"))
	if err != nil {
		return ""
	}
	stages, _ := wf["Stages"].([]any)
	for _, st := range stages {
		stage, _ := st.(map[string]any)
		if pre, _ := stage["Prerequisites"].([]any); cubclient.String(stage, "Name") == variant && len(pre) == 0 {
			return cubclient.String(wf, "Slug")
		}
	}
	return ""
}

// gatedSaid is the first line of require-approval: whose approval a copy
// now waits for, and the rule it waits under.
func gatedSaid(space string, from []string, workflow string) string {
	return fmt.Sprintf("%s now changes only when %s approves a proposed change to it. ConfigHub calls a proposed change a change order; the rule that it waits is workflows/%s.", capital(spokenPlace(space)), strings.Join(from, " or "), workflow)
}

// openSaid is said of a copy that waits for nobody.
func openSaid(space, workflow string) string {
	return fmt.Sprintf("%s needs no approval: a change to the shared settings can reach it at once, under workflows/%s.", capital(spokenPlace(space)), workflow)
}

// approvalCommands are the commands that propose, show, approve and refuse a
// change for a copy behind approval.
func approvalCommands(base, component, workflow, space string) string {
	return fmt.Sprintf(`
After someone, an agent or a person, changes the shared settings (%[1]s), a change order proposes the change for %[5]s:
  cub changeorder create --space %[1]s NAME --in-scope-space %[4]s --change-workflow workflows/%[3]s --description WHY
To see what it would change there, and who must approve it:
  cub mini promote %[4]s --change-order %[1]s/NAME --dry-run
To approve it, which shows it first, records what you read, and puts it in %[5]s:
  %[6]s mini approve %[1]s/NAME
To refuse it, with a reason the agent can read:
  %[6]s mini refuse %[1]s/NAME --reason WHY
`, base, component, workflow, space, copyName(space), personCub())
}

func approvalPrerequisites(space string, ids []string) []string {
	return []string{"--attestation-prerequisite", "approval", "--attestation-prerequisite-from-users", "approval=" + strings.Join(ids, ";"),
		"--attestation-prerequisite-allow-authors", "approval=true",
		"--attestation-prerequisite-description", "approval=read and approved by a person before it reaches " + space}
}
