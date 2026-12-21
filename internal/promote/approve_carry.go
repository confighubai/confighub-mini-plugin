package promote

import (
	"fmt"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// ApproveCarrying is cub mini approve. When what is approved is a starter's
// next version, kept in the hub's starters Space, the approval carries on
// right after it succeeds: each app made from that starter takes the version
// as cub mini upgrade APP takes it, its staging at once and its production as
// a change order that waits for its owner. Nothing it does approves a
// production order. --no-carry approves only.
//
// When production takes the change and the app is linked to Vercel or Fly,
// the approval carries on to delivery in the same command, as cub mini
// deliver APP does it. --no-deliver approves only.
func ApproveCarrying(cub string, args []string, session string) error {
	carryOn, deliverOn := true, true
	var rest []string
	for _, a := range args {
		switch a {
		case "--no-carry", "--no-carry=true":
			carryOn = false
			continue
		case "--no-deliver", "--no-deliver=true":
			deliverOn = false
			continue
		}
		rest = append(rest, a)
	}
	target := ""
	for i := 0; i < len(rest); i++ {
		if a := rest[i]; a == "--note" || a == "--from-slack" {
			i++
		} else if !strings.HasPrefix(a, "-") {
			target = a
			break
		}
	}
	if !strings.HasPrefix(target, starter.HubSpace) {
		if !deliverOn {
			return approveCommand(cub, rest, session)
		}
		return approveDelivering(cub, rest, target, session)
	}
	if !carryOn {
		return approveCommand(cub, rest, session)
	}
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	before := hubVersions(c)
	if err := approveCommand(cub, rest, session); err != nil {
		return err
	}
	// Only a version the hub now counts as approved is carried: an approval
	// that was declined, or that the starter's rule does not count, carries
	// nothing.
	all, err := approvedStarters(c)
	if err != nil {
		fmt.Printf("The approval is recorded. Which starter versions the hub now counts could not be read: %v. Each app made from the starter takes the new version with cub mini upgrade APP.\n", hubError(err))
		return nil
	}
	for _, m := range all {
		if m.Hub == nil || m.Version <= before[m.Starter] {
			continue
		}
		if err := carryStarterVersion(c, m); err != nil {
			fmt.Printf("The starter %s, version %d, is approved. Carrying it on to the apps made from it stopped: %v. For each app, cub mini upgrade APP finishes the job.\n", m.Starter, m.Version, err)
		}
	}
	return nil
}

// approveCommand is cub mini approve itself, as a variable so that a test can
// stand in for the hub's workflow.
var approveCommand = ApproveIn

// hubVersions is the version of each starter the hub counts as approved, as
// a variable for the same reason as approvedStarters.
var hubVersions = readHubVersions

func readHubVersions(c cubclient.Client) map[string]int {
	out := map[string]int{}
	state, err := starter.ReadHub(c)
	if err != nil {
		return out
	}
	hub, _, _ := state.Accepted()
	for _, m := range hub {
		out[m.Starter] = m.Version
	}
	return out
}

// carryStarterVersion takes a starter's newly approved version into each app
// made from it that the signed-in person may change; the others are left to
// their owners, and said.
func carryStarterVersion(c cubclient.Client, m *starter.Manifest) error {
	apps := appsOfStarter(c, m)
	if len(apps) == 0 {
		fmt.Printf("No app is made from the starter %s yet; the next one adopted starts from version %d.\n", m.Starter, m.Version)
		return nil
	}
	me := signedInID(c)
	leave := map[string]bool{}
	var mine, theirs []string
	for _, app := range apps {
		if me == "" || mayChange(c, app+"-base", me) {
			mine = append(mine, app)
		} else {
			theirs = append(theirs, app)
			leave[app+"-base"] = true
		}
	}
	fmt.Printf("Carrying the starter %s, version %d, on to the apps made from it.\n", m.Starter, m.Version)
	// The pattern is shared: the first app that takes the version carries it
	// to the others made from it, which are then not taken again.
	carried := map[string]bool{}
	for _, app := range mine {
		if carried[app] {
			continue
		}
		got, err := takeStarter(c, app, "", false, leave)
		if err != nil {
			return err
		}
		for _, w := range got.asked {
			carried[strings.TrimSuffix(w.space, "-live")] = true
		}
		for _, a := range got.staged {
			carried[a] = true
		}
	}
	for _, app := range theirs {
		fmt.Printf("%s waits for its owner, as you may not change it; they take version %d with: cub mini upgrade %s\n", app, m.Version, app)
	}
	return nil
}

// appsOfStarter is the apps a starter connected, by what each one's Component
// names, and the apps whose base follows the starter's pattern.
func appsOfStarter(c cubclient.Client, m *starter.Manifest) []string {
	var apps []string
	if found, err := rows(c, "component", "list"); err == nil {
		for _, r := range found {
			comp := object(r, "Component")
			annotations := object(comp, "Annotations")
			if name, _, ok := starter.ParseNamed(cubclient.String(annotations, starter.StarterAnnotation)); ok && name == m.Starter {
				apps = append(apps, cubclient.String(comp, "Slug"))
			}
		}
	}
	ps, pu, _ := strings.Cut(starter.Upstream(m), "/")
	if p, err := c.Object("Unit", "unit", "get", "--space", ps, pu); err == nil {
		apps = append(apps, appsFollowing(c, cubclient.String(p, "UnitID"))...)
	}
	sort.Strings(apps)
	return dedupe(apps)
}

// signedInID is the user ID of the one cub is signed in as, or nothing.
func signedInID(c cubclient.Client) string {
	name, err := c.Run("context", "get", "-o", "jq=.coordinate.user")
	if err != nil {
		return ""
	}
	u, err := c.Object("User", "user", "get", strings.Trim(strings.TrimSpace(string(name)), `"`))
	if err != nil {
		return ""
	}
	return cubclient.String(u, "UserID")
}

// mayChange says whether the user may change a Space: its own permissions
// give them a right that writes, or the hub takes a dry run of a change there
// from them, as it does from someone the organization lets change anything.
func mayChange(c cubclient.Client, space, userID string) bool {
	if sp, err := spaceWithPermissions(c, space); err == nil && canWrite(heldOn(object(sp, "Space"), userID)) {
		return true
	}
	_, err := c.Run("unit", "update", "--patch", "--space", space, "--where", "Slug = 'app'", "--upgrade", "--dry-run")
	return err == nil
}
