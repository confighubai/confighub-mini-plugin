package promote

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// The shape the hub returns for POST promote?include=Diff on a dry run.
const preview = `{"DryRun":true,"Plan":"plan-1","Spaces":[{"SpaceSlug":"app-production","Action":"Promote","Units":[{
 "Slug":"stack","Action":"Upgrade","PreviousHeadRevisionNum":7,
 "Diff":{"Resources":[{"Resource":{"ResourceType":"apps/v1/Deployment","ResourceNameWithoutScope":"inference"},"Changes":[
  {"DisplayPath":"spec.template.spec.containers.?name=app.image","ChangeType":"Update","FromValue":"r/s@sha256:old","ToValue":"r/s@sha256:new"},
  {"DisplayPath":"spec.template.spec.containers.?name=app.resources.requests.cpu","ChangeType":"Update","FromValue":"15m","ToValue":"20m"}]}]},
 "Conflicts":[{"Path":"spec.template.spec.containers.?name=app;@0.startupProbe.failureThreshold","Reason":"ProtectedPath",
  "Resource":{"ResourceType":"apps/v1/Deployment","ResourceNameWithoutScope":"inference"},"Source":{"Value":"90\n"},"Target":{"Value":"60\n"}}]}]}]}`

func TestReviewShowsEachEnvironmentsOwnChangesAndKeptValues(t *testing.T) {
	s, err := decodePreview("app-production", []byte(preview))
	if err != nil {
		t.Fatal(err)
	}
	u := s.Units[0]
	if s.Plan != "plan-1" || s.Action != "Promote" || u.Head != 7 || len(u.Changes) != 2 || len(u.Kept) != 1 {
		t.Fatalf("unexpected review: %+v", s)
	}
	// An ordinary unprotected edit the provider also changed is shown as a change.
	if c := u.Changes[1]; c.From != "15m" || c.To != "20m" {
		t.Fatalf("change values lost: %+v", c)
	}
	// A deliberate pin equal to the old default is kept, with the offered value beside it.
	k := u.Kept[0]
	if k.Yours != "60" || k.Offered != "90" || k.Reason != "ProtectedPath" || strings.Contains(k.Path, ";@") {
		t.Fatalf("kept value lost: %+v", k)
	}
}

func TestPreviewOfAnotherOrUnreadableEnvironmentIsRefused(t *testing.T) {
	if _, err := decodePreview("app-staging", []byte(preview)); err == nil {
		t.Fatal("a preview for a different environment was accepted")
	}
	denied := `{"Plan":"p","Spaces":[{"SpaceSlug":"app-staging","Action":"Promote","Units":[{"Slug":"stack","Error":{"Message":"permission denied"}}]}]}`
	if _, err := decodePreview("app-staging", []byte(denied)); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("a refused environment did not stop the review: %v", err)
	}
}

func app() App {
	return App{Format: Format, Name: "app", Cub: "cub", Config: "/private", Context: "app", Base: "app-base", Stages: []string{"app-development", "app-production"}}
}

func TestAppNeedsExplicitHubAndDistinctEnvironments(t *testing.T) {
	if err := app().Validate(); err != nil {
		t.Fatal(err)
	}
	one := app()
	one.Stages = one.Stages[:1]
	if err := one.Validate(); err != nil {
		t.Fatalf("an app with one environment must need no pipeline: %v", err)
	}
	for _, change := range []func(*App){
		func(a *App) { a.Context = "" },
		func(a *App) { a.Config = "" },
		func(a *App) { a.Stages = nil },
		func(a *App) { a.Stages = []string{"app-base"} },
		func(a *App) { a.Stages = []string{"app-production", "app-production"} },
	} {
		a := app()
		change(&a)
		if a.Validate() == nil {
			t.Fatalf("accepted %+v", a)
		}
	}
}

