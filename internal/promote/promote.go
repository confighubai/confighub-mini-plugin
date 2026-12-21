// Package promote takes a provider update into an app's environments with
// ConfigHub's own promotion, path protection, ChangeOrders and Releases.
//
// It is test tooling, not a product surface: every step is a cub command, and
// the package exists to string them together until cub covers the gaps.
//
// It merges nothing and keeps no journal. A review is the hub's dry run; the
// approval is the hub's plan for that dry run; progress is the ChangeOrder. A
// stopped rollout is continued by reviewing again.
package promote

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

const Format = "confighub-mini-native-app-v1"

// App names where an app's configuration lives. Everything else is on the hub.
type App struct {
	Format string `json:"format"`
	Name   string `json:"name"`
	// The caller's own cub, private credential directory and named context.
	Cub     string `json:"cub"`
	Config  string `json:"config"`
	Context string `json:"context"`
	// Base is the provider's Space. Stages are its Variant Spaces in rollout
	// order; an app with one environment has one stage.
	Base   string   `json:"base"`
	Stages []string `json:"stages"`
	Target *Target  `json:"target,omitempty"`
}

type Change struct {
	Resource string `json:"resource"`
	Path     string `json:"path"`
	From     string `json:"from"`
	To       string `json:"to"`
	Type     string `json:"type"`
}

// Kept is a provider change the hub withholds because this environment owns
// the path.
type Kept struct {
	Resource string `json:"resource"`
	Path     string `json:"path"`
	Yours    string `json:"yours"`
	Offered  string `json:"offered"`
	Reason   string `json:"reason"`
	// Removed says the value was taken out here, so Yours is what it was before.
	// OfferedRemoved says the update takes it out.
	Removed        bool `json:"removed,omitempty"`
	OfferedRemoved bool `json:"offeredRemoved,omitempty"`
	// MovedTo names the Unit that holds the same resource after the update,
	// when the update takes the resource out of one Unit and puts it in
	// another, as a chart's later version does when it moves a resource to
	// another namespace.
	MovedTo string `json:"movedTo,omitempty"`
}

type UnitReview struct {
	Unit    string   `json:"unit"`
	Action  string   `json:"action"`
	Reason  string   `json:"reason,omitempty"`
	Head    int      `json:"head"`
	Changes []Change `json:"changes"`
	Kept    []Kept   `json:"kept"`
	// Lost are values protected here that the update takes out along with
	// what holds them, such as a kept environment variable when the update
	// has no env list. The hub's merge does not keep them through that.
	Lost []Kept `json:"lost,omitempty"`
}

type StageReview struct {
	Space  string       `json:"space"`
	Action string       `json:"action"`
	Reason string       `json:"reason,omitempty"`
	Plan   string       `json:"plan"`
	Units  []UnitReview `json:"units"`
}

type Review struct {
	App         string        `json:"app"`
	Hub         string        `json:"hub"`
	ChangeOrder string        `json:"changeOrder,omitempty"`
	Description string        `json:"description,omitempty"`
	State       string        `json:"state,omitempty"`
	Stages      []StageReview `json:"stages"`
}

var slug = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

func Load(path string) (App, error) {
	var a App
	b, err := os.ReadFile(path)
	if err != nil {
		return a, err
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&a); err != nil {
		return a, err
	}
	return a, a.Validate()
}

func (a App) Validate() error {
	if a.Format != Format || !slug.MatchString(a.Name) || !slug.MatchString(a.Base) || len(a.Stages) == 0 {
		return fmt.Errorf("an app names its format, a Base Space and at least one environment")
	}
	if a.Cub == "" || a.Config == "" || a.Context == "" {
		return fmt.Errorf("an explicit cub, credential directory and context are required")
	}
	seen := map[string]bool{a.Base: true}
	for _, s := range a.Stages {
		if !slug.MatchString(s) || seen[s] {
			return fmt.Errorf("invalid or repeated environment %q", s)
		}
		seen[s] = true
	}
	return nil
}

func (a App) hub() cubclient.Client {
	return cubclient.Client{Cub: a.Cub, Config: a.Config, Context: a.Context}
}

