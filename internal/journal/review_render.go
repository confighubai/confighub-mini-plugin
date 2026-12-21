package journal

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// renderedOverlay is what one Kustomize overlay renders to, before the change
// and after it, value by value: what each value becomes on the cluster the
// overlay is for, which a file-by-file review cannot say.
type renderedOverlay struct {
	dir      string
	values   []reviewedValue
	err      string // why it could not be rendered
	renderer string
	// generated are the values a chart makes anew each time it renders, such
	// as a random password, which are not compared.
	generated []string
	// note says which Application of an ApplicationSet this is, and for what.
	note string
}

var kustomizationNames = []string{"kustomization.yaml", "kustomization.yml", "Kustomization"}

// kustomizations are the folders, relative to root, that hold a kustomization,
// and for each the folders it builds on: its resources, bases and components
// that are folders.
func kustomizations(root string) map[string][]string {
	out := map[string][]string{}
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() && (info.Name() == ".git" || info.Name() == "node_modules") {
			return filepath.SkipDir
		}
		for _, n := range kustomizationNames {
			if info.Name() != n {
				continue
			}
			dir := filepath.Dir(path)
			rel, _ := filepath.Rel(root, dir)
			var k struct {
				Resources  []string `yaml:"resources"`
				Bases      []string `yaml:"bases"`
				Components []string `yaml:"components"`
			}
			if b, err := os.ReadFile(path); err == nil {
				_ = yaml.Unmarshal(b, &k)
			}
			var uses []string
			for _, r := range append(append(k.Resources, k.Bases...), k.Components...) {
				if strings.Contains(r, "://") {
					continue
				}
				p := filepath.Join(dir, r)
				st, err := os.Stat(p)
				if err != nil {
					continue
				}
				if !st.IsDir() {
					// A file taken from another folder: that folder is built on too.
					if p = filepath.Dir(p); p == dir {
						continue
					}
				}
				if u, err := filepath.Rel(root, p); err == nil && !slices.Contains(uses, u) {
					uses = append(uses, u)
				}
			}
			out[rel] = uses
		}
		return nil
	})
	return out
}

// overlaysReached are the kustomizations no other builds on, whose folder, or a
// folder they build on, holds a changed file.
func overlaysReached(ks map[string][]string, changed []string) []string {
	usedBy := map[string]bool{}
	for _, uses := range ks {
		for _, u := range uses {
			usedBy[u] = true
		}
	}
	var closure func(dir string, seen map[string]bool) []string
	closure = func(dir string, seen map[string]bool) []string {
		if seen[dir] {
			return nil
		}
		seen[dir] = true
		out := []string{dir}
		for _, u := range ks[dir] {
			out = append(out, closure(u, seen)...)
		}
		return out
	}
	var reached []string
	for dir := range ks {
		if usedBy[dir] {
			continue
		}
		hit := false
		for _, d := range closure(dir, map[string]bool{}) {
			for _, c := range changed {
				if d == "." || strings.HasPrefix(c, d+"/") {
					hit = true
				}
			}
		}
		if hit {
			reached = append(reached, dir)
		}
	}
	sort.Strings(reached)
	return reached
}

// kustomizeRenderer is the command that renders a kustomization here, or none.
func kustomizeRenderer() []string {
	if _, err := exec.LookPath("kubectl"); err == nil {
		return []string{"kubectl", "kustomize"}
	}
	if _, err := exec.LookPath("kustomize"); err == nil {
		return []string{"kustomize", "build"}
	}
	return nil
}

func render(renderer []string, dir string) ([]byte, string) {
	cmd := exec.Command(renderer[0], append(renderer[1:], dir)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if i := strings.IndexByte(msg, '\n'); i > 0 {
			msg = msg[:i]
		}
		return nil, msg
	}
	return out, ""
}

// treeAt writes the repository's files at a commit into a new folder, or
// returns root itself for the files as they are now.
func treeAt(root, rev string) (string, func(), error) {
	if rev == "" {
		return root, func() {}, nil
	}
	dir, err := os.MkdirTemp("", "confighub-mini-review-*")
	if err != nil {
		return "", nil, err
	}
	done := func() { os.RemoveAll(dir) }
	archive := exec.Command("git", "-C", root, "archive", "--format=tar", rev)
	untar := exec.Command("tar", "-x", "-C", dir)
	pipe, err := archive.StdoutPipe()
	if err != nil {
		done()
		return "", nil, err
	}
	untar.Stdin = pipe
	if err := untar.Start(); err != nil {
		done()
		return "", nil, err
	}
	if err := archive.Run(); err != nil {
		done()
		return "", nil, err
	}
	if err := untar.Wait(); err != nil {
		done()
		return "", nil, err
	}
	return dir, done, nil
}

