package promote

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// A copy behind approval, such as live, changes only when the person
// approves, and a provider's settings are a change to it like any other. So
// its Link to the provider never updates it by itself: it is made with
// --no-auto-update, and ConfigHub marks it Stale when the provider moves on.
// What the copy would take is asked for with a change order of its own, a
// need order, in the app's base and headed for the copy under its workflow,
// so that cub mini waiting lists it beside the uploads that wait. Approving
// it resolves the Link once, which writes the provider's values into the copy
// as its own, and records the approval on the revision that holds them.
//
// The hub's own state of such an order says nothing here: it is measured by
// the base's revisions the copy has taken, and a need order carries none. So
// its labels say what it is for, and whether it was taken.
const (
	needLabel     = "Need"
	needCopyLabel = "Copy"
	needFromLabel = "Provider"
	takenLabel    = "Taken"
)

// needOrder is a change order that asks for a provider's settings to reach a
// copy behind approval.
type needOrder struct {
	base, name, kind, copy, provider, description string
	// values are what it proposes, KEY=VALUE, when the one who asked could
	// read the provider; an agent on a key of its own cannot, and its order
	// leaves the provider to the copy's own, read when it is shown.
	values map[string]string
}

func (o needOrder) ref() string { return o.base + "/" + o.name }

// needOrders lists the need orders still waiting: not refused, not taken.
func needOrders(c cubclient.Client) ([]needOrder, error) {
	listed, err := rows(c, "changeorder", "list")
	if err != nil {
		return nil, err
	}
	var out []needOrder
	for _, r := range listed {
		co := object(r, "ChangeOrder")
		if co == nil {
			co = r
		}
		if o, ok := asNeedOrder(co); ok {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

// asNeedOrder reads a change order as a need order that still waits.
func asNeedOrder(co map[string]any) (needOrder, bool) {
	labels := strings2(object(co, "Labels"))
	if labels[needLabel] == "" || labels[takenLabel] != "" || cubclient.String(co, "AbortedReason") != "" || cubclient.String(co, "State") == "Aborted" {
		return needOrder{}, false
	}
	o := needOrder{base: cubclient.String(co, "SpaceSlug"), name: cubclient.String(co, "Slug"), kind: labels[needLabel], copy: labels[needCopyLabel], provider: labels[needFromLabel]}
	o.description, _ = splitProposes(cubclient.String(co, "Description"))
	o.values = providedValues(o.description)
	return o, true
}

// needDescription says who provides what: "provided by NAME: KEY=VALUE".
func needDescription(app, kind, provider string, values map[string]string) string {
	if provider == "" {
		return fmt.Sprintf("%s needs a %s: the provider registered for it gives its settings once approved", app, kind)
	}
	return fmt.Sprintf("provided by %s: %s", provider, strings.Join(pairsList(values, kinds[kind]), ", "))
}

// providedValues reads the values back from a need order's description.
func providedValues(description string) map[string]string {
	_, rest, ok := strings.Cut(description, "provided by ")
	if !ok {
		return nil
	}
	_, list, ok := strings.Cut(rest, ": ")
	if !ok {
		return nil
	}
	out := map[string]string{}
	for _, kv := range strings.Split(list, ", ") {
		if k, v, ok := strings.Cut(strings.TrimSpace(kv), "="); ok && kindOf(k) != "" {
			out[k] = v
		}
	}
	return out
}

func pairsList(values map[string]string, keys []string) []string {
	var out []string
	for _, k := range keys {
		out = append(out, k+"="+values[k])
	}
	return out
}

// needLines are what a need order proposes, one line a setting, as cub mini
// waiting shows a change: from what the copy holds now to the provider's.
func needLines(held, values map[string]string, keys []string) []string {
	var out []string
	for _, k := range keys {
		was, ok := held[k]
		switch {
		case ok && was == values[k]:
			continue
		case ok:
			out = append(out, fmt.Sprintf("app: %s=%s → %s=%s", k, was, k, values[k]))
		default:
			out = append(out, fmt.Sprintf("app: %s=%s added", k, values[k]))
		}
	}
	return out
}

// needOrderName names a need order as an upload's is named, by the kind, the
// time and a few random letters.
func needOrderName(kind string, now time.Time) string {
	return strings.Replace(orderName(now), "upload-", "need-"+kind+"-", 1)
}

// proposeNeed asks, with a need order, for a provider's values to reach a
// copy behind approval, and says how to give it. The Link the copy will
// take them by is made at the approval, by whoever approves; one already
// there is kept from updating the copy by itself. An order already waiting
// for the same values is said again rather than made twice; one waiting for
// other values is closed, since only the newest can be what the person
// approves.
func proposeNeed(c cubclient.Client, app, space, workflow, kind string, p *service, values map[string]string, reason string) error {
	keepFromUpdating(c, space, kind)
	open, err := needOrders(c)
	if err != nil {
		return err
	}
	provider := ""
	if p != nil {
		provider = p.Name
	}
	held, err := heldSettings(c, space)
	if err != nil {
		return err
	}
	met := named(held, kinds[kind]) && !stillNeeded(envText(held), kinds[kind])
	switch {
	case values != nil && met && sameValues(held, values, kinds[kind]) && linkedTo(c, space, kind, p):
		fmt.Printf("%s already takes %s from %s/%s: %s\n", space, kind, servicesSpace, provider, valuesLine(envText(held), kinds[kind]))
		return nil
	case values == nil && met && hasLink(c, space, kind):
		// Which provider it takes, and when that changes, is the person's.
		fmt.Printf("%s already takes %s: %s\n", space, kind, valuesLine(envText(held), kinds[kind]))
		return nil
	}
	base := app + "-base"
	for _, o := range open {
		if o.copy != space || o.kind != kind {
			continue
		}
		// An order that names no values, as an agent's, leaves the values to
		// the one waiting; and the same values are not asked for twice.
		if values == nil || (o.provider == provider && sameValues(o.values, values, kinds[kind])) {
			fmt.Printf("%s takes %s only once approved, and that already waits, as %s.\n  To see it and approve it: "+personCub()+" mini approve %s\n", space, kind, o.ref(), o.ref())
			return nil
		}
		if _, err := c.Run("changeorder", "update", o.name, "--space", o.base, "--aborted-reason", "Superseded by a newer proposal of what the copy takes from its provider"); err != nil {
			return fmt.Errorf("could not close %s, which a newer proposal replaces: %v", o.ref(), hubError(err))
		}
	}
	description := needDescription(app, kind, provider, values)
	if values != nil {
		if lines := needLines(held, values, kinds[kind]); len(lines) > 0 {
			description += proposesMarker + strings.Join(lines, "\n")
		}
	}
	args := []string{"changeorder", "create", "--space", base, "", "--in-scope-space", space, "--change-workflow", "workflows/" + workflow,
		"--description", description, "--label", needLabel + "=" + kind, "--label", needCopyLabel + "=" + space}
	if provider != "" {
		args = append(args, "--label", needFromLabel+"="+provider)
	}
	var name string
	for try := 0; try < 3; try++ {
		name = needOrderName(kind, time.Now())
		args[4] = name
		if _, err = c.Run(args...); err == nil || !nameTaken(err) {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("asking for %s's %s to reach %s failed: %w", provider, kind, space, hubError(err))
	}
	if values != nil {
		fmt.Printf("%s takes %s from %s/%s only once approved: %s. It waits for that, as %s/%s.\n", space, kind, servicesSpace, provider, strings.Join(pairsList(values, kinds[kind]), " "), base, name)
	} else {
		fmt.Printf("%s takes %s, from the provider registered for it, only once approved. It waits for that, as %s/%s.\n", space, kind, base, name)
	}
	fmt.Printf("  To see it and approve it: "+personCub()+" mini approve %s/%s\n", base, name)
	return nil
}

func sameValues(a, b map[string]string, keys []string) bool {
	for _, k := range keys {
		if a[k] != b[k] {
			return false
		}
	}
	return true
}

// hasLink says the copy has a Link for a kind, to any provider.
func hasLink(c cubclient.Client, space, kind string) bool {
	links, err := rows(c, "link", "list", "--space", space, "--where", "Slug = '"+linkSlug(kind)+"'")
	return err == nil && len(links) > 0
}

// linkedTo says the copy's Link for a kind points at the provider.
func linkedTo(c cubclient.Client, space, kind string, p *service) bool {
	if p == nil {
		return false
	}
	links, err := rows(c, "link", "list", "--space", space, "--where", "Slug = '"+linkSlug(kind)+"'")
	if err != nil {
		return false
	}
	for _, r := range links {
		if cubclient.String(object(r, "Link"), "ToUnitID") == p.ID {
			return true
		}
	}
	return false
}

// keepFromUpdating turns off a copy's Link for a kind updating it by itself,
// where one does: a Link made before its copy went behind approval. It writes
// nothing into the copy. A key that may not change the copy's Links, as an
// agent's may not, leaves it to the person's approval, which does the same.
// It says whether it turned one off.
func keepFromUpdating(c cubclient.Client, space, kind string) bool {
	links, err := rows(c, "link", "list", "--space", space, "--where", "Slug = '"+linkSlug(kind)+"'")
	if err != nil {
		return false
	}
	off := false
	for _, r := range links {
		if auto, _ := object(r, "Link")["AutoUpdate"].(bool); auto {
			if _, err := c.Run("link", "update", "--space", space, linkSlug(kind), "--patch", "--no-auto-update"); err == nil {
				off = true
			}
		}
	}
	return off
}

// needProvider is the provider a need order's settings come from: the one it
// names, or, for an order that names none, the one registered for its copy.
func needProvider(c cubclient.Client, o needOrder) (*service, error) {
	providers, err := registered(c, o.kind)
	if err != nil {
		return nil, err
	}
	variant := strings.TrimPrefix(o.copy, strings.TrimSuffix(o.base, "-base")+"-")
	p, several, err := chooseProvider(variant, o.provider, providers)
	switch {
	case err != nil:
		return nil, err
	case p != nil:
		return p, nil
	case len(several) > 0:
		return nil, fmt.Errorf("%s could take %s from %s; say which: cub mini need %s %s --variant %s --provider NAME", o.copy, o.kind, strings.Join(several, " or "), strings.TrimSuffix(o.base, "-base"), o.kind, variant)
	}
	return nil, fmt.Errorf("no provider of %s is registered for %s; register one: cub mini provide NAME %s %s --for %s --change-desc WHY", o.kind, o.copy, o.kind, exampleValues(o.kind), variant)
}

// providerValues reads what a provider gives.
func providerValues(c cubclient.Client, p service) (map[string]string, string, error) {
	data, err := c.Run("unit", "data", "--space", servicesSpace, p.Name)
	if err != nil {
		return nil, "", hubError(err)
	}
	return envValues(string(data)), string(data), nil
}

// mayApprove says whether the one cub is signed in as is someone the copy's
// workflow takes an approval from. The hub decides that for a promotion; a
// need order is taken by resolving a Link, which the hub does for anyone who
// may write the copy, so it is asked here first.
func mayApprove(c cubclient.Client, workflow string) (bool, error) {
	wf, err := c.Object("ChangeWorkflow", "changeworkflow", "get", "--space", "workflows", workflow)
	if err != nil {
		return false, hubError(err)
	}
	from := map[string]bool{}
	prereqs, _ := wf["AttestationPrerequisites"].([]any)
	for _, e := range prereqs {
		p, _ := e.(map[string]any)
		if cubclient.String(p, "Name") != "approval" {
			continue
		}
		ids, _ := p["FromUserIDs"].([]any)
		for _, id := range ids {
			if s, ok := id.(string); ok {
				from[s] = true
			}
		}
	}
	me, err := c.Run("context", "get", "-o", "json")
	if err != nil {
		return false, hubError(err)
	}
	var ctx struct {
		Coordinate struct {
			User string `json:"user"`
		} `json:"coordinate"`
	}
	_ = json.Unmarshal(me, &ctx)
	users, err := rows(c, "user", "list")
	if err != nil {
		// A key that may not list the hub's people is not one of them.
		return false, nil
	}
	for _, r := range users {
		u := object(r, "User")
		if u == nil {
			u = r
		}
		for _, k := range []string{"Username", "Email", "Slug", "UserID"} {
			if n := cubclient.String(u, k); n != "" && n == ctx.Coordinate.User {
				return from[cubclient.String(u, "UserID")], nil
			}
		}
	}
	return false, nil
}

// approveNeed takes a need order the person read: the copy's Link to the
// provider is made, or kept from updating the copy by itself, and resolved
// once, so that the copy holds the provider's values as its own; the approval
// is recorded on the revision that holds them, with what was read; and the
// order is marked taken. The provider's values must still be what the order
// proposes, or nothing is written.
func approveNeed(c cubclient.Client, w waitingOrder, note string, ask func() (bool, error)) error {
	workflow, err := approvalWorkflow(c, w.need.copy)
	if err != nil || workflow == "" {
		return fmt.Errorf("%s is not behind approval, so it takes its providers as they change; nothing was approved", w.need.copy)
	}
	ok, err := mayApprove(c, workflow)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("not approved: only someone workflows/%s names may approve a change to %s, and %s is not one of them. Nothing was approved or written", workflow, w.need.copy, c.Context)
	}
	p, err := needProvider(c, w.need)
	if err != nil {
		return fmt.Errorf("nothing was approved: %w", err)
	}
	values, providerData, err := providerValues(c, *p)
	if err != nil {
		return err
	}
	want := w.need.values
	if want == nil {
		want = w.proposedValues()
	}
	if !sameValues(values, want, kinds[w.need.kind]) {
		return fmt.Errorf("nothing was approved: %s/%s now gives %s, not the %s this order proposes. To propose what it gives now: cub mini need %s %s --variant %s",
			servicesSpace, p.Name, strings.Join(pairsList(values, kinds[w.need.kind]), " "), strings.Join(pairsList(want, kinds[w.need.kind]), " "),
			strings.TrimSuffix(w.base, "-base"), w.need.kind, strings.TrimPrefix(w.need.copy, strings.TrimSuffix(w.base, "-base")+"-"))
	}
	if ok, err := ask(); err != nil || !ok {
		if err == nil {
			fmt.Println("Nothing was approved.")
		}
		return err
	}
	space, kind := w.need.copy, w.need.kind
	why := "Approved with cub mini approve: " + w.need.description
	// The Link binds a setting the copy has: one only its base names yet is
	// named in it first, with no value, as part of what was approved.
	if err := nameNeed(c, space, kinds[kind], why, false); err != nil {
		return err
	}
	appData, err := c.Run("unit", "data", "--space", space, "app")
	if err != nil {
		return hubError(err)
	}
	if err := needLink(c, space, kind, *p, string(appData), providerData); err != nil {
		return err
	}
	if _, err := c.Run("unit", "update", "--space", space, "app", "--patch", "--resolve", "Link:"+linkSlug(kind), "--change-desc", why); err != nil {
		return fmt.Errorf("approved, but %s could not take it: %v", space, hubError(err))
	}
	held, err := heldSettings(c, space)
	if err != nil {
		return err
	}
	if !sameValues(held, values, kinds[kind]) {
		return fmt.Errorf("approved, but %s holds %s after taking it, not %s", space, valuesLine(envText(held), kinds[kind]), strings.Join(pairsList(values, kinds[kind]), " "))
	}
	approve := []string{"variant", "approve", space, "--all", "--note", note}
	for _, cl := range readClaims(w) {
		approve = append(approve, "--claim", cl)
	}
	recorded := true
	if _, err := c.Run(approve...); err != nil {
		recorded = false
	}
	if _, err := c.Run("changeorder", "update", w.name, "--space", w.base, "--patch", "--label", takenLabel+"=true"); err != nil {
		return fmt.Errorf("%s took it, but %s could not be marked taken: %v", space, w.base+"/"+w.name, hubError(err))
	}
	fmt.Printf("Approved %s/%s.\n%s takes %s from %s/%s, as its own: %s\n", w.base, w.name, space, kind, servicesSpace, p.Name, valuesLine(envText(held), kinds[kind]))
	if !recorded {
		fmt.Printf("  The approval could not be recorded on %s's revision; the order and its reason are in %s.\n", space, w.base)
	}
	if sp, err := c.Object("Space", "space", "get", space); err == nil {
		if t := cubclient.String(sp, "ReleaseTargetID"); strings.Trim(t, "0-") != "" {
			fmt.Println(deliverSpace(c, space, "its cluster"))
		}
	}
	return nil
}

// needLink makes the copy's Link to the provider, one that does not update
// the copy by itself, in place of a Link to another provider; a Link already
// to it is kept from updating the copy by itself.
func needLink(c cubclient.Client, space, kind string, p service, appData, providerData string) error {
	slug := linkSlug(kind)
	links, err := rows(c, "link", "list", "--space", space, "--where", "Slug = '"+slug+"'")
	if err != nil {
		return err
	}
	for _, r := range links {
		l := object(r, "Link")
		if cubclient.String(l, "ToUnitID") == p.ID {
			if auto, _ := l["AutoUpdate"].(bool); auto {
				if _, err := c.Run("link", "update", "--space", space, slug, "--patch", "--no-auto-update"); err != nil {
					return hubError(err)
				}
			}
			return nil
		}
		if _, err := c.Run("link", "delete", "--space", space, slug); err != nil {
			return fmt.Errorf("could not replace the provider of %s for %s: %v", kind, space, hubError(err))
		}
	}
	a := []string{"link", "create", "--space", space, slug, "app", p.Name, servicesSpace,
		"--update-type", "NeedsProvides", "--no-auto-update", "--protect", "--display-name", "provided by " + p.Name}
	a = append(a, bindings(kind, envResource(appData), envResource(providerData))...)
	if _, err := c.Run(a...); err != nil {
		return fmt.Errorf("could not link %s to %s/%s: %v", space, servicesSpace, p.Name, hubError(err))
	}
	return nil
}

// proposedValues reads what the order's lines propose, KEY=VALUE.
func (w waitingOrder) proposedValues() map[string]string {
	out := map[string]string{}
	for _, l := range w.proposes {
		if k, v := lineKeyValue(l); kindOf(k) != "" {
			out[k] = v
		}
	}
	return out
}

// needShown fills in what a need order proposes for its copy, as cub mini
// waiting shows it: the lines it carries, or, for an order that names no
// values, from what the provider registered for the copy gives now.
func needShown(c cubclient.Client, w *waitingOrder) {
	held, err := heldSettings(c, w.need.copy)
	if err != nil {
		held = map[string]string{}
	}
	values := w.need.values
	if values == nil {
		if p, err := needProvider(c, w.need); err == nil {
			w.need.provider = p.Name
			values, _, _ = providerValues(c, *p)
		}
	}
	if values != nil {
		w.proposes = needLines(held, values, kinds[w.need.kind])
		if len(w.proposes) == 0 {
			w.proposes = []string{"nothing: " + w.need.copy + " holds these values already"}
		}
	}
	w.changes = make([][]string, len(w.scope))
	for j := range w.scope {
		w.changes[j] = w.proposes
	}
}