// Hash binds an approval to everything the review showed.
func (r Review) Hash() string {
	b, _ := json.Marshal(r)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Pending reports whether any environment still has something to take.
func (r Review) Pending() bool {
	for _, s := range r.Stages {
		if s.Action != "Unchanged" {
			return true
		}
	}
	return false
}

type changeOrder struct {
	ChangeOrderID, Slug, Description, State string
	// SpaceSlug is the Space the order is in, which is how it is named.
	SpaceSlug        string
	ReleasedSpaceIDs []string
}

// Offer finds the provider change to take: the named ChangeOrder, or the
// newest one in the Base that is not yet released everywhere. With none, the
// environments take everything the Base has reached.
func (a App) offer(name string) (*changeOrder, error) {
	c := a.hub()
	if name != "" {
		o, err := c.Object("ChangeOrder", "changeorder", "get", name, "--space", a.Base)
		if err != nil {
			return nil, err
		}
		return decodeOrder(o)
	}
	b, err := c.Run("changeorder", "list", "--space", a.Base, "-o", "json")
	if err != nil {
		return nil, err
	}
	var rows []map[string]any
	if err = json.Unmarshal(b, &rows); err != nil {
		return nil, fmt.Errorf("decode change orders: %w", err)
	}
	var newest *changeOrder
	created := ""
	for _, row := range rows {
		o := row
		if nested, ok := row["ChangeOrder"].(map[string]any); ok {
			o = nested
		}
		co, err := decodeOrder(o)
		if err != nil {
			return nil, err
		}
		at, _ := o["CreatedAt"].(string)
		if co.State != "Released" && co.State != "Aborted" && at > created {
			newest, created = co, at
		}
	}
	return newest, nil
}

func decodeOrder(o map[string]any) (*changeOrder, error) {
	b, _ := json.Marshal(o)
	var co changeOrder
	if err := json.Unmarshal(b, &co); err != nil || co.ChangeOrderID == "" {
		return nil, fmt.Errorf("unreadable change order")
	}
	return &co, nil
}

type promoteResult struct {
	Plan          string
	ChangeOrderID string
	Spaces        []struct {
		SpaceSlug, UpstreamSpaceSlug, Action, Reason string
		Error                                        *struct{ Message string }
		Units                                        []struct {
			Slug, Action, Reason    string
			PreviousHeadRevisionNum int
			Error                   *struct{ Message string }
			Diff                    *struct {
				Resources []struct {
					Resource struct{ ResourceType, ResourceNameWithoutScope string }
					Changes  []struct{ DisplayPath, ChangeType, FromValue, ToValue string }
				}
			}
			Conflicts []struct {
				Path, Reason string
				Resource     struct{ ResourceType, ResourceNameWithoutScope string }
				Source       struct{ Value, MutationType string }
				Target       struct{ Value, MutationType string }
			}
			MergeSelections []struct {
				LinkID          string
				Taken           []any
				DeclinedHeld    []any
				SkipsOverridden []any
				AlreadyHere     []any
			}
		}
	}
}

// alreadyMergedOrder reports whether a POST promote dry-run for a ChangeOrder
// shows every target Unit has already merged all of the order's upstream
// revisions through an earlier promotion ("would take no upstream revisions").
func alreadyMergedOrder(out []byte) (spaceSlug, upstreamSlug, unitSlug string, ok bool) {
	i := bytes.IndexByte(out, '{')
	if i < 0 {
		return "", "", "", false
	}
	var r promoteResult
	if json.Unmarshal(out[i:], &r) != nil || r.ChangeOrderID == "" || len(r.Spaces) != 1 {
		return "", "", "", false
	}
	s := r.Spaces[0]
	if s.Error != nil || s.Action != "Promote" || len(s.Units) == 0 {
		return "", "", "", false
	}
	for _, u := range s.Units {
		if u.Error != nil || u.Action != "Upgrade" || len(u.Conflicts) > 0 || len(u.MergeSelections) == 0 {
			return "", "", "", false
		}
		if u.Diff != nil && len(u.Diff.Resources) > 0 {
			return "", "", "", false
		}
		for _, ms := range u.MergeSelections {
			if len(ms.Taken) > 0 || len(ms.DeclinedHeld) > 0 || len(ms.SkipsOverridden) > 0 || len(ms.AlreadyHere) > 0 {
				return "", "", "", false
			}
		}
	}
	return s.SpaceSlug, s.UpstreamSpaceSlug, s.Units[0].Slug, true
}

var listIndex = regexp.MustCompile(`;@\d+`)

func (a App) preview(space string, co *changeOrder) (StageReview, error) {
	// Squash: an environment takes the reviewed difference in the record it
	// follows, as one revision. The hub's default instead replays the upstream's
	// recorded invocations, which in a sharing chain can apply a change that the
	// record in the middle deliberately withheld.
	body := map[string]any{"DryRun": true, "Squash": true, "WhereSpace": "Slug = '" + space + "'"}
	if co != nil {
		body["ChangeOrderID"] = co.ChangeOrderID
	}
	in, _ := json.Marshal(body)
	out, err := a.hub().Input(in, "api", "POST", "promote", "--query", "include=Diff", "--data", "-")
	if err != nil {
		if why := refusal(out, co, space); why != "" {
			return StageReview{}, fmt.Errorf("%s", why)
		}
		return StageReview{}, hubError(err)
	}
	s, err := decodePreview(space, out)
	if err != nil {
		return s, err
	}
	if co != nil {
		if sp, up, unit, ok := alreadyMergedOrder(out); ok {
			if up == "" {
				up = a.Base
			}
			return StageReview{}, fmt.Errorf("change order %s cannot be promoted to %s: %s/%s has already taken revisions of %s/%s that it holds, with a later promotion. "+
				"cub mini waiting says whether anything of it is left; if nothing is, close it: cub changeorder update %s --space %s --aborted-reason \"Already on %s\"",
				co.Slug, sp, sp, unit, up, unit, co.Slug, up, sp)
		}
	}
	a.fillKeptValues(&s)
	return s, nil
}

// fillKeptValues populates Kept.Yours from unit data when a v0.11.6+ Guarded
// conflict omits Target (for example, guarding an inherited base value without
// modifying it locally).
func (a App) fillKeptValues(s *StageReview) {
	for i := range s.Units {
		u := &s.Units[i]
		var data []byte
		loaded := false
		for j := range u.Kept {
			k := &u.Kept[j]
			if k.Yours != "" || k.Removed || strings.Contains(k.Path, "$comment$") {
				continue
			}
			if !loaded {
				loaded = true
				data, _ = a.hub().Run("unit", "data", u.Unit, "--space", s.Space)
			}
			if len(data) == 0 {
				continue
			}
			typ, res, ok := strings.Cut(k.Resource, " ")
			if !ok {
				continue
			}
			if val := keptValueAt(data, typ, res, k.Path); val != "" {
				k.Yours = val
			}
		}
	}
}

// refusal is why the hub refused a promotion to space, from its answer: the
// gates a change order has not passed, such as an approval it waits for, or the
// hub's own message.
func refusal(out []byte, co *changeOrder, space string) string {
	var r struct {
		Message string
		Stages  []struct {
			Name  string
			Gates []struct {
				Prerequisite, SpaceSlug, Message string
				Satisfied                        bool
			}
		}
	}
	if json.Unmarshal(out, &r) != nil {
		return ""
	}
	var lines []string
	approval, where := false, "SPACE"
	for _, s := range r.Stages {
		for _, g := range s.Gates {
			if g.Satisfied {
				continue
			}
			lines = append(lines, "  "+g.Message)
			if strings.Contains(g.Message, "Approval attestation") {
				approval, where = true, g.SpaceSlug
			}
			if strings.Contains(g.Message, checkType) && co != nil && co.Slug != "" {
				// The check is the person's to run, against a copy already running the change.
				lines = append(lines, "  A check of a copy already running it, recorded with:\n    cub mini check "+strings.TrimSuffix(g.SpaceSlug, "-base")+" --change-order "+g.SpaceSlug+"/"+co.Slug+" --url URL")
			}
		}
	}
	if len(lines) == 0 {
		return strings.TrimSpace(r.Message)
	}
	text := "not promoted; the change order waits for:\n" + strings.Join(lines, "\n")
	if approval {
		// The order is named by the Space it is in. That is the Space the
		// approval is wanted in for an order cub mini upload made, and not
		// for one made elsewhere whose earlier stage ran in a copy.
		order := "SPACE/CHANGE-ORDER"
		if co != nil && co.Slug != "" && co.SpaceSlug != "" {
			order = co.SpaceSlug + "/" + co.Slug
		} else if co != nil && co.Slug != "" && where != "SPACE" && where != "" {
			order = where + "/" + co.Slug
		}
		// What the variant runs now against the revision the change order
		// carries, which can differ from the base as it is now: it needs no
		// release, so it reads the same on a hub with no cluster.
		diff := "\n  cub unit diff --space " + space + " UNIT --with-unit " + where + "/UNIT"
		if revs := coveredRevisions(out); len(revs) > 0 {
			diff = ""
			for _, ur := range revs {
				diff += fmt.Sprintf("\n  cub unit diff --space %s %s --with-unit %s/%s --to %d", space, ur.unit, where, ur.unit, ur.rev)
			}
		}
		text += "\nWhat it changes, value by value, before anyone approves it:" + diff +
			"\nSomeone the workflow names approves and promotes it, after reading it, with:\n  " + personCub() + " mini approve " + order
	}
	return text
}

func decodePreview(space string, out []byte) (StageReview, error) {
	var r promoteResult
	if err := json.Unmarshal(out, &r); err != nil {
		return StageReview{}, fmt.Errorf("decode promotion preview: %w", err)
	}
	if len(r.Spaces) != 1 || r.Spaces[0].SpaceSlug != space {
		return StageReview{}, fmt.Errorf("%s is not a variant this identity can promote", space)
	}
	s := r.Spaces[0]
	stage := StageReview{Space: space, Action: s.Action, Reason: s.Reason, Plan: r.Plan}
	if s.Error != nil {
		return stage, fmt.Errorf("%s: %s", space, s.Error.Message)
	}
	for _, u := range s.Units {
		if u.Error != nil {
			if m := mergedPast.FindStringSubmatch(u.Error.Message); m != nil {
				order, source, base := m[2], m[3], strings.SplitN(m[3], "/", 2)[0]
				return stage, fmt.Errorf("change order %s cannot be promoted to %s: %s has already taken revisions of %s that it holds, with a later promotion. "+
					"cub mini waiting says whether anything of it is left; if nothing is, close it: cub changeorder update %s --space %s --aborted-reason \"Already on %s\"",
					order, space, m[1], source, order, base, space)
			}
			return stage, fmt.Errorf("%s cannot be updated with this key: %s", space, u.Error.Message)
		}
		v := UnitReview{Unit: u.Slug, Action: u.Action, Reason: u.Reason, Head: u.PreviousHeadRevisionNum, Changes: []Change{}, Kept: []Kept{}}
		if u.Diff != nil {
			for _, res := range u.Diff.Resources {
				name := res.Resource.ResourceType + " " + res.Resource.ResourceNameWithoutScope
				for _, ch := range res.Changes {
					v.Changes = append(v.Changes, Change{name, ch.DisplayPath, ch.FromValue, ch.ToValue, ch.ChangeType})
				}
			}
		}
		for _, k := range u.Conflicts {
			name := k.Resource.ResourceType + " " + k.Resource.ResourceNameWithoutScope
			v.Kept = append(v.Kept, Kept{name, listIndex.ReplaceAllString(k.Path, ""), strings.TrimSpace(k.Target.Value), strings.TrimSpace(k.Source.Value), k.Reason,
				k.Target.MutationType == "Delete", k.Source.MutationType == "Delete", ""})
		}
		stage.Units = append(stage.Units, v)
	}
	return stage, nil
}

// Review asks the hub what each environment would take and what it would keep,
// under the named change order, or with none named, the newest open one in the
// base. Nothing is written.
func (a App) Review(changeOrderName string) (Review, error) {
	if err := a.Validate(); err != nil {
		return Review{}, err
	}
	co, err := a.offer(changeOrderName)
	if err != nil {
		return Review{}, err
	}
	return a.reviewWith(co)
}

// reviewWith is Review under one change order, or under none: then each
// environment would take everything the base has reached.
func (a App) reviewWith(co *changeOrder) (Review, error) {
	if err := a.Validate(); err != nil {
		return Review{}, err
	}
	hub, err := a.hub().Coordinate()
	if err != nil {
		return Review{}, err
	}
	r := Review{App: a.Name, Hub: hub.ServerURL}
	if co != nil {
		r.ChangeOrder, r.Description, r.State = co.Slug, co.Description, co.State
	}
	for _, space := range a.Stages {
		s, err := a.preview(space, co)
		if err != nil {
			return r, err
		}
		if err := a.findLost(&s); err != nil {
			return r, err
		}
		r.Stages = append(r.Stages, s)
	}
	return r, nil
}

// findLost finds the protected values in a Space that an update removes
// together with what holds them. The hub reports a removed field as a change,
// not as a conflict with what is protected under it, and then drops the
// protected value, so the preview has to look.
func (a App) findLost(s *StageReview) error {
	for i := range s.Units {
		u := &s.Units[i]
		var removed []Change
		for _, ch := range u.Changes {
			// A vendor writing "args: null" takes the list out as surely as
			// leaving it out does.
			if to := strings.TrimSpace(ch.To); ch.Type == "Delete" || to == "null" || to == "~" {
				removed = append(removed, ch)
			}
		}
		// An update that leaves a Unit empty removes every resource in it,
		// with each value kept on them. The preview lists no change for it.
		emptied := u.Action == "Empty"
		if len(removed) == 0 && !emptied {
			continue
		}
		out, err := a.hub().Run("unit", "blame", u.Unit, "--space", s.Space, "-o", "json")
		if err != nil {
			return hubError(err)
		}
		var fields []struct {
			ResourceType, ResourceName, Path, Value string
			Protected                               bool
			Guards                                  map[string]string
		}
		if err := json.Unmarshal(out, &fields); err != nil {
			return fmt.Errorf("decode what is protected in %s/%s: %w", s.Space, u.Unit, err)
		}
		var data []byte
		for _, f := range fields {
			if !isFieldProtected(f.Protected, f.Guards) || strings.Contains(f.Path, "$comment$") {
				continue
			}
			_, name, ok := strings.Cut(f.ResourceName, "/")
			if !ok {
				name = f.ResourceName
			}
			if emptied {
				if data == nil {
					if data, err = a.hub().Run("unit", "data", u.Unit, "--space", s.Space); err != nil {
						return hubError(err)
					}
				}
				resource := f.ResourceType + " " + name
				moved := holder(*s, u.Unit, resource)
				if moved == "" {
					moved = a.cloneHolding(*s, u.Unit, resource)
				}
				u.Lost = append(u.Lost, Kept{Resource: resource, Path: f.Path, Yours: f.Value, Reason: commentAt(data, f.ResourceType, f.ResourceName, f.Path), OfferedRemoved: true, MovedTo: moved})
				continue
			}
			for _, ch := range removed {
				if ch.Resource != f.ResourceType+" "+name || !strings.HasPrefix(f.Path, ch.Path+".") {
					continue
				}
				if data == nil {
					if data, err = a.hub().Run("unit", "data", u.Unit, "--space", s.Space); err != nil {
						return hubError(err)
					}
				}
				u.Lost = append(u.Lost, Kept{Resource: ch.Resource, Path: f.Path, Yours: f.Value, Reason: commentAt(data, f.ResourceType, f.ResourceName, f.Path), OfferedRemoved: true})
				break
			}
		}
		if len(removed) == 0 {
			continue
		}
		// A kept element of a list with no merge key is recorded by its content,
		// and blame, which looks by position, does not call it protected. Only
		// the Unit's own list of mutations says so.
		out, err = a.hub().Run("unit", "get", u.Unit, "--space", s.Space, "-o", "mutations")
		if err != nil {
			return hubError(err)
		}
		for _, k := range keptElements(string(out)) {
			for _, ch := range removed {
				if ch.Resource != k.resource || !strings.HasPrefix(k.path, ch.Path+".") {
					continue
				}
				yours := k.id
				for _, f := range fields {
					if strings.HasPrefix(f.Path, ch.Path+".") && strings.HasPrefix(f.Value, k.id) {
						yours = f.Value
					}
				}
				u.Lost = append(u.Lost, Kept{Resource: ch.Resource, Path: ch.Path, Yours: yours, OfferedRemoved: true})
				break
			}
		}
	}
	return nil
}

type keptElement struct{ resource, path, id string }

// keptElements reads, from cub's list of a Unit's mutations, the protected
// elements of lists that are named by their content, such as
// args.?~h=19137b37,~i=--metric-resolution,~p=d7aa,~n=^,~l=5.
func keptElements(mutations string) []keptElement {
	var found []keptElement
	resource, kept := "", false
	for _, line := range strings.Split(ansi.ReplaceAllString(mutations, ""), "\n") {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "Locally overridden"):
			kept = true
		case strings.HasPrefix(t, "Eligible for upstream"):
			kept = false
		case strings.HasPrefix(t, "Resource: "):
			f := strings.Fields(strings.TrimPrefix(t, "Resource: "))
			resource = ""
			if len(f) == 2 {
				_, name, ok := strings.Cut(f[1], "/")
				if !ok {
					name = f[1]
				}
				resource = f[0] + " " + name
			}
		case kept && strings.Contains(t, ".?~"):
			f := strings.Fields(t)
			for _, w := range f {
				if !strings.Contains(w, ".?~") {
					continue
				}
				id := ""
				_, after, _ := strings.Cut(w, ".?~")
				for _, part := range strings.Split(after, ",") {
					if v, ok := strings.CutPrefix(part, "~i="); ok {
						id = v
					}
				}
				found = append(found, keptElement{resource, w, id})
			}
		}
	}
	return found
}

