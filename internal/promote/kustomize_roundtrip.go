package promote

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// Include the order and approval of the OCI release the controller reported.
// Field blame can still name the base revision that authored a value, with
// no approval in that value's chain. Never attribute a different release's
// approval to the returned configuration.
func kustomizeReleaseApproval(c cubclient.Client, changes []byte, space, revision string) []byte {
	if _, digest, ok := strings.Cut(revision, "@"); ok {
		revision = digest
	}
	if !strings.HasPrefix(revision, "sha256:") {
		return changes
	}
	releases, err := rows(c, "release", "list", "--space", space)
	if err != nil {
		return changes
	}
	var latest int
	var orderID string
	for _, row := range releases {
		r := unwrapped(row, "Release")
		published, _ := r["Published"].(bool)
		if n := cubclient.Number(r, "ReleaseNum"); published && n > latest && cubclient.String(r, "ManifestDigest") == revision {
			latest, orderID = n, cubclient.String(r, "ChangeOrderID")
		}
	}
	if orderID == "" {
		return changes
	}
	co, err := c.Object("ChangeOrder", "changeorder", "get", orderID)
	if err != nil {
		return changes
	}
	base, slug := cubclient.String(co, "SpaceSlug"), cubclient.String(co, "Slug")
	if base == "" || slug == "" {
		return changes
	}
	order := base + "/" + slug
	if approval := approvedBy(c, order, userNames(c, nil)); approval != "" {
		return fmt.Appendf(changes, "\n## OCI release observed before return to Git\n\nRelease %d (`%s`) from change order `%s` was %s.\n",
			latest, revision, order, approval)
	}
	return changes
}

