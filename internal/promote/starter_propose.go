package promote

import (
	"fmt"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// StarterCommand is cub mini starter: for now, propose, which puts a starter's
// next version in the hub as a change order that waits for its approver.
func StarterCommand(cub string, args []string) error {
	if len(args) == 0 || args[0] != "propose" {
		return fmt.Errorf("say what to do: cub mini starter propose NAME FILE --change-desc WHY")
	}
	return proposeStarter(cub, args[1:])
}

// proposeStarter is cub mini starter propose NAME FILE: the file is read and
// checked as adopt reads a starter, written as the starter's Unit in the hub,
// and a change order is made for it under the starters' approval rule. It
// approves nothing: a revision is a version only once the person the rule
// names approves it, with the command it prints.
func proposeStarter(cub string, args []string) error {
	flags := words.NewFlags("starter propose")
	reason := flags.String("change-desc", "", "why this version; recorded with it and with its change order (required)")
	pos, err := parseAround(flags, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return fmt.Errorf("say which starter and which file: cub mini starter propose NAME FILE --change-desc WHY")
	}
	if strings.TrimSpace(*reason) == "" {
		return fmt.Errorf("say why this version: --change-desc \"...\"")
	}
	name, file := pos[0], pos[1]
	m, err := starter.Load(file)
	if err != nil {
		return fmt.Errorf("%s was not proposed: %w", file, err)
	}
	if m.Starter != name {
		return fmt.Errorf("%s is the starter %s, not %s; nothing was proposed", file, m.Starter, name)
	}
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	if have := hubVersions(c)[name]; m.Version <= have {
		return fmt.Errorf("the hub holds version %d of %s approved already, and %s says version %d; give the next version a higher number. Nothing was proposed", have, name, file, m.Version)
	}
	// Where the hub keeps its starters decides where a version is proposed:
	// as ConfigHub keeps an app, in the Component's base, with the approval
	// in its approved Variant; or as Units of the Space starters. A starter
	// whose versions are still read from the Space starters, as while the
	// move to the Component waits for its approval, is proposed there.
	space, scope, workflow, toolchain := starter.HubSpace, starter.HubSpace, starter.HubWorkflow, starter.LegacyToolchain
	if from := hubSpaceOf(c, name); from == starter.ApprovedSpace || from == "" && spaceExists(c, starter.ApprovedSpace) {
		space, scope, workflow, toolchain = starter.ProposedSpace, starter.ApprovedSpace, starter.ApprovedWorkflow, starter.HubToolchain
	} else if from == "" && !spaceExists(c, starter.HubSpace) {
		return fmt.Errorf("this hub keeps no starters, so there is nowhere to propose one; CUB_MINI_STARTERS=on cub mini adopt brings the package's starters in, behind your approval")
	}
	desc := strings.TrimSpace(*reason)
	if _, err := c.Run("unit", "get", "--space", space, name); err == nil {
		_, err = c.Run("unit", "update", "--space", space, name, file, "--change-desc", desc)
		if err != nil {
			return fmt.Errorf("%s/%s could not take the file: %w", space, name, hubError(err))
		}
	} else if _, err := c.Run("unit", "create", "--space", space, name, file, "--toolchain", toolchain, "--change-desc", desc); err != nil {
		return fmt.Errorf("%s/%s could not be made: %w", space, name, hubError(err))
	}
	order := fmt.Sprintf("%s-v%d", name, m.Version)
	if _, err := c.Run("changeorder", "create", "--space", space, order, "--in-scope-space", scope,
		"--change-workflow", "workflows/"+workflow, "--description", desc); err != nil {
		return fmt.Errorf("the file is in %s/%s, and its change order could not be made: %w. Nothing was approved", space, name, hubError(err))
	}
	fmt.Printf("Proposed version %d of the starter %s, as the change order %s/%s. It is not a version until the person the hub's rule names approves it, and nothing reaches an app before then. To read and approve it, in that person's own terminal:\n  %s mini approve %s/%s\n", m.Version, name, space, order, personCub(), space, order)
	return nil
}

// hubSpaceOf is the Space the hub reads a starter's approved version from, or
// nothing when it holds no approved version of it.
func hubSpaceOf(c cubclient.Client, name string) string {
	state, err := starter.ReadHub(c)
	if err != nil {
		return ""
	}
	hub, _, _ := state.Accepted()
	for _, m := range hub {
		if m.Starter == name && m.Hub != nil {
			return m.Hub.SpaceName()
		}
	}
	return ""
}

func spaceExists(c cubclient.Client, space string) bool {
	_, err := c.Run("space", "get", space)
	return err == nil
}
