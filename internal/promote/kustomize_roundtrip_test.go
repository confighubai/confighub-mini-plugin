package promote

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

func TestDeployFromHubAcceptsAnExplicitChangeOrder(t *testing.T) {
	_, err := parseRoundTrip("deploy-from-hub", []string{"api", "--variant", "live", "--kube-context", "kind-test", "--change-order", "api-base/switch"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDeliveryOrderMustPinEveryCurrentUnit(t *testing.T) {
	for _, tc := range []struct {
		name string
		tag  string
		pins string
		want bool
	}{
		{"matching", "tag-1", `[{"Revision":{"RevisionNum":7}}]`, true},
		{"older approved revision", "tag-1", `[{"Revision":{"RevisionNum":6}}]`, false},
		{"missing unit", "tag-1", `[]`, false},
		{"no release boundary", "", `[]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cub, log := fake(t, "cub", map[string]string{
				"changeorder get switch --space api-base":        jsonString(t, map[string]any{"ChangeOrder": map[string]any{"ReleaseTagID": tc.tag}}),
				"unit list --space api-live":                     `[{"Unit":{"Slug":"app","HeadRevisionNum":7}}]`,
				"revision list app --space api-live --tag tag-1": tc.pins,
			})
			err := verifySwitchOrder(cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "test"}, "api-live", "api-base/switch")
			if (err == nil) != tc.want {
				t.Fatalf("got %v; wanted acceptance %v", err, tc.want)
			}
			if strings.Contains(logOf(t, log), "publish") || strings.Contains(logOf(t, log), "update") {
				t.Fatal("verification changed the hub")
			}
		})
	}
}

// A clean checkout of exactly the deployed revision is enough to verify a
// local overlay. Removing the old blanket refusal must not bypass rendering.
func TestDeployKustomizeVerifiesTheDeployedOverlay(t *testing.T) {
	needsRenderer(t)
	for _, changed := range []bool{false, true} {
		t.Run(map[bool]string{false: "matching", true: "changed overlay"}[changed], func(t *testing.T) {
			repo := t.TempDir()
			git1(t, repo, "init", "-q", "-b", "main")
			git1(t, repo, "config", "user.name", "test")
			git1(t, repo, "config", "user.email", "test@example.com")
			folder := filepath.Join(repo, "web")
			if err := os.MkdirAll(folder, 0755); err != nil {
				t.Fatal(err)
			}
			for name, data := range map[string]string{"kustomization.yaml": "resources: [web.yaml]\n", "web.yaml": webYAML} {
				if err := os.WriteFile(filepath.Join(folder, name), []byte(data), 0644); err != nil {
					t.Fatal(err)
				}
			}
			git1(t, repo, "add", ".")
			git1(t, repo, "commit", "-qm", "the overlay")
			git1(t, repo, "remote", "add", "origin", "git://host.docker.internal:19419/acme.git")
			// Adoption adds its own note without committing the person's app.
			if err := os.WriteFile(filepath.Join(repo, ".confighub-app"), []byte("web\n"), 0644); err != nil {
				t.Fatal(err)
			}
			app := gitApp("web-from-git", webResources...)
			app["status"].(map[string]any)["sync"].(map[string]any)["revision"] = git1(t, repo, "rev-parse", "HEAD")
			app["spec"].(map[string]any)["source"].(map[string]any)["kustomize"] = map[string]any{}
			if changed {
				if err := os.WriteFile(filepath.Join(folder, "web.yaml"), []byte(strings.Replace(webYAML, "replicas: 2", "replicas: 3", 1)), 0644); err != nil {
					t.Fatal(err)
				}
			}
			cub, cubLog, kubectl, kubeLog := setUp(t, []map[string]any{app}, "", webYAML)
			var out bytes.Buffer
			err := deployFromHub(cub, kube{Kubectl: kubectl}, &out, []string{"web", "--variant", "acme", "--kube-context", "kind-dh", "--repo", repo, "--dry-run"})
			if changed {
				if err == nil || !strings.Contains(err.Error(), "uncommitted") {
					t.Fatalf("changed overlay: %v", err)
				}
			} else if err != nil {
				t.Fatalf("matching overlay refused: %v\n%s", err, out.String())
			}
			for _, file := range []string{cubLog, kubeLog} {
				if log := logOf(t, file); strings.Contains(log, " patch ") || strings.Contains(log, " publish ") {
					t.Fatalf("dry run wrote: %s", log)
				}
			}
		})
	}
}

func TestKustomizeReturnPreservesTheBaseAndChecksItsPatches(t *testing.T) {
	needsRenderer(t)
	for _, generated := range []bool{false, true} {
		t.Run(map[bool]string{false: "ConfigMap", true: "hashed generator"}[generated], func(t *testing.T) {
			files := map[string]string{}
			for p, v := range kustomizeFixture {
				files[p] = v
			}
			if generated {
				files["base/kustomization.yaml"] = "resources: [deployment.yaml, service.yaml]\nconfigMapGenerator:\n- name: orders-config\n  literals: [LOG_LEVEL=info]\n"
				files["overlays/prod/kustomization.yaml"] = "namespace: orders\nresources: [../../base]\n"
			}
			repo := writeKustomizeFixture(t, files)
			git1(t, repo, "init", "-q", "-b", "main")
			git1(t, repo, "add", ".")
			git1(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "overlay")
			docs, err := renderedKustomize(repo, filepath.Join(repo, "overlays/prod"))
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range docs {
				if str(d, "kind") == "Deployment" {
					d["spec"].(map[string]any)["replicas"] = 5
				}
			}
			out := filepath.Join(t.TempDir(), "app.yaml")
			if err := os.WriteFile(out, marshalDocs(docs), 0600); err != nil {
				t.Fatal(err)
			}
			rec := deployRecord{GitPath: "overlays/prod", Kustomize: true}
			if _, err := returnKustomize(repo, rec, []string{out}, []byte("Five replicas for the sale\n"), true); err != nil {
				t.Fatal(err)
			}
			if dirty := git1(t, repo, "status", "--porcelain"); dirty != "" {
				t.Fatalf("dry run changed files: %s", dirty)
			}
			if _, err := returnKustomize(repo, rec, []string{out}, []byte("Five replicas for the sale\n"), false); err != nil {
				t.Fatal(err)
			}
			got, err := renderedKustomize(repo, filepath.Join(repo, "overlays/prod"))
			if err != nil {
				t.Fatal(err)
			}
			a, _ := configurationMap(docs)
			b, _ := configurationMap(got)
			if err := sameConfiguration(a, b); err != nil {
				t.Fatal(err)
			}
			for p, want := range files {
				if p == "overlays/prod/kustomization.yaml" {
					continue
				}
				b, _ := os.ReadFile(filepath.Join(repo, p))
				if string(b) != want {
					t.Errorf("changed unrelated %s", p)
				}
			}
			// A planted mismatch must fail the same comparator used before switch-back.
			for _, d := range got {
				if str(d, "kind") == "Deployment" {
					d["spec"].(map[string]any)["replicas"] = 99
				}
			}
			bad, _ := configurationMap(got)
			if sameConfiguration(a, bad) == nil {
				t.Fatal("judge accepted a planted mismatch")
			}
		})
	}
}

func TestKustomizeReturnRefusesUnreproducibleChangesWithoutWriting(t *testing.T) {
	needsRenderer(t)
	repo := writeKustomizeFixture(t, kustomizeFixture)
	git1(t, repo, "init", "-q", "-b", "main")
	git1(t, repo, "add", ".")
	git1(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "overlay")
	docs, err := renderedKustomize(repo, filepath.Join(repo, "overlays/prod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if str(d, "kind") == "Deployment" {
			d["metadata"].(map[string]any)["name"] = "different"
		}
	}
	p := filepath.Join(t.TempDir(), "changed.yaml")
	os.WriteFile(p, marshalDocs(docs), 0600)
	if _, err := returnKustomize(repo, deployRecord{GitPath: "overlays/prod"}, []string{p}, []byte("reason"), false); err == nil {
		t.Fatal("accepted changed identity")
	}
	if dirty := git1(t, repo, "status", "--porcelain"); dirty != "" {
		t.Fatalf("refusal changed files: %s", dirty)
	}
}

func TestKustomizeInputsCannotFetchOrLeaveTheCheckout(t *testing.T) {
	for _, source := range []string{"https://example.invalid/base", "github.com/example/base?ref=main", "../outside"} {
		t.Run(source, func(t *testing.T) {
			repo := t.TempDir()
			b, _ := json.Marshal(map[string]any{"resources": []string{source}})
			os.WriteFile(filepath.Join(repo, "kustomization.yaml"), b, 0644)
			if _, err := renderedKustomize(repo, repo); err == nil {
				t.Fatal("accepted remote or outside input")
			}
		})
	}
}

func TestKustomizeSecondaryInputsStayInsideTheCheckout(t *testing.T) {
	for _, source := range []string{
		"openapi: {path: https://example.invalid/schema.json}\n",
		"replacements: [{path: https://example.invalid/replacement.yaml}]\n",
		"configMapGenerator: [{name: cfg, env: https://example.invalid/settings}]\n",
	} {
		t.Run(source, func(t *testing.T) {
			repo := t.TempDir()
			os.WriteFile(filepath.Join(repo, "kustomization.yaml"), []byte(source), 0644)
			repo, _ = filepath.EvalSymlinks(repo)
			if err := localKustomize(repo, repo, map[string]bool{}); err == nil {
				t.Fatal("input validator accepted a remote secondary input")
			}
		})
	}
}

func TestAdoptValidatesInputsBeforeInvokingAnyRenderer(t *testing.T) {
	repo := t.TempDir()
	os.WriteFile(filepath.Join(repo, "kustomization.yaml"), []byte("resources: [https://example.invalid/base]\n"), 0644)
	bin := t.TempDir()
	marker := filepath.Join(bin, "called")
	for _, name := range []string{"kubectl", "kustomize"} {
		os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n/usr/bin/touch "+marker+"\nexit 1\n"), 0755)
	}
	t.Setenv("PATH", bin)
	if _, err := readKustomize(repo, false); err == nil {
		t.Fatal("remote input accepted")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("renderer was invoked before input validation")
	}
}

func TestAdoptRefusesTwoOverlaysMappedToOneCopy(t *testing.T) {
	files := map[string]string{}
	for p, v := range kustomizeFixture {
		files[p] = v
	}
	files["overlays/production/kustomization.yaml"] = "resources: [../../base]\n"
	if _, err := readKustomize(writeKustomizeFixture(t, files), false); err == nil || !strings.Contains(err.Error(), "both map to live") {
		t.Fatalf("ambiguous overlays: %v", err)
	}
}

func TestAdoptCarriesAnEnvironmentSpecificGeneratedConfigMap(t *testing.T) {
	needsRenderer(t)
	files := map[string]string{}
	for p, v := range kustomizeFixture {
		files[p] = v
	}
	files["base/kustomization.yaml"] = "resources: [deployment.yaml, service.yaml]\nconfigMapGenerator:\n- name: orders-config\n  literals: [LOG_LEVEL=info]\n"
	files["overlays/staging/kustomization.yaml"] = "namespace: orders-staging\nresources: [../../base]\nconfigMapGenerator:\n- name: orders-config\n  behavior: merge\n  literals: [LOG_LEVEL=debug]\n"
	files["overlays/prod/kustomization.yaml"] = "namespace: orders\nresources: [../../base]\n"
	k, err := readKustomize(writeKustomizeFixture(t, files), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(k.notCarried) > 0 {
		t.Fatalf("generated configuration lost: %v", k.notCarried)
	}
	hasName, hasData := false, false
	for _, f := range k.own["staging"].Fields {
		if f.Kind == "ConfigMap" && f.Path == "metadata.name" {
			hasName = true
		}
		if f.Kind == "ConfigMap" && f.Path == "data.LOG_LEVEL" && f.Value == "debug" {
			hasData = true
		}
	}
	if !hasName || !hasData {
		t.Fatalf("missing generated name or data: %v", k.own["staging"].Fields)
	}
}

// Explicit integration probe, isolated from the ordinary Go suite. It runs
// against the released, unchanged ConfigHub server and removes its own hub.
func TestGeneratedConfigMapAgainstReleasedServer(t *testing.T) {
	pkg := os.Getenv("PRD_LIVE_PACKAGE")
	if pkg == "" {
		t.Skip("set PRD_LIVE_PACKAGE for the isolated native-server probe")
	}
	checks := []map[string]any{}
	defer func() {
		if path := os.Getenv("PRD_SETUP_RESULT"); path != "" {
			b, _ := json.MarshalIndent(map[string]any{"work_package": "WP2", "scope": "native setup report and override regression only", "passed": !t.Failed(), "checks": checks, "limits": []string{"No agent benchmark, expert baseline or outside person.", "Pattern means the adopted Kustomize base's contents, not another upstream relationship."}}, "", "  ")
			if err := os.WriteFile(path, append(b, '\n'), 0644); err != nil {
				t.Error(err)
			}
		}
	}()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	work, err := os.MkdirTemp(home, ".confighub-prd-wp1-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", filepath.Join(work, "config"))
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("PATH", filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	cub := filepath.Join(pkg, "bin/cub")
	if b, e := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", os.Getenv("CUB_CONFIG")).CombinedOutput(); e != nil {
		t.Fatalf("fixture plugin setup: %v %s", e, b)
	}
	run := func(args ...string) []byte {
		t.Helper()
		b, e := exec.Command(cub, args...).CombinedOutput()
		if e != nil {
			t.Fatalf("cub %v: %v\n%s", args, e, b)
		}
		return b
	}
	t.Cleanup(func() {
		cmd := exec.Command(cub, "mini", "uninstall", "--name", "prd-wp1", "--delete-data")
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Errorf("own hub cleanup: %v %s; retained %s", e, b, work)
			return
		}
		os.RemoveAll(work)
	})
	run("mini", "install", "--name", "prd-wp1")
	context, err := os.ReadFile(filepath.Join(work, "config", "servers", "prd-wp1", "owner-context"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONTEXT", strings.TrimSpace(string(context)))
	files := map[string]string{}
	for p, v := range kustomizeFixture {
		files[p] = v
	}
	files["base/kustomization.yaml"] = "resources: [deployment.yaml, service.yaml]\nconfigMapGenerator:\n- name: orders-config\n  literals: [LOG_LEVEL=info]\n"
	files["overlays/staging/kustomization.yaml"] = "namespace: orders-staging\nresources: [../../base]\nconfigMapGenerator:\n- name: orders-config\n  behavior: merge\n  literals: [LOG_LEVEL=debug]\n"
	files["overlays/prod/kustomization.yaml"] = "namespace: orders\nresources: [../../base]\n"
	repo := writeKustomizeFixture(t, files)
	if err := Adopt(cub, []string{repo, "--name", "orders"}); err != nil {
		t.Fatal(err)
	}
	got, err := documents(run("unit", "data", "--space", "orders-staging", "app"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := renderedKustomize(repo, filepath.Join(repo, "overlays/staging"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := configurationMap(want)
	if err != nil {
		t.Fatal(err)
	}
	b, err := configurationMap(got)
	if err != nil {
		t.Fatal(err)
	}
	if err := sameConfiguration(a, b); err != nil {
		t.Fatal(err)
	}
	// WP2: an expert changes native policy, a protected value and the
	// upstream pattern. Later mini operations must preserve all three.
	run("changeworkflow", "update", "--space", "workflows", "orders-live-approval", "--attestation-prerequisite-max-age", "approval=24h")
	run("function", "set", "--space", "orders-staging", "--resource", "Deployment/orders-staging/orders", "--toolchain", "Kubernetes/YAML", "--protect", "--change-desc", "Expert keeps four staging replicas", "--", "set-replicas", "4")
	// A Kustomize app's base is its pattern. This is a change to that
	// pattern's contents, not reassignment to another upstream Unit.
	run("function", "set", "--space", "orders-base", "--resource", "Deployment/orders", "--toolchain", "Kubernetes/YAML", "--protect", "--change-desc", "Expert's base pattern", "--", "set-env", "orders", "EXPERT_PATTERN=yes")
	c := cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: os.Getenv("CUB_CONTEXT")}
	beforeRule, err := c.Object("ChangeWorkflow", "changeworkflow", "get", "orders-live-approval", "--space", "workflows")
	if err != nil {
		t.Fatal(err)
	}
	beforeBase := run("unit", "data", "app", "--space", "orders-base")
	if !bytes.Contains(beforeBase, []byte("EXPERT_PATTERN")) || cubclient.String(beforeRule, "Hash") == "" {
		t.Fatal("expert baseline has no changed pattern or workflow hash")
	}
	if err := Set(cub, []string{"orders", "container-image", "orders", "registry.k8s.io/pause:3.10", "--variant", "staging", "--change-desc", "WP2 later mini change, keep expert choices"}); err != nil {
		t.Fatal(err)
	}
	if err := RequireApproval(cub, []string{"orders", "--variant", "live"}, false); err != nil {
		t.Fatal(err)
	}
	afterRule, err := c.Object("ChangeWorkflow", "changeworkflow", "get", "orders-live-approval", "--space", "workflows")
	if err != nil {
		t.Fatal(err)
	}
	afterBase := run("unit", "data", "app", "--space", "orders-base")
	if cubclient.String(beforeRule, "Hash") != cubclient.String(afterRule, "Hash") {
		t.Fatal("mini reset the expert approval rule")
	}
	checks = append(checks, map[string]any{"check": "expert approval rule hash survives later mini commands", "pass": true})
	if !bytes.Equal(beforeBase, afterBase) {
		t.Fatal("mini reset the expert pattern")
	}
	checks = append(checks, map[string]any{"check": "expert base pattern contents survive later mini commands", "pass": true})
	current, err := documents(run("unit", "data", "app", "--space", "orders-staging"))
	if err != nil {
		t.Fatal(err)
	}
	kept := false
	for _, doc := range current {
		replicas, integer := at(doc, "spec", "replicas").(int)
		if str(doc, "kind") == "Deployment" && integer && replicas == 4 {
			kept = true
		}
	}
	if !kept {
		t.Fatal("mini reset the expert protected value")
	}
	checks = append(checks, map[string]any{"check": "expert protected replicas survive an unrelated mini change", "pass": true})
	report, err := readSetupReport(c, "orders")
	if err != nil || !report.WorkflowRequired || len(report.Copies) != 3 {
		t.Fatalf("native setup report: %+v %v", report, err)
	}
	checks = append(checks, map[string]any{"check": "fresh setup report reads the native component and copies", "pass": true})
}

// An agent or a person adopts from inside the repository, as "cub mini adopt .".
// The boundary check must read a relative folder as the same place.
func TestKustomizeBoundaryAcceptsARelativeFolder(t *testing.T) {
	repo := writeKustomizeFixture(t, kustomizeFixture)
	root, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	if err := localKustomize(root, filepath.Join(".", "overlays/prod"), map[string]bool{}); err != nil {
		t.Fatalf("a relative folder inside the checkout was refused: %v", err)
	}
}
