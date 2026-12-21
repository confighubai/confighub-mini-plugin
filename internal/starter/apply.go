package starter

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// Annotations kept on the app's Component, so that the hub says which
// starter connected the app and where its approved copy goes.
const (
	StarterAnnotation  = "confighub-mini.starter"
	DeliveryAnnotation = "confighub-mini.starter-delivery"
	// LeftAnnotation is each default the starter left alone when it
	// connected the app, with who had set it: the hub keeps the back-off
	// with the app, so a report can say it later from the hub alone.
	LeftAnnotation = "confighub-mini.starter-left"
	// OrderAnnotation is, for an app two starters connected, each at its
	// version, beneath first: "web@1 then vercel@1".
	OrderAnnotation = "confighub-mini.starter-order"
)

// ConnectedOrder is the order an app's Component names: each starter and
// its version, beneath first; nil for an app one starter connected.
func ConnectedOrder(c cubclient.Client, app string) map[string]int {
	out, err := c.Run("component", "get", app, "-o", "json")
	if err != nil {
		return nil
	}
	var row map[string]any
	if json.Unmarshal(out, &row) != nil {
		return nil
	}
	if inner, found := row["Component"].(map[string]any); found {
		row = inner
	}
	a, _ := row["Annotations"].(map[string]any)
	v, _ := a[OrderAnnotation].(string)
	if v == "" {
		return nil
	}
	got := map[string]int{}
	for _, part := range strings.Split(v, " then ") {
		if n, ver, ok := ParseNamed(strings.TrimSpace(part)); ok {
			got[n] = ver
		}
	}
	return got
}

// Connected is the starter an app's Component names, and the version it
// was connected with or last took; ok is false for an app no starter
// connected, or one the hub does not hold.
func Connected(c cubclient.Client, app string) (name string, version int, ok bool) {
	out, err := c.Run("component", "get", app, "-o", "json")
	if err != nil {
		return "", 0, false
	}
	var row map[string]any
	if json.Unmarshal(out, &row) != nil {
		return "", 0, false
	}
	if inner, found := row["Component"].(map[string]any); found {
		row = inner
	}
	annotations, _ := row["Annotations"].(map[string]any)
	return ParseNamed(fmt.Sprint(annotations[StarterAnnotation]))
}

// ParseNamed reads the starter annotation's value, NAME@VERSION.
func ParseNamed(value string) (name string, version int, ok bool) {
	name, v, found := strings.Cut(value, "@")
	n, err := strconv.Atoi(v)
	if !found || err != nil || !nameForm.MatchString(name) {
		return "", 0, false
	}
	return name, n, true
}

// LeftEntry is one default a starter left alone, as the hub keeps it.
type LeftEntry struct {
	Key   string `json:"key"`
	Copy  string `json:"copy,omitempty"`
	Value string `json:"value"`
	By    string `json:"by"`
}

// LeftValue is the annotation's value for what a starter left alone: one
// entry for each key and copy, sorted.
func LeftValue(left []Left) string {
	seen := map[string]bool{}
	out := []LeftEntry{}
	for _, l := range left {
		id := l.Key + "\x00" + l.Copy
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, LeftEntry{Key: l.Key, Copy: l.Copy, Value: l.Value, By: l.By})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key+"\x00"+out[i].Copy < out[j].Key+"\x00"+out[j].Copy })
	b, _ := json.Marshal(out)
	// cub reads an annotation as KEY=VALUE and refuses a second "=", so an
	// "=" in a value is written as JSON's \u003d.
	return strings.ReplaceAll(string(b), "=", `\u003d`)
}

