package hub

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

// connectWithKey is "cub mini connect --to-context HUB": the confighub-mini becomes a
// holder of a key in HUB, the hub its work was copied up to, as any other holder
// is (docs/use/identity.md), and signs in with that key, not as the person. In HUB,
// signed in as the person, it makes a service account for this confighub-mini with no
// rights of its own, registers only the public half of a key the confighub-mini made,
// and grants it the right to read the work copied up from here and to write
// offers in this confighub-mini's Space of offers, and nothing else. The confighub-mini then
// signs in with its key, under a context named after it, and the person's
// current context is left as it was. Last, the work is connected as the plain
// connect does, by that context, so that later versions come down and offers go
// up by the confighub-mini's own key.
func connectWithKey(cub string, args []string) error {
	journal.CountFlow("C1")
	flags := words.NewFlags("connect")
	to := flags.String("to-context", "", "the cub context the person signs in to the other hub with")
	flags.Bool("own-key", true, "")
	dry := flags.Bool("dry-run", false, "say what would be done, and change nothing")
	var components []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		components = append(components, strings.Split(rest[0], ",")...)
		rest = rest[1:]
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	switch {
	case config == "" || context == "":
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	case *to == "" || *to == context:
		return fmt.Errorf("name the context you sign in to the hub the work was copied up to with: cub mini connect --to-context NAME")
	}
	here := cubclient.Client{Cub: cub, Config: config, Context: context}
	there := cubclient.Client{Cub: cub, Config: config, Context: *to}
	me, err := here.Coordinate()
	if err != nil {
		return err
	}
	parent, err := there.Coordinate()
	if err != nil {
		return err
	}
	copied, err := promote.CopiedUp(here, there, components)
	if err != nil {
		return err
	}
	if len(copied) == 0 {
		return fmt.Errorf("%s has nothing copied from this hub; copy it up first: cub --context %s mini copy --from-context %s COMPONENT", *to, *to, context)
	}
	offers := promote.OffersSpace(me)
	name := strings.Replace(offers, "offers-", "confighub-mini-", 1)
	keyPath := filepath.Join(config, "keys", name+".jwk")
	fmt.Printf("In %s, signed in as you: a service account %s for this confighub-mini, with no rights of its own;\n", *to, name)
	fmt.Printf("  the public half of its key registered there, the private half in %s;\n", keyPath)
	for c, spaces := range copied {
		fmt.Printf("  the right to read %s and its Spaces, %s;\n", c, strings.Join(spaces, ", "))
	}
	fmt.Printf("  the right to write offers in %s.\n", offers)
	fmt.Printf("Then this confighub-mini signs in with its key, as the context %s; your current context is left as it is.\n", name)
	if *dry {
		fmt.Println("Nothing was changed.")
		return nil
	}

	if err := serviceAccountWithKey(there, name, "confighub-mini on "+hostName(), keyPath); err != nil {
		return fmt.Errorf("in %s: %w", *to, err)
	}

	// What it may do: read what was copied up from here, and write offers.
	who := "serviceaccount:" + name
	for c, spaces := range copied {
		if _, err := there.Run("component", "update", c, "--permission", "View:"+who); err != nil {
			return err
		}
		for _, s := range spaces {
			// A Space's own rights do not reach its Units: those are its children's.
			if _, err := there.Run("space", "update", s, "--permission", "View:"+who, "--permission", "ViewChildren:"+who); err != nil {
				return err
			}
		}
	}
	if err := promote.EnsureOffersSpace(there, me); err != nil {
		return err
	}
	if _, err := there.Run("space", "update", offers, "--permission", "View:"+who, "--permission", "EditChildren:"+who); err != nil {
		return err
	}

	if err := signInWithKey(cub, config, name, keyPath, parent.ServerURL); err != nil {
		return err
	}
	link := cubclient.Client{Cub: cub, Config: config, Context: name}
	if c, err := link.Coordinate(); err != nil || c.ServerURL != parent.ServerURL || c.OrganizationID != parent.OrganizationID {
		return fmt.Errorf("the context %s does not reach %s as this confighub-mini", name, *to)
	}
	connect := []string{"--to-context", name}
	for c := range copied {
		connect = append(connect, c)
	}
	if err := promote.Connect(cub, connect); err != nil {
		return err
	}
	fmt.Printf("\nThis confighub-mini signs in to %s as %s, with its own key. From now on:\n  cub mini copy --from-context %s COMPONENT     its later versions, down\n  cub mini offer --to-context %s --change-desc WHY   changes, offered up\n%s can remove it at any time: cub --context %s serviceaccount delete %s\n", *to, name, name, name, *to, *to, name)
	return nil
}