func TestRolloutRefusesAnApprovalForAnotherReviewBeforeCallingTheHub(t *testing.T) {
	r := Review{App: "app", Stages: []StageReview{{Space: "app-development", Action: "Promote", Plan: "p1"}, {Space: "app-production", Action: "Promote", Plan: "p2"}}}
	a := app()
	a.Cub = "/nonexistent/cub" // any hub call would fail differently
	if _, err := a.RollOut(r, "not-the-hash", "reason", func(string) {}); err == nil || !strings.Contains(err.Error(), "approval differs") {
		t.Fatalf("wrong approval: %v", err)
	}
	if _, err := a.RollOut(r, r.Hash(), " ", func(string) {}); err == nil || !strings.Contains(err.Error(), "reason") {
		t.Fatalf("missing reason: %v", err)
	}
	changed := r
	changed.Stages = r.Stages[:1]
	if _, err := a.RollOut(changed, changed.Hash(), "reason", func(string) {}); err == nil || !strings.Contains(err.Error(), "review again") {
		t.Fatalf("changed environments: %v", err)
	}
	other := r
	other.Stages = []StageReview{r.Stages[0], {Space: "app-production", Action: "Promote", Plan: "p3"}}
	if other.Hash() == r.Hash() {
		t.Fatal("a different plan must be a different review")
	}
}

func TestPendingOnlyWhenSomeEnvironmentHasSomethingToTake(t *testing.T) {
	r := Review{Stages: []StageReview{{Action: "Unchanged"}, {Action: "Unchanged"}}}
	if r.Pending() {
		t.Fatal("nothing is pending")
	}
	r.Stages[1].Action = "Promote"
	if !r.Pending() {
		t.Fatal("an update is pending")
	}
}

