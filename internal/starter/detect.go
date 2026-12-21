package starter

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// The most a presence test reads: a key's file of up to 1 MiB, and a
// folder of up to 10,000 entries for a pattern. Past either, the test does
// not hold, and says why, rather than reading on.
const (
	maxKeyFile   = 1 << 20
	maxListedDir = 10000
)

// Inputs is what detection may read: the app's folder, and, only where a
// manifest asks for one, a cluster's Git source or a provider's stand-in.
type Inputs struct {
	Dir string
	// KubeContext and Source name the cluster and the GitOps source that
	// deploys the app on it, for a manifest that looks for one.
	KubeContext, Source string
	// GitOpsController limits detection when a planner selected a controller.
	GitOpsController string
	// GitOpsPath is the source path in the selected plan.
	GitOpsPath string
	// ProviderRoot is a marked provider stand-in, for a manifest that looks
	// for a provider.
	ProviderRoot string
	// Live selects a linked live provider.
	Live bool
	// Where asks the hub whether a where condition holds over a facts
	// document. Nil means there is no hub to ask.
	Where func(expr string, facts []byte) (bool, error)
	// Kubectl runs kubectl; tests give their own. Nil runs kubectl.
	Kubectl func(args ...string) ([]byte, error)
}

// Match is one starter and whether each of its presence tests held.
type Match struct {
	Starter *Manifest
	Matched bool
	// Found is what each test that held found; Missing what each other
	// test did not.
	Found, Missing []string
}

// Detect runs each starter's presence tests against the app. It reads only
// the paths a manifest names, and the cluster or provider only when a
// manifest asks for one.
func Detect(starters []*Manifest, in Inputs) []Match {
	var out []Match
	for _, m := range starters {
		out = append(out, detectOne(m, in))
	}
	return out
}

func detectOne(m *Manifest, in Inputs) Match {
	r := Match{Starter: m, Matched: true}
	fail := func(format string, args ...any) {
		r.Matched = false
		r.Missing = append(r.Missing, fmt.Sprintf(format, args...))
	}
	ok := func(format string, args ...any) { r.Found = append(r.Found, fmt.Sprintf(format, args...)) }
	if in.Live && m.provider == nil {
		fail("the starter has no linked provider")
	}
	for _, f := range m.LooksFor.Files {
		if present(in.Dir, f) {
			ok("%s is there", f)
		} else {
			fail("no %s", f)
		}
	}
	if len(m.LooksFor.AnyFile) > 0 {
		var found string
		for _, f := range m.LooksFor.AnyFile {
			if present(in.Dir, f) {
				found = f
				break
			}
		}
		if found != "" {
			ok("%s is there", found)
		} else {
			fail("none of %s", strings.Join(m.LooksFor.AnyFile, ", "))
		}
	}
	for _, p := range m.LooksFor.FilesMatching {
		if why, found := matching(in.Dir, p); found {
			ok("%s", why)
		} else {
			fail("%s", why)
		}
	}
	if m.LooksFor.Where != "" {
		if why, found := detectWhere(m, in); found {
			ok("%s", why)
		} else {
			fail("%s", why)
		}
	}
	for _, f := range m.LooksFor.Absent {
		if absent(in.Dir, f) || plantedIs("absent-ignored") {
			ok("%s is absent", f)
		} else {
			fail("%s is there", f)
		}
	}
	for _, k := range m.LooksFor.Keys {
		if why, found := keySet(in.Dir, k); found {
			ok("%s", why)
		} else {
			fail("%s", why)
		}
	}
	if k := m.LooksFor.Provider; k != "" {
		if why, found := providerLinked(m, in); found {
			ok("%s", why)
		} else {
			fail("%s", why)
		}
	}
	if k := m.LooksFor.GitOps; k != "" {
		if why, found := gitopsSource(k, in); found {
			ok("%s", why)
		} else {
			fail("%s", why)
		}
	}
	return r
}