// holder names the Unit of a stage, other than the one given, whose update
// brings in the resource, so that a value kept on it can be set again there.
func holder(s StageReview, except, resource string) string {
	for _, u := range s.Units {
		if u.Unit == except {
			continue
		}
		for _, ch := range u.Changes {
			if ch.Resource == resource {
				return u.Unit
			}
		}
	}
	return ""
}

// cloneHolding names the Unit an update brings into a Space, other than the
// one given, that holds the resource, read from the Space it is made from: a
// Unit new to the Space lists no changes in the preview, only that it is cloned.
func (a App) cloneHolding(s StageReview, except, resource string) string {
	sp, err := a.hub().Object("Space", "space", "get", s.Space)
	if err != nil {
		return ""
	}
	up, _ := object(sp, "Annotations")["UpstreamSpaceID"].(string)
	if up == "" {
		return ""
	}
	upstream, err := a.hub().Object("Space", "space", "get", up)
	if err != nil {
		return ""
	}
	from := cubclient.String(upstream, "Slug")
	for _, u := range s.Units {
		if u.Unit == except || (u.Action != "Clone" && u.Action != "Create") {
			continue
		}
		data, err := a.hub().Run("unit", "data", u.Unit, "--space", from)
		if err != nil {
			continue
		}
		docs, err := documents(data)
		if err != nil {
			continue
		}
		for _, doc := range docs {
			apiVersion, _ := doc["apiVersion"].(string)
			kind, _ := doc["kind"].(string)
			meta, _ := doc["metadata"].(map[string]any)
			name, _ := meta["name"].(string)
			if apiVersion+"/"+kind+" "+name == resource {
				return u.Unit
			}
		}
	}
	return ""
}

