package starter

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// KeepsStarters says whether the hub keeps starters: it has the Space
// HubSpace. That is the switch a person turned on by having the starters
// brought in, or by making the Space themselves.
func KeepsStarters(c cubclient.Client) bool {
	for _, space := range []string{ApprovedSpace, HubSpace} {
		if _, err := c.Run("space", "get", space); err == nil {
			return true
		}
	}
	return false
}

// Seeded is what SeedHub did.
type Seeded struct {
	// Names are the starters put in the hub, as version 1.
	Names []string
	// Approve is the one command that makes them versions.
	Approve string
}

// SeedHub brings the given starters into a hub that keeps none, with
// ordinary cub commands only, as ConfigHub keeps an app: the Component
// StarterComponent, its base Space ProposedSpace holding each starter as a
// Unit of data at version 1, its approved Variant ApprovedSpace, and the rule
// that makes a revision in the Variant a version only on the owner's
// approval. It approves nothing. It does nothing, and returns nil, where the
// hub keeps starters already. A key that belongs to an agent never does it.
func SeedHub(c cubclient.Client, ms []*Manifest) (*Seeded, error) {
	if KeepsStarters(c) || len(ms) == 0 || plantedIs("not-seeded") {
		return nil, nil
	}
	return bringIn(c, ms, "from the package")
}

// MigrateHub makes the Component and its Variant from the starters a hub
// kept as Units of the Space starters, each at its accepted version, behind
// the owner's approval. Until the owner approves, the Units of the Space
// starters are still where the versions are read from. It does nothing
// where the Variant exists already.
func MigrateHub(c cubclient.Client, accepted []*Manifest) (*Seeded, error) {
	if _, err := c.Run("space", "get", ApprovedSpace); err == nil || len(accepted) == 0 || plantedIs("not-migrated") {
		return nil, nil
	}
	return bringIn(c, accepted, "moved from the Space "+HubSpace)
}

func bringIn(c cubclient.Client, ms []*Manifest, from string) (*Seeded, error) {
	user, err := c.Run("context", "get", "-o", "jq=.coordinate.user")
	if err != nil {
		return nil, fmt.Errorf("could not tell who the hub's owner is: %w", err)
	}
	who := strings.Trim(strings.TrimSpace(string(user)), `"`)
	if who == "" || strings.Contains(who, "@serviceaccount.") {
		return nil, fmt.Errorf("the hub keeps no starters as a Component, and this is %q, not the hub's owner, so they were not made; the owner's own terminal does it with cub mini adopt", who)
	}
	// Every name the starters take is free, or the starters are not brought
	// in: a Component or Space of the same name is someone's app, such as
	// one named starters, whose base is starters-base.
	if taken := takenNames(c); len(taken) > 0 {
		return nil, fmt.Errorf("the hub already has %s, which the starters would be made as; an app named %s owns those names, or they are left from an earlier try. The starters were not brought in and nothing was changed: rename the app, or delete what is left if it is not an app's", strings.Join(taken, ", "), StarterComponent)
	}
	// What this run made, in the order it made it: only that is taken back
	// if a later step fails.
	var made [][]string
	undo := func(err error) error { return seedFailed(c, made, err) }
	if _, err := c.Run("space", "create", "workflows", "--allow-exists"); err != nil {
		return nil, undo(err)
	}
	if _, err := c.Run("component", "create", StarterComponent); err != nil {
		return nil, undo(err)
	}
	made = append(made, []string{"component", "delete", StarterComponent})
	if _, err := c.Run("space", "create", ProposedSpace, "--component", StarterComponent, "--label", "Variant=base"); err != nil {
		return nil, undo(err)
	}
	made = append(made, []string{"space", "delete", ProposedSpace, "--recursive"})
	sort.Slice(ms, func(i, j int) bool { return ms[i].Starter < ms[j].Starter })
	out := &Seeded{}
	for _, m := range ms {
		tmp, err := os.CreateTemp("", "starter-*.yaml")
		if err != nil {
			return nil, undo(err)
		}
		defer os.Remove(tmp.Name())
		tmp.Write(m.Raw)
		tmp.Close()
		if _, err := c.Run("unit", "create", "--space", ProposedSpace, m.Starter, tmp.Name(), "--toolchain", HubToolchain,
			"--change-desc", fmt.Sprintf("The %s starter, version %d, %s", m.Starter, m.Version, from)); err != nil {
			return nil, undo(err)
		}
		out.Names = append(out.Names, m.Starter)
	}
	if _, err := c.Run("variant", "create", "approved", ProposedSpace); err != nil {
		// The Variant's Space was free before this run, so one there now is
		// this run's, made before the step failed.
		if _, gerr := c.Run("space", "get", ApprovedSpace); gerr == nil {
			made = append(made, []string{"space", "delete", ApprovedSpace, "--recursive"})
		}
		return nil, undo(err)
	}
	made = append(made, []string{"space", "delete", ApprovedSpace, "--recursive"})
	if _, err := c.Run("mini", "require-approval", StarterComponent, "--variant", "approved"); err != nil {
		if _, gerr := c.Run("changeworkflow", "get", "--space", "workflows", ApprovedWorkflow); gerr == nil {
			made = append(made, []string{"changeworkflow", "delete", "--space", "workflows", ApprovedWorkflow})
		}
		return nil, undo(err)
	}
	out.Approve = fmt.Sprintf("cub variant approve %s --all --note \"Read them\"", ApprovedSpace)
	return out, nil
}

// takenNames are the names the starters are made as that the hub already
// has, each said as what it is.
func takenNames(c cubclient.Client) []string {
	var taken []string
	if _, err := c.Run("component", "get", StarterComponent); err == nil {
		taken = append(taken, "the Component "+StarterComponent)
	}
	for _, space := range []string{ProposedSpace, ApprovedSpace} {
		if _, err := c.Run("space", "get", space); err == nil {
			taken = append(taken, "the Space "+space)
		}
	}
	if _, err := c.Run("changeworkflow", "get", "--space", "workflows", ApprovedWorkflow); err == nil {
		taken = append(taken, "the ChangeWorkflow workflows/"+ApprovedWorkflow)
	}
	return taken
}

// seedFailed takes back what this run made, newest first, so that the next
// try starts again, and says what went wrong. Nothing that was there before
// the run is deleted.
func seedFailed(c cubclient.Client, made [][]string, err error) error {
	for i := len(made) - 1; i >= 0; i-- {
		_, _ = c.Run(made[i]...)
	}
	return fmt.Errorf("could not bring the starters into the hub: %w", err)
}
