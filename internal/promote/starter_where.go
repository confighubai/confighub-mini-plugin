package promote

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// factsSpace holds, for the moment a condition is asked, the facts document
// of the app's folder. The Unit is deleted as soon as the hub has answered.
const factsSpace = "starters-facts"

// whereOnHub asks the hub whether a starter's where condition holds over
// the facts of an app's folder, with ordinary cub commands: the facts are
// put in a Unit, cub unit list --where-data is asked of it, and the Unit is
// deleted.
func whereOnHub(c cubclient.Client) func(expr string, facts []byte) (bool, error) {
	return func(expr string, facts []byte) (bool, error) {
		if _, err := c.Run("space", "create", factsSpace, "--allow-exists"); err != nil {
			return false, err
		}
		id := make([]byte, 4)
		rand.Read(id)
		unit := "facts-" + hex.EncodeToString(id)
		f, err := os.CreateTemp("", "facts-*.yaml")
		if err != nil {
			return false, err
		}
		defer os.Remove(f.Name())
		f.Write(facts)
		f.Close()
		if _, err := c.Run("unit", "create", "--space", factsSpace, unit, f.Name(), "--toolchain", starter.HubToolchain,
			"--change-desc", "The facts one app's folder gives a starter's where condition"); err != nil {
			return false, err
		}
		defer c.Run("unit", "delete", "--space", factsSpace, unit)
		out, err := c.Run("unit", "list", "--space", factsSpace, "--where", "Slug = '"+unit+"'", "--where-data", expr, "-o", "json")
		if err != nil {
			return false, err
		}
		var rows []any
		if json.Unmarshal(out, &rows) != nil {
			return false, fmt.Errorf("cub unit list said %q", strings.TrimSpace(string(out)))
		}
		return len(rows) > 0, nil
	}
}

// printFacts shows, for a dry run, each fact a starter's where condition is
// asked of: names only, what the folder has among those the condition names.
func printFacts(manifests []*starter.Manifest, dir string) {
	for _, m := range manifests {
		if m.LooksFor.Where == "" {
			continue
		}
		terms, err := starter.ParseWhere(m.LooksFor.Where)
		if err != nil {
			continue
		}
		fmt.Printf("Starter %s asks the hub: %s\n  over these facts about %s, which name only what is there:\n", m.Starter, m.LooksFor.Where, dir)
		for _, l := range strings.Split(strings.TrimRight(string(starter.Facts(dir, terms)), "\n"), "\n") {
			fmt.Printf("    %s\n", l)
		}
	}
}

// usesWhere says whether any starter fits by a where condition, which a dry
// run asks of the hub with a temporary Unit.
func usesWhere(manifests []*starter.Manifest) bool {
	for _, m := range manifests {
		if m.LooksFor.Where != "" {
			return true
		}
	}
	return false
}