// Losing says whether taking the review would drop a value protected somewhere.
func (r Review) Losing() bool {
	for _, s := range r.Stages {
		for _, u := range s.Units {
			if len(u.Lost) > 0 {
				return true
			}
		}
	}
	return false
}

// Promote writes one environment exactly as reviewed. The hub refuses if the
// environment or the offered change differs from the plan.
func (a App) Promote(r Review, s StageReview, reason string) error {
	if s.Action == "Unchanged" {
		return nil
	}
	args := []string{"variant", "promote", s.Space, "--squash", "--expected-plan", s.Plan, "--change-desc", reason + keptNote(s), "--quiet"}
	if r.ChangeOrder != "" {
		args = append(args, "--change-order", r.ChangeOrder)
	}
	_, err := a.hub().Run(args...)
	return hubError(err)
}

// hubError keeps the hub's own sentence and drops the command line around it.
func hubError(err error) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	if i := strings.LastIndex(text, "Failed: "); i >= 0 {
		text = text[i+len("Failed: "):]
	}
	if i := strings.Index(text, " for req "); strings.HasPrefix(text, "HTTP ") && i > 0 {
		if j := strings.Index(text[i:], ": "); j > 0 {
			text = text[:i] + text[i+j:]
		}
	}
	lines := strings.Split(text, "\n")
	text = strings.TrimSpace(lines[0])
	// A first line that ends in a colon is followed by what it is about, each
	// on an indented line of its own; without them it says nothing.
	if strings.HasSuffix(text, ":") {
		var items []string
		for _, l := range lines[1:] {
			if !strings.HasPrefix(l, " ") || strings.TrimSpace(l) == "" {
				break
			}
			items = append(items, strings.TrimSpace(l))
		}
		if len(items) > 0 {
			text += " " + strings.Join(items, "; ")
		}
	}
	if i := strings.Index(text, quotaExceeded); i >= 0 {
		return fmt.Errorf("this hub holds as many %ss as it can. What was being written may be only partly there. Delete Components it no longer needs, or put this one in another hub", strings.TrimSpace(text[i+len(quotaExceeded):]))
	}
	return fmt.Errorf("%s", text)
}