// plainCub runs cub on its own current context, not the one a plugin was
// called with, for the commands that manage contexts.
func plainCub(cub, config string, args ...string) ([]byte, error) {
	cmd := exec.Command(cub, args...)
	for _, e := range os.Environ() {
		key := strings.SplitN(e, "=", 2)[0]
		if !strings.HasPrefix(key, "CUB_") && !strings.HasPrefix(key, "CONFIGHUB_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "CUB_CONFIG="+config)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("cub %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// currentContextIn is the name of cub's current context in a configuration, or empty.
func currentContextIn(cub, config string) string {
	out, err := plainCub(cub, config, "context", "get", "-o", "json")
	if err != nil {
		return ""
	}
	var c struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(out, &c)
	return c.Name
}

// withoutArg is args without one flag.
func withoutArg(args []string, flag string) []string {
	var out []string
	for _, a := range args {
		if a != flag {
			out = append(out, a)
		}
	}
	return out
}

func hostName() string {
	host, _ := os.Hostname()
	return host
}

// serviceAccountWithKey makes, in the hub c reaches, a service account with no
// rights of its own, makes a key for it on this machine in keyPath, and
// registers only the key's public half. A step done before is not done again.
func serviceAccountWithKey(c cubclient.Client, name, display, keyPath string) error {
	// The service account, and its user ID, which its key names.
	sa, err := c.Object("ServiceAccount", "serviceaccount", "get", name)
	if err != nil {
		if _, err := c.Run("serviceaccount", "create", name, "--display-name", display); err != nil {
			return fmt.Errorf("making the service account %s: %w", name, err)
		}
		sa, err = c.Object("ServiceAccount", "serviceaccount", "get", name)
	}
	if err != nil {
		return err
	}
	return registerServiceKey(c, name, keyPath, sa)
}

// Only a new account with no organization role may sign in before the app
// exists. Reject a name collision instead of registering a key on that account.
func createPreviewAgent(c cubclient.Client, name string) (cubclient.Object, error) {
	return c.Object("ServiceAccount", "serviceaccount", "create", name, "--display-name", "agent "+name+" on "+hostName(), "--org-role", "none")
}

func registerServiceKey(c cubclient.Client, name, keyPath string, sa map[string]any) error {
	userID := cubclient.String(sa, "UserID")
	if userID == "" {
		return fmt.Errorf("the hub did not identify the service account %s", name)
	}
	external := "confighub:serviceaccount:" + userID

	// The key, made here; only its public half leaves this machine.
	if exists(keyPath) {
		var k map[string]any
		if json.Unmarshal(readIfExists(keyPath), &k) != nil || k[externalIDMember] != external {
			return fmt.Errorf("%s is not the key of the service account %s; move it aside and try again", keyPath, name)
		}
	} else {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		x, d := base64.RawURLEncoding.EncodeToString(pub), base64.RawURLEncoding.EncodeToString(priv.Seed())
		if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(keyPath, []byte(fmt.Sprintf(`{"kty":"OKP","crv":"Ed25519","x":%q,"d":%q,%q:%q}`+"\n", x, d, externalIDMember, external)), 0o600); err != nil {
			return err
		}
	}
	public, err := publicHalf(privateToPublic(readIfExists(keyPath)))
	if err != nil {
		return err
	}
	registered, err := c.Run("serviceaccount", "key", "list", name, "-o", "json")
	if err != nil {
		return err
	}
	var x struct{ X string }
	_ = json.Unmarshal([]byte(public), &x)
	if !strings.Contains(string(registered), x.X) {
		tmp, err := os.CreateTemp("", "confighub-mini-key-*.pub.jwk")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		if _, err := tmp.WriteString(public + "\n"); err != nil {
			return err
		}
		tmp.Close()
		if _, err := c.Run("serviceaccount", "key", "add", name, "--public-key", tmp.Name()); err != nil {
			return fmt.Errorf("registering the key of %s: %w", name, err)
		}
	}

	return nil
}

// signInWithKey signs in with a service account's key, as a cub context
// named after it, and leaves the person's current context as it was.
func signInWithKey(cub, config, name, keyPath, server string) error {
	out, err := plainCub(cub, config, "context", "get", name, "-o", "json")
	created := err != nil
	if created {
		// Creating the named context leaves the owner's current one selected.
		if _, err := plainCub(cub, config, "context", "create", name, "--server", server); err != nil {
			return err
		}
	} else {
		// An interrupted setup can leave a named context with no login.
		// Reauthenticate only after confirming where that context points.
		var current struct {
			Coordinate cubclient.Coordinate `json:"coordinate"`
		}
		if json.Unmarshal(out, &current) != nil || strings.TrimRight(current.Coordinate.ServerURL, "/") != strings.TrimRight(server, "/") {
			return fmt.Errorf("context %s does not point at %s", name, server)
		}
	}
	if _, err := plainCub(cub, config, "--context", name, "auth", "login", "--private-key="+keyPath); err != nil {
		if created {
			_, cleanup := plainCub(cub, config, "context", "delete", name)
			err = errors.Join(err, cleanup)
		}
		return fmt.Errorf("signing in with the key of %s: %w", name, err)
	}
	return nil
}
