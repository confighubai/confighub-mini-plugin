package promote

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/terminal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// secretsSpace is where one copy's secrets live: a Space of its own, beside
// the copy, that belongs to no Component. An agent's key is a service account
// with no organization role, so it reaches only what it was given a right on,
// and nothing gives it one here: the agent can change the base and propose,
// and cannot read this. The app's copies name a secret, KEY_FILE, never hold
// its value. Belonging to no Component keeps it out of cub mini copies and
// out of promotion, which only move settings.
func secretsSpace(app, variant string) string { return app + "-" + variant + "-secrets" }

const secretsUnit = "secrets"

// secretName is what a secret may be called: an environment variable's name,
// which is also a safe file name where files writes it.
var secretName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Secret is "cub mini secret": a secret an app reads at run time, such as a
// database password, kept in the hub under the person's key where the agent's
// own key cannot read it, and read out only by whatever runs the app.
//
//	cub mini secret set APP KEY[=VALUE] --variant V --change-desc WHY
//	cub mini secret list APP --variant V
//	cub mini secret files APP --variant V --dir DIR [--dry-run]
func Secret(cub string, args []string) error {
	journal.CountFlow("M25")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("say what to do: cub mini secret set APP KEY[=VALUE] --variant V --change-desc WHY, cub mini secret list APP --variant V, or cub mini secret files APP --variant V --dir DIR")
	}
	what, rest := args[0], args[1:]
	flags := words.NewFlags("secret " + what)
	variant := flags.String("variant", "", "which copy of the app the secret is for, such as live (required)")
	reason := flags.String("change-desc", "", "why; recorded with the change (set: required)")
	dir := flags.String("dir", "", "where files writes each secret, as DIR/KEY (files: required)")
	dry := flags.Bool("dry-run", false, "say what would be done, and do nothing")
	var pos []string
	for r := rest; ; {
		if err := words.Parse(flags, r); err != nil {
			return err
		}
		if r = flags.Args(); len(r) == 0 {
			break
		}
		pos, r = append(pos, r[0]), r[1:]
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	if len(pos) == 0 || *variant == "" {
		return fmt.Errorf("name the app and the copy: cub mini secret %s APP --variant VARIANT", what)
	}
	app := pos[0]
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	switch what {
	case "set":
		if len(pos) != 2 {
			return fmt.Errorf("name one secret: cub mini secret set APP KEY[=VALUE] --variant VARIANT --change-desc WHY")
		}
		if strings.TrimSpace(*reason) == "" {
			return fmt.Errorf("say why: --change-desc \"...\"")
		}
		return setSecret(c, config, app, *variant, pos[1], strings.TrimSpace(*reason), *dry)
	case "list":
		return listSecrets(c, app, *variant)
	case "files":
		if *dir == "" {
			return fmt.Errorf("say where: cub mini secret files %s --variant %s --dir DIR", app, *variant)
		}
		return secretFiles(c, app, *variant, *dir, *dry)
	}
	return fmt.Errorf("cub mini secret %s is not a command: set, list or files", what)
}