// mergedPast is how the hub words a change order that starts before what the
// variant has already merged from its base: a later promotion took it there.
var mergedPast = regexp.MustCompile(`unit (\S+): change order (\S+) starts at revision \d+ of (\S+), but .+? has already merged as far as revision \d+`)

// quotaExceeded is how the server words reaching the most of a kind of entity
// one organization may hold.
const quotaExceeded = "exceeded maximum quota for entity type "

type Release struct {
	ReleaseID      string `json:"releaseID"`
	ReleaseNum     int    `json:"releaseNum"`
	ManifestDigest string `json:"manifestDigest"`
	UnitCount      int    `json:"unitCount"`
	ChangeOrderID  string `json:"changeOrderID,omitempty"`
}

// Publish makes the environment's native Release. With a ChangeOrder the
// Release is pinned to that change and recorded on it.
func (a App) Publish(r Review, space string) (Release, error) {
	// A Release is what a cluster pulls: starting values an agent wrote are
	// not released until a person has approved that exact revision.
	if err := MayDeliver(a.hub(), space, "no Release was published"); err != nil {
		return Release{}, err
	}
	args := []string{"release", "publish", space}
	if r.ChangeOrder != "" {
		args = append(args, "--revision", "ChangeOrder:"+a.Base+"/"+r.ChangeOrder)
	}
	o, err := a.hub().Object("Release", args...)
	if err != nil {
		return Release{}, hubError(err)
	}
	rel := Release{cubclient.String(o, "ReleaseID"), cubclient.Number(o, "ReleaseNum"), cubclient.String(o, "ManifestDigest"), cubclient.Number(o, "UnitCount"), cubclient.String(o, "ChangeOrderID")}
	if rel.ReleaseID == "" || !strings.HasPrefix(rel.ManifestDigest, "sha256:") {
		return rel, fmt.Errorf("release for %s has no manifest digest", space)
	}
	return rel, nil
}

