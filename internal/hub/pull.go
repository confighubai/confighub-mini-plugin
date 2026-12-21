package hub

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

// pullKey is cub mini pull-key NAME COMPONENT --variant V: a key for the
// machine that runs the service, with the right to read COMPONENT-V and
// nothing else. It is "cub serviceaccount create", "cub serviceaccount key
// add" and the permissions, with the rest filled in. The private half is made
// here and never registered; it is carried to that machine, which signs in
// with it and runs cub mini pull. What the key cannot do is the point: it
// cannot write the variant, change the base, or approve, so the machine that
// runs the service decides nothing about its settings, and an agent that got
// onto that machine would find nothing to change the hub with.
func pullKey(cub string, args []string) error {
	journal.CountFlow("M6")
	name, component, variant, dry, secrets := "", "", "", false, false
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--variant" && i+1 < len(args):
			variant = args[i+1]
			i++
		case strings.HasPrefix(a, "--variant="):
			variant = strings.TrimPrefix(a, "--variant=")
		case a == "--dry-run":
			dry = true
		case a == "--secrets":
			secrets = true
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown flag %s: cub mini pull-key NAME COMPONENT --variant VARIANT [--secrets] [--dry-run]", a)
		case name == "":
			name = a
		case component == "":
			component = a
		default:
			return fmt.Errorf("name one key and one Component: cub mini pull-key NAME COMPONENT --variant VARIANT")
		}
	}
	if name == "" || component == "" || variant == "" {
		return fmt.Errorf("name the key, the Component and the variant: cub mini pull-key NAME COMPONENT --variant VARIANT")
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub the key is for")
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	me, err := c.Coordinate()
	if err != nil {
		return err
	}
	space := component + "-" + variant
	if _, err := c.Run("space", "get", space); err != nil {
		return fmt.Errorf("there is no %s in this hub: make the variant first, with cub variant create %s %s-base", space, variant, component)
	}
	// A key that reads the copy for delivery is not handed out while its
	// starting values wait for a person: with it, plain cub reads them too.
	if err := promote.MayDeliver(c, space, "no key was made"); err != nil {
		return err
	}
	keyPath := filepath.Join(config, "keys", name+".jwk")
	who := "serviceaccount:" + name
	// The copy's secrets are a Space of their own, which only this flag gives
	// a key the right to read; the agent's key never gets it.
	secretsSpace, reads := space+"-secrets", space
	if secrets {
		if _, err := c.Run("space", "get", secretsSpace); err != nil {
			return fmt.Errorf("there are no secrets for %s yet: cub mini secret set %s KEY --variant %s --change-desc WHY keeps one first", space, component, variant)
		}
		reads = space + " and its secrets, " + secretsSpace
	}
	if dry {
		fmt.Printf("Would make the service account %s with a key in %s, and give it the right to read %s and nothing else. Nothing has been changed.\n", name, keyPath, reads)
		return nil
	}
	if err := serviceAccountWithKey(c, name, "pulls "+space+" for "+name, keyPath); err != nil {
		return err
	}
	grants := [][]string{
		{"component", "update", component, "--permission", "View:" + who},
		{"space", "update", space, "--permission", "View:" + who, "--permission", "ViewChildren:" + who},
	}
	if secrets {
		grants = append(grants, []string{"space", "update", secretsSpace, "--permission", "View:" + who, "--permission", "ViewChildren:" + who})
	}
	for _, g := range grants {
		if _, err := c.Run(g...); err != nil {
			return fmt.Errorf("granting %s its right to read %s: %w", name, space, err)
		}
	}
	server := me.ServerURL
	fmt.Printf(`The key %[1]s may read %[7]s and nothing else: not write it, not change %[3]s-base, not approve.
Its private half is %[4]s; only its public half is in the hub.

On the machine that runs the service, with cub and cub mini installed and the key copied there:
  cub auth login --new-context --private-key=%[1]s.jwk --server %[5]s
  cub context rename "$(cub context get -o json | jq -r .name)" %[1]s      # or leave the name cub gave it
  CUB_CONTEXT=%[1]s cub mini pull %[3]s --variant %[6]s --dir /etc/%[3]s --restart "systemctl restart %[3]s" --timer 30s

Every 30 seconds it then writes %[2]s's files into that directory and restarts the service only when one changed.
To take the key's right away: cub mini revoke-agent %[1]s
`, name, space, component, keyPath, server, variant, reads)
	if secrets {
		fmt.Printf("  And its secrets, each as a file the service reads, as its settings name them (KEY_FILE=/run/secrets/%[1]s/KEY):\n  CUB_CONTEXT=%[2]s cub mini secret files %[1]s --variant %[3]s --dir /run/secrets/%[1]s\n", component, name, variant)
	}
	// The key is for a machine elsewhere, and this hub cannot be reached from
	// there: the one sentence, at the moment it is true.
	if promote.OnThisMachine(server) {
		fmt.Printf("\n%s\n", promote.NeedsReachableHub(context, server, fmt.Sprintf("cub --context TEAM mini copy --from-context %s %s, and make the key there: cub --context TEAM mini pull-key %s %s --variant %s", context, component, name, component, variant)))
	}
	return nil
}
