package promote

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestEveryStarterKeepsTheContract runs the starter check, as a starter's
// author runs it, on every file in starters/: the loader, the test worlds
// and the contract on a hub, with its two planted faults. Each must pass.
// STARTER_LIVE_PACKAGE names an unpacked experimental package.
func TestEveryStarterKeepsTheContract(t *testing.T) {
	pkg := os.Getenv("STARTER_LIVE_PACKAGE")
	if pkg == "" {
		t.Skip("set STARTER_LIVE_PACKAGE to an unpacked package for the starter contract")
	}
	files, _ := filepath.Glob(filepath.Join("..", "..", "starters", "*.yaml"))
	if len(files) == 0 {
		t.Fatal("no starters")
	}
	check, _ := filepath.Abs(filepath.Join("..", "..", "examples", "starter-check", "check"))
	results := map[string]any{}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".yaml")
		out := filepath.Join(t.TempDir(), name+".json")
		args := []string{"-I", check, f, "--package", pkg, "--json", out}
		if name == "temporal-worker" || name == "unikraft" {
			args = append(args, "--check-addon")
		}
		cmd := exec.Command("python3", args...)
		cmd.Env = withoutCub()
		said, err := cmd.CombinedOutput()
		var r map[string]any
		b, _ := os.ReadFile(out)
		json.Unmarshal(b, &r)
		if err != nil {
			t.Errorf("%s does not keep the contract: %v\n%s", name, err, said)
		}
		results[name] = r
	}
	starterRecord(t, "contract", results)
}

func withoutCub() []string {
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "CUB_") {
			env = append(env, e)
		}
	}
	return env
}

