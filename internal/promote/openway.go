package promote

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// ownOrder reports whether a promotion to space, with no change order named,
// needs one made for it: its Component takes changes only by change order, which
// "cub mini require-approval" sets for the whole Component, and the newest open
// one, which would otherwise be taken, is not headed for space, such as one for live.
func (a App) ownOrder(space string) bool {
	c := a.hub()
	sp, err := c.Object("Space", "space", "get", space)
	if err != nil {
		return false
	}
	if !requiresOrders(c, space) {
		return false
	}
	co, err := a.offer("")
	if err != nil || co == nil {
		return err == nil
	}
	o, err := c.Object("ChangeOrder", "changeorder", "get", co.Slug, "--space", a.Base)
	if err != nil {
		return false
	}
	ids, _ := o["InScopeSpaceIDs"].([]any)
	for _, id := range ids {
		if id == cubclient.String(sp, "SpaceID") {
			return false
		}
	}
	return len(ids) > 0
}

// OpenCopies are the copies of a Component that take a change at once, with
// nothing to wait for, such as staging once live requires an approval: each
// Space made from its base whose stage waits for no approval. A copy whose
// workflow cannot be read is left out, so that a way past an approval is
// never counted as open.
func OpenCopies(c cubclient.Client, component string) ([]string, error) {
	variants, err := descendantSpaces(c, component)
	if err != nil {
		return nil, err
	}
	var out []string
	review := copyApprovalReader(c)
	for _, sp := range variants {
		slug := cubclient.String(sp, "Slug")
		if wf, err := review(slug, sp); err == nil && wf == "" {
			out = append(out, slug)
		}
	}
	return out, nil
}

// An isolated try is made from staging rather than directly from the base.
// It still belongs to the app. Follow only the app's connected descendants,
// leaving orphans and unrelated Spaces out of an agent's grants.
func descendantSpaces(c cubclient.Client, component string) ([]cubclient.Object, error) {
	listed, baseID, err := ownSpaces(c, component)
	if err != nil || baseID == "" {
		return nil, err
	}
	seen := map[string]bool{baseID: true}
	var out []cubclient.Object
	for {
		added := false
		for _, r := range listed {
			sp := object(r, "Space")
			id := cubclient.String(sp, "SpaceID")
			upstream := cubclient.String(object(sp, "Annotations"), "UpstreamSpaceID")
			if id == "" || seen[id] || !seen[upstream] {
				continue
			}
			seen[id], added = true, true
			out = append(out, sp)
		}
		if !added {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return cubclient.String(out[i], "Slug") < cubclient.String(out[j], "Slug") })
	return out, nil
}

// requiresOrders says whether a Space's Component takes changes only by change
// order, as "cub mini require-approval" sets for the whole Component, so that
// the hub refuses a promotion to any of its Spaces under none.
func requiresOrders(c cubclient.Client, space string) bool {
	sp, err := c.Object("Space", "space", "get", space)
	if err != nil {
		return false
	}
	comp, err := c.Object("Component", "component", "get", cubclient.String(sp, "ComponentID"))
	if err != nil {
		return false
	}
	return requiredOn(c, comp)
}

// orderFor makes the change order a promotion to space needs when the
// Component takes changes only by change order and space has no approval of its
// own, such as staging once live requires one. It is ConfigHub's own: a
// ChangeWorkflow whose one stage is the variant, with nothing to wait for,
// allowed on the Component beside the ones it already allows, and a change order
// under it. A variant with an approval workflow gets none, so this never opens a
// way past an approval.
func (a App) orderFor(space string) (string, string, error) {
	workflow, err := wayFor(a.hub(), space)
	if err != nil {
		return "", "", err
	}
	order := fmt.Sprintf("promote-%s-%d", strings.TrimPrefix(workflow, strings.TrimSuffix(a.Base, "-base")+"-"), time.Now().Unix())
	if _, err := a.hub().Run("changeorder", "create", "--space", a.Base, order, "--in-scope-space", space, "--change-workflow", "workflows/"+workflow,
		"--description", "Promote "+space+" from "+a.Base); err != nil {
		return "", "", hubError(err)
	}
	return order, workflow, nil
}

// wayFor is the workflow a promotion to space goes by when its Component takes
// changes only by change order: the one the Component allows with a stage for
// space that waits for nothing, made once if there is none. A stage that waits
// for something, such as an approval, is refused here, so no way past it is made.
// approvalWorkflow names the workflow a gated copy takes changes under, when
// its stage waits for something, such as an approval; "" when nothing gates it.
func approvalWorkflow(c cubclient.Client, space string) (string, error) {
	sp, err := c.Object("Space", "space", "get", space)
	if err != nil {
		return "", err
	}
	return copyApprovalReader(c)(space, sp)
}