// csvField quotes a flag value cub reads as one comma-separated field.
func csvField(s string) string {
	if !strings.ContainsAny(s, ",\"") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// ParseLeft reads what LeftValue wrote; anything else is nothing.
func ParseLeft(value string) []LeftEntry {
	var out []LeftEntry
	if json.Unmarshal([]byte(value), &out) != nil {
		return nil
	}
	return out
}

// PatternSpace and PatternUnit are where a settings starter's defaults are
// kept in the hub: one Unit, each default written by its own change with
// its reason, which the app is made from as from the team's pattern. The
// names are adopt's own: the web starter's are pattern-web/web-service.
func PatternSpace(m *Manifest) string { return "pattern-" + m.Starter }

func PatternUnit(m *Manifest) string { return m.Starter + "-service" }

// Upstream is the Unit an app made with this starter follows.
func Upstream(m *Manifest) string { return PatternSpace(m) + "/" + PatternUnit(m) }

// HubDefaults is what the hub holds for the starter now, if it holds it.
func HubDefaults(c cubclient.Client, m *Manifest) (map[string]string, bool) {
	out, err := c.Run("unit", "data", "--space", PatternSpace(m), PatternUnit(m))
	if err != nil {
		return nil, false
	}
	return envValues(string(out)), true
}

// HubChanged is each default whose key someone in the hub has set to
// another value: the starter leaves it as the hub has it.
func HubChanged(m *Manifest, hub map[string]string) Already {
	out := Already{}
	for _, d := range m.Defaults {
		if v, ok := hub[d.Key]; ok && v != d.Value {
			out.Add(d.Key, Left{Value: v, By: "someone in the hub, in " + Upstream(m)})
		}
	}
	return out
}

// EnsureDefaults makes the starter's Unit of defaults where the hub has
// none, and adds a default the Unit lacks. It never changes a value the Unit
// holds: that is the team's from the first write on. It returns what the
// Unit holds once done.
func EnsureDefaults(c cubclient.Client, m *Manifest) (map[string]string, error) {
	return EnsureDefaultsOn(c, m, "")
}

// unitID is a Unit's ID and the ID of the Unit it follows.
func unitID(c cubclient.Client, space, unit string) (id, upstream string, ok bool) {
	out, err := c.Run("unit", "get", "--space", space, unit, "-o", "json")
	if err != nil {
		return "", "", false
	}
	var row map[string]any
	if json.Unmarshal(out, &row) != nil {
		return "", "", false
	}
	if u, found := row["Unit"].(map[string]any); found {
		row = u
	}
	return fmt.Sprint(row["UnitID"]), fmt.Sprint(row["UpstreamUnitID"]), true
}

// EnsureDefaultsOn is EnsureDefaults for a starter that is after another:
// its Unit of defaults is made following under, the other starter's Unit,
// so the order is kept in the hub as an upstream. A Unit made earlier that
// does not follow it is refused, rather than the order quietly not held.
func EnsureDefaultsOn(c cubclient.Client, m *Manifest, under string) (map[string]string, error) {
	if under != "" {
		us, uu, _ := strings.Cut(under, "/")
		underID, _, ok := unitID(c, us, uu)
		if !ok {
			return nil, fmt.Errorf("%s is after the starter kept in %s, which the hub does not hold yet", m.Starter, under)
		}
		if _, follows, held := unitID(c, PatternSpace(m), PatternUnit(m)); held && follows != underID && !plantedIs("after-not-kept") {
			return nil, &Refused{Problems: []Problem{{AfterUnknown, fmt.Sprintf("%s holds %s's defaults and does not follow %s, so the order %s declares is not kept; make %s follow it (cub unit update --patch --space %s %s --upstream-unit %s), or take after out of %s", Upstream(m), m.Starter, under, m.Starter, Upstream(m), PatternSpace(m), PatternUnit(m), under, m.Starter)}}}
		}
	}
	hub, ok := HubDefaults(c, m)
	if !ok {
		if _, err := c.Run("space", "get", PatternSpace(m)); err != nil {
			if _, err := c.Run("space", "create", PatternSpace(m), "--label", "confighub-mini-starter="+m.Starter); err != nil {
				return nil, fmt.Errorf("could not make %s for the starter's defaults: %w", PatternSpace(m), err)
			}
		}
		tmp, err := os.CreateTemp("", "starter-defaults-*.env")
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp.Name())
		tmp.WriteString("configHub.configName=app\n")
		tmp.Close()
		create := []string{"unit", "create", "--space", PatternSpace(m), PatternUnit(m), tmp.Name(), "--toolchain", "AppConfig/Env",
			"--change-desc", fmt.Sprintf("Starter %s, version %d: %s", m.Starter, m.Version, m.About)}
		if under != "" {
			// Made from the Unit it follows, as an app is made from a
			// pattern: it holds those defaults beneath its own.
			create = []string{"unit", "create", "--space", PatternSpace(m), PatternUnit(m), "--upstream-unit", under, "--toolchain", "AppConfig/Env",
				"--change-desc", fmt.Sprintf("Starter %s, version %d, after %s: %s", m.Starter, m.Version, strings.Join(m.After, ", "), m.About)}
		}
		if _, err := c.Run(create...); err != nil {
			return nil, fmt.Errorf("could not make %s: %w", Upstream(m), err)
		}
		hub = map[string]string{}
		if under != "" {
			hub, _ = HubDefaults(c, m)
		}
	}
	for _, d := range m.Defaults {
		if _, held := hub[d.Key]; held && !plantedIs("no-back-off") {
			continue
		}
		if _, err := c.Run("function", "set", "--space", PatternSpace(m), "--unit", PatternUnit(m), "--toolchain", "AppConfig/Env",
			"--change-desc", reasonFor(m, d), "--", "set-string-path", "*", d.Key, d.Value); err != nil {
			return nil, fmt.Errorf("could not set %s in %s: %w", d.Key, Upstream(m), err)
		}
		hub[d.Key] = d.Value
	}
	return hub, nil
}