type StageResult struct {
	Space    string       `json:"space"`
	Promoted bool         `json:"promoted"`
	Release  Release      `json:"release"`
	Running  *Observation `json:"running,omitempty"`
	// Unpublished is set when the environment has nowhere to deliver to, so
	// its configuration was updated and no Release was made.
	Unpublished bool `json:"unpublished,omitempty"`
	// Reported is what the hub was told about delivery of this Release, and by
	// whom. It is empty when nothing in the cluster reports to the hub.
	Reported string `json:"reported,omitempty"`
}

// LiveWait is how long a promotion waits for the hub to be told that a Release
// is synced and healthy before it stops.
var LiveWait = 5 * time.Minute

// reporter names whatever tells the hub about delivery in this Space, read
// from the Releases already there. Empty means nothing does.
func (a App) reporter(space string) string {
	b, err := a.hub().Run("release", "list", "--space", space, "-o", "json")
	if err != nil {
		return ""
	}
	var rows []map[string]any
	if json.Unmarshal(b, &rows) != nil {
		return ""
	}
	for _, row := range rows {
		rel, _ := row["Release"].(map[string]any)
		live, _ := rel["LiveStatus"].(map[string]any)
		if name, _ := live["Reporter"].(string); name != "" {
			return name
		}
	}
	return ""
}