// renderOverlays renders each overlay the change reaches, before and after,
// and compares what it renders. A value's reason is taken from the file
// change that set it, the same path to the same value.
func renderOverlays(root, base, head string, changed []string, files []reviewedFile) []renderedOverlay {
	renderer := kustomizeRenderer()
	headTree, doneHead, err := treeAt(root, head)
	if err != nil {
		return nil
	}
	defer doneHead()
	baseTree, doneBase, err := treeAt(root, base)
	if err != nil {
		return nil
	}
	defer doneBase()
	ks := kustomizations(headTree)
	for dir, uses := range kustomizations(baseTree) {
		if _, ok := ks[dir]; !ok {
			ks[dir] = uses
		}
	}
	reached := overlaysReached(ks, changed)
	if len(reached) == 0 {
		return nil
	}
	whyOf := map[string]*recorded{}
	for _, f := range files {
		for _, v := range f.values {
			if v.why != nil {
				whyOf[v.Path+"\x00"+v.New] = v.why
			}
		}
	}
	var out []renderedOverlay
	for _, dir := range reached {
		o := renderedOverlay{dir: dir}
		if renderer == nil {
			o.err = "neither kubectl nor kustomize is installed here"
			out = append(out, o)
			continue
		}
		o.renderer = strings.Join(renderer, " ")
		before, after := map[string]string{}, map[string]string{}
		if _, err := os.Stat(filepath.Join(baseTree, dir)); err == nil {
			b, msg := render(renderer, filepath.Join(baseTree, dir))
			if msg != "" {
				o.err = "before: " + msg
			} else if v, ok := Flat("rendered.yaml", b); ok {
				before = v
			}
		}
		if _, err := os.Stat(filepath.Join(headTree, dir)); err == nil {
			b, msg := render(renderer, filepath.Join(headTree, dir))
			if msg != "" {
				o.err = "after: " + msg
			} else if v, ok := Flat("rendered.yaml", b); ok {
				after = v
			}
		}
		if o.err == "" {
			for _, v := range Compare(before, after) {
				if identifies(v) {
					continue
				}
				o.values = append(o.values, reviewedValue{Value: v, why: whyOf[v.Path+"\x00"+v.New]})
			}
		}
		out = append(out, o)
	}
	return out
}

// chartRelease is a Flux HelmRelease, or an Argo CD Application with a Helm
// source, and where its chart comes from, so that it can be rendered here as
// Flux or Argo CD would render it.
type chartRelease struct {
	file, name, namespace string
	values                map[string]any
	// An Application's values may also come from files of its chart, as YAML
	// text, and as parameters, applied in that order after the map.
	valueFiles []string // relative to the chart folder
	valuesText string
	params     []string // --set or --set-string, then name=value
	// chart is the chart's folder in this repository, or else remote is the
	// chart helm fetches: a name in the HTTP repository repo, or an oci:// URL.
	chart, repo, remote, version string
	cannot                       string // why it cannot be rendered here
	// An Application an ApplicationSet makes: the ApplicationSet, and what
	// this Application is for.
	appSet, note string
}

type fluxObject struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Metadata   struct{ Name, Namespace string }
	Spec       struct {
		// HelmRelease
		TargetNamespace string `yaml:"targetNamespace"`
		ReleaseName     string `yaml:"releaseName"`
		Chart           struct {
			Spec struct {
				Chart, Version string
				SourceRef      struct{ Kind, Name, Namespace string } `yaml:"sourceRef"`
			}
		}
		ChartRef   struct{ Kind, Name, Namespace string } `yaml:"chartRef"`
		Values     map[string]any
		ValuesFrom []any `yaml:"valuesFrom"`
		// HelmRepository and OCIRepository
		URL       string `yaml:"url"`
		Type      string `yaml:"type"`
		SecretRef any    `yaml:"secretRef"`
		Ref       struct{ Tag, Semver, Digest string }
	}
}