func reasonFor(m *Manifest, d Default) string {
	return fmt.Sprintf("Starter %s, version %d: %s", m.Starter, m.Version, d.Reason)
}

// SetAnnotations writes each default the plan sets as an annotation on
// every resource of the app's base and staging copies, after checking
// again in the hub that no resource there carries the key already. Live
// takes them from the base only through the owner's approval.
func SetAnnotations(c cubclient.Client, p *Plan, app string) (set []Default, left []Left, err error) {
	for _, d := range p.Set {
		wrote := false
		for _, copy := range []string{"base", "staging"} {
			space := app + "-" + copy
			out, err := c.Run("unit", "data", "--space", space, "app")
			if err != nil {
				return set, left, fmt.Errorf("could not read %s/app: %w", space, err)
			}
			if v, ok := annotationIn(string(out), d.Key); ok && !plantedIs("no-back-off") {
				left = append(left, Left{Key: d.Key, Value: v, By: "a resource in " + space})
				continue
			}
			if _, err := c.Run("function", "set", "--space", space, "--unit", "app", "--toolchain", "Kubernetes/YAML",
				"--change-desc", reasonFor(p.Starter, d), "--", "set-annotation", d.Key, d.Value); err != nil {
				return set, left, fmt.Errorf("could not set %s on %s: %w", d.Key, space, err)
			}
			wrote = true
		}
		if wrote {
			set = append(set, d)
		}
	}
	return set, left, nil
}

// annotationIn says whether any resource in a unit's YAML has the key.
func annotationIn(data, key string) (string, bool) {
	docs := strings.Split(data, "\n---")
	for _, doc := range docs {
		var m map[string]any
		if err := yaml.Unmarshal([]byte(doc), &m); err != nil || m == nil {
			continue
		}
		if v, ok := annotationsOf(m)[key]; ok {
			return v, true
		}
	}
	return "", false
}

// Wire connects what the starter wires, with ordinary cub commands, after
// adopt has made the app's copies and put live behind approval. Nothing
// is delivered: the owner approves the order first.
func Wire(c cubclient.Client, p *Plan, app, description string, left []Left) ([]string, error) {
	m := p.Starter
	var done []string
	if m.Wires.Reader == "live" {
		if _, err := c.Run("mini", "pull-key", app+"-delivery", app, "--variant", "live"); err != nil {
			return done, fmt.Errorf("could not make the reader key %s-delivery: %w", app, err)
		}
		done = append(done, fmt.Sprintf("the reader key %s-delivery, kept in %s", app, keyPath(c, app)))
	}
	args := []string{"component", "update", "--patch", app, "--annotation", fmt.Sprintf("%s=%s@%d", StarterAnnotation, m.Starter, m.Version)}
	args = append(args, SourceArgs(m)...)
	if o := p.OrderText(); o != "" {
		args = append(args, "--annotation", OrderAnnotation+"="+o)
	}
	delivery := ""
	switch d := m.Wires.Delivery; {
	case d.Controller != "":
		delivery = "controller " + d.Controller
	case d.Addon != "":
		delivery = "add-on " + d.Addon + " to " + d.Target
	}
	if len(left) > 0 {
		args = append(args, "--annotation", csvField(LeftAnnotation+"="+LeftValue(left)))
	}
	for _, a := range KeyAnnotations(m) {
		args = append(args, "--annotation", csvField(a))
	}
	if len(p.Considered) > 0 && !plantedIs("no-report-kept") {
		args = append(args, "--annotation", csvField(ConsideredAnnotation+"="+ConsideredValue(Consider(p.Considered, m))))
	}
	if _, err := c.Run(args...); err != nil {
		return done, fmt.Errorf("could not record the starter on %s: %w", app, err)
	}
	if delivery == "" {
		done = append(done, fmt.Sprintf("%s's Component names the starter", app))
		// With no delivery to connect, the approval is adopt's own order.
		return done, nil
	}
	done = append(done, fmt.Sprintf("%s's Component names the starter and its delivery (%s)", app, delivery))
	if _, err := c.Run("changeorder", "create", "connect", "--space", app+"-live", "--in-scope-space", app+"-live",
		"--change-workflow", "workflows/"+app+"-live-approval", "--description", description); err != nil {
		return done, fmt.Errorf("could not open the order %s-live/connect: %w", app, err)
	}
	done = append(done, fmt.Sprintf("the order %s-live/connect, which waits for your approval: cub mini waiting shows it", app))
	return done, nil
}