func setSecret(c cubclient.Client, config, app, variant, keyValue, reason string, dry bool) error {
	key, value, given := strings.Cut(keyValue, "=")
	if !secretName.MatchString(key) {
		return fmt.Errorf("%q is not a name a setting can have: letters, digits and _, as in DATABASE_PASSWORD", key)
	}
	// A copy behind an approval takes a change only once a person approves
	// it, and a change order would show a secret's value to whoever reads it.
	// So the person sets it, in a terminal of their own: a value piped in
	// there, as from a vault, still has the terminal on stderr. An agent's
	// shell has neither.
	if wf, err := approvalWorkflow(c, app+"-"+variant); err == nil && wf != "" && !dry && !terminal.Stdin() && !terminal.Is(os.Stderr) {
		return fmt.Errorf("nothing was changed: %s's %s copy takes a change only once a person approves it, and a secret's value is never put in a change order, so cub mini secret set writes it only for the person. Run it yourself, in your own terminal:\n  %s mini secret set %s %s --variant %s --change-desc %q", app, variant, personCub(), app, key, variant, reason)
	}
	// The value not on the command line, where a shell's history and the
	// record of an agent's session would keep it.
	if !given {
		if terminal.Stdin() {
			fmt.Fprintf(os.Stderr, "The value of %s (one line): ", key)
		}
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("no value for %s was given: KEY=VALUE, or one line on standard input", key)
		}
		value = strings.TrimRight(line, "\r\n")
	}
	if value == "" || strings.ContainsAny(value, "\n\r") {
		return fmt.Errorf("the value of %s must be one line, and not empty", key)
	}
	for _, s := range []string{app + "-base", app + "-" + variant} {
		if _, err := c.Run("space", "get", s); err != nil {
			return fmt.Errorf("there is no %s here: a secret is set for a copy of an app, such as cub mini secret set %s %s --variant live", s, app, key)
		}
	}
	space := secretsSpace(app, variant)
	held, exists, err := heldSecrets(c, space)
	if err != nil {
		return err
	}
	readers, agents, err := secretReaders(c, space, app)
	if err != nil {
		return err
	}
	_, had := held[key]
	if dry {
		fmt.Printf("Would keep %s for %s's %s copy in %s/%s, %s, which the agent keys on %s (%s) have no right to read. Nothing has been changed.\n",
			key, app, variant, space, secretsUnit, map[bool]string{true: "replacing the value there", false: "a new one"}[had], app, names(agents))
		return nil
	}
	if !exists {
		if _, err := c.Run("space", "create", space, "--allow-exists", "--label", "Secrets="+app); err != nil {
			return hubError(err)
		}
	}
	held[key] = value
	// Through a file only the person can read, in their own cub configuration,
	// and gone as soon as the hub has it.
	tmp, err := os.CreateTemp(config, "secret-*.env")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	if _, err := tmp.WriteString(envText(held)); err != nil {
		return err
	}
	tmp.Close()
	if had || len(held) > 1 {
		_, err = c.Run("unit", "update", "--space", space, secretsUnit, tmp.Name(), "--change-desc", reason)
	} else {
		_, err = c.Run("unit", "create", "--space", space, secretsUnit, tmp.Name(), "--toolchain", "AppConfig/Env", "--change-desc", reason)
	}
	if err != nil {
		return hubError(err)
	}
	fmt.Printf("%s for %s's %s copy is in %s/%s, %s.\n", key, app, variant, space, secretsUnit, map[bool]string{true: "replacing the value it had", false: "new"}[had])
	fmt.Printf("Who can read it: you, and %s.\n", readersLine(readers))
	if len(agents) > 0 {
		fmt.Printf("Cannot read it: %s, the agent %s on %s; an agent's key reaches only what it was given, and nothing gives it this. cub mini reach NAME shows what each reaches.\n",
			names(agents), words.Agree(len(agents), "key", "keys"), app)
	}
	fmt.Printf("In %s's settings, name it, never its value:\n  %s_FILE=/run/secrets/%s/%s\n", app, key, app, key)
	fmt.Printf("Where %s runs, with a key that may read it (cub mini pull-key NAME %s --variant %s --secrets):\n  cub mini secret files %s --variant %s --dir /run/secrets/%s\n", app, app, variant, app, variant, app)
	return nil
}

func listSecrets(c cubclient.Client, app, variant string) error {
	space := secretsSpace(app, variant)
	held, exists, err := heldSecrets(c, space)
	if err != nil {
		return err
	}
	if !exists {
		fmt.Printf("%s's %s copy has no secrets in the hub. cub mini secret set %s KEY --variant %s --change-desc WHY keeps one.\n", app, variant, app, variant)
		return nil
	}
	readers, agents, err := secretReaders(c, space, app)
	if err != nil {
		return err
	}
	fmt.Printf("%s's %s copy, in %s/%s: %s.\n", app, variant, space, secretsUnit, strings.Join(sortedKeys(held), ", "))
	fmt.Printf("Who can read them: you, and %s.\n", readersLine(readers))
	if len(agents) > 0 {
		fmt.Printf("Cannot: %s, the agent %s on %s.\n", names(agents), words.Agree(len(agents), "key", "keys"), app)
	}
	return nil
}

