package promote

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// A need is a kind of service the app reads at start, named by the settings
// it reads for it: a postgres is DATABASE_URL. A provider is a Unit in the
// services Space holding those settings for one copy of an app, or for any.
// The match is ConfigHub's own: a NeedsProvides Link from the copy to the
// provider, with a binding stated per setting and the values claimed as the
// copy's own. The hub writes them, writes them again when the provider
// changes, and keeps them through a later version of the base. A copy behind
// approval is the exception: it takes them only by a change order the person
// approves (needgate.go). Nothing here is kept outside the hub.
const (
	servicesSpace = "services"
	placeholder   = "confighubplaceholder"
	providesLabel = "Provides"
	forLabel      = "For"
)

// kinds are the services an app can name, each by the settings a provider of
// it gives. One kind per need, plain values: a password is never one of them,
// and goes with cub mini secret.
var kinds = map[string][]string{
	"postgres": {"DATABASE_URL"},
	"redis":    {"REDIS_URL"},
	"s3":       {"S3_BUCKET", "S3_ENDPOINT"},
	"mail":     {"SMTP_URL"},
}

func kindNames() []string {
	var names []string
	for k := range kinds {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// kindOf names the kind a setting belongs to, or nothing.
func kindOf(key string) string {
	for kind, keys := range kinds {
		for _, k := range keys {
			if k == key {
				return kind
			}
		}
	}
	return ""
}

func kindsLine() string {
	var parts []string
	for _, k := range kindNames() {
		parts = append(parts, k+" ("+strings.Join(kinds[k], ", ")+")")
	}
	return strings.Join(parts, ", ")
}

// linkSlug names the Link that matches one need of a copy.
func linkSlug(kind string) string { return "needs-" + kind }

// service is a registered provider: a Unit in the services Space.
type service struct {
	Name, ID, Kind, For string
}

// chooseProvider picks the provider a copy takes for a kind: the one named,
// else the one registered for that copy, else the one registered for any
// copy. Several of the same standing is a choice to make by name, and is
// reported as such; none is an unmet need.
func chooseProvider(variant, named string, providers []service) (*service, []string, error) {
	if named != "" {
		for i := range providers {
			if providers[i].Name == named {
				if providers[i].For != "" && providers[i].For != variant {
					return nil, nil, fmt.Errorf("%s is registered for %s, not %s", named, providers[i].For, variant)
				}
				return &providers[i], nil, nil
			}
		}
		return nil, nil, fmt.Errorf("there is no provider %s in %s", named, servicesSpace)
	}
	for _, want := range []string{variant, ""} {
		var found []service
		for _, p := range providers {
			if p.For == want {
				found = append(found, p)
			}
		}
		switch len(found) {
		case 0:
			continue
		case 1:
			return &found[0], nil, nil
		}
		var names []string
		for _, p := range found {
			names = append(names, p.Name)
		}
		sort.Strings(names)
		return nil, names, nil
	}
	return nil, nil, nil
}

// settingsOnly refuses a provider's values that are not settings: a password
// or token, by its name or written into an address, which goes with cub mini
// secret; and a setting the kind does not name, since the copy takes exactly
// the kind's settings.
func settingsOnly(kind string, values map[string]string) error {
	keys := kinds[kind]
	for _, k := range sortedKeys(values) {
		if secretSetting(k, values[k]) || journal.Credential(k, values[k]) {
			return fmt.Errorf("%s holds a password or a token. A provider's values are settings, and go into the app's copies; keep the secret with cub mini secret set APP %s_PASSWORD --variant V --change-desc WHY, and give the address without it", k, strings.TrimSuffix(k, "_URL"))
		}
		if kindOf(k) != kind {
			return fmt.Errorf("a %s gives %s, not %s", kind, strings.Join(keys, " and "), k)
		}
	}
	for _, k := range keys {
		if _, ok := values[k]; !ok {
			return fmt.Errorf("a %s gives %s; say %s=VALUE", kind, strings.Join(keys, " and "), k)
		}
	}
	return nil
}

// envResource names the one resource of an env Unit as a Link's binding
// names it: the configHub.configName the file carries, or NoName.
func envResource(data string) string {
	for _, l := range strings.Split(data, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && strings.TrimSpace(k) == "configHub.configName" {
			return strings.TrimSpace(v)
		}
	}
	return "NoName"
}

// bindings states, for each setting of a kind, where the copy needs it and
// where the provider gives it.
func bindings(kind, appResource, providerResource string) []string {
	var out []string
	for _, k := range kinds[kind] {
		out = append(out, "--manual-binding", "NoSchema:"+appResource+":"+k+"=NoSchema:"+providerResource+":"+k)
	}
	return out
}

// Need is "cub mini need APP KIND": the app names a service it reads, and each
// copy takes the values of the provider registered for it.
//
//	cub mini need APP KIND [--variant V] [--provider NAME] [--change-desc WHY] [--dry-run]
func Need(cub string, args []string) error {
	journal.CountFlow("M27")
	flags := words.NewFlags("need")
	variant := flags.String("variant", "", "only this copy of the app; by default every copy")
	named := flags.String("provider", "", "the provider to take, when several are registered")
	reason := flags.String("change-desc", "", "why the app needs it; recorded with the change")
	dry := flags.Bool("dry-run", false, "say what would be done, and do nothing")
	var pos []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		pos, rest = append(pos, rest[0]), rest[1:]
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	if len(pos) != 2 {
		return fmt.Errorf("name the app and the kind of service: cub mini need APP KIND, where KIND is one of %s", strings.Join(kindNames(), ", "))
	}
	app, kind := pos[0], pos[1]
	keys, ok := kinds[kind]
	if !ok {
		return fmt.Errorf("%q is not a kind of service this knows: %s", kind, kindsLine())
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	exists, variants, err := componentSpaces(c, app)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("there is no app named %s here; cub mini adopt DIR makes one", app)
	}
	var copies []made
	for _, v := range variants {
		if *variant == "" || v.Variant == *variant {
			copies = append(copies, v)
		}
	}
	if len(copies) == 0 {
		return fmt.Errorf("%s has no copy %q; its copies are %s", app, *variant, strings.Join(slugs(variants), ", "))
	}
	if *reason == "" {
		*reason = fmt.Sprintf("%s needs a %s", app, kind)
	}
	providers, readable, err := registeredReadable(c, kind)
	if err != nil {
		return err
	}
	gated := map[string]string{}
	for _, cp := range copies {
		if wf, err := approvalWorkflow(c, cp.Slug); err == nil && wf != "" {
			gated[cp.Slug] = wf
		}
	}
	if *dry {
		fmt.Printf("Without --dry-run, this names %s in %s-base with no value yet, and in each copy:\n", strings.Join(keys, " and "), app)
		for _, cp := range copies {
			p, several, err := chooseProvider(cp.Variant, *named, providers)
			switch {
			case err != nil:
				return err
			case p != nil && gated[cp.Slug] != "":
				fmt.Printf("  %s would take them from %s/%s only once approved: a change order would wait for that\n", cp.Slug, servicesSpace, p.Name)
			case p != nil:
				fmt.Printf("  %s takes them from %s/%s, as its own\n", cp.Slug, servicesSpace, p.Name)
			case len(several) > 0:
				fmt.Printf("  %s could take them from %s; say which with --provider\n", cp.Slug, strings.Join(several, " or "))
			default:
				fmt.Printf("  %s has no provider of %s yet, and says what it needs\n", cp.Slug, kind)
			}
		}
		return nil
	}
	// The base says what the app reads, with no value: a copy made from it
	// later starts with the need, and a value the base already gives is left.
	if err := nameNeed(c, app+"-base", keys, *reason, true); err != nil {
		return err
	}
	var unmet []string
	for _, cp := range copies {
		p, several, err := chooseProvider(cp.Variant, *named, providers)
		if err != nil {
			return err
		}
		if wf := gated[cp.Slug]; wf != "" {
			// Behind approval: nothing is written into the copy; what it
			// would take is proposed, and waits for the person.
			switch {
			case p != nil:
				values, _, err := providerValues(c, *p)
				if err != nil {
					return err
				}
				if err := proposeNeed(c, app, cp.Slug, wf, kind, p, values, *reason); err != nil {
					return err
				}
			case len(several) > 0:
				fmt.Printf("%s could take %s from %s. Say which: cub mini need %s %s --variant %s --provider NAME\n", cp.Slug, kind, strings.Join(several, " or "), app, kind, cp.Variant)
				unmet = append(unmet, cp.Slug)
			case !readable:
				// A key that cannot read the providers, as an agent's, still
				// proposes: the person's approval reads the copy's provider.
				if err := proposeNeed(c, app, cp.Slug, wf, kind, nil, nil, *reason); err != nil {
					return err
				}
			default:
				fmt.Printf("%s: no provider of %s is registered for it. It takes one only once you approve it: registering one proposes it.\n", cp.Slug, kind)
				unmet = append(unmet, cp.Slug)
			}
			continue
		}
		if err := nameNeed(c, cp.Slug, keys, *reason, false); err != nil {
			return err
		}
		switch {
		case p != nil:
			if err := take(c, cp.Slug, kind, *p, *reason); err != nil {
				return err
			}
		case len(several) > 0:
			fmt.Printf("%s could take %s from %s. Say which: cub mini need %s %s --variant %s --provider NAME\n", cp.Slug, kind, strings.Join(several, " or "), app, kind, cp.Variant)
			unmet = append(unmet, cp.Slug)
		default:
			fmt.Printf("%s: no provider of %s is registered for it, so it says what it needs: %s\n", cp.Slug, kind, placeholderLine(keys))
			unmet = append(unmet, cp.Slug)
		}
	}
	if len(unmet) > 0 {
		fmt.Printf("Register one, and each copy that needs it takes it: cub mini provide NAME %s %s --for %s --change-desc WHY. cub mini needs %s lists what is still unmet.\n",
			kind, exampleValues(kind), copies[0].Variant, app)
	}
	return nil
}

func placeholderLine(keys []string) string {
	var parts []string
	for _, k := range keys {
		parts = append(parts, k+"="+placeholder)
	}
	return strings.Join(parts, " ")
}

func exampleValues(kind string) string {
	var parts []string
	for _, k := range kinds[kind] {
		parts = append(parts, k+"=...")
	}
	return strings.Join(parts, " ")
}

// nameNeed writes each setting into a Space's app Unit with no value, where
// the Unit does not have it. A value already there, the provider's or the
// app's own, is left. In the base the need is kept as the app's own, so that
// the pattern's next version does not take it away.
func nameNeed(c cubclient.Client, space string, keys []string, reason string, own bool) error {
	held, err := heldSettings(c, space)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if _, ok := held[k]; ok {
			continue
		}
		a := []string{"function", "set", "--space", space, "--toolchain", "AppConfig/Env", "--unit", "app", "--change-desc", reason}
		if own {
			a = append(a, "--protect")
		}
		a = append(a, "--", "set-string-path", "*", k, placeholder)
		if _, err := c.Run(a...); err != nil {
			return fmt.Errorf("could not name %s in %s: %v", k, space, hubError(err))
		}
	}
	return nil
}

// registered lists the providers of a kind.
func registered(c cubclient.Client, kind string) ([]service, error) {
	out, _, err := registeredReadable(c, kind)
	return out, err
}

// registeredReadable lists the providers of a kind, and says whether the
// services Space could be read at all: a key that cannot read it, as an
// agent's, sees none whether or not there are some.
func registeredReadable(c cubclient.Client, kind string) ([]service, bool, error) {
	if _, err := c.Run("space", "get", servicesSpace); err != nil {
		return nil, false, nil
	}
	listed, err := rows(c, "unit", "list", "--space", servicesSpace, "--where", "Labels."+providesLabel+" = '"+kind+"'")
	if err != nil {
		return nil, true, err
	}
	var out []service
	for _, r := range listed {
		u := object(r, "Unit")
		labels := strings2(object(u, "Labels"))
		out = append(out, service{Name: cubclient.String(u, "Slug"), ID: cubclient.String(u, "UnitID"), Kind: labels[providesLabel], For: labels[forLabel]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, true, nil
}

// take links one copy to a provider, so that the hub writes the provider's
// values into it as the copy's own, and prints what the copy now holds.
func take(c cubclient.Client, space, kind string, p service, reason string) error {
	appData, err := c.Run("unit", "data", "--space", space, "app")
	if err != nil {
		return hubError(err)
	}
	providerData, err := c.Run("unit", "data", "--space", servicesSpace, p.Name)
	if err != nil {
		return hubError(err)
	}
	slug := linkSlug(kind)
	links, err := rows(c, "link", "list", "--space", space, "--where", "Slug = '"+slug+"'")
	if err != nil {
		return err
	}
	for _, r := range links {
		l := object(r, "Link")
		if cubclient.String(l, "ToUnitID") == p.ID {
			fmt.Printf("%s already takes %s from %s/%s: %s\n", space, kind, servicesSpace, p.Name, valuesLine(string(appData), kinds[kind]))
			return nil
		}
		// Another provider: the old match goes, and the new one writes over
		// the values it left.
		if _, err := c.Run("link", "delete", "--space", space, slug); err != nil {
			return fmt.Errorf("could not replace the provider of %s for %s: %v", kind, space, hubError(err))
		}
	}
	a := []string{"link", "create", "--space", space, slug, "app", p.Name, servicesSpace,
		"--update-type", "NeedsProvides", "--auto-update", "--protect", "--display-name", "provided by " + p.Name}
	a = append(a, bindings(kind, envResource(string(appData)), envResource(string(providerData)))...)
	if _, err := c.Run(a...); err != nil {
		return fmt.Errorf("could not link %s to %s/%s: %v", space, servicesSpace, p.Name, hubError(err))
	}
	// The hub resolves the Link in the background; the values are shown once
	// they are there, so that the person sees what the copy holds now.
	data := string(appData)
	for try := 0; try < 40; try++ {
		if b, err := c.Run("unit", "data", "--space", space, "app"); err == nil {
			data = string(b)
		}
		if !strings.Contains(data, placeholder) || !stillNeeded(data, kinds[kind]) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	fmt.Printf("%s takes %s from %s/%s, as its own: %s\n", space, kind, servicesSpace, p.Name, valuesLine(data, kinds[kind]))
	if stillNeeded(data, kinds[kind]) {
		fmt.Printf("  The hub has not written it yet; cub unit data --space %s app shows it once it has.\n", space)
	}
	return nil
}

// stillNeeded says a setting of the kind has no value yet.
func stillNeeded(data string, keys []string) bool {
	values := envValues(data)
	for _, k := range keys {
		if values[k] == placeholder || values[k] == "" {
			return true
		}
	}
	return false
}

func valuesLine(data string, keys []string) string {
	values := envValues(data)
	var parts []string
	for _, k := range keys {
		parts = append(parts, k+"="+values[k])
	}
	return strings.Join(parts, " ")
}

// Provide is "cub mini provide NAME KIND KEY=VALUE...": a service registered
// in the hub, with the values an app reads for it, and every copy that needs
// the kind and has no provider yet takes it.
//
//	cub mini provide NAME KIND KEY=VALUE... [--for V] --change-desc WHY [--dry-run]
func Provide(cub string, args []string) error {
	journal.CountFlow("M27")
	flags := words.NewFlags("provide")
	forCopy := flags.String("for", "", "the copy it is for, such as staging or live; by default any")
	reason := flags.String("change-desc", "", "what it is; recorded with the change (required)")
	dry := flags.Bool("dry-run", false, "say what would be done, and do nothing")
	var pos []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		pos, rest = append(pos, rest[0]), rest[1:]
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	if len(pos) < 3 {
		return fmt.Errorf("name the provider, its kind and its values: cub mini provide NAME KIND KEY=VALUE..., for example cub mini provide pg-staging postgres DATABASE_URL=postgres://app@db.staging.internal:5432/app --for staging --change-desc WHY")
	}
	name, kind := pos[0], pos[1]
	if !appName.MatchString(name) {
		return fmt.Errorf("%q cannot name a provider: use lowercase letters, digits and dashes, starting with a letter", name)
	}
	if _, ok := kinds[kind]; !ok {
		return fmt.Errorf("%q is not a kind of service this knows: %s", kind, kindsLine())
	}
	values := map[string]string{}
	for _, kv := range pos[2:] {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !secretName.MatchString(k) || v == "" {
			return fmt.Errorf("%q is not a setting: KEY=VALUE, as in DATABASE_URL=postgres://app@db:5432/app", kv)
		}
		values[k] = v
	}
	if err := settingsOnly(kind, values); err != nil {
		return err
	}
	if strings.TrimSpace(*reason) == "" && !*dry {
		return fmt.Errorf("say what it is, so that whoever reads it later knows: --change-desc \"...\"")
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	had := false
	if _, err := c.Run("space", "get", servicesSpace); err == nil {
		if _, err := c.Run("unit", "get", "--space", servicesSpace, name); err == nil {
			had = true
		}
	}
	waiting, err := unmetCopies(c, kind, *forCopy)
	if err != nil {
		return err
	}
	var gatedTakers []copyNeed
	if had {
		if gatedTakers, err = gatedCopiesOf(c, kind, name); err != nil {
			return err
		}
	}
	if *dry {
		what := "a new one"
		if had {
			what = "replacing its values"
		}
		fmt.Printf("Without --dry-run, this registers %s as a %s in %s/%s, %s", name, kind, servicesSpace, name, what)
		if *forCopy != "" {
			fmt.Printf(", for %s copies", *forCopy)
		}
		fmt.Println(".")
		for _, w := range waiting {
			if w.workflow != "" {
				fmt.Printf("  %s needs a %s and has no provider: it would take this one only once approved, by a change order that waits for that\n", w.slug, kind)
				continue
			}
			fmt.Printf("  %s needs a %s and has no provider: it would take this one\n", w.slug, kind)
		}
		for _, w := range gatedTakers {
			fmt.Printf("  %s takes it only once approved: a change order would wait for that\n", w.slug)
		}
		return nil
	}
	if !had {
		if _, err := c.Run("space", "create", servicesSpace, "--allow-exists"); err != nil {
			return refusedProvider(name, err)
		}
	}
	// Before the provider changes: a Link to it that updates a copy behind
	// approval by itself, made before the copy went behind it, would write
	// the change into the copy as soon as the provider holds it.
	for _, w := range gatedTakers {
		keepFromUpdating(c, w.slug, kind)
	}
	tmp, err := os.CreateTemp(config, "provider-*.env")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(envText(values)); err != nil {
		return err
	}
	tmp.Close()
	labels := []string{"--label", providesLabel + "=" + kind}
	if *forCopy != "" {
		labels = append(labels, "--label", forLabel+"="+*forCopy)
	}
	if had {
		_, err = c.Run(append([]string{"unit", "update", "--space", servicesSpace, name, tmp.Name(), "--change-desc", *reason}, labels...)...)
	} else {
		_, err = c.Run(append([]string{"unit", "create", "--space", servicesSpace, name, tmp.Name(), "--toolchain", "AppConfig/Env", "--change-desc", *reason}, labels...)...)
	}
	if err != nil {
		return refusedProvider(name, err)
	}
	forLine := "any copy"
	if *forCopy != "" {
		forLine = *forCopy + " copies"
	}
	if had && len(gatedTakers) > 0 {
		fmt.Printf("%s/%s, a %s for %s, now gives %s. Every copy that takes it takes the change, except a copy behind approval, which takes it only once approved.\n", servicesSpace, name, kind, forLine, pairs(values))
	} else if had {
		fmt.Printf("%s/%s, a %s for %s, now gives %s. Every copy that takes it takes the change.\n", servicesSpace, name, kind, forLine, pairs(values))
	} else {
		fmt.Printf("%s/%s, a %s for %s, gives %s.\n", servicesSpace, name, kind, forLine, pairs(values))
	}
	p := service{Name: name, Kind: kind, For: *forCopy}
	if u, err := c.Object("Unit", "unit", "get", "--space", servicesSpace, name); err == nil {
		p.ID = cubclient.String(u, "UnitID")
	}
	providers, err := registered(c, kind)
	if err != nil {
		return err
	}
	asked := map[string]bool{}
	for _, w := range gatedTakers {
		asked[w.slug] = true
	}
	for _, w := range waiting {
		if asked[w.slug] {
			continue
		}
		if w.workflow == "" {
			if err := take(c, w.slug, kind, p, *reason); err != nil {
				return err
			}
			continue
		}
		// A copy behind approval is proposed only the provider it would
		// take, so that one for any copy does not ask in place of its own.
		if chosen, _, _ := chooseProvider(w.variant, "", providers); chosen == nil || chosen.Name != name {
			continue
		}
		gatedTakers = append(gatedTakers, w)
	}
	for _, w := range gatedTakers {
		if err := proposeNeed(c, strings.TrimSuffix(w.slug, "-"+w.variant), w.slug, w.workflow, kind, &p, values, *reason); err != nil {
			return err
		}
	}
	return nil
}

// refusedProvider says why the hub would not register a provider: most often
// a key that may not write the services Space, as an agent's may not. What a
// provider gives reaches every copy that takes it, so it is the person's.
func refusedProvider(name string, err error) error {
	err = hubError(err)
	if strings.Contains(err.Error(), "403") {
		return fmt.Errorf("the hub refused to register %s: %v. This key may not write %s; a provider is registered by the person, and a copy behind approval takes its settings only once the person approves them", name, err, servicesSpace)
	}
	return err
}

// copyNeed is a copy of an app that needs a kind, and the workflow its
// approval goes by, when it is behind one.
type copyNeed struct{ slug, variant, workflow string }

// gatedCopiesOf lists the copies behind approval that take a kind from a
// provider, by its Link or by a need order still waiting: a change to the
// provider is proposed to each of them.
func gatedCopiesOf(c cubclient.Client, kind, provider string) ([]copyNeed, error) {
	u, err := c.Object("Unit", "unit", "get", "--space", servicesSpace, provider)
	if err != nil {
		return nil, nil
	}
	id := cubclient.String(u, "UnitID")
	open, err := needOrders(c)
	if err != nil {
		return nil, err
	}
	spaces, err := rows(c, "space", "list")
	if err != nil {
		return nil, err
	}
	var out []copyNeed
	for _, r := range spaces {
		sp := object(r, "Space")
		variant := cubclient.String(object(sp, "Labels"), "Variant")
		if cubclient.String(sp, "ComponentID") == "" || variant == "" || variant == "base" {
			continue
		}
		slug := cubclient.String(sp, "Slug")
		takes := false
		for _, o := range open {
			if o.copy == slug && o.kind == kind && o.provider == provider {
				takes = true
			}
		}
		if !takes {
			links, err := rows(c, "link", "list", "--space", slug, "--where", "Slug = '"+linkSlug(kind)+"'")
			if err != nil {
				continue
			}
			for _, l := range links {
				if cubclient.String(object(l, "Link"), "ToUnitID") == id {
					takes = true
				}
			}
		}
		if !takes {
			continue
		}
		if wf, err := approvalWorkflow(c, slug); err == nil && wf != "" {
			out = append(out, copyNeed{slug, variant, wf})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].slug < out[j].slug })
	return out, nil
}

// unmetCopies lists the copies that name a kind with no value and have no
// provider of it: those a new provider for their copy, or for any, would serve.
// A copy behind approval names it in its base, since nothing is written into
// the copy until the person approves.
func unmetCopies(c cubclient.Client, kind, forCopy string) ([]copyNeed, error) {
	spaces, err := rows(c, "space", "list")
	if err != nil {
		return nil, err
	}
	var out []copyNeed
	for _, r := range spaces {
		sp := object(r, "Space")
		variant := cubclient.String(object(sp, "Labels"), "Variant")
		if cubclient.String(sp, "ComponentID") == "" || variant == "" || variant == "base" || (forCopy != "" && variant != forCopy) {
			continue
		}
		slug := cubclient.String(sp, "Slug")
		held, err := heldSettings(c, slug)
		if err != nil {
			continue
		}
		wf, _ := approvalWorkflow(c, slug)
		if !stillNeeded(envText(held), kinds[kind]) {
			continue
		}
		if !named(held, kinds[kind]) {
			base, err := heldSettings(c, strings.TrimSuffix(slug, "-"+variant)+"-base")
			if wf == "" || err != nil || !named(base, kinds[kind]) {
				continue
			}
		}
		links, err := rows(c, "link", "list", "--space", slug, "--where", "Slug = '"+linkSlug(kind)+"'")
		if err != nil || len(links) > 0 {
			continue
		}
		out = append(out, copyNeed{slug, variant, wf})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].slug < out[j].slug })
	return out, nil
}

// named says a copy names every setting of a kind, with or without a value.
func named(held map[string]string, keys []string) bool {
	for _, k := range keys {
		if _, ok := held[k]; !ok {
			return false
		}
	}
	return true
}

// Needs is "cub mini needs [APP]": what each copy needs, from which provider,
// and what is still unmet.
func Needs(cub string, args []string) error {
	journal.CountFlow("M27")
	flags := words.NewFlags("needs")
	var pos []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		pos, rest = append(pos, rest[0]), rest[1:]
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	if len(pos) > 1 {
		return fmt.Errorf("name one app, or none for every app: cub mini needs [APP]")
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	spaces, err := rows(c, "space", "list")
	if err != nil {
		return err
	}
	byApp := map[string][]map[string]any{}
	for _, r := range spaces {
		sp := object(r, "Space")
		slug, variant := cubclient.String(sp, "Slug"), cubclient.String(object(sp, "Labels"), "Variant")
		if cubclient.String(sp, "ComponentID") == "" || variant == "" || variant == "base" {
			continue
		}
		app := strings.TrimSuffix(slug, "-"+variant)
		if len(pos) == 1 && app != pos[0] {
			continue
		}
		byApp[app] = append(byApp[app], sp)
	}
	if len(pos) == 1 && len(byApp) == 0 {
		return fmt.Errorf("there is no app named %s here, or it has no copies", pos[0])
	}
	var apps []string
	for a := range byApp {
		apps = append(apps, a)
		// The hub lists Spaces in no settled order; the copies read the same each time.
		sort.Slice(byApp[a], func(i, j int) bool {
			return cubclient.String(byApp[a][i], "Slug") < cubclient.String(byApp[a][j], "Slug")
		})
	}
	sort.Strings(apps)
	unmet := map[string][]string{}
	listed := 0
	open, _ := needOrders(c)
	for _, app := range apps {
		var lines []string
		base, _ := heldSettings(c, app+"-base")
		for _, sp := range byApp[app] {
			slug := cubclient.String(sp, "Slug")
			held, err := heldSettings(c, slug)
			if err != nil {
				continue
			}
			wf, _ := approvalWorkflow(c, slug)
			stale := map[string]bool{}
			from := map[string]string{}
			if links, err := rows(c, "link", "list", "--space", slug); err == nil {
				for _, r := range links {
					l := object(r, "Link")
					if kind, ok := strings.CutPrefix(cubclient.String(l, "Slug"), "needs-"); ok {
						from[kind] = cubclient.String(object(r, "ToSpace"), "Slug") + "/" + cubclient.String(object(r, "ToUnit"), "Slug")
						stale[kind], _ = l["Stale"].(bool)
					}
				}
			}
			for _, kind := range kindNames() {
				if !named(held, kinds[kind]) && (wf == "" || !named(base, kinds[kind])) {
					continue
				}
				now := valuesLine(envText(held), kinds[kind])
				if !named(held, kinds[kind]) {
					now = "unmet"
				} else if stillNeeded(envText(held), kinds[kind]) {
					now = "unmet: " + placeholderLine(kinds[kind])
				} else if from[kind] != "" {
					now += ", from " + from[kind]
				}
				var waits *needOrder
				for i := range open {
					if open[i].copy == slug && open[i].kind == kind {
						waits = &open[i]
					}
				}
				switch {
				case wf != "" && waits != nil:
					what := "the values of the provider registered for it"
					if waits.values != nil {
						what = strings.Join(pairsList(waits.values, kinds[kind]), " ") + " from " + servicesSpace + "/" + waits.provider
					}
					lines = append(lines, fmt.Sprintf("  %-24s %-9s %s; waits for approval: %s, for %s", slug, kind, now, waits.ref(), what))
				case wf != "" && from[kind] != "" && stale[kind]:
					lines = append(lines, fmt.Sprintf("  %-24s %-9s %s; %s has changed since, and %s takes that only once approved: cub mini need %s %s --variant %s proposes it", slug, kind, now, from[kind], slug, app, kind, strings.TrimPrefix(slug, app+"-")))
				case wf != "" && !named(held, kinds[kind]):
					lines = append(lines, fmt.Sprintf("  %-24s %-9s %s", slug, kind, now))
					unmet[kind] = append(unmet[kind], slug)
				case from[kind] != "":
					lines = append(lines, fmt.Sprintf("  %-24s %-9s %s, from %s", slug, kind, valuesLine(envText(held), kinds[kind]), from[kind]))
				case stillNeeded(envText(held), kinds[kind]):
					lines = append(lines, fmt.Sprintf("  %-24s %-9s unmet: %s", slug, kind, placeholderLine(kinds[kind])))
					unmet[kind] = append(unmet[kind], slug)
				default:
					lines = append(lines, fmt.Sprintf("  %-24s %-9s %s, its own", slug, kind, valuesLine(envText(held), kinds[kind])))
				}
			}
		}
		if len(lines) == 0 {
			continue
		}
		listed++
		fmt.Printf("%s\n%s\n", app, strings.Join(lines, "\n"))
	}
	if listed == 0 {
		fmt.Println("No app here names a service it needs. cub mini need APP KIND names one.")
		return nil
	}
	for _, kind := range kindNames() {
		if copies := unmet[kind]; len(copies) > 0 {
			fmt.Printf("Unmet: %s for %s. Register one: cub mini provide NAME %s %s [--for V] --change-desc WHY\n", kind, strings.Join(copies, ", "), kind, exampleValues(kind))
		}
	}
	return nil
}