// chartReleases are the HelmReleases in a tree, keyed by namespace and name,
// each with its chart found among the tree's folders and Flux sources, and
// the Argo CD Applications with a Helm chart.
func chartReleases(root string) map[string]chartRelease {
	return chartReleasesFrom(root, gitOrigin(root))
}

func chartReleasesFrom(root, origin string) map[string]chartRelease {
	type found struct {
		file string
		obj  fluxObject
	}
	var releases []found
	sources := map[string]fluxObject{} // kind/namespace/name
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() && (info.Name() == ".git" || info.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if info.IsDir() || !(strings.HasSuffix(path, ".yaml") || strings.HasSuffix(path, ".yml")) {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(b, []byte("fluxcd.io/")) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		dec := yaml.NewDecoder(bytes.NewReader(b))
		for {
			var d fluxObject
			if err := dec.Decode(&d); err != nil {
				// A document of another shape is skipped; a file that is not
				// YAML, such as a template, ends the file, since the decoder
				// would return the same error forever.
				var shape *yaml.TypeError
				if errors.As(err, &shape) {
					continue
				}
				break
			}
			switch {
			case d.Kind == "HelmRelease" && strings.HasPrefix(d.APIVersion, "helm.toolkit.fluxcd.io/"):
				// One with no chart is a Kustomize patch of a release defined
				// elsewhere, and must not take that release's place.
				if d.Spec.Chart.Spec.Chart != "" || d.Spec.ChartRef.Kind != "" {
					releases = append(releases, found{rel, d})
				}
			case (d.Kind == "HelmRepository" || d.Kind == "OCIRepository") && strings.HasPrefix(d.APIVersion, "source.toolkit.fluxcd.io/"):
				sources[d.Kind+"/"+d.Metadata.Namespace+"/"+d.Metadata.Name] = d
			}
		}
		return nil
	})
	out := map[string]chartRelease{}
	for _, f := range releases {
		d := f.obj
		r := chartRelease{file: f.file, name: d.Metadata.Name, namespace: d.Spec.TargetNamespace, values: d.Spec.Values}
		// Flux names the Helm release [targetNamespace-]name unless it is given
		// one, and shortens a name longer than Helm allows.
		switch {
		case d.Spec.ReleaseName != "":
			r.name = d.Spec.ReleaseName
		case d.Spec.TargetNamespace != "":
			r.name = d.Spec.TargetNamespace + "-" + d.Metadata.Name
		}
		if len(r.name) > 53 {
			r.cannot = "its release name is longer than Helm allows, and Flux shortens it"
		}
		if r.namespace == "" {
			r.namespace = d.Metadata.Namespace
		}
		source := func(kind, name, ns string) (fluxObject, bool) {
			if ns == "" {
				ns = d.Metadata.Namespace
			}
			s, ok := sources[kind+"/"+ns+"/"+name]
			if !ok {
				r.cannot = "its " + kind + " " + name + " is not defined in this repository"
			} else if s.Spec.SecretRef != nil {
				r.cannot = "its " + kind + " " + name + " needs credentials"
			}
			return s, ok && r.cannot == ""
		}
		spec := d.Spec.Chart.Spec
		switch {
		case len(d.Spec.ValuesFrom) > 0:
			r.cannot = "it takes values from ConfigMaps or Secrets on the cluster (valuesFrom)"
		case d.Spec.ChartRef.Kind == "OCIRepository":
			if s, ok := source("OCIRepository", d.Spec.ChartRef.Name, d.Spec.ChartRef.Namespace); ok {
				r.remote, r.version = s.Spec.URL, s.Spec.Ref.Tag
				if r.version == "" {
					r.version = s.Spec.Ref.Semver
				}
				if s.Spec.Ref.Digest != "" {
					r.remote, r.version = s.Spec.URL+"@"+s.Spec.Ref.Digest, ""
				}
			}
		case d.Spec.ChartRef.Kind != "":
			r.cannot = "its chart comes from a " + d.Spec.ChartRef.Kind + ", which the review does not follow"
		case spec.SourceRef.Kind == "HelmRepository":
			if s, ok := source("HelmRepository", spec.SourceRef.Name, spec.SourceRef.Namespace); ok {
				r.version = spec.Version
				if s.Spec.Type == "oci" || strings.HasPrefix(s.Spec.URL, "oci://") {
					r.remote = strings.TrimSuffix(s.Spec.URL, "/") + "/" + spec.Chart
				} else {
					r.repo, r.remote = s.Spec.URL, spec.Chart
				}
			}
		case spec.SourceRef.Kind == "GitRepository" || spec.SourceRef.Kind == "Bucket":
			chart := strings.TrimPrefix(filepath.Clean(spec.Chart), "./")
			if st, err := os.Stat(filepath.Join(root, chart, "Chart.yaml")); filepath.IsAbs(chart) || strings.HasPrefix(chart, "..") || err != nil || st.IsDir() {
				r.cannot = "its chart folder " + spec.Chart + " is not in this repository"
			} else {
				r.chart = chart
			}
		default:
			r.cannot = "it names no chart source the review knows"
		}
		out["HelmRelease "+r.namespace+"/"+d.Metadata.Name] = r
	}
	for k, r := range argoApplications(root, origin) {
		out[k] = r
	}
	return out
}