func kustomizationFile(dir string) string {
	for _, name := range []string{"kustomization.yaml", "kustomization.yml", "Kustomization"} {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

// Reject remote inputs, plugins and files outside this checkout before invoking
// a renderer. The renderer is never permitted to fetch a different base.
func localKustomize(repo, dir string, seen map[string]bool) error {
	// A folder named relative to where the command runs, such as ".", is
	// the same place as its absolute path.
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(repo, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("Kustomize input leaves the checkout: %s", dir)
	}
	if seen[real] {
		return nil
	}
	seen[real] = true
	kf := kustomizationFile(real)
	if kf == "" {
		return fmt.Errorf("%s has no Kustomization", real)
	}
	b, err := os.ReadFile(kf)
	if err != nil {
		return err
	}
	var k map[string]any
	if err = yaml.Unmarshal(b, &k); err != nil {
		return err
	}
	// The file as the person names it, for a refusal that says where to look.
	named := kf
	if r, err := filepath.Rel(repo, kf); err == nil {
		named = r
	}
	var inputs []string
	for _, field := range []string{"helmCharts", "helmGlobals", "generators", "transformers", "validators"} {
		if k[field] != nil {
			// Kustomize's own transformers and generators, configured in
			// files of the checkout, render from nothing but those files.
			if files, ok := builtinOnly(real, k[field]); ok && (field == "transformers" || field == "generators") {
				inputs = append(inputs, files...)
				continue
			}
			return fmt.Errorf("Kustomize %s is outside this round trip: %s sets it, and nothing but the files of the checkout is rendered. Render what it makes into files that resources names, and take %s out", field, named, field)
		}
	}
	if p := str(k, "openapi", "path"); p != "" {
		inputs = append(inputs, p)
	}
	for _, replacement := range list(k, "replacements") {
		if p := str(replacement, "path"); p != "" {
			inputs = append(inputs, p)
		}
	}
	for _, field := range []string{"resources", "bases", "components", "configurations", "crds"} {
		for _, v := range list(k, field) {
			inputs = append(inputs, text(v))
		}
	}
	for _, field := range []string{"patches", "patchesStrategicMerge", "patchesJson6902"} {
		for _, v := range list(k, field) {
			if p := str(v, "path"); p != "" {
				inputs = append(inputs, p)
			} else if s, ok := v.(string); ok && !strings.Contains(s, "\n") {
				inputs = append(inputs, s)
			}
		}
	}
	for _, field := range []string{"configMapGenerator", "secretGenerator"} {
		for _, generator := range list(k, field) {
			if p := str(generator, "env"); p != "" {
				inputs = append(inputs, p)
			}
			for _, p := range list(generator, "envs") {
				inputs = append(inputs, text(p))
			}
			for _, p := range list(generator, "files") {
				_, file, has := strings.Cut(text(p), "=")
				if !has {
					file = text(p)
				}
				inputs = append(inputs, file)
			}
		}
	}
	for _, p := range inputs {
		if p == "" || filepath.IsAbs(p) || strings.Contains(p, "://") || strings.Contains(p, "?") {
			return fmt.Errorf("remote or invalid Kustomize input %q is outside this round trip: %s names it, and nothing is fetched to render an app. Copy it into the checkout and name the copy", p, named)
		}
		file, err := filepath.EvalSymlinks(filepath.Join(real, p))
		if err != nil {
			return err
		}
		r, err := filepath.Rel(repo, file)
		if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return fmt.Errorf("Kustomize input leaves the checkout: %s", p)
		}
		st, err := os.Stat(file)
		if err != nil {
			return err
		}
		if st.IsDir() {
			if err := localKustomize(repo, file, seen); err != nil {
				return err
			}
		}
	}
	return nil
}

// builtinOnly says whether every entry of a kustomization's transformers or
// generators is a file of Kustomize's own built-in kinds, configured by its
// own fields: apiVersion builtin, and no path, file or env to read. It returns
// the files, to be checked as the other inputs are, inside the checkout.
func builtinOnly(dir string, entries any) ([]string, bool) {
	list, ok := entries.([]any)
	if !ok || len(list) == 0 {
		return nil, false
	}
	var files []string
	for _, e := range list {
		p, ok := e.(string)
		if !ok || p == "" || strings.Contains(p, "\n") || strings.Contains(p, "://") || filepath.IsAbs(p) {
			return nil, false
		}
		b, err := os.ReadFile(filepath.Join(dir, p))
		if err != nil {
			return nil, false
		}
		docs, err := documents(b)
		if err != nil || len(docs) == 0 {
			return nil, false
		}
		for _, d := range docs {
			if d["apiVersion"] != "builtin" {
				return nil, false
			}
			for _, reads := range []string{"path", "files", "envs", "env"} {
				if d[reads] != nil {
					return nil, false
				}
			}
		}
		files = append(files, p)
	}
	return files, true
}

func renderedKustomize(repo, folder string) ([]map[string]any, error) {
	var err error
	repo, err = filepath.EvalSymlinks(repo)
	if err != nil {
		return nil, err
	}
	if err := localKustomize(repo, folder, map[string]bool{}); err != nil {
		return nil, err
	}
	b, why := journal.RenderKustomize(folder)
	if why != "" {
		return nil, fmt.Errorf("Kustomize build: %s", why)
	}
	return documents(b)
}

func configurationMap(docs []map[string]any) (map[objRef]map[string]any, error) {
	out := map[objRef]map[string]any{}
	for _, doc := range docs {
		// Strip only ConfigHub's own top-level origin marker, not app fields.
		canonical([]map[string]any{doc})
		r := refOf(doc)
		if r.Kind == "" || r.Name == "" {
			return nil, fmt.Errorf("rendered object has no kind or name")
		}
		if out[r] != nil {
			return nil, fmt.Errorf("duplicate rendered object %s", r)
		}
		out[r] = doc
	}
	return out, nil
}

func sameConfiguration(left, right map[objRef]map[string]any) error {
	refs := []objRef{}
	for r := range left {
		refs = append(refs, r)
	}
	for r := range right {
		if left[r] == nil {
			refs = append(refs, r)
		}
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].String() < refs[j].String() })
	for _, r := range refs {
		if left[r] == nil || right[r] == nil {
			return fmt.Errorf("rendered object set differs at %s", r)
		}
		a, _ := json.Marshal(left[r])
		b, _ := json.Marshal(right[r])
		if !bytes.Equal(a, b) {
			la, lb := map[string]any{}, map[string]any{}
			leaves(left[r], "", la)
			leaves(right[r], "", lb)
			keys := []string{}
			for k := range la {
				keys = append(keys, k)
			}
			for k := range lb {
				if _, ok := la[k]; !ok {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			for _, key := range keys {
				a, oka := la[key]
				b, okb := lb[key]
				if oka != okb || scalarText(a) != scalarText(b) {
					return fmt.Errorf("rendered configuration differs at %s: %s", r, unescapePath(key))
				}
			}
			return fmt.Errorf("rendered configuration differs at %s (object structure)", r)
		}
	}
	return nil
}

// Record only what changed, rather than freezing the entire rendered resource
// into an overlay. Lists with stable positions are compared element by element.
func jsonChanges(before, after any, path string) []map[string]any {
	a, _ := json.Marshal(before)
	b, _ := json.Marshal(after)
	if bytes.Equal(a, b) {
		return nil
	}
	if left, ok := before.(map[string]any); ok {
		if right, ok := after.(map[string]any); ok {
			keys := []string{}
			for k := range left {
				keys = append(keys, k)
			}
			for k := range right {
				if _, has := left[k]; !has {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			var out []map[string]any
			for _, k := range keys {
				p := path + "/" + strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1")
				old, had := left[k]
				value, has := right[k]
				switch {
				case !has:
					out = append(out, map[string]any{"op": "remove", "path": p})
				case !had:
					out = append(out, map[string]any{"op": "add", "path": p, "value": value})
				default:
					out = append(out, jsonChanges(old, value, p)...)
				}
			}
			return out
		}
	}
	if left, ok := before.([]any); ok {
		if right, ok := after.([]any); ok && len(left) == len(right) {
			stable := true
			for i := range left {
				if str(left[i], "name") != str(right[i], "name") {
					stable = false
				}
			}
			if stable {
				var out []map[string]any
				for i := range left {
					out = append(out, jsonChanges(left[i], right[i], fmt.Sprintf("%s/%d", path, i))...)
				}
				return out
			}
		}
	}
	return []map[string]any{{"op": "replace", "path": path, "value": after}}
}

func verifyKustomizeCheckout(dir string, d deployer, held map[objRef]map[string]any) (bool, error) {
	if dir == "" {
		return false, fmt.Errorf("a Kustomize source requires --repo DIR to verify the exact deployed overlay")
	}
	repo, err := gitTop(dir)
	if err != nil {
		return false, err
	}
	repo, err = filepath.EvalSymlinks(repo)
	if err != nil {
		return false, err
	}
	folder := filepath.Join(repo, filepath.FromSlash(d.GitPath))
	if kustomizationFile(folder) == "" {
		return false, nil
	}
	if d.Controller == "argocd" && len(object(d.source, "kustomize")) > 0 {
		return false, fmt.Errorf("controller-side source.kustomize overrides are outside this round trip")
	}
	if d.Revision == "" {
		return false, fmt.Errorf("the controller reports no deployed Git revision")
	}
	rec := deployRecord{GitURL: d.GitURL, GitPath: d.GitPath, Branch: d.Branch, Revision: d.Revision}
	if _, err := sameRepository(repo, rec); err != nil {
		return false, err
	}
	if dirty, err := git(repo, "status", "--porcelain", "--", ".", ":(exclude)**/.confighub-app", ":(exclude).confighub-app"); err != nil || dirty != "" {
		return false, fmt.Errorf("the Kustomize checkout has uncommitted changes; nothing was changed")
	}
	head, err := git(repo, "rev-parse", "HEAD")
	if err != nil || strings.TrimSpace(head) != d.Revision {
		return false, fmt.Errorf("the checkout is not at the controller's deployed revision %s", d.Revision)
	}
	docs, err := renderedKustomize(repo, folder)
	if err != nil {
		return false, err
	}
	built, err := configurationMap(docs)
	if err != nil {
		return false, err
	}
	if err := sameConfiguration(built, held); err != nil {
		return false, err
	}
	return true, nil
}

// Prepare and render in a disposable copy. Do not touch the person's checkout
// until the return overlay produces exactly the hub's configuration.
func returnKustomize(repo string, rec deployRecord, files []string, changes []byte, dry bool) ([]string, error) {
	tmp, err := os.MkdirTemp("", "kustomize-return-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	cmd := exec.Command("git", "clone", "--quiet", "--no-hardlinks", repo, tmp)
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("prepare return checkout: %w", err)
	}
	folder := filepath.Join(tmp, filepath.FromSlash(rec.GitPath))
	docs, err := renderedKustomize(tmp, folder)
	if err != nil {
		return nil, err
	}
	before, err := configurationMap(docs)
	if err != nil {
		return nil, err
	}
	var wanted []map[string]any
	for _, file := range files {
		b, e := os.ReadFile(file)
		if e != nil {
			return nil, e
		}
		ds, e := documents(b)
		if e != nil {
			return nil, e
		}
		wanted = append(wanted, ds...)
	}
	after, err := configurationMap(wanted)
	if err != nil {
		return nil, err
	}
	if len(before) != len(after) {
		return nil, fmt.Errorf("Kustomize return would change the object set; hub delivery is unchanged")
	}
	kf := kustomizationFile(folder)
	b, err := os.ReadFile(kf)
	if err != nil {
		return nil, err
	}
	var k map[string]any
	if err = yaml.Unmarshal(b, &k); err != nil {
		return nil, err
	}
	patches := list(k, "patches")
	// Kustomize patches a resource before this kustomization's own
	// namePrefix and nameSuffix rename it, so a patch names it as it was.
	own := renaming{}
	own.prefix, _ = k["namePrefix"].(string)
	own.suffix, _ = k["nameSuffix"].(string)
	refs := []objRef{}
	for r := range after {
		refs = append(refs, r)
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].String() < refs[j].String() })
	for _, r := range refs {
		if before[r] == nil {
			return nil, fmt.Errorf("Kustomize return changes object identity %s", r)
		}
		a, _ := json.Marshal(before[r])
		b, _ := json.Marshal(after[r])
		if bytes.Equal(a, b) {
			continue
		}
		if r.Kind == "Secret" {
			return nil, fmt.Errorf("Kustomize return cannot copy a Secret")
		}
		patch, _ := json.Marshal(jsonChanges(before[r], after[r], ""))
		group, version, _ := strings.Cut(str(after[r], "apiVersion"), "/")
		if version == "" {
			version = group
			group = ""
		}
		patches = append(patches, map[string]any{"target": map[string]any{"group": group, "version": version, "kind": r.Kind, "name": regexp.QuoteMeta(own.original(r.Name))}, "patch": string(patch)})
	}
	k["patches"] = patches
	b, err = yaml.Marshal(k)
	if err != nil {
		return nil, err
	}
	if err = os.WriteFile(kf, b, 0644); err != nil {
		return nil, err
	}
	verified, err := renderedKustomize(tmp, folder)
	if err != nil {
		return nil, fmt.Errorf("return overlay cannot be built: %w", err)
	}
	check, err := configurationMap(verified)
	if err != nil {
		return nil, err
	}
	if err = sameConfiguration(check, after); err != nil {
		return nil, fmt.Errorf("return overlay does not reproduce the hub: %w", err)
	}
	if dry {
		return []string{filepath.Base(kf), "CHANGES.md"}, nil
	}
	// Only these two files change. Base files and other overlays stay as they are.
	dst := filepath.Join(repo, rec.GitPath, filepath.Base(kf))
	if err = os.WriteFile(dst, b, 0644); err != nil {
		return nil, err
	}
	if err = os.WriteFile(filepath.Join(repo, rec.GitPath, "CHANGES.md"), changes, 0644); err != nil {
		return nil, err
	}
	return []string{filepath.Base(kf), "CHANGES.md"}, nil
}