// awaitLive waits until the hub's own record of this Release says it is synced
// and healthy. It asks only the hub: whatever watches the cluster wrote it there.
func (a App) awaitLive(space string, rel Release) (string, error) {
	deadline := time.Now().Add(LiveWait)
	last := "nothing reported yet"
	for {
		o, err := a.hub().Object("Release", "release", "get", fmt.Sprint(rel.ReleaseNum), "--space", space)
		if err == nil {
			live, _ := o["LiveStatus"].(map[string]any)
			sync, _ := live["Sync"].(string)
			health, _ := live["Health"].(string)
			operation, _ := live["Operation"].(string)
			who, _ := live["Reporter"].(string)
			if sync != "" {
				last = sync + "/" + health
				if msg, _ := live["Message"].(string); msg != "" && operation == "Failed" {
					last += ": " + msg
				}
			}
			if sync == "Synced" && health == "Healthy" && operation != "Running" && operation != "Failed" {
				return last + ", reported by " + who, nil
			}
		}
		if time.Now().After(deadline) {
			return last, fmt.Errorf("release %d was published but the hub was not told it is running within %s (last: %s)", rel.ReleaseNum, LiveWait, last)
		}
		time.Sleep(3 * time.Second)
	}
}

// RollOut takes the reviewed change through the environments in order. It
// stops at the first failure and leaves later environments untouched. Calling
// Review again afterwards shows exactly what remains.
func (a App) RollOut(r Review, approved, reason string, progress func(string)) ([]StageResult, error) {
	if approved == "" || approved != r.Hash() {
		return nil, fmt.Errorf("approval differs from the review")
	}
	if strings.TrimSpace(reason) == "" {
		return nil, fmt.Errorf("a reason is required")
	}
	if len(r.Stages) != len(a.Stages) {
		return nil, fmt.Errorf("the app's environments changed; review again")
	}
	done := []StageResult{}
	for i, s := range r.Stages {
		if s.Space != a.Stages[i] {
			return done, fmt.Errorf("the app's environments changed; review again")
		}
		progress("Updating " + s.Space)
		if err := a.Promote(r, s, reason); err != nil {
			return done, fmt.Errorf("%s was not updated: %w", s.Space, err)
		}
		space, err := a.hub().Object("Space", "space", "get", s.Space)
		if err != nil {
			return done, fmt.Errorf("%s was updated but could not be read back: %w", s.Space, err)
		}
		if target := cubclient.String(space, "ReleaseTargetID"); target == "" || strings.Trim(target, "0-") == "" {
			done = append(done, StageResult{Space: s.Space, Promoted: s.Action != "Unchanged", Unpublished: true})
			continue
		}
		who := ""
		if a.Target == nil {
			who = a.reporter(s.Space)
		}
		progress("Publishing " + s.Space)
		rel, err := a.Publish(r, s.Space)
		if err != nil {
			return done, fmt.Errorf("%s was updated but not published: %w", s.Space, err)
		}
		result := StageResult{Space: s.Space, Promoted: s.Action != "Unchanged", Release: rel}
		if who != "" {
			progress("Waiting for " + who + " to report " + s.Space + " running")
			if result.Reported, err = a.awaitLive(s.Space, rel); err != nil {
				return append(done, result), fmt.Errorf("%s: %w", s.Space, err)
			}
		}
		if a.Target != nil {
			progress("Checking " + s.Space)
			seen, err := a.Target.Observe(a, s.Space, rel)
			if err != nil {
				return append(done, result), fmt.Errorf("%s was published but is not verified running: %w", s.Space, err)
			}
			result.Running = &seen
		}
		done = append(done, result)
	}
	return done, nil
}

// keptNote says, in the reason recorded on a Space, which values it kept. Without
// it a Space that declined part of an update carries the update's description
// and reads as if it had taken all of it.
func keptNote(s StageReview) string {
	var kept []string
	for _, u := range s.Units {
		for _, k := range u.Kept {
			if k.Removed {
				kept = append(kept, Named(k.Resource, k.Path)+" removed")
			} else {
				kept = append(kept, Named(k.Resource, k.Path)+" "+k.Yours)
			}
		}
	}
	// A value kept here that the update took out is named too, so the record
	// says it was given up rather than silently gone.
	var lost []string
	for _, u := range s.Units {
		for _, k := range u.Lost {
			lost = append(lost, Named(k.Resource, k.Path)+" "+k.Yours)
		}
	}
	note := ""
	switch {
	case len(kept) > 3:
		note = fmt.Sprintf(". Kept here: %s and %d more", strings.Join(kept[:3], ", "), len(kept)-3)
	case len(kept) > 0:
		note = ". Kept here: " + strings.Join(kept, ", ")
	}
	if len(lost) > 0 {
		note += ". Given up, as the update takes out what held it: " + strings.Join(lost, ", ")
	}
	return note
}