// reviewedReleases are what a review renders: the HelmReleases and
// Applications in a tree, and the Applications its ApplicationSets make.
func reviewedReleases(root, origin string) map[string]chartRelease {
	out := chartReleasesFrom(root, origin)
	for k, r := range argoAppSetReleases(root, origin) {
		out[k] = r
	}
	return out
}

type argoSource struct {
	RepoURL        string `yaml:"repoURL"`
	Chart          string `yaml:"chart"`
	Path           string `yaml:"path"`
	TargetRevision string `yaml:"targetRevision"`
	// Ref names this source so that the others' value files reach its files
	// as $ref/path.
	Ref  string `yaml:"ref"`
	Helm *argoHelm
}

type argoHelm struct {
	ReleaseName  string         `yaml:"releaseName"`
	ValueFiles   []string       `yaml:"valueFiles"`
	Values       string         `yaml:"values"`
	ValuesObject map[string]any `yaml:"valuesObject"`
	Parameters   []argoParameter
}

type argoParameter struct {
	Name, Value string
	ForceString bool `yaml:"forceString"`
}

// argoRelease is the release an Argo CD source with a Helm chart makes: a
// chart from a Helm repository, or a folder of this repository holding one.
// refs are the repositories of the sources named with ref. False when the
// source holds no chart.
func argoRelease(r *appSetReader, file, name, namespace string, src argoSource, refs map[string]string) (chartRelease, bool) {
	out := chartRelease{file: file, name: name, namespace: namespace}
	switch {
	case src.Chart != "":
		out.version = src.TargetRevision
		if strings.HasPrefix(src.RepoURL, "http://") || strings.HasPrefix(src.RepoURL, "https://") {
			out.repo, out.remote = src.RepoURL, src.Chart
		} else {
			out.remote = "oci://" + strings.TrimSuffix(strings.TrimPrefix(src.RepoURL, "oci://"), "/") + "/" + src.Chart
		}
	case src.Path != "":
		chart := strings.TrimPrefix(filepath.Clean(src.Path), "./")
		if st, err := os.Stat(filepath.Join(r.root, chart, "Chart.yaml")); filepath.IsAbs(chart) || strings.HasPrefix(chart, "..") || err != nil || st.IsDir() || !r.here(src.RepoURL) {
			return out, false // not a chart here: Kustomize or plain files, or another repository
		}
		out.chart = chart
	default:
		return out, false
	}
	h := src.Helm
	if h == nil {
		return out, true
	}
	if h.ReleaseName != "" {
		out.name = h.ReleaseName
	}
	out.values, out.valuesText = h.ValuesObject, h.Values
	for _, f := range h.ValueFiles {
		vf, cannot := valueFileFor(r, out.chart, f, refs)
		if cannot != "" && out.cannot == "" {
			out.cannot = cannot
		}
		out.valueFiles = append(out.valueFiles, vf)
	}
	for _, p := range h.Parameters {
		flag := "--set"
		if p.ForceString {
			flag = "--set-string"
		}
		out.params = append(out.params, flag, p.Name+"="+p.Value)
	}
	return out, true
}