// TestAKustomizeUploadKeepsTheStartersAnnotations answers whether a later
// cub mini upload from the checkout keeps the annotations a manifest starter
// set, which the hub holds and the repository does not. The app is
// connected with the kustomize-argocd starter (its Argo CD source answered
// by a stand-in kubectl), the person changes a value in the staging overlay
// and uploads. The annotations must still be on every resource of the base
// and staging; with one taken out of staging, as an upload that dropped it
// would leave it, the same check must fail. What the upload did with the
// person's change is recorded.
func TestAKustomizeUploadKeepsTheStartersAnnotations(t *testing.T) {
	pkg := os.Getenv("STARTER_LIVE_PACKAGE")
	if pkg == "" {
		t.Skip("set STARTER_LIVE_PACKAGE to an unpacked package for the Kustomize upload")
	}
	kubectl, err := exec.LookPath("kubectl")
	if err != nil {
		t.Skip("needs kubectl, for kustomize")
	}
	home, _ := os.UserHomeDir()
	work, err := os.MkdirTemp(home, ".confighub-mini-ku-")
	if err != nil {
		t.Fatal(err)
	}
	owner := ""
	h := liveHub{t: t, cub: filepath.Join(pkg, "bin/cub"), config: filepath.Join(work, "cfg"), owner: &owner}
	bin := filepath.Join(work, "bin")
	os.MkdirAll(bin, 0o700)
	os.WriteFile(filepath.Join(bin, "kubectl"), []byte("#!/bin/sh\ncase \"$*\" in\n  *\"get applications.argoproj.io\"*) echo '{\"items\":[{\"kind\":\"Application\",\"metadata\":{\"name\":\"orders\",\"namespace\":\"argocd\"},\"spec\":{\"source\":{\"repoURL\":\"https://git.example.invalid/orders.git\"}}}]}'; exit 0;;\nesac\nexec "+kubectl+" \"$@\"\n"), 0o700)
	t.Setenv("CUB_CONFIG", h.config)
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	if b, e := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", h.config).CombinedOutput(); e != nil {
		t.Fatalf("plugin: %v %s", e, b)
	}
	t.Cleanup(func() {
		if out, err := h.as("", "mini", "uninstall", "--name", "ku", "--delete-data"); err != nil {
			t.Errorf("hub cleanup: %v %s; kept %s", err, out, work)
			return
		}
		os.RemoveAll(work)
	})
	h.run("mini", "install", "--name", "ku", "--use")
	b, err := os.ReadFile(filepath.Join(h.config, "servers", "ku", "owner-context"))
	if err != nil {
		t.Fatal(err)
	}
	owner = strings.TrimSpace(string(b))
	t.Setenv("CUB_CONTEXT", owner)
	files := map[string]string{}
	for p, v := range kustomizeFixture {
		files[p] = v
	}
	repo := filepath.Join(work, "orders")
	for p, body := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(repo, p)), 0o700)
		os.WriteFile(filepath.Join(repo, p), []byte(body), 0o600)
	}
	git := func(args ...string) {
		if b, e := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); e != nil {
			t.Fatalf("git %v: %v %s", args, e, b)
		}
	}
	git("init", "-q", "-b", "main")
	git("add", ".")
	git("-c", "user.name=p", "-c", "user.email=p@example.invalid", "commit", "-qm", "app")
	notes := filepath.Join(work, "notes")
	os.MkdirAll(notes, 0o700)
	starters, _ := filepath.Abs(filepath.Join("..", "..", "starters"))
	t.Setenv("CUB_MINI_STARTERS", starters)
	var said string
	said = capture(t, func() {
		err = Adopt(h.cub, []string{repo, "--name", "orders", "--kube-context", "standin", "--source", "orders", "--note-dir", notes})
	})
	if err != nil {
		t.Fatalf("adopt: %v\n%s", err, said)
	}
	annotations := func(space string) (resources int, missing []string) {
		docs, err := documents([]byte(h.run("unit", "data", "app", "--space", space)))
		if err != nil {
			t.Fatal(err)
		}
		for _, doc := range docs {
			resources++
			held, _ := at(doc, "metadata", "annotations").(map[string]any)
			for _, k := range []string{"argocd.argoproj.io/sync-options", "argocd.argoproj.io/compare-options", "argocd.argoproj.io/sync-wave"} {
				if _, ok := held[k]; !ok {
					missing = append(missing, space+": "+str(doc, "kind")+"/"+str(doc, "metadata", "name")+" "+k)
				}
			}
		}
		return resources, missing
	}
	kept := func() []string {
		var all []string
		for _, s := range []string{"orders-base", "orders-staging"} {
			_, m := annotations(s)
			all = append(all, m...)
		}
		return all
	}
	if m := kept(); len(m) > 0 {
		t.Fatalf("the starter's annotations are not all there after adopt: %v", m)
	}
	overlay := filepath.Join(repo, "overlays/staging/configmap.yaml")
	b, _ = os.ReadFile(overlay)
	os.WriteFile(overlay, []byte(strings.Replace(string(b), "LOG_LEVEL: debug", "LOG_LEVEL: trace", 1)), 0o600)
	git("-c", "user.name=p", "-c", "user.email=p@example.invalid", "commit", "-qam", "trace")
	upload, uerr := h.as("", "mini", "upload", repo, "--component", "orders", "--change-desc", "Trace logging in staging for one test")
	staging := h.run("unit", "data", "app", "--space", "orders-staging")
	took := strings.Contains(staging, "LOG_LEVEL: trace")
	after := kept()
	if uerr != nil || !took {
		t.Errorf("an upload from the checkout did not take the person's change to staging: %v\n%s", uerr, upload)
	}
	if len(after) > 0 {
		t.Errorf("an upload from the checkout dropped the starter's annotations: %v\n%s", after, upload)
	}
	// Planted: an annotation taken out of staging, as an upload that did not
	// keep it would leave it. The same check must fail.
	h.run("function", "set", "--space", "orders-staging", "--unit", "app", "--toolchain", "Kubernetes/YAML", "--change-desc", "planted: an annotation dropped",
		"--", "delete-path", "v1/ConfigMap", "metadata.annotations.argocd~1argoproj~1io/sync-wave")
	planted := kept()
	if len(planted) == 0 {
		t.Errorf("with an annotation taken out of staging, the check still passes")
	}
	starterRecord(t, "kustomize_upload", map[string]any{
		"annotations_kept_after_upload": len(after) == 0, "upload_exit_ok": uerr == nil, "upload_took_the_persons_change": took,
		"upload_said": strings.TrimSpace(upload), "planted_annotation_dropped_found": planted})
}