func keyPath(c cubclient.Client, app string) string {
	return strings.TrimRight(c.Config, "/") + "/keys/" + app + "-delivery.jwk"
}

// ConnectNote is the order's description, as the prototype gives it.
const ConnectNote = "Connect the existing app without changing its running configuration"

// envValues reads KEY=VALUE lines, leaving out comments and the hub's own line.
func envValues(text string) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "export "))
		k, v, ok := strings.Cut(l, "=")
		if !ok || k == "" || strings.HasPrefix(k, "#") || strings.HasPrefix(k, "configHub.") {
			continue
		}
		out[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return out
}

// SourceArgs are the flags that record, on an app's Component, which
// revision of the hub's starter connected it; none for a starter read from
// a file.
func SourceArgs(m *Manifest) []string {
	if m.Hub == nil {
		return nil
	}
	return []string{"--annotation", fmt.Sprintf("%s=%s/%s@%d", SourceAnnotation, m.Hub.SpaceName(), m.Hub.Unit, m.Hub.Revision)}
}

// Taken is what a newer accepted version wrote into the Unit an app is
// made from, and what it left alone.
type Taken struct {
	Wrote []Default
	Left  []Left
	// From is the version the Unit held before.
	From int
}

// heldVersion is the starter's version the Unit of defaults was last
// brought to: the highest one its changes name. adopt's own pattern, made
// before starters, is the web starter's version 1.
func heldVersion(c cubclient.Client, m *Manifest, space, unit string) int {
	return heldVersionAt(c, m.Starter, space, unit, 0)
}

// heldVersionAt is heldVersion counting only the Unit's revisions up to
// upTo, or all of them for 0.
func heldVersionAt(c cubclient.Client, name, space, unit string, upTo int) int {
	out, err := c.Run("revision", "list", unit, "--space", space, "-o", "json")
	if err != nil {
		return 0
	}
	var rows []map[string]any
	json.Unmarshal(out, &rows)
	held := 0
	prefix := "Starter " + name + ", version "
	for _, r := range rows {
		rev, _ := r["Revision"].(map[string]any)
		if upTo > 0 && cubclient.Number(rev, "RevisionNum") > upTo {
			continue
		}
		d, _ := rev["Description"].(string)
		if rest, ok := strings.CutPrefix(d, prefix); ok {
			n := strings.TrimRightFunc(rest, func(r rune) bool { return r < '0' || r > '9' })
			if i := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
				n = rest[:i]
			}
			if v, err := strconv.Atoi(n); err == nil && v > held {
				held = v
			}
		} else if strings.HasPrefix(d, webPattern) && name == "web" && held < 1 {
			held = 1
		}
	}
	return held
}

// webPattern is how adopt describes making its starter pattern, which is
// the web starter's version 1.
const webPattern = "What every small web service starts from"