// valueFileFor is a value file of an Argo CD source as helm is given it,
// relative to the chart's folder: a file of the chart, or a file of this
// repository that another of the Application's sources names with ref and
// the value file reaches as $ref/path. It says why when the file is not here.
func valueFileFor(r *appSetReader, chart, f string, refs map[string]string) (string, string) {
	if !strings.HasPrefix(f, "$") {
		if chart == "" {
			return f, "its value files are in the chart's repository, not here"
		}
		return f, ""
	}
	ref, rest, _ := strings.Cut(f, "/")
	repo, has := refs[ref]
	switch {
	case !has || plantedIs("review-no-ref"):
		return f, "its value file " + f + " names a source it does not have"
	case !r.here(repo):
		return f, "its value file " + rest + " is in another repository, " + repo
	}
	p := filepath.Clean(rest)
	if st, err := os.Stat(filepath.Join(r.root, p)); filepath.IsAbs(p) || strings.HasPrefix(p, "..") || err != nil || st.IsDir() {
		return f, "its value file " + rest + " is not in this repository"
	}
	if chart == "" {
		return p, ""
	}
	rel, err := filepath.Rel(chart, p)
	if err != nil {
		return f, err.Error()
	}
	return rel, ""
}

// sourceRefs are the repositories of an Application's sources named with ref.
func sourceRefs(srcs []argoSource) map[string]string {
	refs := map[string]string{}
	for _, s := range srcs {
		if s.Ref != "" {
			refs["$"+s.Ref] = s.RepoURL
		}
	}
	return refs
}

// argoApplications are the Argo CD Applications in a tree with a Helm source:
// a chart from a Helm repository, or a folder of this repository holding a
// chart. An Application with several sources gives one for each. origin is
// the repository's own URL, since a tree written out from a commit has none.
func argoApplications(root, origin string) map[string]chartRelease {
	reader := &appSetReader{root: root, origin: origin}
	out := map[string]chartRelease{}
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() && (info.Name() == ".git" || info.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if info.IsDir() || !(strings.HasSuffix(path, ".yaml") || strings.HasSuffix(path, ".yml")) {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(b, []byte("argoproj.io/")) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		dec := yaml.NewDecoder(bytes.NewReader(b))
		for {
			var d struct {
				APIVersion string `yaml:"apiVersion"`
				Kind       string `yaml:"kind"`
				Metadata   struct{ Name, Namespace string }
				Spec       struct {
					Source      *argoSource
					Sources     []argoSource
					Destination struct{ Namespace string }
				}
			}
			if err := dec.Decode(&d); err != nil {
				// A document of another shape is skipped; a file that is not
				// YAML, such as a template, ends the file, since the decoder
				// would return the same error forever.
				var shape *yaml.TypeError
				if errors.As(err, &shape) {
					continue
				}
				break
			}
			if d.Kind != "Application" || !strings.HasPrefix(d.APIVersion, "argoproj.io/") {
				continue
			}
			sources := d.Spec.Sources
			if d.Spec.Source != nil {
				sources = append([]argoSource{*d.Spec.Source}, sources...)
			}
			made := map[int]chartRelease{}
			for i, src := range sources {
				if r, ok := argoRelease(reader, rel, d.Metadata.Name, d.Spec.Destination.Namespace, src, sourceRefs(sources)); ok {
					made[i] = r
				}
			}
			for i, r := range made {
				key := "Application " + d.Metadata.Namespace + "/" + d.Metadata.Name
				if len(made) > 1 {
					key += fmt.Sprintf(" (source %d)", i+1)
				}
				out[key] = r
			}
		}
		return nil
	})
	return out
}

// owns says whether a file of the repository is the release's own: its
// definition, or a file of its chart.
func (r chartRelease) owns(name string) bool {
	if name == r.file || (r.chart != "" && strings.HasPrefix(name, r.chart+"/")) {
		return true
	}
	// A value file it reads from elsewhere in the repository.
	for _, f := range r.valueFiles {
		if filepath.ToSlash(filepath.Join(r.chart, f)) == name && !plantedIs("review-value-file-not-owned") {
			return true
		}
	}
	return false
}