// present says whether a file the manifest names is in the folder, as a
// regular file whose real path stays inside the folder: a link that leads
// out of it is not present.
func present(dir, rel string) bool {
	if plantedIs("files-always-present") {
		return true
	}
	if leavesFolder(rel) {
		return false
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	p := filepath.Join(root, filepath.FromSlash(rel))
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	if !plantedIs("follow-links-out") {
		if within, err := filepath.Rel(root, real); err != nil || within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) {
			return false
		}
	}
	info, err := os.Stat(real)
	return err == nil && info.Mode().IsRegular()
}

// absent says whether nothing at all is at a path in the folder: no file,
// folder or link, not even one that leads nowhere.
func absent(dir, rel string) bool {
	if leavesFolder(rel) {
		return false
	}
	_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	return os.IsNotExist(err)
}

// matching looks for a file whose name matches a simple pattern, in the
// one folder the pattern names, reading at most maxListedDir entries.
// Each match must be present as present says: a regular file inside the
// folder.
func matching(dir, pattern string) (string, bool) {
	if plantedIs("pattern-ignored") {
		return pattern + " matches", true
	}
	if leavesFolder(pattern) {
		return fmt.Sprintf("%s is not a pattern inside the folder", pattern), false
	}
	sub, last := path.Split(pattern)
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Sprintf("nothing matches %s", pattern), false
	}
	folder, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(sub)))
	if err != nil {
		return fmt.Sprintf("nothing matches %s", pattern), false
	}
	if within, err := filepath.Rel(root, folder); (err != nil || within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator))) && !plantedIs("follow-links-out") {
		return fmt.Sprintf("nothing matches %s: %s leads out of the folder", pattern, strings.TrimSuffix(sub, "/")), false
	}
	f, err := os.Open(folder)
	if err != nil {
		return fmt.Sprintf("nothing matches %s", pattern), false
	}
	defer f.Close()
	limit := maxListedDir + 1
	if plantedIs("listing-unbounded") {
		limit = -1
	}
	entries, _ := f.ReadDir(limit)
	if len(entries) > maxListedDir && limit > 0 {
		return fmt.Sprintf("%s was not looked through: its folder holds more than %d entries", pattern, maxListedDir), false
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, n := range names {
		if ok, _ := path.Match(last, n); ok && present(dir, sub+n) {
			return fmt.Sprintf("%s matches %s", sub+n, pattern), true
		}
	}
	return fmt.Sprintf("nothing matches %s", pattern), false
}

// keySet says whether a file of the folder sets a key, and to the literal
// value when the test names one. It reads only a regular text file inside
// the folder of up to maxKeyFile bytes, and prints no value it read.
func keySet(dir string, k KeyTest) (string, bool) {
	wanted := k.Key
	if k.Equals != nil {
		wanted = fmt.Sprintf("%s to %q", k.Key, *k.Equals)
	}
	if plantedIs("key-ignored") {
		return fmt.Sprintf("%s sets %s", k.File, wanted), true
	}
	if !present(dir, k.File) {
		return fmt.Sprintf("no %s, which would set %s", k.File, k.Key), false
	}
	p := filepath.Join(dir, filepath.FromSlash(k.File))
	if info, err := os.Stat(p); err != nil || (info.Size() > maxKeyFile && !plantedIs("size-unbounded")) {
		return fmt.Sprintf("%s was not read: it is larger than 1 MiB", k.File), false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return fmt.Sprintf("%s cannot be read", k.File), false
	}
	if (bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b)) && !plantedIs("binary-read") {
		return fmt.Sprintf("%s was not read: it is not text", k.File), false
	}
	value, found, why := valueIn(k.File, b, k.Key)
	if why != "" {
		return why, false
	}
	if !found {
		return fmt.Sprintf("%s does not set %s", k.File, k.Key), false
	}
	if k.Equals != nil && value != *k.Equals && !plantedIs("equals-ignored") {
		return fmt.Sprintf("%s sets %s, but not to %q", k.File, k.Key, *k.Equals), false
	}
	return fmt.Sprintf("%s sets %s", k.File, wanted), true
}