// secretFiles is the reader's side, on the machine that runs the app: each
// secret as a file only this user can read, named as the app's settings name
// it. It only reads the hub, with whatever key it was given.
func secretFiles(c cubclient.Client, app, variant, dir string, dry bool) error {
	space := secretsSpace(app, variant)
	held, exists, err := heldSecrets(c, space)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("there are no secrets for %s's %s copy in this hub, or this key may not read %s", app, variant, space)
	}
	keys := sortedKeys(held)
	if dry {
		fmt.Printf("Would write %s in %s. Nothing has been written.\n", strings.Join(keys, ", "), dir)
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, k := range keys {
		if !secretName.MatchString(k) {
			return fmt.Errorf("%s/%s holds %q, which is not a name a file can safely have; nothing more was written", space, secretsUnit, k)
		}
		if err := os.WriteFile(filepath.Join(dir, k), []byte(held[k]), 0o600); err != nil {
			return err
		}
	}
	fmt.Printf("Wrote %s in %s, each readable by this user only.\n", strings.Join(keys, ", "), dir)
	return nil
}

// heldSecrets is what the hub holds for one copy, and whether the Space is
// there at all; a key with no right on it sees it as not there, which is what
// the hub answers.
func heldSecrets(c cubclient.Client, space string) (map[string]string, bool, error) {
	if _, err := c.Run("space", "get", space); err != nil {
		return map[string]string{}, false, nil
	}
	out, err := c.Run("unit", "data", "--space", space, secretsUnit)
	if err != nil {
		if strings.Contains(err.Error(), "404") || strings.Contains(strings.ToLower(err.Error()), "not found") {
			return map[string]string{}, true, nil
		}
		return nil, true, hubError(err)
	}
	return envValues(string(out)), true, nil
}

// secretReaders names the service accounts given a right on the secrets
// Space, and the app's agents, the service accounts with a right on its base,
// that have none there.
func secretReaders(c cubclient.Client, space, app string) (readers, agents []string, err error) {
	accounts, err := rows(c, "serviceaccount", "list")
	if err != nil {
		return nil, nil, err
	}
	bySubject := map[string]string{}
	for _, r := range accounts {
		sa := object(r, "ServiceAccount")
		if sa == nil {
			sa = r
		}
		bySubject[cubclient.String(sa, "UserID")] = cubclient.String(sa, "Slug")
	}
	subjects := func(spaceSlug string) map[string]bool {
		out := map[string]bool{}
		sp, err := c.Object("Space", "space", "get", spaceSlug)
		if err != nil {
			return out
		}
		perms, _ := sp["Permissions"].(map[string]any)
		for _, v := range perms {
			if m, ok := v.(map[string]any); ok {
				for id := range object(m, "UserIDs") {
					if name, ok := bySubject[id]; ok {
						out[name] = true
					}
				}
			}
		}
		return out
	}
	onSecrets, onBase := subjects(space), subjects(app+"-base")
	for name := range onSecrets {
		readers = append(readers, name)
	}
	for name := range onBase {
		if !onSecrets[name] {
			agents = append(agents, name)
		}
	}
	sort.Strings(readers)
	sort.Strings(agents)
	return readers, agents, nil
}

func readersLine(readers []string) string {
	if len(readers) == 0 {
		return "no key yet: cub mini pull-key NAME APP --variant V --secrets gives the machine that runs the app one"
	}
	return "the " + words.Agree(len(readers), "key", "keys") + " " + names(readers)
}

func names(list []string) string {
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, ", ")
}