// helmTemplateArgs are the arguments to helm that render a release with the
// values in the file values.
func helmTemplateArgs(root string, r chartRelease, values string) []string {
	args := []string{"template", r.name}
	switch {
	case r.chart != "":
		args = append(args, filepath.Join(root, r.chart))
	case r.repo != "":
		args = append(args, r.remote, "--repo", r.repo)
		if user := strings.TrimSpace(os.Getenv("CUB_MINI_HELM_USERNAME")); user != "" {
			args = append(args, "--username", user)
		}
		if pass := os.Getenv("CUB_MINI_HELM_PASSWORD"); pass != "" {
			args = append(args, "--password", pass)
		}
	default:
		args = append(args, r.remote)
	}
	args = append(args, "--skip-tests")
	if r.version != "" {
		args = append(args, "--version", r.version)
	}
	for _, f := range r.valueFiles {
		args = append(args, "-f", filepath.Join(root, r.chart, f))
	}
	args = append(args, "-f", values)
	args = append(args, r.params...)
	if r.namespace != "" {
		args = append(args, "--namespace", r.namespace)
	}
	return args
}

// renderRelease renders a HelmRelease's chart with its values, as Flux would.
// copied says that root is a copy of the repository written out for the
// review, where the chart's dependencies may be built.
func renderRelease(root string, r chartRelease, copied bool) (map[string]string, string) {
	if r.cannot != "" {
		return nil, r.cannot
	}
	if _, err := exec.LookPath("helm"); err != nil {
		return nil, "helm is not installed here"
	}
	if msg := buildDependencies(root, r.chart, copied); msg != "" {
		return nil, msg
	}
	values, err := yaml.Marshal(r.values)
	if err != nil {
		return nil, err.Error()
	}
	if r.values == nil && r.valuesText != "" {
		values = []byte(r.valuesText)
	}
	f, err := os.CreateTemp("", "confighub-mini-values-*.yaml")
	if err != nil {
		return nil, err.Error()
	}
	defer os.Remove(f.Name())
	_, _ = f.Write(values)
	f.Close()
	cmd := exec.Command("helm", helmTemplateArgs(root, r, f.Name())...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		m := strings.TrimSpace(stderr.String())
		if i := strings.IndexByte(m, '\n'); i > 0 {
			m = m[:i]
		}
		return nil, m
	}
	v, ok := Flat("rendered.yaml", b)
	if !ok {
		return nil, "the chart did not render as Kubernetes objects"
	}
	return v, ""
}

// buildDependencies builds a chart's dependencies, such as a library chart
// of the repository it takes with file://, when they are not built yet, as
// helm template needs and as Argo CD and Flux do themselves. It does so only
// in a copy of the repository, never in the person's own files.
func buildDependencies(root, chart string, copied bool) string {
	if chart == "" {
		return ""
	}
	dir := filepath.Join(root, chart)
	b, err := os.ReadFile(filepath.Join(dir, "Chart.yaml"))
	if err != nil {
		return ""
	}
	var c struct {
		Dependencies []struct{ Name string }
	}
	if yaml.Unmarshal(b, &c) != nil || len(c.Dependencies) == 0 {
		return ""
	}
	if _, err := os.Stat(filepath.Join(dir, "charts")); err == nil {
		return ""
	}
	if !copied || plantedIs("review-no-dependency-build") {
		return "its chart's dependencies are not built here: run helm dependency build in " + chart + ", or review a commit"
	}
	cmd := exec.Command("helm", "dependency", "build", "--skip-refresh", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		m := strings.TrimSpace(string(out))
		if i := strings.LastIndexByte(m, '\n'); i > 0 {
			m = m[i+1:]
		}
		return "its chart's dependencies could not be built: " + m
	}
	return ""
}

