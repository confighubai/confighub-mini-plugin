package starter

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// record keeps a test's result in STARTER_RECORD/result.json, under its
// name, when that setting names a folder; the run record is written so.
func record(t *testing.T, name string, value any) {
	t.Helper()
	dir := os.Getenv("STARTER_RECORD")
	if dir == "" {
		return
	}
	file := filepath.Join(dir, "result.json")
	all := map[string]any{}
	if b, err := os.ReadFile(file); err == nil {
		json.Unmarshal(b, &all)
	}
	all[name] = value
	b, _ := json.MarshalIndent(all, "", "  ")
	// Where this machine keeps temporary files and homes is not part of a result.
	home, _ := os.UserHomeDir()
	tmp, _ := filepath.EvalSymlinks(os.TempDir())
	for _, p := range []string{strings.TrimRight(os.TempDir(), "/"), tmp, home} {
		if p != "" && p != "/" {
			b = []byte(strings.ReplaceAll(string(b), p, "~"))
		}
	}
	if err := os.WriteFile(file, append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// plant runs f with a fault planted, and takes it out again.
func plant(fault string, f func()) {
	planted = fault
	defer func() { planted = "" }()
	f()
}

func shipped(t *testing.T) []*Manifest {
	t.Helper()
	ms, err := LoadDir(filepath.Join("..", "..", "starters"))
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

func byName(ms []*Manifest, name string) *Manifest {
	for _, m := range ms {
		if m.Starter == name {
			return m
		}
	}
	return nil
}

func TestTheShippedStartersAreValidAndClaimNoKeyTwice(t *testing.T) {
	ms := shipped(t)
	var names []string
	for _, m := range ms {
		names = append(names, m.Starter)
	}
	if strings.Join(names, " ") != "coder daytona google-ax kustomize-argocd kustomize-flux nextjs-vercel nono openai parameter-store rails-fly resend-mail rex stripe supabase temporal-worker unikraft vercel web yaml-configmap" {
		t.Fatalf("starters: %v", names)
	}
	for i := range ms {
		for j := i + 1; j < len(ms); j++ {
			if o := Overlap(ms[i], ms[j]); len(o) > 0 {
				t.Errorf("%s and %s both claim %v", ms[i].Starter, ms[j].Starter, o)
			}
		}
	}
}

// write makes a folder with these files; a value starting "->" is a link.
func write(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if strings.HasPrefix(body, "->") {
			if err := os.Symlink(strings.TrimPrefix(body, "->"), p); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// fakeKubectl answers as a cluster with one Argo CD Application from Git
// named shop, one named packaged from an OCI registry, and one Flux
// Kustomization named orders from a GitRepository.
func fakeKubectl(args ...string) ([]byte, error) {
	resource := args[3]
	var items []string
	if strings.Contains(resource, "applications") {
		items = append(items,
			`{"kind":"Application","metadata":{"name":"shop","namespace":"argocd"},"spec":{"source":{"repoURL":"http://git.example.invalid/shop.git"}}}`,
			`{"kind":"Application","metadata":{"name":"packaged","namespace":"argocd"},"spec":{"source":{"repoURL":"oci://registry.example.invalid/packaged"}}}`)
	}
	if strings.Contains(resource, "kustomizations") {
		items = append(items, `{"kind":"Kustomization","metadata":{"name":"orders","namespace":"flux-system"},"spec":{"sourceRef":{"kind":"GitRepository"}}}`)
	}
	return []byte(`{"items":[` + strings.Join(items, ",") + `]}`), nil
}

type presenceCase struct {
	name    string
	starter string
	files   map[string]string
	in      Inputs
	want    bool
	fault   string // the planted fault this case is to catch
}

func presenceCases(t *testing.T) []presenceCase {
	stand := func(marker string) string { return write(t, map[string]string{marker: "stand-in\n"}) }
	vercelRoot, ssmRoot := stand(".vercel-contract-stand-in"), stand(".ssm-contract-stand-in")
	outside := write(t, map[string]string{"production.env": "LIMIT=1\n"})
	link := `{"projectId":"prj_fixture","orgId":"team_fixture"}`
	kustomize := map[string]string{"base/kustomization.yaml": "resources: [deploy.yaml]\n"}
	return []presenceCase{
		{"a linked Vercel project with its stand-in fits vercel", "vercel",
			map[string]string{".vercel/project.json": link, ".env.production": "LIMIT=120\n"}, Inputs{ProviderRoot: vercelRoot}, true, ""},
		{"a missing file is not present", "vercel",
			map[string]string{".vercel/project.json": link}, Inputs{ProviderRoot: vercelRoot}, false, "files-always-present"},
		{"a link that leads out of the folder is not present", "vercel",
			map[string]string{".vercel/project.json": link, ".env.production": "->" + filepath.Join(outside, "production.env")}, Inputs{ProviderRoot: vercelRoot}, false, "follow-links-out"},
		{"a Vercel link that names no team does not fit", "vercel",
			map[string]string{".vercel/project.json": `{"projectId":"prj_fixture"}`, ".env.production": "LIMIT=120\n"}, Inputs{ProviderRoot: vercelRoot}, false, "link-fields-ignored"},
		{"a provider root without the stand-in's mark does not fit", "parameter-store",
			map[string]string{".env.staging": "LIMIT=60\n", ".env.production": "LIMIT=120\n"}, Inputs{ProviderRoot: vercelRoot}, false, "marker-ignored"},
		{"a Parameter Store stand-in fits parameter-store", "parameter-store",
			map[string]string{".env.staging": "LIMIT=60\n", ".env.production": "LIMIT=120\n"}, Inputs{ProviderRoot: ssmRoot}, true, ""},
		{"live AWS import links the app without a fixture", "parameter-store",
			map[string]string{".env.staging": "LIMIT=60\n", ".env.production": "LIMIT=120\n", ".confighub-parameter-store.json": `{"path":"/confighub-test/job","parameter":"LIMIT","region":"eu-north-1"}`}, Inputs{}, true, ""},
		{"environment files alone do not select AWS", "parameter-store",
			map[string]string{".env.staging": "LIMIT=60\n", ".env.production": "LIMIT=120\n"}, Inputs{}, false, ""},
		{"none of any_file present does not fit", "kustomize-argocd",
			map[string]string{"README.md": "an app\n"}, Inputs{KubeContext: "lab", Source: "shop", Kubectl: fakeKubectl}, false, "files-always-present"},
		{"an Argo CD Application from Git fits kustomize-argocd", "kustomize-argocd",
			kustomize, Inputs{KubeContext: "lab", Source: "shop", Kubectl: fakeKubectl}, true, ""},
		{"a Flux Kustomization does not fit the Argo CD starter", "kustomize-argocd",
			kustomize, Inputs{KubeContext: "lab", Source: "orders", Kubectl: fakeKubectl}, false, "gitops-any-kind"},
		{"an Argo CD Application from OCI is not a Git source", "kustomize-argocd",
			kustomize, Inputs{KubeContext: "lab", Source: "packaged", Kubectl: fakeKubectl}, false, "gitops-not-git"},
		{"a Flux Kustomization from Git fits kustomize-flux", "kustomize-flux",
			kustomize, Inputs{KubeContext: "lab", Source: "orders", Kubectl: fakeKubectl}, true, ""},
	}
}

// presenceFailures runs every presence case and gives the ones whose
// result is not what it should be.
func presenceFailures(t *testing.T, cases []presenceCase) []string {
	ms := shipped(t)
	var failed []string
	for _, c := range cases {
		in := c.in
		in.Dir = write(t, c.files)
		got := Detect([]*Manifest{byName(ms, c.starter)}, in)[0]
		if got.Matched != c.want {
			failed = append(failed, fmt.Sprintf("%s: matched %t (found %v, missing %v)", c.name, got.Matched, got.Found, got.Missing))
		}
	}
	return failed
}

// TestEachPresenceTestIsSeenToFail runs each presence test, then plants
// the fault each case is there to catch and sees that case fail.
func TestEachPresenceTestIsSeenToFail(t *testing.T) {
	cases := presenceCases(t)
	if failed := presenceFailures(t, cases); len(failed) > 0 {
		t.Fatalf("presence tests failed:\n%s", strings.Join(failed, "\n"))
	}
	type result struct {
		Case, Fault string
		Before      string `json:"before"`
		After       string `json:"after"`
	}
	var results []result
	for _, c := range cases {
		if c.fault == "" {
			continue
		}
		var after []string
		plant(c.fault, func() { after = presenceFailures(t, []presenceCase{c}) })
		r := result{Case: c.name, Fault: c.fault, Before: "pass"}
		if len(after) == 0 {
			r.After = "still passes: the fault was not caught"
			t.Errorf("%s: still passes with %s planted", c.name, c.fault)
		} else {
			r.After = "fails: " + after[0]
		}
		results = append(results, r)
	}
	record(t, "presence_tests", results)
}

type hostile struct {
	file, refusal, fault, with string
}

func hostiles(t *testing.T) []hostile {
	files, _ := filepath.Glob(filepath.Join("testdata", "hostile", "*.yaml"))
	var out []hostile
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		first, _, _ := strings.Cut(string(b), "\n")
		var h hostile
		h.file = f
		head := strings.TrimPrefix(first, "# refused: ")
		refused, fault, _ := strings.Cut(head, "; fault: ")
		h.refusal, h.with, _ = strings.Cut(refused, " with ")
		h.fault = fault
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].file < out[j].file })
	return out
}

// refusedFor says why a hostile input is refused: every refusal, from
// loading the manifest, or from planning it beside another starter that
// fits the same app.
func refusedFor(t *testing.T, h hostile) []Refusal {
	m, err := Load(h.file)
	if err == nil && h.with != "" {
		other, lerr := Load(filepath.Join(filepath.Dir(h.file), h.with))
		if lerr != nil {
			t.Fatal(lerr)
		}
		_, err = Make([]Match{{Starter: other, Matched: true}, {Starter: m, Matched: true}}, nil)
	}
	var r *Refused
	if !errors.As(err, &r) {
		return nil
	}
	var why []Refusal
	for _, p := range r.Problems {
		why = append(why, p.Refusal)
	}
	return why
}

// TestHostileManifestsAreRefusedForTheirStatedReason loads each hostile
// manifest, which must be refused for the one reason its first line
// states and no other, then plants the fault that takes that check out and
// sees the input no longer refused for it.
func TestHostileManifestsAreRefusedForTheirStatedReason(t *testing.T) {
	hs := hostiles(t)
	if len(hs) < 10 {
		t.Fatalf("%d hostile manifests; ten or more are kept", len(hs))
	}
	type result struct {
		File, Refusal, Fault string
		Before, After        []Refusal
		Caught               bool
	}
	var results []result
	for _, h := range hs {
		before := refusedFor(t, h)
		if len(before) != 1 || string(before[0]) != h.refusal {
			t.Errorf("%s: refused for %v, not for %s alone", filepath.Base(h.file), before, h.refusal)
		}
		var after []Refusal
		plant(h.fault, func() { after = refusedFor(t, h) })
		caught := true
		for _, r := range after {
			if string(r) == h.refusal {
				caught = false
			}
		}
		if !caught {
			t.Errorf("%s: still refused for %s with %s planted, so the planted fault is not what refuses it", filepath.Base(h.file), h.refusal, h.fault)
		}
		results = append(results, result{filepath.Base(h.file), h.refusal, h.fault, before, after, caught})
	}
	record(t, "hostile_manifests", results)
}

func TestAPlanBacksOffAKeySetAlready(t *testing.T) {
	m := byName(shipped(t), "vercel")
	already := Already{}
	already.Add("EDGE_REGION", Left{Value: "fra1", By: "you, in .env"})
	already.Add("EDGE_CACHE_SECONDS", Left{Value: "5", By: "someone in the hub, in starter-vercel/defaults"})
	check := func() []string {
		p, err := Make([]Match{{Starter: m, Matched: true}}, already)
		if err != nil {
			t.Fatal(err)
		}
		var failed []string
		if keys := strings.Join(p.Keys(), " "); keys != "EDGE_MAX_DURATION" {
			failed = append(failed, "sets "+keys)
		}
		if len(p.LeftAlone) != 2 {
			failed = append(failed, fmt.Sprintf("leaves %d alone", len(p.LeftAlone)))
		}
		return failed
	}
	if failed := check(); len(failed) > 0 {
		t.Fatal(failed)
	}
	var after []string
	plant("no-back-off", func() { after = check() })
	if len(after) == 0 {
		t.Fatal("with the back-off taken out the plan still left both keys alone")
	}
	record(t, "plan_back_off", map[string]any{"before": "pass", "after_no_back_off": after})
}

func TestTwoStartersWithoutOverlapAreRefusedAsTwoForOneApp(t *testing.T) {
	ms := shipped(t)
	_, err := Make([]Match{{Starter: byName(ms, "vercel"), Matched: true}, {Starter: byName(ms, "parameter-store"), Matched: true}}, nil)
	var r *Refused
	if !errors.As(err, &r) || !r.Has(TwoDeliveries) || r.Has(TwoStarters) {
		t.Fatalf("got %v", err)
	}
}

func TestAnnotationsInFindsWhatTheManifestsSet(t *testing.T) {
	dir := write(t, map[string]string{
		"base/deploy.yaml":                    "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api\n  annotations:\n    argocd.argoproj.io/sync-wave: \"-1\"\n",
		"overlays/prod/kustomization.yaml":    "resources: [../../base]\ncommonAnnotations:\n  argocd.argoproj.io/compare-options: IgnoreExtraneous\n",
		".git/objects/kustomization.yaml":     "commonAnnotations: {argocd.argoproj.io/sync-options: Prune=false}\n",
		"overlays/staging/kustomization.yaml": "resources: [../../base]\n",
	})
	got, err := AnnotationsIn(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["argocd.argoproj.io/sync-wave"][0].By != "you, in base/deploy.yaml" || got["argocd.argoproj.io/compare-options"][0].Value != "IgnoreExtraneous" {
		t.Fatalf("got %v", got)
	}
}

// What a starter left alone is kept on the Component as one annotation,
// which cub takes only with one "=", and is read back as it was.
func TestWhatWasLeftAloneIsReadBackAsWritten(t *testing.T) {
	left := []Left{{Key: "argocd.argoproj.io/sync-options", Value: "ServerSideApply=true", By: "you, in base/deployment.yaml"}, {Key: "EDGE_REGION", Copy: "live", Value: "fra1, eu", By: `you, in ".env.production"`}}
	v := LeftValue(left)
	if strings.Contains(v, "=") {
		t.Fatalf("the value holds an =: %s", v)
	}
	got := ParseLeft(v)
	if len(got) != 2 || got[0].Key != "EDGE_REGION" || got[0].Value != "fra1, eu" || got[1].Value != "ServerSideApply=true" || got[0].Copy != "live" {
		t.Fatalf("read back %+v from %s", got, v)
	}
}

// A files-only starter that names the files it needs is chosen over one
// that fits by one of a list, as the web starter does any app with a .env;
// two that each name their files are still refused together.
func TestAStarterThatNamesItsFilesIsChosenOverOneThatFitsByAList(t *testing.T) {
	job, err := Parse("job.yaml", []byte("starter: nightly-job\nversion: 1\nabout: A scheduled job.\nlooks_for:\n  files: [crontab, app.env]\nowns: [JOB_]\ndefaults:\n  - key: JOB_RETRIES\n    value: \"2\"\n    reason: Twice more.\nwires:\n  approval: live\n"))
	if err != nil {
		t.Fatal(err)
	}
	web := byName(shipped(t), "web")
	choose := func() (string, error) {
		p, err := Make([]Match{{Starter: web, Matched: true}, {Starter: job, Matched: true}}, nil)
		if err != nil || p == nil || p.Starter == nil {
			return "", err
		}
		return p.Starter.Starter, nil
	}
	if got, err := choose(); got != "nightly-job" {
		t.Fatalf("chose %q (%v), not nightly-job", got, err)
	}
	var planted error
	plant("no-precedence", func() { _, planted = choose() })
	var r *Refused
	if !errors.As(planted, &r) || !r.Has(TwoDeliveries) {
		t.Fatalf("with the precedence taken out, the two are not refused together: %v", planted)
	}
	other := *job
	other.Starter = "other-job"
	other.Owns = []string{"OTHER_"}
	other.Defaults = []Default{{Key: "OTHER_RETRIES", Value: "1", Reason: "Once more."}}
	_, err = Make([]Match{{Starter: job, Matched: true}, {Starter: &other, Matched: true}}, nil)
	if !errors.As(err, &r) || !r.Has(TwoDeliveries) {
		t.Fatalf("two starters that each name their files are not refused together: %v", err)
	}
}

// A GitOps starter whose files are all in the folder misses only the
// cluster and source adopt was not given. Without them the person or
// agent would not learn the starter is one flag away, so the no-match
// report says which flags let it look; with any file missing, it says
// nothing more.
func TestNoMatchSaysHowToLetAGitOpsStarterLook(t *testing.T) {
	ms := shipped(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "base"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "base", "kustomization.yaml"), []byte("resources: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	NoMatch(Detect(ms, Inputs{Dir: dir}), &out)
	for _, want := range []string{
		"kustomize-argocd fits this folder's files. To look for the rest, run adopt with --kube-context CONTEXT --source NAME, NAME being the Argo CD Application",
		"kustomize-flux fits this folder's files. To look for the rest, run adopt with --kube-context CONTEXT --source NAME, NAME being the Flux Kustomization",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	NoMatch(Detect(ms, Inputs{Dir: t.TempDir()}), &out)
	if strings.Contains(out.String(), "To look for the rest") {
		t.Errorf("with no kustomization in the folder, the report still offers the flags:\n%s", out.String())
	}
}

// Live matching requires an explicit request, a full project link, and the
// packaged adapter. Detection itself reads only local files.
func TestLinkedProviderNeedsOptIn(t *testing.T) {
	for _, provider := range []struct{ name, file, full, partial string }{
		{"vercel", ".vercel/project.json", `{"projectId":"prj_fixture","orgId":"team_fixture"}`, `{"projectId":"prj_fixture"}`},
		{"unikraft", ".confighub-unikraft.json", `{"service":"ch-fixture","metro":"fra","image":"fixture","endpoint":"fixture"}`, `{"service":"ch-fixture"}`},
	} {
		t.Run(provider.name, func(t *testing.T) {
			checkLinkedProviderOptIn(t, provider.name, provider.file, provider.full, provider.partial)
		})
	}
}

func checkLinkedProviderOptIn(t *testing.T, name, file, fullJSON, partialJSON string) {
	t.Helper()
	m := byName(shipped(t), name)
	m.provider.Dir = t.TempDir()
	link := func(value string) string {
		return write(t, map[string]string{file: value, ".env.production": "EDGE_REGION=fra1\n"})
	}
	full := link(fullJSON)
	in := Inputs{Dir: full, Live: true}
	if Detect([]*Manifest{m}, in)[0].Matched {
		t.Fatal("live matched without the packaged adapter")
	}
	if err := os.WriteFile(filepath.Join(m.provider.Dir, name+"-delivery"), []byte("fixture"), 0755); err != nil {
		t.Fatal(err)
	}
	if !Detect([]*Manifest{m}, in)[0].Matched {
		t.Fatal("a linked app did not match after opt-in")
	}
	in.Dir = link(partialJSON)
	if Detect([]*Manifest{m}, in)[0].Matched {
		t.Fatal("live matched an incomplete project link")
	}
	if Detect([]*Manifest{m}, Inputs{Dir: full})[0].Matched {
		t.Fatal("live matched without opt-in")
	}
}