// CatchUp brings the Unit an app is made from to an accepted version of a
// starter the hub keeps, once: it is the write a starter makes when a new
// version is accepted. For each default of the new version, a key the Unit
// lacks is added, and a key that still holds the value the earlier version
// gave it is the starter's own and takes the new value, with the new
// version's reason. A value anyone else set in the Unit is left alone and
// said. A key the new version no longer has is left as it is. Run again,
// it writes nothing.
func CatchUp(c cubclient.Client, m *Manifest, upstream string, dry bool) (Taken, error) {
	space, unit, _ := strings.Cut(upstream, "/")
	t := Taken{}
	if m.Hub == nil {
		return t, nil
	}
	t.From = heldVersion(c, m, space, unit)
	if t.From >= m.Version {
		return t, nil
	}
	var earlier *Manifest
	for _, e := range m.Hub.Earlier {
		if e.Version == t.From {
			earlier = e
		}
	}
	out, err := c.Run("unit", "data", "--space", space, unit)
	if err != nil {
		return t, fmt.Errorf("could not read %s: %w", upstream, err)
	}
	now := envValues(string(out))
	was := map[string]string{}
	if earlier != nil {
		for _, d := range earlier.Defaults {
			was[d.Key] = d.Value
		}
	}
	for _, d := range m.Defaults {
		v, held := now[d.Key]
		old, had := was[d.Key]
		switch {
		case held && v == d.Value:
			continue
		case held && !(had && v == old) && !plantedIs("no-back-off"):
			t.Left = append(t.Left, Left{Key: d.Key, Value: v, By: "someone in the hub, in " + upstream})
			continue
		}
		if !dry {
			if _, err := c.Run("function", "set", "--space", space, "--unit", unit, "--toolchain", "AppConfig/Env",
				"--change-desc", reasonFor(m, d), "--", "set-string-path", "*", d.Key, d.Value); err != nil {
				return t, fmt.Errorf("could not set %s in %s: %w", d.Key, upstream, err)
			}
		}
		t.Wrote = append(t.Wrote, d)
	}
	return t, nil
}

// RecordTaken brings an app's record of its starter up to date after the
// app took its Unit of defaults, upstream, by cub mini upgrade, so that the
// query of which app is on which version says what the app's base now
// holds: the starter at the version its Unit holds, the hub's revision of
// that version for a starter the hub keeps (hub is the hub's accepted
// starters), and, for two starters, the order, with the one beneath at the
// version the top Unit took. A record only moves forward. An app no
// starter connected, or one made from another Unit, is left as it is. It
// says what it recorded, or nothing.
func RecordTaken(c cubclient.Client, app, upstream string, hub []*Manifest) (string, error) {
	out, err := c.Run("component", "get", app, "-o", "json")
	if err != nil {
		return "", nil
	}
	var row map[string]any
	if json.Unmarshal(out, &row) != nil {
		return "", nil
	}
	if inner, found := row["Component"].(map[string]any); found {
		row = inner
	}
	a, _ := row["Annotations"].(map[string]any)
	text := func(k string) string { s, _ := a[k].(string); return s }
	name, was, ok := ParseNamed(text(StarterAnnotation))
	if !ok || "pattern-"+name+"/"+name+"-service" != upstream || plantedIs("upgrade-not-recorded") {
		return "", nil
	}
	space, unit, _ := strings.Cut(upstream, "/")
	now := max(was, heldVersionAt(c, name, space, unit, 0))
	args := []string{"component", "update", "--patch", app}
	if now != was {
		args = append(args, "--annotation", fmt.Sprintf("%s=%s@%d", StarterAnnotation, name, now))
		if text(SourceAnnotation) != "" {
			if space, rev := hubRevision(hub, name, now); rev > 0 {
				args = append(args, "--annotation", fmt.Sprintf("%s=%s/%s@%d", SourceAnnotation, space, name, rev))
			}
		}
	}
	order := text(OrderAnnotation)
	if beneath, _, found := strings.Cut(order, " then "); found {
		if under, uv, ok := ParseNamed(beneath); ok {
			// The Unit beneath, at the revision the top Unit took from it.
			took := 0
			if u, err := c.Object("Unit", "unit", "get", "--space", space, unit); err == nil {
				took = cubclient.Number(u, "UpstreamRevisionNum")
			}
			if took > 0 {
				uv = max(uv, heldVersionAt(c, under, "pattern-"+under, under+"-service", took))
			}
			if o := fmt.Sprintf("%s@%d then %s@%d", under, uv, name, now); o != order {
				args = append(args, "--annotation", OrderAnnotation+"="+o)
			}
		}
	}
	if len(args) == 4 {
		return "", nil
	}
	if _, err := c.Run(args...); err != nil {
		return "", fmt.Errorf("could not record on %s the version of %s it now holds: %w", app, name, err)
	}
	return fmt.Sprintf("%s now holds %s, version %d, and its Component says so.", app, name, now), nil
}

// hubRevision is the revision of the hub's starter that is the version.
func hubRevision(hub []*Manifest, name string, version int) (string, int) {
	for _, m := range hub {
		if m.Starter != name || m.Hub == nil {
			continue
		}
		for _, v := range append(append([]*Manifest{}, m.Hub.Earlier...), m) {
			if v.Version == version && v.Hub != nil {
				return v.Hub.SpaceName(), v.Hub.Revision
			}
		}
	}
	return "", 0
}