// renderReleases renders each HelmRelease the change reaches, its own file or
// its chart's, before and after.
func renderReleases(root, base, head string, changed []string, files []reviewedFile) []renderedOverlay {
	headTree, doneHead, err := treeAt(root, head)
	if err != nil {
		return nil
	}
	defer doneHead()
	baseTree, doneBase, err := treeAt(root, base)
	if err != nil {
		return nil
	}
	defer doneBase()
	origin := gitOrigin(root)
	now, then := reviewedReleases(headTree, origin), reviewedReleases(baseTree, origin)
	var keys []string
	for k := range now {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []renderedOverlay
	// An ApplicationSet can make hundreds of Applications; a change to its
	// chart reaches each. The review renders the first few of each.
	rendered, skipped := map[string]int{}, map[string]int{}
	for _, k := range keys {
		r := now[k]
		hit := false
		for _, c := range changed {
			if r.owns(c) {
				hit = true
			}
		}
		if !hit {
			continue
		}
		if r.appSet != "" {
			if rendered[r.appSet] >= maxAppSetRenders {
				skipped[r.appSet]++
				continue
			}
			rendered[r.appSet]++
		}
		// A rendered value set from the release's values, or from its chart,
		// takes the reason recorded for that file's change.
		// A value the chart builds from a changed value, such as an argument,
		// takes the reason all the changes reaching the release share, if they
		// share one.
		whyOf := map[string]*recorded{}
		var shared *recorded
		one := true
		for _, f := range files {
			if !r.owns(f.name) {
				continue
			}
			for _, v := range f.values {
				if v.why != nil {
					whyOf[v.New] = v.why
				}
				switch {
				case v.why == nil || (shared != nil && *shared != *v.why):
					one = false
				case shared == nil:
					shared = v.why
				}
			}
		}
		if !one || plantedIs("review-no-shared-reason") {
			shared = nil
		}
		o := renderedOverlay{dir: k, renderer: "helm template", note: r.note}
		after, msg := renderRelease(headTree, r, headTree != root)
		if r.cannot != "" {
			o.err = msg
			out = append(out, o)
			continue
		}
		if msg != "" {
			o.err = "after: " + msg
			out = append(out, o)
			continue
		}
		before := map[string]string{}
		if p, ok := then[k]; ok {
			b, msg := renderRelease(baseTree, p, baseTree != root)
			if msg != "" {
				o.err = "before: " + msg
				out = append(out, o)
				continue
			}
			before = b
		}
		again, _ := renderRelease(headTree, r, headTree != root)
		for p, v := range after {
			if again[p] != v {
				o.generated = append(o.generated, p)
			}
		}
		sort.Strings(o.generated)
		for _, v := range Compare(before, after) {
			if identifies(v) || strings.HasSuffix(v.Path, "metadata.labels.helm.sh/chart") {
				continue
			}
			if again[v.Path] != after[v.Path] {
				continue
			}
			why := whyOf[v.New]
			if why == nil {
				why = shared
			}
			o.values = append(o.values, reviewedValue{Value: v, why: why})
		}
		out = append(out, o)
	}
	var sets []string
	for s := range skipped {
		sets = append(sets, s)
	}
	sort.Strings(sets)
	for _, s := range sets {
		out = append(out, renderedOverlay{dir: s, err: fmt.Sprintf("%d more of the Applications it makes that the change reaches, after the first %d above", skipped[s], maxAppSetRenders)})
	}
	return out
}

// maxAppSetRenders is how many of one ApplicationSet's Applications a review renders.
const maxAppSetRenders = 12

// argoAppSet is an Argo CD ApplicationSet, as far as the review renders it.
type argoAppSet struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Metadata   struct{ Name, Namespace string }
	Spec       struct {
		Generators []appSetGenerator
		Template   struct {
			Metadata struct{ Name string }
			Spec     struct {
				Source      *argoSource
				Sources     []argoSource
				Destination struct{ Namespace string }
			}
		}
	}
}

// argoAppSetReleases are the Applications with a Helm chart that the
// ApplicationSets in a tree make. Where the generators say from the files
// what each Application is (a list, or folders or files of this repository),
// there is one for each. Where only Argo CD knows, as for a clusters
// generator, there is one for each file of this repository that a templated
// value file names, such as clusters/{{name}}/values.yaml: the clusters this
// repository keeps values for.
func argoAppSetReleases(root, origin string) map[string]chartRelease {
	reader := &appSetReader{root: root, origin: origin}
	out := map[string]chartRelease{}
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() && (info.Name() == ".git" || info.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if info.IsDir() || !isYAML(strings.ToLower(path)) || info.Size() > maxFile {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(b, []byte("ApplicationSet")) || inChartTemplates(path) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		dec := yaml.NewDecoder(bytes.NewReader(b))
		for {
			var d argoAppSet
			if err := dec.Decode(&d); err != nil {
				var shape *yaml.TypeError
				if errors.As(err, &shape) {
					continue
				}
				break
			}
			if d.Kind != "ApplicationSet" || !strings.HasPrefix(d.APIVersion, "argoproj.io/") || plantedIs("review-no-appsets") {
				continue
			}
			for k, r := range appSetApplications(reader, filepath.ToSlash(rel), d) {
				out[k] = r
			}
		}
		return nil
	})
	return out
}

