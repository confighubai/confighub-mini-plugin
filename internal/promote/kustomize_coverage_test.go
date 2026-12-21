package promote

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Explicit native-hub coverage. The inventory and target are fixtures for a
// structural dry run; no claim that these public apps ran on a cluster.
// Clone pinned repositories first with examples/kustomize-coverage/fetch.py.
func TestPublicKustomizeRoundTripCoverage(t *testing.T) {
	input, pkg, output := os.Getenv("PRD_KUSTOMIZE_REPOS"), os.Getenv("PRD_LIVE_PACKAGE"), os.Getenv("PRD_KUSTOMIZE_RESULT")
	if input == "" || pkg == "" || output == "" {
		t.Skip("set PRD_KUSTOMIZE_REPOS, PRD_LIVE_PACKAGE and PRD_KUSTOMIZE_RESULT for public-repository coverage")
	}
	var repos []struct {
		Repository string `json:"repository"`
		Root       string `json:"root"`
		Adopt      string `json:"adopt"`
		Deploy     string `json:"deploy"`
		Expected   *bool  `json:"expected,omitempty"`
		Refusal    string `json:"refusal,omitempty"`
	}
	b, err := os.ReadFile(input)
	if err != nil || json.Unmarshal(b, &repos) != nil || len(repos) < 10 {
		t.Fatal("coverage needs at least ten pinned repositories")
	}
	// One input alone, for a run with a fault planted for that input.
	if only := os.Getenv("PRD_KUSTOMIZE_CASE"); only != "" {
		all := repos
		repos = nil
		for _, r := range all {
			if r.Repository == "fixture/"+only {
				repos = append(repos, r)
			}
		}
		if len(repos) != 1 {
			t.Fatalf("PRD_KUSTOMIZE_CASE names %q, which is not one of the inputs", only)
		}
	}
	home, _ := os.UserHomeDir()
	w, err := os.MkdirTemp(home, ".confighub-prd-coverage-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", filepath.Join(w, "cfg"))
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("PATH", filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	cub := filepath.Join(pkg, "bin/cub")
	run := func(args ...string) []byte {
		t.Helper()
		b, err := exec.Command(cub, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("fixture cub %v: %v %s", args, err, b)
		}
		return b
	}
	if b, err := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", os.Getenv("CUB_CONFIG")).CombinedOutput(); err != nil {
		t.Fatalf("fixture plugin: %v %s", err, b)
	}
	t.Cleanup(func() {
		b, err := exec.Command(cub, "mini", "uninstall", "--name", "coverage", "--delete-data").CombinedOutput()
		if err != nil {
			t.Errorf("cleanup: %v %s; retained %s", err, b, w)
			return
		}
		os.RemoveAll(w)
	})
	run("mini", "install", "--name", "coverage")
	context, err := os.ReadFile(filepath.Join(w, "cfg/servers/coverage/owner-context"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONTEXT", strings.TrimSpace(string(context)))
	// Real cub for adoption and every hub read. Only cluster wiring is a
	// fixture, as explicitly named in the result's limits.
	proxy := filepath.Join(w, "cub-proxy")
	targets := `[{"Space":{"Slug":"dh"},"Target":{"Slug":"target","Annotations":{"confighub.com/apps-space":"dh-argo-apps","confighub.com/cluster-controller":"argo"}}}]`
	script := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in\n*\"target list --space\"*) printf '%%s' '%s';;\n*) exec %q \"$@\";;\nesac\n", targets, cub)
	if err := os.WriteFile(proxy, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(proxy, "context", "get", "-o", "json").CombinedOutput(); err != nil {
		t.Fatalf("coverage adapter must pass a real read before any refusal is counted: %v %s", err, b)
	}
	results := []map[string]any{}
	seen := map[string]bool{}
	for i, r := range repos {
		if seen[r.Repository] {
			t.Fatal("duplicate repository " + r.Repository)
		}
		seen[r.Repository] = true
		row := map[string]any{"repository": r.Repository, "adopt_path": r.Adopt, "deploy_path": r.Deploy, "adopted": false, "dry_run_accepted": false}
		results = append(results, row)
		revision, err := git(r.Root, "rev-parse", "HEAD")
		if err != nil {
			row["refusal"] = err.Error()
			continue
		}
		row["revision"] = strings.TrimSpace(revision)
		app := fmt.Sprintf("public-%d", i+1)
		if err := Adopt(cub, []string{filepath.Join(r.Root, r.Adopt), "--name", app}); err != nil {
			row["refusal"] = "adopt: " + err.Error()
			continue
		}
		row["adopted"] = true
		docs, err := renderedKustomize(r.Root, filepath.Join(r.Root, r.Deploy))
		if err != nil {
			row["refusal"] = "render deployed path: " + err.Error()
			continue
		}
		refs := []string{}
		answers := map[string]string{}
		for _, doc := range docs {
			ref := refOf(doc)
			refs = append(refs, ref.Group+"/"+ref.Kind+"/"+ref.Namespace+"/"+ref.Name)
			if workloadKinds[ref.Kind] {
				ns := ref.Namespace
				if ns == "" {
					ns = "default"
				}
				answers[fmt.Sprintf("get %s.%s %s -n %s", strings.ToLower(ref.Kind), ref.Group, ref.Name, ns)] = jsonString(t, doc)
				// Pod identity is not claimed by this dry run. The live checks
				// exercise real identities on Argo CD and Flux separately.
				answers["get replicasets.apps -n "+ns] = `{"items":[]}`
				answers["get pods -n "+ns] = `{"items":[]}`
			}
		}
		a := gitApp("public", refs...)
		source := object(a, "spec")["source"].(map[string]any)
		url, err := git(r.Root, "remote", "get-url", "origin")
		if err != nil {
			row["refusal"] = err.Error()
			continue
		}
		source["repoURL"], source["path"], source["targetRevision"], source["kustomize"] = strings.TrimSpace(url), r.Deploy, "HEAD", map[string]any{}
		object(a, "spec")["destination"] = map[string]any{"namespace": "default"}
		object(a, "status")["sync"].(map[string]any)["revision"] = strings.TrimSpace(revision)
		answers["get applications.argoproj.io -A"] = jsonString(t, map[string]any{"items": []any{a, rootApp}})
		answers["get kustomizations.kustomize.toolkit.fluxcd.io -A"] = `!error: the server doesn't have a resource type "kustomizations"`
		kubectl, log := fake(t, "kubectl", answers)
		var out bytes.Buffer
		err = deployFromHub(proxy, kube{Kubectl: kubectl}, &out, []string{app, "--variant", "live", "--repo", r.Root, "--kube-context", "fixture", "--controller", "argocd", "--dry-run"})
		if err != nil {
			row["refusal"] = err.Error()
		} else {
			row["dry_run_accepted"] = true
		}
		if text := logOf(t, log); strings.Contains(text, " patch ") || strings.Contains(text, " apply ") {
			t.Fatal("coverage dry run changed its controller fixture")
		}
		row["output"] = out.String()
	}
	accepted, adopted := 0, 0
	for i, r := range results {
		if r["adopted"] == true {
			adopted++
		}
		if r["dry_run_accepted"] == true {
			accepted++
		}
		if repos[i].Expected != nil {
			r["expected_acceptance"] = *repos[i].Expected
			r["pass"] = (r["dry_run_accepted"] == true) == *repos[i].Expected
			// A refusal counts only when it is the refusal the input is there
			// to meet: refused for another reason, it was not handled.
			if want := repos[i].Refusal; want != "" {
				r["expected_refusal"] = want
				said, _ := r["refusal"].(string)
				r["pass"] = r["pass"] == true && strings.Contains(said, want)
			}
			if r["pass"] != true {
				t.Errorf("%s: expected acceptance %v, got %v: %v", repos[i].Repository, *repos[i].Expected, r["dry_run_accepted"], r["refusal"])
			}
		}
	}
	record := map[string]any{"work_package": "WP1", "repositories": results, "count": len(results), "adopted": adopted, "dry_run_accepted": accepted,
		"limits": []string{"Native unchanged hub and actual public repository content; synthetic controller inventory and target for structural dry runs.", "No public app was deployed; no pod continuity, actual controller render, approval or release publication is proved here.", "A gated Component also needs an explicitly approved change order before real publication."}}
	b, _ = json.MarshalIndent(record, "", "  ")
	if err := os.WriteFile(output, append(b, '\n'), 0644); err != nil {
		t.Fatal(err)
	}
}