// valueIn reads one key's value from a file's text: a JSON object for a
// .json file, and otherwise KEY=VALUE lines, the last one winning, with
// export, spaces around = and quotes around the value allowed. A key set
// to nothing is not set.
func valueIn(file string, b []byte, key string) (string, bool, string) {
	if strings.HasSuffix(strings.ToLower(file), ".json") {
		var doc any
		if json.Unmarshal(b, &doc) != nil {
			return "", false, fmt.Sprintf("%s cannot be read as JSON", file)
		}
		switch v := jsonPath(doc, key).(type) {
		case string:
			return v, v != "", ""
		case float64, bool:
			s := fmt.Sprint(v)
			return s, true, ""
		case nil:
			return "", false, ""
		default:
			return "", true, ""
		}
	}
	value, found := "", false
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") || strings.TrimSpace(k) != key {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		value, found = v, v != ""
	}
	return value, found, ""
}

// providerLinked looks for the provider by what its add-on declares: the
// file the provider's tool leaves in the app's folder, naming each key, and
// the file that marks the provider's stand-in. Live matching reads the declared
// link file only. Delivery is a separate action.
func providerLinked(m *Manifest, in Inputs) (string, bool) {
	kind := m.LooksFor.Provider
	a := m.provider
	if a == nil {
		return fmt.Sprintf("the add-on %s is not in the starters folder's %s", kind, AddonsFolder), false
	}
	live := in.ProviderRoot == "" && a.LiveLink.File != "" && (!a.LiveOptIn || in.Live)
	if a.LiveOptIn && in.ProviderRoot == "" && !in.Live {
		// The hint is for a folder linked to the provider; one that is not
		// is told so, as any app with no link is.
		if why := linkProblem(in.Dir, a.LiveLink, kind); why != "" {
			return why, false
		}
		return fmt.Sprintf("pass --live to select the linked %s add-on", kind), false
	}
	if live && a.LiveProgram != "" {
		checked := *a
		checked.Program = a.LiveProgram
		if why := checked.programProblem(); why != nil {
			return fmt.Sprintf("the live %s add-on cannot run: %s", kind, why.Detail), false
		}
	}
	if in.Live && !live {
		return fmt.Sprintf("the %s add-on declares no live link", kind), false
	}
	l := a.Link
	if live {
		l = a.LiveLink
	}
	if why := linkProblem(in.Dir, l, kind); why != "" {
		return why, false
	}
	if live {
		return fmt.Sprintf("%s links an app to %s for live delivery", l.File, kind), true
	}
	if in.ProviderRoot == "" {
		return fmt.Sprintf("no --provider-root: a %s starter runs only against a marked stand-in", kind), false
	}
	if !present(in.ProviderRoot, a.StandIn) && !plantedIs("marker-ignored") {
		return fmt.Sprintf("%s is not a marked %s stand-in (no %s)", in.ProviderRoot, kind, a.StandIn), false
	}
	if a.Link.File != "" {
		return fmt.Sprintf("%s links a %s project, and %s is its stand-in", a.Link.File, kind, in.ProviderRoot), true
	}
	return fmt.Sprintf("%s is a %s stand-in", in.ProviderRoot, kind), true
}

// linkProblem says why the folder is not linked to the provider by the link
// file, or "" when the file is there with every key the add-on declares, or
// the add-on declares none.
func linkProblem(dir string, l Link, kind string) string {
	if l.File == "" {
		return ""
	}
	if !present(dir, l.File) {
		return fmt.Sprintf("no %s: the folder is not linked to a %s project", l.File, kind)
	}
	// The link file is read as a key test reads its file: a JSON object,
	// or KEY=VALUE lines, as a tool such as flyctl leaves in fly.toml.
	p := filepath.Join(dir, filepath.FromSlash(l.File))
	b, err := os.ReadFile(p)
	if info, serr := os.Stat(p); err != nil || serr != nil || info.Size() > maxKeyFile || bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) {
		return fmt.Sprintf("%s cannot be read", l.File)
	}
	for _, f := range l.Keys {
		_, found, why := valueIn(l.File, b, f)
		if why != "" {
			return fmt.Sprintf("%s cannot be read", l.File)
		}
		if !found && !plantedIs("link-fields-ignored") {
			return fmt.Sprintf("%s names no %s", l.File, f)
		}
	}
	return ""
}

