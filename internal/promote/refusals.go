package promote

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// refusedLines is what a change order proposed, one line a value, as cub mini
// waiting matches it against what a later order carries: the lines an upload
// wrote into its description, or, for a file proposal, the settings its
// parameters set, as "app: KEY=VALUE". An order made otherwise says nothing
// that can be matched.
func refusedLines(co map[string]any) []string {
	_, proposes := splitProposes(cubclient.String(co, "Description"))
	if len(proposes) > 0 {
		return proposes
	}
	if str(co, "UpdateType") != "Invoke" || !strings.HasSuffix(cubclient.String(co, "SpaceSlug"), "-file-proposals") {
		return nil
	}
	var attributes []map[string]any
	if json.Unmarshal([]byte(str(co, "Parameters", "attributes")), &attributes) != nil {
		return nil
	}
	var out []string
	for _, a := range attributes {
		key, value := str(a, "Path"), str(a, "Value")
		if !fileSettingName.MatchString(key) || secretSetting(key, value) {
			continue
		}
		out = append(out, "app: "+key+"="+value)
	}
	return out
}

// appOf is the app a change order's Space belongs to: greeter for
// greeter-base and greeter-file-proposals.
func appOf(space string) string {
	for _, suffix := range []string{"-file-proposals", "-base"} {
		if strings.HasSuffix(space, suffix) {
			return strings.TrimSuffix(space, suffix)
		}
	}
	return ""
}

// refusalOf is a refused order as the plugin tells the next agent of it: the
// values it proposed, and whether it was headed for production. ok is false
// for an order whose values cannot be read, such as one made with plain cub.
func refusalOf(base, name, reason string, at time.Time, scope []string, lines []string, file bool) (journal.Refusal, bool) {
	app := appOf(base)
	if app == "" || strings.TrimSpace(reason) == "" {
		return journal.Refusal{}, false
	}
	r := journal.Refusal{App: app, Order: base + "/" + name, At: at, Reason: reason, For: scope, File: file}
	for _, sp := range scope {
		if sp == app+"-live" || sp == app+"-production" || sp == app+"-prod" {
			r.Production = true
		}
	}
	for _, l := range lines {
		if strings.HasSuffix(l, " removed") {
			continue
		}
		k, v := lineKeyValue(strings.TrimPrefix(l, "also "))
		if k == "" || !fileSettingName.MatchString(k) {
			continue
		}
		r.Values = append(r.Values, journal.RefusedValue{Key: k, Value: v})
	}
	return r, len(r.Values) > 0
}

// Refusals reads an app's refused change orders from the hub, with whatever
// key c holds: those its rights let it list. An order whose Spaces it cannot
// name is taken as headed for production only when it is a file proposal,
// which always is.
func Refusals(c cubclient.Client, app string) ([]journal.Refusal, error) {
	orders, err := rows(c, "changeorder", "list")
	if err != nil {
		return nil, err
	}
	slugs := map[string]string{}
	if found, err := rows(c, "space", "list"); err == nil {
		for _, r := range found {
			sp := object(r, "Space")
			if sp == nil {
				sp = r
			}
			slugs[cubclient.String(sp, "SpaceID")] = cubclient.String(sp, "Slug")
		}
	}
	var out []journal.Refusal
	for _, row := range orders {
		co := object(row, "ChangeOrder")
		if co == nil {
			co = row
		}
		base := cubclient.String(co, "SpaceSlug")
		if cubclient.String(co, "State") != "Aborted" || appOf(base) != app {
			continue
		}
		file := strings.HasSuffix(base, "-file-proposals")
		var scope []string
		if ids, ok := co["InScopeSpaceIDs"].([]any); ok {
			for _, id := range ids {
				if s, ok := id.(string); ok && slugs[s] != "" {
					scope = append(scope, slugs[s])
				}
			}
		}
		if file && len(scope) == 0 {
			scope = []string{app + "-live"}
		}
		at, _ := time.Parse(time.RFC3339, cubclient.String(co, "UpdatedAt"))
		if r, ok := refusalOf(base, cubclient.String(co, "Slug"), cubclient.String(co, "AbortedReason"), at, scope, refusedLines(co), file); ok {
			out = append(out, r)
		}
	}
	return out, nil
}

// refusedSaid is what refusing an order says: what refusing does not do,
// and, once the plugin has been left the refusal on this machine, that the
// next agent is told the reason. An upload's change stays in the base, which
// the next order carries from; a file proposal's never reached anything but
// its own Space, which the next one starts again from what live holds.
func refusedSaid(w waitingOrder, reason string, noted *journal.Refusal) string {
	s := fmt.Sprintf("Refused %s/%s, with your reason: %s\n", w.base, w.name, reason)
	if w.fileOrder != nil {
		app := strings.TrimSuffix(w.base, "-file-proposals")
		s += fmt.Sprintf("Production (%s-live) does not get it, and the next production change proposed from the app's files starts again from what production holds. If the value is proposed again, cub mini waiting and cub mini approve will show it as a value you refused, with your reason.\n", app)
	} else {
		s += fmt.Sprintf("The refused value stays in the shared settings (%s) until someone changes it back, so the next change proposed from them includes it too. cub mini waiting and cub mini approve will show it as a value you refused, with your reason.\n", w.base)
	}
	if noted != nil && noted.Production && len(noted.Values) > 0 {
		var values []string
		for _, v := range noted.Values {
			if journal.Credential(v.Key, v.Value) {
				values = append(values, v.Key+"'s refused value")
				continue
			}
			values = append(values, v.Key+"="+v.Value)
		}
		s += fmt.Sprintf("With the ConfigHub plugin, the next agent on this machine that finds or sets %s where production would take it is told your reason.\n", andList(values))
	}
	return s
}

// andList joins names as a sentence does: "A and B", "A, B and C".
func andList(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
