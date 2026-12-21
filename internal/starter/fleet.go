package starter

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// OverridesFromBlame is each key a unit's own record sets, from the JSON
// that cub unit blame -o json gives: a field whose value was set in the
// unit itself and in no Unit it follows. The hub's own settings are left
// out.
func OverridesFromBlame(data []byte) []string {
	var fields []struct {
		Path  string
		Chain []json.RawMessage
	}
	if json.Unmarshal(data, &fields) != nil {
		return nil
	}
	var out []string
	for _, f := range fields {
		if f.Path != "" && len(f.Chain) == 1 && !strings.HasPrefix(f.Path, "configHub.") {
			out = append(out, f.Path)
		}
	}
	sort.Strings(out)
	return out
}

// FleetApp is one app a starter connected, the version its base holds now,
// and the keys it sets itself.
type FleetApp struct {
	App       string   `json:"app"`
	Version   int      `json:"version"`
	Overrides []string `json:"overrides,omitempty"`
}

// Fleet is every app one starter connected, and the newest version the hub
// approved for it; Latest is 0 when the hub keeps no version of it.
type Fleet struct {
	Latest         int        `json:"latest,omitempty"`
	LatestRevision int        `json:"latest_revision,omitempty"`
	LatestSpace    string     `json:"latest_space,omitempty"`
	Apps           []FleetApp `json:"apps"`
}

// Behind is each app whose base holds an older version than Latest.
func (f Fleet) Behind() []string {
	var out []string
	for _, a := range f.Apps {
		if f.Latest > 0 && a.Version < f.Latest {
			out = append(out, a.App)
		}
	}
	return out
}

// ReadFleet reads, with ordinary cub commands, which apps the starter
// connected (the Components that name it), the version each app's base
// holds (the revision of the starter's Unit it last took, read from that
// Unit's changes), the keys each sets itself (cub unit blame), and the
// newest version the hub approved, from hub.
func ReadFleet(c cubclient.Client, name string, hub []*Manifest) Fleet {
	f := Fleet{Apps: []FleetApp{}}
	for _, m := range hub {
		if m.Starter == name && m.Hub != nil {
			f.Latest, f.LatestRevision, f.LatestSpace = m.Version, m.Hub.Revision, m.Hub.SpaceName()
		}
	}
	out, err := c.Run("component", "list", "-o", "json")
	if err != nil {
		return f
	}
	var rows []map[string]any
	json.Unmarshal(out, &rows)
	for _, r := range rows {
		comp, ok := r["Component"].(map[string]any)
		if !ok {
			comp = r
		}
		a, _ := comp["Annotations"].(map[string]any)
		n, version, ok := ParseNamed(strings.TrimSpace(stringOf(a[StarterAnnotation])))
		if !ok || n != name {
			continue
		}
		app := cubclient.String(comp, "Slug")
		fa := FleetApp{App: app, Version: version}
		if u, err := c.Object("Unit", "unit", "get", "--space", app+"-base", "app"); err == nil {
			if took := cubclient.Number(u, "UpstreamRevisionNum"); took > 0 {
				fa.Version = heldVersionAt(c, name, "pattern-"+name, name+"-service", took)
			}
			if b, err := c.Run("unit", "blame", "app", "--space", app+"-base", "-o", "json"); err == nil {
				fa.Overrides = OverridesFromBlame(b)
			}
		}
		f.Apps = append(f.Apps, fa)
	}
	sort.Slice(f.Apps, func(i, j int) bool { return f.Apps[i].App < f.Apps[j].App })
	return f
}

func stringOf(v any) string { s, _ := v.(string); return s }