// jsonPath is the value at a key in a JSON object: a name, or names joined
// by dots for a nested key. Anything not an object on the way is nothing.
func jsonPath(v any, path string) any {
	for _, part := range strings.Split(path, ".") {
		obj, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = obj[part]
	}
	return v
}

// gitopsSource looks on the named cluster for exactly one Git source of the
// kind, by the name the person gave, deploying from Git and active.
// NoGitOpsInputs begins what a GitOps starter misses when adopt was not
// told where to look: the only test it cannot run on the folder alone.
const NoGitOpsInputs = "no --kube-context and --source"

func gitopsSource(kind string, in Inputs) (string, bool) {
	if in.GitOpsController != "" && kind != in.GitOpsController {
		return "the GitOps plan selected " + in.GitOpsController, false
	}
	if in.KubeContext == "" || in.Source == "" {
		return fmt.Sprintf(NoGitOpsInputs+": the %s source cannot be looked for", kind), false
	}
	resource := map[string]string{
		"argocd": "applications.argoproj.io",
		"flux":   "kustomizations.kustomize.toolkit.fluxcd.io",
	}[kind]
	if plantedIs("gitops-any-kind") {
		resource = "applications.argoproj.io,kustomizations.kustomize.toolkit.fluxcd.io"
	}
	run := in.Kubectl
	if run == nil {
		run = func(args ...string) ([]byte, error) { return exec.Command("kubectl", args...).Output() }
	}
	out, err := run("--context", in.KubeContext, "get", resource, "-A", "-o", "json")
	if err != nil {
		return fmt.Sprintf("%s has no %s that kubectl can list", in.KubeContext, resource), false
	}
	var list struct {
		Items []struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
			Spec struct {
				Path   string `json:"path"`
				Source *struct {
					RepoURL string `json:"repoURL"`
					Path    string `json:"path"`
				} `json:"source"`
				SourceRef *struct {
					Kind string `json:"kind"`
				} `json:"sourceRef"`
				Suspend bool `json:"suspend"`
			} `json:"spec"`
		} `json:"items"`
	}
	if json.Unmarshal(out, &list) != nil {
		return fmt.Sprintf("%s answered with something other than a list", in.KubeContext), false
	}
	var found []string
	namespace, name, qualified := strings.Cut(in.Source, "/")
	for _, i := range list.Items {
		if qualified && (i.Metadata.Name != name || i.Metadata.Namespace != namespace) ||
			!qualified && i.Metadata.Name != in.Source {
			continue
		}
		fromGit := false
		sourcePath := i.Spec.Path
		switch {
		case i.Spec.Source != nil:
			sourcePath = i.Spec.Source.Path
			u := i.Spec.Source.RepoURL
			fromGit = strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "ssh://") || strings.HasPrefix(u, "git@")
		case i.Spec.SourceRef != nil:
			fromGit = i.Spec.SourceRef.Kind == "GitRepository" && !i.Spec.Suspend
		}
		if in.GitOpsPath != "" && (sourcePath == "" || path.Clean(sourcePath) != path.Clean(in.GitOpsPath)) {
			continue
		}
		if fromGit || plantedIs("gitops-not-git") {
			found = append(found, i.Metadata.Namespace+"/"+i.Metadata.Name)
		}
	}
	switch len(found) {
	case 0:
		return fmt.Sprintf("%s has no active %s source from Git named %s", in.KubeContext, kind, in.Source), false
	case 1:
		return fmt.Sprintf("%s deploys from Git on %s (%s)", found[0], in.KubeContext, kind), true
	default:
		return fmt.Sprintf("%s has %d %s sources named %s (%s); name one", in.KubeContext, len(found), kind, in.Source, strings.Join(found, ", ")), false
	}
}