// appSetApplications are the Applications with a Helm chart one
// ApplicationSet makes, as far as this repository's files say.
func appSetApplications(reader *appSetReader, file string, d argoAppSet) map[string]chartRelease {
	set := "ApplicationSet " + d.Metadata.Namespace + "/" + d.Metadata.Name
	srcs := d.Spec.Template.Spec.Sources
	if s := d.Spec.Template.Spec.Source; s != nil {
		srcs = append([]argoSource{*s}, srcs...)
	}
	gen := reader.generate(d.Spec.Generators)
	sets, fromFiles := gen.sets, false
	if !gen.known || len(sets) == 0 {
		sets, fromFiles = setsFromValueFiles(reader, srcs), true
	}
	out := map[string]chartRelease{}
	for _, values := range sets {
		name, _, ok := fill(d.Spec.Template.Metadata.Name, values)
		if !ok || name == "" {
			continue
		}
		filled := make([]argoSource, len(srcs))
		fillsAll := true
		for i, s := range srcs {
			filled[i], ok = fillSource(s, values)
			fillsAll = fillsAll && ok
		}
		namespace, _, _ := fill(d.Spec.Template.Spec.Destination.Namespace, values)
		made := map[int]chartRelease{}
		for i, s := range filled {
			if r, ok := argoRelease(reader, file, name, namespace, s, sourceRefs(filled)); ok {
				made[i] = r
			}
		}
		for i, r := range made {
			if !fillsAll {
				r.cannot = "its template uses something other than its generators' values, such as a function, which the review does not fill in"
			}
			r.appSet = set
			if fromFiles {
				r.note = "for " + values[onlyKey(values)] + ", whose values this repository keeps. The ApplicationSet makes one Application " + gen.says + "; Argo CD knows the full list."
			}
			key := set + ": Application " + name
			if len(made) > 1 {
				key += fmt.Sprintf(" (source %d)", i+1)
			}
			out[key] = r
		}
	}
	return out
}

// setsFromValueFiles are the values an ApplicationSet's template is filled
// in with for each file of this repository that one of its templated value
// files names, when that file is templated with one value only.
func setsFromValueFiles(reader *appSetReader, srcs []argoSource) []map[string]string {
	refs := sourceRefs(srcs)
	for _, s := range srcs {
		if s.Helm == nil {
			continue
		}
		for _, vf := range s.Helm.ValueFiles {
			path := vf
			if strings.HasPrefix(vf, "$") {
				ref, rest, _ := strings.Cut(vf, "/")
				repo, has := refs[ref]
				if !has || (!appSetAction.MatchString(repo) && !reader.here(repo)) {
					continue
				}
				path = rest
			} else {
				if appSetAction.MatchString(s.Path) || !reader.here(s.RepoURL) || s.Path == "" {
					continue
				}
				path = filepath.Join(s.Path, vf)
			}
			actions := appSetAction.FindAllStringSubmatch(path, -1)
			if len(actions) != 1 {
				continue
			}
			key := strings.TrimPrefix(actions[0][1], ".")
			pattern, bounded := pathPattern(path)
			if !bounded {
				continue
			}
			var sets []map[string]string
			for _, m := range reader.glob(pattern, false) {
				sets = append(sets, map[string]string{key: m[1]})
			}
			if len(sets) > 0 {
				return sets
			}
		}
	}
	return nil
}

// onlyKey is the one value a set made from value files has.
func onlyKey(values map[string]string) string {
	for k := range values {
		return k
	}
	return ""
}

// fillSource is an ApplicationSet template's source filled in with one
// Application's values; false when something in it is not one of them.
func fillSource(s argoSource, values map[string]string) (argoSource, bool) {
	ok := true
	one := func(t string) string {
		v, _, filled := fill(t, values)
		ok = ok && filled
		return v
	}
	out := s
	out.RepoURL, out.Chart, out.Path, out.TargetRevision = one(s.RepoURL), one(s.Chart), one(s.Path), one(s.TargetRevision)
	if s.Helm != nil {
		h := *s.Helm
		h.ReleaseName, h.Values = one(s.Helm.ReleaseName), one(s.Helm.Values)
		h.ValueFiles = nil
		for _, f := range s.Helm.ValueFiles {
			h.ValueFiles = append(h.ValueFiles, one(f))
		}
		h.Parameters = nil
		for _, p := range s.Helm.Parameters {
			p.Value = one(p.Value)
			h.Parameters = append(h.Parameters, p)
		}
		out.Helm = &h
	}
	return out, ok
}
