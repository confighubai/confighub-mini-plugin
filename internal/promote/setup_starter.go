package promote

import (
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// SetupStarter is the starter that connected an app, read from the hub: the
// Component that names it, the Unit or annotations it wrote, and the
// description of each change. For each of its keys in each copy it says
// who set the value there: the starter, at which version, or, where the
// starter backed off, the person in the app's own file, someone in the
// hub, or another starter.
type SetupStarter struct {
	Name     string `json:"name"`
	Version  int    `json:"version"`
	KeptIn   string `json:"kept_in"`
	Delivery string `json:"delivery,omitempty"`
	// Order is, for an app two starters connected, each at its version,
	// beneath first.
	Order string `json:"order,omitempty"`
	// Annotations is true for an app held as manifests: each default is an
	// annotation on every resource, not a setting.
	Annotations bool           `json:"annotations"`
	Values      []StarterValue `json:"values"`
	// Absent is each of the starter's keys a copy does not hold.
	Absent map[string][]string `json:"absent,omitempty"`
	// Considered is every starter adopt considered when it connected the
	// app, and Owns and Keys the reference of the keys this starter owns, as
	// the Component keeps them.
	Considered []starter.Considered `json:"considered,omitempty"`
	Owns       []string             `json:"owns,omitempty"`
	Keys       []starter.KeyRef     `json:"keys,omitempty"`
	// Fleet is every app this starter connected, the version each holds,
	// and the keys each sets itself, read from the hub's Components and
	// Units.
	Fleet *starter.Fleet `json:"fleet,omitempty"`
}

// StarterValue is one key's value in one or more copies, and who set it.
// SetBy is "starter" (this starter, at Version), and, for a value it backed
// off from, "person-file", "hub" or "other-starter".
type StarterValue struct {
	Key     string   `json:"key"`
	Value   string   `json:"value"`
	Copies  []string `json:"copies"`
	SetBy   string   `json:"set_by"`
	Starter string   `json:"starter,omitempty"`
	Version int      `json:"version,omitempty"`
	Where   string   `json:"where,omitempty"`
	Why     string   `json:"why"`
}

// starterChange is how a starter describes each change it writes.
var starterChange = regexp.MustCompile(`^Starter ([a-z][a-z0-9-]*), version ([0-9]+): (.*)$`)

// webPatternChange is how adopt describes making its starter pattern, which
// is the web starter's version 1 (starters/web.yaml, held to it by a test).
const webPatternChange = "What every small web service starts from"

// webPatternReasons is the reason starters/web.yaml gives each of its
// defaults. Adopt makes pattern-web in one change, so the hub keeps one
// description for all of them; the report gives each its own reason.
var webPatternReasons = map[string]string{
	"PORT":      "Every small web service listens on one port, the same in every copy.",
	"LOG_LEVEL": "Logs say what happened without the detail of debug; a copy turns debug on for a reason.",
	"REPLICAS":  "Two instances, so that one can restart without the service going down.",
	"RELEASE":   "Nothing is released until a copy names a release.",
	"PUBLIC":    "A service is private until someone decides it is public.",
}

func changeDescription(d string) string {
	d, _, _ = strings.Cut(d, "| Functions:")
	return strings.TrimSpace(d)
}

// readStarterSetup reads the starter an app's Component names, or nil when
// none does.
func readStarterSetup(c cubclient.Client, app string, comp map[string]any, copies []SetupCopy) *SetupStarter {
	annotations, _ := comp["Annotations"].(map[string]any)
	name, version, ok := starter.ParseNamed(text(annotations[starter.StarterAnnotation]))
	if !ok {
		return nil
	}
	s := &SetupStarter{Name: name, Version: version, Delivery: text(annotations[starter.DeliveryAnnotation]), Order: text(annotations[starter.OrderAnnotation]), Values: []StarterValue{}}
	left := starter.ParseLeft(text(annotations[starter.LeftAnnotation]))
	pattern := "pattern-" + name + "/" + name + "-service"
	held, err := c.Run("unit", "data", "--space", "pattern-"+name, name+"-service")
	s.Annotations = err != nil
	s.Owns, s.Keys = starter.ParseKeys(annotations, name, s.Annotations)
	s.Considered = starter.ParseConsidered(text(annotations[starter.ConsideredAnnotation]))
	keys := map[string]bool{}
	if s.Annotations {
		s.KeptIn = "annotations on each resource of " + app + "-base and " + app + "-staging"
	} else {
		s.KeptIn = pattern
		for k := range envValues(string(held)) {
			keys[k] = true
		}
	}
	for _, l := range left {
		keys[l.Key] = true
	}
	type found struct {
		key, value, copy string
		protected        bool
		origin, space    string
	}
	var fields []found
	for _, cp := range copies {
		blame, err := rows(c, "unit", "blame", "app", "--space", cp.Space)
		if err != nil {
			continue
		}
		for _, f := range blame {
			path := cubclient.String(f, "Path")
			key := ""
			if s.Annotations {
				k, ok := strings.CutPrefix(path, "metadata.annotations.")
				if !ok {
					continue
				}
				// A path's segments are joined by dots, so a dot in a key
				// is written ~1, and a tilde ~0.
				key = strings.ReplaceAll(strings.ReplaceAll(k, "~1", "."), "~0", "~")
			} else if cubclient.String(f, "ResourceType") == "NoSchema" {
				key = path
			}
			if key == "" {
				continue
			}
			chain := list(f, "Chain")
			if len(chain) == 0 {
				continue
			}
			origin := chain[len(chain)-1]
			desc := changeDescription(str(origin, "Description"))
			if desc == webPatternChange && str(origin, "SpaceSlug") == "pattern-web" {
				desc = "Starter web, version 1: what every small web service starts from, as adopt makes it"
				if why, ok := webPatternReasons[key]; ok {
					desc = "Starter web, version 1: " + why
				}
			}
			if s.Annotations && starterChange.MatchString(desc) {
				keys[key] = true
			}
			protected := isBlameMapProtected(f)
			fields = append(fields, found{key: key, value: cubclient.String(f, "Value"), copy: cp.Space, protected: protected, origin: desc, space: str(origin, "SpaceSlug") + "/" + str(origin, "UnitSlug")})
		}
	}
	// A value a copy keeps as its own; in the base, it is the value for the
	// whole app, which the other copies take from it.
	own := map[string]bool{}
	for _, f := range fields {
		if f.protected {
			own[f.copy+"\x00"+f.key] = true
		}
	}
	groups := map[string]*StarterValue{}
	has := map[string]bool{}
	for _, f := range fields {
		space, key := f.copy, f.key
		if !keys[key] {
			continue
		}
		has[space+"\x00"+key] = true
		v := StarterValue{Key: key, Value: f.value}
		var mine *starter.LeftEntry
		for i, l := range left {
			if l.Key == key && l.Value == f.value && (l.Copy == "" || app+"-"+l.Copy == space) {
				mine = &left[i]
			}
		}
		m := starterChange.FindStringSubmatch(f.origin)
		file, byPerson := "", false
		if mine != nil {
			file, byPerson = strings.CutPrefix(mine.By, "you, in ")
		}
		switch {
		// A person's value equal to the default came from the starter's
		// Unit, so the hub credits the starter with it; it is the person's
		// because it is kept as the copy's own.
		case byPerson && (f.protected || m == nil || mine.Copy == "" && own[app+"-base\x00"+key]):
			v.SetBy, v.Where, v.Why = "person-file", file, "set in the app's own file"
		case m != nil:
			n, _ := strconv.Atoi(m[2])
			v.SetBy, v.Starter, v.Version, v.Why = "starter", m[1], n, m[3]
			if m[1] != name && !strings.Contains(" "+text(annotations[starter.OrderAnnotation])+" ", " "+m[1]+"@") {
				v.SetBy = "other-starter"
			}
		default:
			v.SetBy, v.Where, v.Why = "hub", f.space, f.origin
		}
		id := strings.Join([]string{v.Key, v.Value, v.SetBy, v.Starter, strconv.Itoa(v.Version), v.Where, v.Why}, "\x00")
		if groups[id] == nil {
			groups[id] = &v
		}
		if !contains(groups[id].Copies, space) {
			groups[id].Copies = append(groups[id].Copies, space)
		}
	}
	for _, v := range groups {
		sort.Strings(v.Copies)
		s.Values = append(s.Values, *v)
	}
	sort.Slice(s.Values, func(i, j int) bool {
		a, b := s.Values[i], s.Values[j]
		if a.Key != b.Key {
			return a.Key < b.Key
		}
		return strings.Join(a.Copies, ",") < strings.Join(b.Copies, ",")
	})
	for key := range keys {
		for _, cp := range copies {
			if !has[cp.Space+"\x00"+key] {
				if s.Absent == nil {
					s.Absent = map[string][]string{}
				}
				s.Absent[key] = append(s.Absent[key], cp.Space)
			}
		}
	}
	if !s.Annotations {
		var approved []*starter.Manifest
		if state, err := starter.ReadHub(c); err == nil && state.HasSpace {
			approved, _, _ = state.Accepted()
		}
		f := starter.ReadFleet(c, name, approved)
		s.Fleet = &f
	}
	return s
}

// printStarterSetup is the starter part of the setup report: for each value
// which starter set it and at which version, and for each value it left
// alone, that it backed off and why.
func printStarterSetup(w io.Writer, app string, s *SetupStarter) {
	if s == nil {
		return
	}
	fmt.Fprintf(w, "  Starter: %s, version %d, connected %s; its defaults are %s.", s.Name, s.Version, app, keptIn(s))
	if s.Order != "" {
		fmt.Fprintf(w, " The order: %s, each value credited to the starter that set it.", s.Order)
	}
	if s.Delivery != "" {
		fmt.Fprintf(w, " It names the delivery: %s.", s.Delivery)
	}
	fmt.Fprintln(w)
	for _, v := range s.Values {
		where := " in " + listed(v.Copies)
		switch v.SetBy {
		case "starter":
			fmt.Fprintf(w, "    %s=%s%s: set by the starter %s, version %d: %s\n", v.Key, v.Value, where, v.Starter, v.Version, v.Why)
		case "person-file":
			fmt.Fprintf(w, "    %s=%s%s: the starter backed off: set by a person in the app's own file, %s.\n", v.Key, v.Value, where, v.Where)
		case "other-starter":
			fmt.Fprintf(w, "    %s=%s%s: the starter backed off: owned by another starter, %s, version %d: %s\n", v.Key, v.Value, where, v.Starter, v.Version, v.Why)
		default:
			fmt.Fprintf(w, "    %s=%s%s: the starter backed off: set by someone in the hub, in %s: %q.\n", v.Key, v.Value, where, v.Where, v.Why)
		}
	}
	printFleet(w, app, s)
	var absent []string
	for k := range s.Absent {
		absent = append(absent, k)
	}
	sort.Strings(absent)
	for _, k := range absent {
		fmt.Fprintf(w, "    %s is not in %s.\n", k, listed(s.Absent[k]))
	}
	if len(s.Considered) > 0 {
		fmt.Fprintf(w, "    When it connected %s:\n", app)
		var b strings.Builder
		starter.WriteConsidered(&b, s.Considered)
		for _, l := range strings.Split(strings.TrimRight(b.String(), "\n"), "\n") {
			fmt.Fprintf(w, "    %s\n", l)
		}
	}
	if len(s.Keys) > 0 {
		var b strings.Builder
		starter.WriteReference(&b, s.Name, s.Owns, s.Keys)
		for _, l := range strings.Split(strings.TrimRight(b.String(), "\n"), "\n") {
			fmt.Fprintf(w, "    %s\n", l)
		}
	}
	fmt.Fprintln(w, "    Why: a starter writes once, when the app is connected or takes its next version, and never over a value a person or another starter set; what it set is then the team's to change.")
	if s.Annotations {
		fmt.Fprintf(w, "    Change it: cub function set --space %s-base --unit app --toolchain Kubernetes/YAML --change-desc WHY -- set-annotation KEY VALUE (live takes it when you approve)\n", app)
	} else {
		fmt.Fprintf(w, "    Change it: cub function set --space pattern-%s --unit %s-service --toolchain AppConfig/Env --change-desc WHY -- set-string-path '*' KEY VALUE, then cub mini upgrade pattern-%s/%s-service --change-desc WHY. That changes the base of each app made from the starter.\n", s.Name, s.Name, s.Name, s.Name)
		fmt.Fprintf(w, "    Staging then takes the change at once: cub mini promote %s-staging --change-desc WHY\n", app)
		fmt.Fprintf(w, "    Production takes it only once you approve a change order: "+personCub()+" changeorder create --space %[1]s-base NAME --in-scope-space %[1]s-live --change-workflow workflows/%[1]s-live-approval --description WHY, then "+personCub()+" mini approve %[1]s-base/NAME\n", app)
		fmt.Fprintf(w, "    To change staging alone: cub mini set %s KEY=VALUE --variant staging --change-desc WHY\n", app)
	}
}

func keptIn(s *SetupStarter) string {
	if s.Annotations {
		return s.KeptIn + ", which live takes when you approve"
	}
	return "kept in " + s.KeptIn + ", which the app is made from"
}

// printFleet says which apps use the starter, at which version, which keys
// each sets itself, and which are behind the newest approved version.
func printFleet(w io.Writer, app string, s *SetupStarter) {
	f := s.Fleet
	if f == nil || len(f.Apps) == 0 {
		return
	}
	var apps []string
	for _, a := range f.Apps {
		apps = append(apps, fmt.Sprintf("%s at version %d", a.App, a.Version))
	}
	fmt.Fprintf(w, "    Apps using %s: %s.\n", s.Name, strings.Join(apps, ", "))
	for _, a := range f.Apps {
		if len(a.Overrides) > 0 {
			fmt.Fprintf(w, "    %s sets %s itself.\n", a.App, strings.Join(a.Overrides, ", "))
		}
	}
	if f.Latest > 0 {
		if behind := f.Behind(); len(behind) > 0 {
			fmt.Fprintf(w, "    The newest version the hub approved is %d (%s/%s revision %d). Behind it: %s. cub mini adopt on the app writes it once into pattern-%s/%s-service; cub mini upgrade pattern-%s/%s-service --change-desc WHY takes it into each app, keeping the keys it sets itself.\n", f.Latest, firstOf(f.LatestSpace, starter.HubSpace), s.Name, f.LatestRevision, strings.Join(behind, ", "), s.Name, s.Name, s.Name, s.Name)
		} else {
			fmt.Fprintf(w, "    Every app holds the newest version the hub approved, version %d.\n", f.Latest)
		}
	}
	fmt.Fprintf(w, "    The same answers, with plain cub: cub component list --where \"Annotations.confighub-mini.starter LIKE '%s@%%'\"; cub unit blame app --space %s-base, where a field set in %s-base itself is the app's own; cub unit list --space \"*\" --where \"UpstreamUnit.Slug = '%s-service'\", whose UPGRADE-NEEDED column says which apps are behind their starter's Unit.\n", s.Name, app, app, s.Name)
}