func TestPublishedContentComparesWithoutTheHubsOriginAnnotation(t *testing.T) {
	published, err := documents([]byte("kind: Service\nmetadata:\n  name: x\n  annotations:\n    confighub.com/origin: '{\"spaceSlug\":\"s\",\"unitSlug\":\"stack\",\"revisionNum\":5}'\nspec:\n  port: 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	recorded, _ := documents([]byte("kind: Service\nmetadata:\n  name: x\nspec:\n  port: 1\n"))
	a, origins := canonical(published)
	b, none := canonical(recorded)
	if a != b || len(origins) != 1 || len(none) != 0 {
		t.Fatalf("origin handling: %s %s %v", a, b, origins)
	}
	different, _ := documents([]byte("kind: Service\nmetadata:\n  name: x\nspec:\n  port: 2\n"))
	if c, _ := canonical(different); c == b {
		t.Fatal("different configuration compared equal")
	}
}

func TestHubErrorKeepsTheHubsSentence(t *testing.T) {
	err := hubError(errors.New("cub variant promote s --expected-plan p: exit status 1: Failed: HTTP 412 for req AbC: the promotion no longer matches the plan that was previewed; preview it again\n"))
	if err.Error() != "HTTP 412: the promotion no longer matches the plan that was previewed; preview it again" {
		t.Fatalf("got %q", err)
	}
}

func TestHubErrorKeepsTheListAfterAColon(t *testing.T) {
	err := hubError(errors.New("cub link create --space s l a b --filename f: exit status 1: Failed: the Link input has fields that would not be written:\n  Stale: set by the server, so a write ignores it\n  UpstreamLinkID: set by the server, so a write ignores it\nRun `cub link explain` to list the fields\n"))
	want := "the Link input has fields that would not be written: Stale: set by the server, so a write ignores it; UpstreamLinkID: set by the server, so a write ignores it"
	if err.Error() != want {
		t.Fatalf("got %q", err)
	}
}

// A Link read from a hub, or from a file an earlier package wrote, keeps no
// field only the server sets: cub refuses a Link given one.
func TestLinkDefinitionLeavesOutWhatTheServerSets(t *testing.T) {
	read := map[string]any{"LinkID": "1", "Slug": "api-to-namespace", "DisplayName": "api-to-namespace", "UpdateType": "NeedsProvides", "Stale": true,
		"UpstreamLinkID": "2", "UpstreamSpaceID": "3", "BackingUnitID": "4", "Bindings": []any{}, "AutoUpdate": true, "UpstreamPaths": []any{"a"}, "Labels": nil}
	def := linkDefinition(read)
	for _, k := range []string{"LinkID", "Slug", "Stale", "UpstreamLinkID", "UpstreamSpaceID", "BackingUnitID", "Bindings", "Labels"} {
		if _, ok := def[k]; ok {
			t.Errorf("%s kept", k)
		}
	}
	for _, k := range []string{"DisplayName", "UpdateType", "AutoUpdate", "UpstreamPaths"} {
		if _, ok := def[k]; !ok {
			t.Errorf("%s left out", k)
		}
	}
}

// A value's reason goes with a copy, and comes back out of it with the hub it
// was set in named once.
func TestCarriedExplanationsComeBackWithTheirHub(t *testing.T) {
	rows := []carriedRow{{"Deployment api", "spec.replicas", "4", "Four for the sale", "maya", "2026-10-26", "laptop"},
		{"Deployment api", "spec.template.spec.containers.?name=api.image", "x:1.9.0", "Fixes the timeout (copied from first)", "bot", "2026-11-05", "second"}}
	enc, _ := json.Marshal(rows)
	got := carriedExplanations(map[string]string{explainsAnnotation: base64.RawURLEncoding.EncodeToString(enc)})
	r := got["Deployment api spec.replicas"]
	if r.Value != "4" || r.By != "maya" || r.When != "2026-10-26" || r.reason() != "Four for the sale (copied from laptop)" {
		t.Fatalf("replicas: %+v, %q", r, r.reason())
	}
	if r := got["Deployment api spec.template.spec.containers.?name=api.image"]; r.reason() != "Fixes the timeout (copied from first)" {
		t.Fatalf("image: %q", r.reason())
	}
	if len(carriedExplanations(map[string]string{explainsAnnotation: ""})) != 0 || len(carriedExplanations(map[string]string{explainsAnnotation: "not base64!"})) != 0 {
		t.Fatal("an empty or unreadable annotation carries nothing")
	}
	if !loadedByCopy("CloneUnit", "") || !loadedByCopy("", "Copied from hub: s/u at revision 3") || loadedByCopy("set-container-image", "Roll out 1.9.0") {
		t.Fatal("loadedByCopy")
	}
}

func TestRolloutFormNeedsThisPagesTokenAndSameOrigin(t *testing.T) {
	p := &page{app: app(), token: "secret"}
	post := func(form url.Values, site string) int {
		r := httptest.NewRequest(http.MethodPost, "/rollout", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if site != "" {
			r.Header.Set("Sec-Fetch-Site", site)
		}
		w := httptest.NewRecorder()
		p.handle(w, r)
		return w.Code
	}
	if code := post(url.Values{"approved": {"x"}, "reason": {"r"}}, "same-origin"); code != http.StatusForbidden {
		t.Fatalf("missing token: %d", code)
	}
	if code := post(url.Values{"token": {"secret"}, "approved": {"x"}, "reason": {"r"}}, "cross-site"); code != http.StatusForbidden {
		t.Fatalf("cross-site request: %d", code)
	}
}

func TestApprovalFlagIsHonouredAfterTheCommandToo(t *testing.T) {
	dir := t.TempDir()
	file := dir + "/app.json"
	// A hub that cannot be reached: reaching it at all means the arguments were accepted.
	body := `{"format":"confighub-mini-native-app-v1","name":"app","cub":"/nonexistent/cub","config":"` + dir + `","context":"app","base":"app-base","stages":["app-production"]}`
	if err := os.WriteFile(file, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--app", file, "rollout", "a reason", "--approved", "abc"},
		{"--app", file, "rollout", "a reason", "stray"},
		{"--app", file, "review", "stray"},
	} {
		if err := Command(args); err == nil || strings.Contains(err.Error(), "nonexistent") {
			t.Fatalf("%v was accepted: %v", args, err)
		}
	}
	// With the flag after the command, the hash must be parsed as the approval, not as the reason.
	err := Command([]string{"--app", file, "rollout", "--approved", "abc", "a reason"})
	if err == nil || !strings.Contains(err.Error(), "nonexistent") {
		t.Fatalf("flag after the command was not parsed as a flag: %v", err)
	}
}

func TestSnapshotNeedsANameAndAReasonBeforeTouchingEitherHub(t *testing.T) {
	a := app()
	a.Cub = "/nonexistent/cub"
	for _, c := range [][2]string{{"", "why"}, {"Bad Name", "why"}, {"case", " "}} {
		if _, err := a.Snapshot(cubclient.Client{Cub: "/nonexistent/cub", Config: "/x", Context: "c"}, c[0], c[1]); err == nil || strings.Contains(err.Error(), "nonexistent") {
			t.Fatalf("%q/%q: %v", c[0], c[1], err)
		}
	}
}

func TestPathsReadAsWordsAPersonWouldUse(t *testing.T) {
	for path, want := range map[string]string{
		"spec.template.spec.containers.?name=app.env.?name=MODEL.value":            "MODEL",
		"spec.template.spec.containers.?name=app;@0.env.?name=MODEL;@1.value":      "MODEL",
		"spec.template.spec.containers.?name=app.image":                            "Image",
		"spec.template.spec.containers.?name=app;@0.startupProbe.failureThreshold": "Startup probe failure threshold",
		"spec.template.spec.containers.?name=app.resources.requests.cpu":           "Resources requests cpu",
		"metadata.namespace": "Namespace",
		"spec.template.spec.nodeSelector.nvidia~1com/gpu~1pool": "Node selector nvidia.com/gpu.pool",
		"spec.replicas": "Replicas",
	} {
		if got := Readable(path); got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}

func TestCopyLabelFlags(t *testing.T) {
	base := &copySpace{Labels: map[string]string{"Variant": "base", "Team": "platform"}}
	if got := strings.Join(labelFlags(base, nil), " "); got != "--label Team=platform --variant base" {
		t.Fatalf("base: %s", got)
	}
	// A Space made from another passes only what differs from it, and never the
	// Variant, which "cub variant create" takes as its own argument.
	spoke := &copySpace{Labels: map[string]string{"Variant": "spoke", "Stage": "prod", "Team": "platform", "Tier": "edge"}}
	if got := strings.Join(labelFlags(spoke, base), " "); got != "--stage prod --space-label Tier=edge" {
		t.Fatalf("made from another: %s", got)
	}
}

func TestKeptNote(t *testing.T) {
	if got := keptNote(StageReview{Units: []UnitReview{{Changes: []Change{{}}}}}); got != "" {
		t.Fatalf("nothing kept: %q", got)
	}
	s := StageReview{Units: []UnitReview{{Kept: []Kept{{Path: "spec.replicas", Yours: "3", Offered: "4"}}}}}
	if got := keptNote(s); got != ". Kept here: Replicas 3" {
		t.Fatalf("one kept: %q", got)
	}
}

func TestCopySelectComponents(t *testing.T) {
	all := []copySpace{
		{Slug: "web-base", ID: "1", Component: "web", Labels: map[string]string{"Variant": "base"}},
		{Slug: "web-dev", ID: "2", Component: "web", Upstream: "1", Labels: map[string]string{"Variant": "dev"}},
		{Slug: "web-prod", ID: "3", Component: "web", Upstream: "2", Labels: map[string]string{"Variant": "prod"}},
		{Slug: "api-base", ID: "4", Component: "api", Labels: map[string]string{"Variant": "base"}},
		{Slug: "notes", ID: "5"},
	}
	slugs := func(in []copySpace) string {
		var out []string
		for _, s := range in {
			out = append(out, s.Slug)
		}
		return strings.Join(out, " ")
	}
	got, err := selectComponents(all, []string{"web"}, nil)
	if err != nil || slugs(got) != "web-base web-dev web-prod" {
		t.Fatalf("whole component: %s %v", slugs(got), err)
	}
	// A variant brings the Spaces it was made from, however long the chain.
	got, err = selectComponents(all, []string{"web"}, []string{"prod"})
	if err != nil || slugs(got) != "web-base web-dev web-prod" {
		t.Fatalf("one variant: %s %v", slugs(got), err)
	}
	got, err = selectComponents(all, []string{"web"}, []string{"dev"})
	if err != nil || slugs(got) != "web-base web-dev" {
		t.Fatalf("middle variant: %s %v", slugs(got), err)
	}
	if _, err = selectComponents(all, []string{"web", "api"}, []string{"dev"}); err == nil {
		t.Fatal("a variant one of the Components lacks must be refused")
	}
	if _, err = selectComponents(all, []string{"nosuch"}, nil); err == nil {
		t.Fatal("an unknown Component must be refused")
	}
}

func TestCopyFileRoundTrip(t *testing.T) {
	in := copyBundle{Source: "team", Server: "http://hub", Organization: "org", Components: []copyComponent{{Slug: "web", Labels: map[string]string{"Team": "platform"}}},
		Spaces: []copySpace{
			{Slug: "web-base", ID: "1", Component: "web", Labels: map[string]string{"Variant": "base"}, Units: []copyUnit{{Slug: "web", Revision: 3, Reason: "first", Data: []byte("kind: Deployment\n")}}},
			{Slug: "web-prod", ID: "2", Component: "web", Upstream: "1", Units: []copyUnit{{Slug: "web", Data: []byte("kind: Deployment\nreplicas: 3\n"), Protect: []string{"apps/v1/Deployment:web:spec.replicas"}}}},
		}}
	path := filepath.Join(t.TempDir(), "web.tgz")
	if _, err := writeCopyFile(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := readCopyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if out.Source != "team" || len(out.Spaces) != 2 || out.Spaces[1].Upstream != "1" || out.Components[0].Labels["Team"] != "platform" {
		t.Fatalf("manifest: %+v", out)
	}
	u := out.Spaces[1].Units[0]
	if string(u.Data) != "kind: Deployment\nreplicas: 3\n" || len(u.Protect) != 1 || out.Spaces[0].Units[0].Reason != "first" {
		t.Fatalf("unit: %+v", u)
	}
	if _, err := readCopyFile(filepath.Join(t.TempDir(), "missing.tgz")); err == nil {
		t.Fatal("a missing file must be refused")
	}
}

func TestAddCovers(t *testing.T) {
	need := map[string]string{"ResourceType": "networking.k8s.io/v1/IngressClass"}
	if !covers(map[string]string{"ResourceType": "networking.k8s.io/v1/IngressClass", "Namespace": "x"}, need) {
		t.Fatal("a provider with every required property, and more, covers the need")
	}
	if covers(map[string]string{"ResourceType": "v1/Service"}, need) {
		t.Fatal("a provider of another kind does not cover the need")
	}
	if !covers(map[string]string{}, nil) {
		t.Fatal("a need that requires nothing is covered")
	}
}

func TestReadableKeepsSettingsKeys(t *testing.T) {
	if got := Readable("TIMEOUT_SECONDS"); got != "TIMEOUT_SECONDS" {
		t.Fatalf("a settings key: %q", got)
	}
	if got := Readable("spec.replicas"); got != "Replicas" {
		t.Fatalf("a Kubernetes path: %q", got)
	}
}

func TestNamedAndRemoved(t *testing.T) {
	if got := Named("NoSchema startpage", "links.wiki"); got != "links.wiki" {
		t.Fatalf("a settings key keeps its own name: %q", got)
	}
	if got := Named("apps/v1/Deployment traefik", "spec.replicas"); got != "Replicas" {
		t.Fatalf("a Kubernetes path is made readable: %q", got)
	}
	if got := Named("v1/Service traefik", ""); got != "v1/Service traefik" {
		t.Fatalf("a whole resource is named by itself: %q", got)
	}
	// A value taken out here is reported as removed, not by what it used to be.
	out := []byte(`{"Plan":"p","Spaces":[{"SpaceSlug":"s","Action":"Promote","Units":[{"Slug":"u","Action":"Upgrade","Conflicts":[
	 {"Path":"links.wiki","Reason":"ProtectedPath","Resource":{"ResourceType":"NoSchema","ResourceNameWithoutScope":"startpage"},
	  "Source":{"Value":"new","MutationType":"Update"},"Target":{"Value":"old","MutationType":"Delete"}}]}]}]}`)
	st, err := decodePreview("s", out)
	if err != nil || len(st.Units) != 1 || len(st.Units[0].Kept) != 1 || !st.Units[0].Kept[0].Removed {
		t.Fatalf("removed here: %+v %v", st, err)
	}
	if got := keptNote(st); got != ". Kept here: links.wiki removed" {
		t.Fatalf("note: %q", got)
	}
}

func TestKeptNoteNamesWhatWasGivenUp(t *testing.T) {
	s := StageReview{Units: []UnitReview{{
		Kept: []Kept{{Resource: "apps/v1/Deployment web", Path: "spec.replicas", Yours: "4"}},
		Lost: []Kept{{Resource: "apps/v1/Deployment web", Path: "spec.template.spec.containers.?name=web.env.?name=QUIET.value", Yours: "1"}},
	}}}
	if got, want := keptNote(s), ". Kept here: Replicas 4. Given up, as the update takes out what held it: QUIET 1"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRefusal(t *testing.T) {
	out := []byte(`{"DryRun":true,"Stages":[{"Name":"live","Gates":[{"Prerequisite":"Promoted","SpaceSlug":"api-base","Satisfied":true},{"Prerequisite":"owner-approval","SpaceSlug":"api-base","Satisfied":false,"Message":"requires owner-approval: 1 Approval attestation(s) from eligible attesters; api revision 4 has 0 of 1"}]}]}`)
	got := refusal(out, &changeOrder{Slug: "sale-4"}, "api-live")
	if !strings.Contains(got, "0 of 1") || !strings.Contains(got, "cub mini approve api-base/sale-4") || !strings.Contains(got, "cub unit diff --space api-live UNIT --with-unit api-base/UNIT") || strings.Contains(got, "Promoted") {
		t.Errorf("refusal = %q", got)
	}
	if got := refusal([]byte(`{"Message":"component api requires a ChangeWorkflow; use a ChangeOrder that has one"}`), nil, "api-live"); !strings.Contains(got, "requires a ChangeWorkflow") {
		t.Errorf("refusal = %q", got)
	}
	if refusal([]byte("not json"), nil, "api-live") != "" {
		t.Error("a refusal read from nothing")
	}
}

// A value under a key with dots in it, written ~1 in a path, is found.
func TestAtPathReadsDottedKeys(t *testing.T) {
	doc := map[string]any{"spec": map[string]any{"nodeSelector": map[string]any{"nvidia.com/gpu.pool": "shared"}}}
	if got := atPath(doc, "spec.nodeSelector.nvidia~1com/gpu~1pool"); got != "shared" {
		t.Errorf("got %v", got)
	}
}

func TestHolderFindsTheUnitAResourceMovedTo(t *testing.T) {
	s := StageReview{Units: []UnitReview{
		{Unit: "cloudnative-pg", Action: "Empty"},
		{Unit: "cloudnative-pg-deployment", Action: "Create", Changes: []Change{{Resource: "apps/v1/Deployment cloudnative-pg", Path: "spec.replicas", To: "1"}}},
		{Unit: "cnpg-webhook-service-cnpg-system-service", Action: "Create", Changes: []Change{{Resource: "v1/Service cnpg-webhook-service"}}},
	}}
	if got := holder(s, "cloudnative-pg", "apps/v1/Deployment cloudnative-pg"); got != "cloudnative-pg-deployment" {
		t.Fatalf("holder = %q, want cloudnative-pg-deployment", got)
	}
	if got := holder(s, "cloudnative-pg", "apps/v1/Deployment gone"); got != "" {
		t.Fatalf("holder of a resource nothing brings in = %q, want none", got)
	}
}

// cub mini approve and refuse take a change order by BASE/ORDER, by a Space it
// is headed for, or by its base; nothing named is every one.
func TestMatchWaiting(t *testing.T) {
	w := []waitingOrder{{base: "api-base", name: "sale", scope: []string{"api-live"}}, {base: "api-base", name: "fix", scope: []string{"api-staging"}},
		{base: "web-base", name: "sale", scope: []string{"web-live"}}}
	for name, want := range map[string]int{"": 3, "api-base/sale": 1, "api-live": 1, "api-base": 2, "web-live": 1, "nothing": 0, "api-base/none": 0} {
		if got := matchWaiting(w, name); len(got) != want {
			t.Errorf("matchWaiting(%q) = %d, want %d", name, len(got), want)
		}
	}
}

// Ten kept values with a long reason each are more than a hub allows in one
// annotation. They go in parts, each under the limit, and come back whole.
func TestLongExplanationsAreCarriedInPartsUnderTheLimit(t *testing.T) {
	// Each reason is 200 characters that read like nobody else's, rather
	// than one sentence repeated, which would compress to nothing.
	letters := rand.New(rand.NewSource(7))
	var rows []carriedRow
	for i := 0; i < 10; i++ {
		reason := make([]byte, 200)
		for j := range reason {
			reason[j] = " abcdefghijklmnopqrstuvwxyz"[letters.Intn(27)]
		}
		rows = append(rows, carriedRow{"Env app", fmt.Sprintf("KEY_%d", i), fmt.Sprintf("value-%d", i), string(reason), "maya", "2026-11-07", "laptop"})
	}
	parts, err := explainsAnnotations(rows)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) < 2 {
		t.Fatalf("ten 200-character reasons fit in %d annotation", len(parts))
	}
	for k, v := range parts {
		if !isExplainsPart(k) || len(v) > explainsPartSize || strings.Contains(v, ",") {
			t.Fatalf("%s: %d characters, or not a part a hub takes", k, len(v))
		}
	}
	for n := 1; n <= len(parts); n++ {
		if _, ok := parts[explainsPartKey(n)]; !ok {
			t.Fatalf("part %d missing from %d", n, len(parts))
		}
	}
	got := carriedExplanations(parts)
	if len(got) != 10 {
		t.Fatalf("%d of 10 came back", len(got))
	}
	for _, r := range rows {
		c := got[r.Resource+" "+r.Path]
		if c.Reason != r.Reason || c.Value != r.Value || c.By != r.By || c.From != r.From {
			t.Fatalf("%s came back as %+v", r.Path, c)
		}
	}
	// A short one is written as it always was, in one plain annotation.
	short, err := explainsAnnotations(rows[:1])
	if err != nil || len(short) != 1 || short[explainsAnnotation] == "" {
		t.Fatalf("one short reason: %v, %v", short, err)
	}
	if isExplainsPart("CopyExplainsX") || isExplainsPart("CopyExplains1") || isExplainsPart("CopySource") || !isExplainsPart("CopyExplains12") {
		t.Fatal("isExplainsPart")
	}
}

// A copy taken in under another name makes the app's Component and Spaces
// under that name, and says how to make an app of one's own from it.
func TestACopyTakenInUnderAnotherName(t *testing.T) {
	b := copyBundle{Components: []copyComponent{{Slug: "greeter", DisplayName: "greeter"}},
		Spaces: []copySpace{{Slug: "greeter-base", ID: "1", Component: "greeter", Units: []copyUnit{{Slug: "app"}}},
			{Slug: "greeter-live", ID: "2", Component: "greeter", Upstream: "1"},
			{Slug: "pattern-web", ID: "3"}}}
	if err := renameApp(&b, "notes-shared"); err != nil {
		t.Fatal(err)
	}
	if b.Components[0].Slug != "notes-shared" || b.Components[0].DisplayName != "notes-shared" {
		t.Fatalf("component: %+v", b.Components[0])
	}
	if b.Spaces[0].Slug != "notes-shared-base" || b.Spaces[1].Slug != "notes-shared-live" || b.Spaces[1].Component != "notes-shared" || b.Spaces[2].Slug != "pattern-web" || b.Spaces[1].Upstream != "1" {
		t.Fatalf("spaces: %+v", b.Spaces)
	}
	if apps := adoptedApps(b); len(apps) != 1 || apps[0] != "notes-shared" {
		t.Fatalf("adopted apps: %v", apps)
	}
	if h := handover(b, "--from-file greeter-setup.tar.gz"); !strings.Contains(h, "cub mini copy --from-file greeter-setup.tar.gz --name NAME") || !strings.Contains(h, "cub mini adopt FOLDER --pattern NAME") {
		t.Fatalf("handover: %q", h)
	}
	two := copyBundle{Components: []copyComponent{{Slug: "a"}, {Slug: "b"}}}
	if err := renameApp(&two, "c"); err == nil {
		t.Fatal("two Components renamed as one")
	}
	if h := handover(two, "--from-file x.tar.gz"); strings.Contains(h, "--name") {
		t.Fatalf("handover of two Components names an app: %q", h)
	}
}