// Reuse successful reads while inspecting one set of copies. Each scan starts
// afresh, including the one after grants change. Space membership comes from
// the hub, even for copies nested below staging.
func copyApprovalReader(c cubclient.Client) func(string, cubclient.Object) (string, error) {
	components := map[string]cubclient.Object{}
	workflows := map[string]cubclient.Object{}
	return func(space string, sp cubclient.Object) (string, error) {
		componentID := cubclient.String(sp, "ComponentID")
		comp := components[componentID]
		if comp == nil {
			var err error
			comp, err = c.Object("Component", "component", "get", componentID)
			if err != nil {
				return "", err
			}
			components[componentID] = comp
		}
		variant := strings.TrimPrefix(space, cubclient.String(comp, "Slug")+"-")
		for _, v := range list(comp, "AllowedChangeWorkflowIDs") {
			id := text(v)
			wf := workflows[id]
			if wf == nil {
				var err error
				wf, err = c.Object("ChangeWorkflow", "changeworkflow", "get", "--space", "workflows", id)
				if err != nil {
					return "", fmt.Errorf("cannot establish %s's approval requirements: %w", space, err)
				}
				workflows[id] = wf
			}
			for _, stage := range list(wf, "Stages") {
				if str(stage, "Name") == variant && len(list(stage, "Prerequisites")) > 0 {
					return cubclient.String(wf, "Slug"), nil
				}
			}
		}
		return "", nil
	}
}

func wayFor(c cubclient.Client, space string) (string, error) {
	sp, err := c.Object("Space", "space", "get", space)
	if err != nil {
		return "", err
	}
	id := cubclient.String(sp, "ComponentID")
	if id == "" {
		return "", fmt.Errorf("%s belongs to no Component", space)
	}
	comp, err := c.Object("Component", "component", "get", id)
	if err != nil {
		return "", err
	}
	component := cubclient.String(comp, "Slug")
	variant := strings.TrimPrefix(space, component+"-")
	if variant == space || variant == "" {
		return "", fmt.Errorf("%s is not named as a variant of %s", space, component)
	}
	// What the Component already allows decides: a workflow with a stage for this
	// variant that waits for something, such as an approval, is the only way in,
	// and one that waits for nothing is used as it is.
	var allowed []string
	if list, ok := comp["AllowedChangeWorkflowIDs"].([]any); ok {
		for _, v := range list {
			if s, ok := v.(string); ok && s != "" {
				allowed = append(allowed, s)
			}
		}
	}
	workflow := ""
	for _, id := range allowed {
		wf, err := c.Object("ChangeWorkflow", "changeworkflow", "get", "--space", "workflows", id)
		if err != nil {
			return "", fmt.Errorf("%s takes changes only by change order, and the workflow %s it allows cannot be read: %v", component, id, hubError(err))
		}
		stages, _ := wf["Stages"].([]any)
		for _, st := range stages {
			stage, _ := st.(map[string]any)
			if cubclient.String(stage, "Name") != variant {
				continue
			}
			if pre, _ := stage["Prerequisites"].([]any); len(pre) > 0 {
				return "", fmt.Errorf("%s takes a change only once approved: ask with a change order under workflows/%s", space, cubclient.String(wf, "Slug"))
			}
			workflow = cubclient.String(wf, "Slug")
		}
	}
	// The way is made once, by someone who may change the Component; after that,
	// anyone who may ask for the variant only makes the change order.
	if workflow == "" {
		workflow = component + "-" + variant
		steps := [][]string{}
		if object(sp, "Labels")["Stage"] != variant {
			steps = append(steps, []string{"space", "update", "--patch", space, "--label", "Stage=" + variant})
		}
		steps = append(steps,
			[]string{"changeworkflow", "create", "--space", "workflows", workflow, "--allow-exists", "--stage", variant})
		for _, s := range steps {
			if _, err := c.Run(s...); err != nil {
				return "", fmt.Errorf("%s takes changes only by change order, and the way for it is not set up yet, which needs someone who may change %s: %v", space, component, hubError(err))
			}
		}
		if err := requireWorkflow(c, component, append([]string{"workflows/" + workflow}, allowed...)); err != nil {
			return "", fmt.Errorf("%s takes changes only by change order, and the way for it is not set up yet, which needs someone who may change %s: %v", space, component, err)
		}
	}
	return workflow, nil
}
