package journal

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// The inventory says what a repository deploys, read from its files alone: no
// cluster, no account. Each Kustomize overlay, Helm release and Argo CD
// Application, what deploys it, the values that differ between the
// environments an app is deployed to, and the values agents changed, with why.

type inventoryObject struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Metadata   struct {
		Name      string `yaml:"name"`
		Namespace string `yaml:"namespace"`
	} `yaml:"metadata"`
	Spec struct {
		// Flux Kustomization
		Path      string `yaml:"path"`
		SourceRef struct {
			Kind, Name string
		} `yaml:"sourceRef"`
		// Flux GitRepository
		URL string `yaml:"url"`
		// Argo CD ApplicationSet
		Generators []appSetGenerator `yaml:"generators"`
		Template   struct {
			Spec struct {
				Source  *argoInvSource  `yaml:"source"`
				Sources []argoInvSource `yaml:"sources"`
			}
		} `yaml:"template"`
		// Flux ArtifactGenerator: each artifact is copied from folders of a source
		Artifacts []struct {
			Name string
			Copy []struct{ From, To string }
		} `yaml:"artifacts"`
		// Argo CD Application
		Source      *argoInvSource  `yaml:"source"`
		Sources     []argoInvSource `yaml:"sources"`
		Destination struct {
			Server, Name, Namespace string
		} `yaml:"destination"`
	} `yaml:"spec"`
}

type argoInvSource struct {
	RepoURL        string `yaml:"repoURL"`
	Path           string `yaml:"path"`
	Chart          string `yaml:"chart"`
	TargetRevision string `yaml:"targetRevision"`
	// Ref names a source whose files the others' value files reach as $ref.
	Ref  string `yaml:"ref"`
	Helm *struct {
		ValueFiles []string `yaml:"valueFiles"`
	} `yaml:"helm"`
}

// deployer is something in the repository that deploys a folder.
type deployer struct {
	what, file string
	// note says more after the file, such as which clusters it deploys to.
	note string
	// flux: a Flux Kustomization, which deploys every folder under its path
	// when that path has no kustomization of its own.
	flux bool
}

// fluxDeploy is a Flux Kustomization, before its path is resolved through its source.
type fluxDeploy struct {
	path, sourceKind, sourceName string
	by                           deployer
}

type plainFolder struct {
	dir     string
	objects []string
}

type inventoryData struct {
	overlays    []string            // kustomizations no other builds on
	bases       map[string][]string // overlay -> the kustomizations it builds on
	deployedBy  map[string][]deployer
	releases    []chartRelease
	charts      []string // folders with a Chart.yaml, described
	apps        []string // Argo CD Applications, described
	appSets     []appSetLines
	plain       []plainFolder
	fluxPaths   map[string]bool
	kustomized  map[string]bool     // folders with a kustomization file
	users       map[string][]string // kustomization -> the ones that build on it
	root        string
	unrendered  string
	differences []envDifference

	// Folders an ApplicationSet may deploy, by a templated path only Argo CD
	// fills in, and ApplicationSets whose path could be any folder.
	maybeBy      map[string][]deployer
	unknownPaths []deployer
	// Folders of Helm value files Argo CD reads, and the files read in each.
	valuesFor  map[string][]deployer
	valueFiles map[string][]string
	valueReads []appSetValueRead
	// Charts kept here that others take as a dependency from a folder.
	chartUsers map[string][]string
	library    map[string]bool
	// The values that differ between the files an ApplicationSet reads for
	// each Application.
	valueDifferences []envDifference
}

type envDifference struct {
	base   string
	envs   []string
	values [][]string // path, then one value for each env
	// title: base is the table's whole title, and envs its columns' names.
	title bool
}

type appSetLines struct {
	name, head string
	lines      []string
}

// readInventoryFiles is what the repository's files say deploys what, without
// rendering the environments to compare them.
func readInventoryFiles(root string) inventoryData {
	inv := inventoryData{bases: map[string][]string{}, deployedBy: map[string][]deployer{}, fluxPaths: map[string]bool{},
		kustomized: map[string]bool{}, users: map[string][]string{}, root: root,
		maybeBy: map[string][]deployer{}, valuesFor: map[string][]deployer{}, valueFiles: map[string][]string{},
		chartUsers: map[string][]string{}, library: map[string]bool{}}
	ks := kustomizations(root)
	usedBy := map[string]bool{}
	for dir, uses := range ks {
		inv.kustomized[dir] = true
		for _, u := range uses {
			usedBy[u] = true
			inv.users[u] = append(inv.users[u], dir)
		}
	}
	var fluxDeploys []fluxDeploy
	type appSetFound struct {
		o    inventoryObject
		file string
	}
	var appSets []appSetFound
	gitURLs := map[string]string{}        // GitRepository name -> URL
	artifacts := map[string][][2]string{} // artifact name -> (from, to) folders
	inKustomization := map[string]bool{}
	for dir, uses := range ks {
		inKustomization[dir] = true
		if !usedBy[dir] {
			inv.overlays = append(inv.overlays, dir)
			inv.bases[dir] = uses
		}
	}
	sort.Strings(inv.overlays)

	// Every YAML or JSON document: Flux Kustomizations and Argo CD
	// Applications, and plain Kubernetes objects in folders no kustomization
	// covers. A chart's templates are rendered by Helm, so only the Argo CD
	// Applications in them are read, as an app-of-apps chart keeps them.
	origin := gitOrigin(root)
	argo := &appSetReader{root: root, origin: origin, inv: &inv}
	plain := map[string][]string{}
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			switch info.Name() {
			case ".git", "node_modules", ".cub-mini":
				return filepath.SkipDir
			}
			return nil
		}
		lower := strings.ToLower(path)
		isJSON := strings.HasSuffix(lower, ".json")
		if !(isYAML(lower) || isJSON) || info.Size() > maxFile {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		template := inChartTemplates(path)
		if template {
			if !bytes.Contains(data, []byte("argoproj.io")) {
				return nil
			}
			data = withoutTemplating(data)
		}
		rel, _ := filepath.Rel(root, path)
		// A chart kept in the repository; one under another chart's charts/
		// folder is that chart's dependency.
		if info.Name() == "Chart.yaml" && filepath.Base(filepath.Dir(filepath.Dir(path))) != "charts" {
			var c struct{ Name, Version string }
			_ = yaml.Unmarshal(data, &c)
			inv.charts = append(inv.charts, filepath.Dir(rel)+"\x00"+strings.TrimSpace(c.Name+" "+c.Version))
			chartDependencies(&inv, filepath.ToSlash(filepath.Dir(rel)), data)
			return nil
		}
		dec := yaml.NewDecoder(bytes.NewReader(data))
		for {
			var o inventoryObject
			if err := dec.Decode(&o); err != nil {
				break
			}
			if o.Kind == "" || (isJSON && o.APIVersion == "") {
				continue
			}
			group := strings.SplitN(o.APIVersion, "/", 2)[0]
			if template && !(o.Kind == "Application" && group == "argoproj.io") {
				continue
			}
			if toolConfig[group] {
				// A dev tool's or a node's config, which no cluster runs.
				continue
			}
			switch {
			case o.Kind == "Kustomization" && strings.HasPrefix(group, "kustomize.toolkit.fluxcd.io"):
				p := filepath.Clean(strings.TrimPrefix(o.Spec.Path, "./"))
				fluxDeploys = append(fluxDeploys, fluxDeploy{p, o.Spec.SourceRef.Kind, o.Spec.SourceRef.Name,
					deployer{what: "Flux Kustomization " + named(o), file: rel, flux: true}})
			case o.Kind == "GitRepository" && strings.HasPrefix(group, "source.toolkit.fluxcd.io"):
				gitURLs[o.Metadata.Name] = o.Spec.URL
			case o.Kind == "ArtifactGenerator" && strings.HasPrefix(group, "source.extensions.fluxcd.io"):
				for _, a := range o.Spec.Artifacts {
					for _, c := range a.Copy {
						artifacts[a.Name] = append(artifacts[a.Name], [2]string{artifactFolder(c.From), artifactFolder(c.To)})
					}
				}
			case o.Kind == "Application" && group == "argoproj.io":
				srcs := o.Spec.Sources
				if o.Spec.Source != nil {
					srcs = append([]argoInvSource{*o.Spec.Source}, srcs...)
				}
				argo.argoValueFiles(srcs, deployer{what: "Argo CD Application " + named(o), file: rel})
				dest := o.Spec.Destination.Name
				if dest == "" {
					dest = o.Spec.Destination.Server
				}
				for _, s := range srcs {
					what := ""
					switch {
					case s.Chart != "":
						what = "chart " + s.Chart + " " + s.TargetRevision + " from " + s.RepoURL
					case s.Path != "":
						what = s.Path + " in " + s.RepoURL
						if s.TargetRevision != "" {
							what += " at " + s.TargetRevision
						}
						// A folder of another repository, with the same name as
						// one of this, is not one this deploys. A templated URL is
						// taken to be this repository's, as an app-of-apps chart's
						// values usually make it.
						if origin == "" || strings.Contains(s.RepoURL, templated) || sameRepo(s.RepoURL, origin) {
							p := filepath.Clean(strings.TrimPrefix(s.Path, "./"))
							inv.deployedBy[p] = append(inv.deployedBy[p], deployer{what: "Argo CD Application " + named(o), file: rel})
						}
					default:
						continue
					}
					to := ""
					if dest != "" {
						to = ", to " + dest
						if o.Spec.Destination.Namespace != "" {
							to += " namespace " + o.Spec.Destination.Namespace
						}
					}
					// A value the chart sets is shown as the template writes it.
					inv.apps = append(inv.apps, strings.ReplaceAll(fmt.Sprintf("%s: %s%s (%s)", named(o), what, to, rel), templated, "{{…}}"))
				}
			case o.Kind == "ApplicationSet" && group == "argoproj.io":
				appSets = append(appSets, appSetFound{o, rel})
			case o.Kind == "HelmRelease" || strings.Contains(group, "fluxcd.io") || group == "argoproj.io":
			default:
				dir := filepath.Dir(rel)
				covered := false
				for d := range inKustomization {
					if dir == d || strings.HasPrefix(dir, d+"/") || d == "." {
						covered = true
					}
				}
				if !covered && o.Metadata.Name != "" {
					plain[dir] = append(plain[dir], o.Kind+" "+o.Metadata.Name)
				}
			}
		}
		return nil
	})
	for _, f := range fluxDeploys {
		for _, p := range fluxRepoPaths(f, artifacts, gitURLs, origin) {
			inv.fluxPaths[p] = true
			known := false
			for _, d := range inv.deployedBy[p] {
				known = known || d == f.by
			}
			if !known {
				inv.deployedBy[p] = append(inv.deployedBy[p], f.by)
			}
		}
	}
	for _, a := range appSets {
		head, lines := argo.appSet(a.o, a.file)
		inv.appSets = append(inv.appSets, appSetLines{named(a.o), head, lines})
	}
	inv.valueDifferences = valueDifferences(root, inv.valueReads)
	for dir, objs := range plain {
		inv.plain = append(inv.plain, plainFolder{dir, objs})
	}
	sort.Slice(inv.plain, func(i, j int) bool { return inv.plain[i].dir < inv.plain[j].dir })
	sort.Strings(inv.apps)
	sort.Slice(inv.appSets, func(i, j int) bool { return inv.appSets[i].name < inv.appSets[j].name })

	for _, r := range chartReleases(root) {
		inv.releases = append(inv.releases, r)
	}
	sort.Slice(inv.releases, func(i, j int) bool {
		return inv.releases[i].file+inv.releases[i].name < inv.releases[j].file+inv.releases[j].name
	})

	return inv
}

func readInventory(root string) inventoryData {
	inv := readInventoryFiles(root)
	inv.differences, inv.unrendered = environmentDifferences(root, inv)
	return inv
}

// toolConfig are the API groups of files that look like Kubernetes objects and
// are a tool's or a node's own config, which no cluster runs.
var toolConfig = map[string]bool{
	"skaffold": true, "kind.x-k8s.io": true, "k3d.io": true, "ctlptl.dev": true, "kpt.dev": true, "fn.kpt.dev": true,
	"garden.io": true, "config.kubernetes.io": true, "kustomize.config.k8s.io": true, "kubeadm.k8s.io": true,
	"kubelet.config.k8s.io": true, "kubeproxy.config.k8s.io": true, "apiserver.config.k8s.io": true, "audit.k8s.io": true,
}

// inChartTemplates says whether a file is in a Helm chart's templates folder.
func inChartTemplates(path string) bool {
	for d := filepath.Dir(path); filepath.Base(d) != "." && d != filepath.Dir(d); d = filepath.Dir(d) {
		if filepath.Base(d) == "templates" {
			if _, err := os.Stat(filepath.Join(filepath.Dir(d), "Chart.yaml")); err == nil {
				return true
			}
		}
	}
	return false
}

// templated stands in for a Helm template's actions, so that the YAML around
// them can be read.
const templated = "HELM-TEMPLATED"

var (
	templateLine   = regexp.MustCompile(`(?m)^\s*\{\{[^\n]*\}\}\s*$`)
	templateAction = regexp.MustCompile(`\{\{[^\n]*?\}\}`)
)

// withoutTemplating is a template with its lines that are only actions, such
// as {{- range }}, taken out, and its other actions replaced by a word.
func withoutTemplating(b []byte) []byte {
	b = templateLine.ReplaceAll(b, nil)
	return templateAction.ReplaceAll(b, []byte(templated))
}

// artifactFolder is the folder of an ArtifactGenerator copy rule:
// "@monorepo/apps/staging/**" is apps/staging, "@artifact/staging/" is staging.
func artifactFolder(s string) string {
	if strings.HasPrefix(s, "@") {
		if i := strings.Index(s, "/"); i >= 0 {
			s = s[i+1:]
		} else {
			s = ""
		}
	}
	s = strings.TrimSuffix(strings.TrimSuffix(s, "**"), "*")
	if s = strings.Trim(s, "/"); s == "" {
		return "."
	}
	return filepath.Clean(s)
}

// fluxRepoPaths are the folders of this repository a Flux Kustomization
// deploys. Its path is in its source: this repository, a folder of it that an
// ArtifactGenerator copied, or another repository, which deploys none of these.
func fluxRepoPaths(f fluxDeploy, artifacts map[string][][2]string, gitURLs map[string]string, origin string) []string {
	switch f.sourceKind {
	case "ExternalArtifact":
		var out []string
		for _, c := range artifacts[f.sourceName] {
			from, to := c[0], c[1]
			switch {
			case to == ".":
				out = append(out, filepath.Join(from, f.path))
			case f.path == to || strings.HasPrefix(f.path, to+"/"):
				out = append(out, filepath.Join(from, strings.TrimPrefix(f.path, to)))
			}
		}
		return out
	case "GitRepository", "":
		if u := gitURLs[f.sourceName]; u != "" && origin != "" && sameRepo(u, origin) == false {
			return nil
		}
	}
	return []string{f.path}
}

// gitOrigin is the URL of the repository's origin remote, or "".
func gitOrigin(root string) string {
	out, err := exec.Command("git", "-C", root, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// sameRepo says whether two Git URLs name one repository, whether written
// as ssh or https, with or without .git.
func sameRepo(a, b string) bool {
	norm := func(u string) string {
		u = strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(u, "/"), ".git"))
		for _, p := range []string{"https://", "http://", "ssh://", "git@"} {
			u = strings.TrimPrefix(u, p)
		}
		if i := strings.Index(u, "@"); i >= 0 {
			u = u[i+1:]
		}
		return strings.Replace(u, ":", "/", 1)
	}
	return norm(a) == norm(b)
}

func named(o inventoryObject) string {
	if o.Metadata.Namespace != "" {
		return o.Metadata.Namespace + "/" + o.Metadata.Name
	}
	return o.Metadata.Name
}

// environmentDifferences renders the overlays that build on one base, and
// gives the values that differ between them: what changes from one
// environment to the next. It needs kubectl or kustomize; without either, it
// says so.
func environmentDifferences(root string, inv inventoryData) ([]envDifference, string) {
	byBase := map[string][]string{}
	for _, o := range inv.overlays {
		for _, b := range inv.bases[o] {
			byBase[b] = append(byBase[b], o)
		}
	}
	var groups []string
	for b, overlays := range byBase {
		if len(overlays) > 1 {
			groups = append(groups, b)
		}
	}
	if len(groups) == 0 {
		return nil, ""
	}
	renderer := kustomizeRenderer()
	if renderer == nil {
		return nil, "to see the values that differ between environments, install kubectl or kustomize"
	}
	sort.Strings(groups)
	var out []envDifference
	rendered := 0
	for _, b := range groups {
		envs := byBase[b]
		sort.Strings(envs)
		vals := map[string]map[string]string{}
		var ok []string
		for _, e := range envs {
			if rendered >= 20 {
				break
			}
			rendered++
			data, why := render(renderer, filepath.Join(root, e))
			if why != "" {
				continue
			}
			v, flat := Flat("rendered.yaml", data)
			if !flat {
				continue
			}
			vals[e] = v
			ok = append(ok, e)
		}
		if len(ok) < 2 {
			continue
		}
		if diff := differing(vals, ok); len(diff) > 0 {
			out = append(out, envDifference{base: b, envs: ok, values: diff})
		}
	}
	return out, ""
}

// differing are the values that are not the same in each of envs, a row for
// each: its path, then its value in each, with credentials not shown.
func differing(vals map[string]map[string]string, envs []string) [][]string {
	const most = 12
	paths := map[string]bool{}
	for _, e := range envs {
		for p := range vals[e] {
			paths[p] = true
		}
	}
	var diff [][]string
	var keys []string
	for p := range paths {
		if strings.Contains(p, "/metadata.") || strings.HasSuffix(p, "/metadata") {
			continue
		}
		keys = append(keys, p)
	}
	sort.Strings(keys)
	for _, p := range keys {
		row := []string{p}
		same := true
		for i, e := range envs {
			v, has := vals[e][p]
			if !has {
				v = "(not set)"
			}
			if Credential(p, v) {
				v = "(not shown)"
			}
			row = append(row, v)
			if i > 0 && v != row[1] {
				same = false
			}
		}
		if !same {
			diff = append(diff, row)
		}
	}
	if len(diff) > most {
		diff = append(diff[:most], []string{fmt.Sprintf("… and %d more", len(diff)-most)})
	}
	return diff
}

// Inventory prints what the repository at dir deploys, for cub mini inventory.
func Inventory(args []string, w io.Writer) error {
	dir := "."
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		dir = args[0]
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	root := gitRoot(abs)
	if root == "" {
		root = abs
	}
	CountFlow("P4")
	inv := readInventory(root)
	fmt.Fprintf(w, "What %s deploys, read from its files\n", root)
	empty := len(inv.overlays) == 0 && len(inv.releases) == 0 && len(inv.apps) == 0 && len(inv.appSets) == 0 && len(inv.charts) == 0 && len(inv.plain) == 0
	if empty {
		fmt.Fprintln(w, "\nNo Kubernetes manifests, Kustomize overlays, Helm releases or Argo CD Applications were found.")
	}

	if len(inv.overlays) > 0 {
		fmt.Fprintln(w, "\nKustomize overlays")
		for _, o := range inv.overlays {
			line := "  " + o
			if bs := inv.bases[o]; len(bs) > 0 {
				line += ", built on " + strings.Join(bs, ", ")
			}
			fmt.Fprintln(w, line)
			fmt.Fprintln(w, "      "+deployedLine(inv, o))
		}
	}
	if len(inv.releases) > 0 {
		fmt.Fprintln(w, "\nHelm releases")
		for _, r := range inv.releases {
			chart := r.chart
			if chart == "" {
				chart = r.remote
			}
			if r.version != "" {
				chart += " " + r.version
			}
			if r.repo != "" {
				chart += " from " + r.repo
			}
			name := r.name
			if r.namespace != "" {
				name = r.namespace + "/" + r.name
			}
			fmt.Fprintf(w, "  %s: chart %s (%s)\n", name, chart, r.file)
			fmt.Fprintln(w, "      "+deployedLine(inv, filepath.Dir(r.file)))
		}
	}
	if len(inv.charts) > 0 {
		fmt.Fprintln(w, "\nHelm charts kept in this repository")
		for _, c := range inv.charts {
			dir, what, _ := strings.Cut(c, "\x00")
			fmt.Fprintf(w, "  %s/: chart %s\n", dir, what)
			fmt.Fprintln(w, "      "+deployedLine(inv, dir))
		}
	}
	if len(inv.apps) > 0 || len(inv.appSets) > 0 {
		fmt.Fprintln(w, "\nArgo CD")
		for _, a := range inv.apps {
			fmt.Fprintln(w, "  Application "+a)
		}
		for _, a := range inv.appSets {
			fmt.Fprintln(w, "  ApplicationSet "+a.head)
			for _, l := range a.lines {
				fmt.Fprintln(w, "      "+l)
			}
		}
	}
	if len(inv.plain) > 0 {
		fmt.Fprintln(w, "\nPlain manifests")
		for _, p := range inv.plain {
			objs := p.objects
			more := ""
			if len(objs) > 6 {
				more = fmt.Sprintf(" and %d more", len(objs)-6)
				objs = objs[:6]
			}
			fmt.Fprintf(w, "  %s/: %s%s\n", p.dir, strings.Join(objs, ", "), more)
			fmt.Fprintln(w, "      "+deployedLine(inv, p.dir))
		}
	}
	// The folders of Helm value files Argo CD reads that are not listed above.
	var valueDirs []string
	for d := range inv.valueFiles {
		if !slices.ContainsFunc(inv.plain, func(p plainFolder) bool { return p.dir == d }) {
			valueDirs = append(valueDirs, d)
		}
	}
	sort.Strings(valueDirs)
	if len(valueDirs) > 0 {
		fmt.Fprintln(w, "\nHelm value files Argo CD reads from this repository")
		for _, d := range valueDirs {
			fmt.Fprintf(w, "  %s/: %s\n", d, strings.Join(inv.valueFiles[d], ", "))
			fmt.Fprintln(w, "      "+deployedLine(inv, d))
		}
	}
	if diffs := append(append([]envDifference{}, inv.differences...), inv.valueDifferences...); len(diffs) > 0 {
		fmt.Fprintln(w, "\nValues that differ between environments")
		for _, d := range diffs {
			writeDifference(w, d)
		}
		if len(inv.differences) == 0 && inv.unrendered != "" {
			fmt.Fprintf(w, "\n(%s.)\n", inv.unrendered)
		}
	} else if inv.unrendered != "" {
		fmt.Fprintf(w, "\n(%s.)\n", inv.unrendered)
	}

	changed := agentChanges(abs, 10)
	if len(changed) > 0 {
		fmt.Fprintln(w, "\nValues agents changed, latest first (from the record)")
		for _, c := range changed {
			fmt.Fprintln(w, "  "+c)
		}
		fmt.Fprintln(w, "  /confighub:changes and /confighub:why VALUE say more.")
	}

	if !empty && tipsOn() && !keepingInHub() {
		fmt.Fprintln(w, "\n"+inventoryTip(inv))
	}
	return nil
}

// reviewAction is where the pull request review is set up.
const reviewAction = "https://github.com/confighubai/confighub-mini-plugin/tree/main/review"

// inventoryTip is the inventory's last line: the next step that fits the
// repository. Where Argo CD or Flux deploys it, that is the review on each
// pull request, which keeps them reading Git and installs nothing on anyone's
// computer; otherwise, a local hub that keeps each environment's values.
func inventoryTip(inv inventoryData) string {
	var tools []string
	if len(inv.appSets) > 0 || len(inv.apps) > 0 {
		tools = append(tools, "Argo CD")
	}
	if len(inv.fluxPaths) > 0 {
		tools = append(tools, "Flux")
	}
	tool, keeps := strings.Join(tools, " and "), " keeps"
	if len(tools) > 1 {
		keeps = " keep"
	}
	if tool == "" || plantedIs("tip-ignores-gitops") {
		return "confighub mini can keep these values, with a copy for each environment and the reason for each change. To set it up, type /confighub:staging in Claude Code. CUB_MINI_TIPS=0 turns this line off."
	}
	return "Next: on each pull request, a GitHub Action can say what every changed value becomes on each cluster, and why, while " + tool +
		keeps + " reading Git. It is one workflow file, and installs nothing on anyone's computer: " + reviewAction + ". CUB_MINI_TIPS=0 turns this line off."
}

// deployedLine says what in the repository deploys a folder, or that nothing does.
func deployedLine(inv inventoryData, dir string) string {
	dir = filepath.Clean(dir)
	parts := byWhat(inv.deployedBy[dir])
	// A Flux Kustomization whose path has no kustomization of its own deploys
	// every folder under it.
	for a := filepath.Dir(dir); dir != "." && !inv.kustomized[a]; a = filepath.Dir(a) {
		for _, d := range inv.deployedBy[a] {
			if d.flux {
				parts = append(parts, fmt.Sprintf("%s (%s), which deploys every folder under %s", d.what, d.file, a))
			}
		}
		if a == "." {
			break
		}
	}
	if len(parts) > 3 {
		parts = append(parts[:3], fmt.Sprintf("and %d more", len(parts)-3))
	}
	if len(parts) > 0 {
		return "deployed by: " + strings.Join(parts, "; ")
	}
	if filepath.Base(dir) == "flux-system" {
		if _, err := os.Stat(filepath.Join(inv.root, dir, "gotk-components.yaml")); err == nil {
			return "Flux itself: flux bootstrap installs it, and Flux then keeps it in step with this folder"
		}
	}
	if overlays := overlaysUsing(inv, dir); len(overlays) > 0 {
		return "deployed through " + strings.Join(overlays, ", ")
	}
	if line := libraryLine(inv, dir); line != "" {
		return line
	}
	if vs := inv.valuesFor[dir]; len(vs) > 0 {
		return "read as Helm values by: " + strings.Join(byWhat(vs), "; ")
	}
	if ms := inv.maybeBy[dir]; len(ms) > 0 {
		return "perhaps deployed by: " + strings.Join(byWhat(ms), "; ")
	}
	if len(inv.unknownPaths) > 0 && !plantedIs("unknown-is-nothing") {
		return "not known: nothing else in this repository deploys it, but it may be deployed by " + strings.Join(byWhat(inv.unknownPaths), "; ")
	}
	return "deployed by: nothing in this repository (perhaps kubectl, CI, or something in another repository)"
}

// byWhat names each deployer once, with its files and what it notes. One
// named in several files, such as the same Flux Kustomization in each
// cluster's folder, is named once, with its files.
func byWhat(ds []deployer) []string {
	var names []string
	files, notes := map[string][]string{}, map[string][]string{}
	for _, d := range ds {
		if files[d.what] == nil {
			names = append(names, d.what)
		}
		files[d.what] = appendNew(files[d.what], d.file)
		if d.note != "" {
			notes[d.what] = appendNew(notes[d.what], d.note)
		}
	}
	var parts []string
	for _, n := range names {
		part := n + " (" + strings.Join(files[n], ", ") + ")"
		if len(notes[n]) > 0 {
			part += ", " + strings.Join(notes[n], "; ")
		}
		parts = append(parts, part)
	}
	return parts
}

// overlaysUsing are the overlays that build on a folder, directly or through
// other kustomizations.
func overlaysUsing(inv inventoryData, dir string) []string {
	seen := map[string]bool{}
	var out []string
	var walk func(string)
	walk = func(d string) {
		for _, u := range inv.users[d] {
			if seen[u] {
				continue
			}
			seen[u] = true
			if len(inv.users[u]) == 0 {
				out = append(out, u)
			}
			walk(u)
		}
	}
	walk(dir)
	sort.Strings(out)
	return out
}

// agentChanges are the latest recorded changes to values in the folder, one
// line each, with the reason or the request.
func agentChanges(project string, n int) []string {
	var ids []string
	var sets [][]Entry
	for _, r := range records(Project(project), false) {
		ids, sets = append(ids, r.id), append(sets, r.entries)
	}
	_, byValue := valueHistory(ids, sets, func(string, string) bool { return true })
	type latest struct {
		key string
		h   hit
	}
	var all []latest
	for k, hits := range byValue {
		all = append(all, latest{k, hits[len(hits)-1]})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].h.at.After(all[j].h.at) })
	var out []string
	for i, l := range all {
		if i == n {
			out = append(out, fmt.Sprintf("… and %d more", len(all)-n))
			break
		}
		file, path, _ := strings.Cut(l.key, "\x00")
		change := show(l.h.old) + " → " + show(l.h.new)
		if l.h.hidden {
			change = "changed"
		}
		why := ""
		switch {
		case l.h.why != "":
			why = fmt.Sprintf(", because %q", clipLine(wholeLine(l.h.why), 80))
		case l.h.asked != "":
			why = fmt.Sprintf(", asked %q", clipLine(wholeLine(l.h.asked), 80))
		}
		out = append(out, fmt.Sprintf("%s %s: %s, %s%s", file, path, change, l.h.at.Local().Format("2 January"), why))
	}
	return out
}

// writeDifference prints one base's environments as a table: a column for
// each, named by the overlay's own folder when those names are enough.
func writeDifference(w io.Writer, d envDifference) {
	names := make([]string, len(d.envs))
	seen := map[string]bool{}
	short := true
	for i, e := range d.envs {
		names[i] = filepath.Base(e)
		if seen[names[i]] {
			short = false
		}
		seen[names[i]] = true
	}
	if !short || d.title {
		copy(names, d.envs)
	}
	width := 0
	for _, row := range d.values {
		if len(row) > 1 && len(row[0]) > width {
			width = len(row[0])
		}
	}
	cols := make([]int, len(names))
	for i, n := range names {
		cols[i] = len(n)
		for _, row := range d.values {
			if len(row) > i+1 && len(row[i+1]) > cols[i] {
				cols[i] = len(row[i+1])
			}
		}
	}
	line := func(first string, rest []string) string {
		s := "    " + first + strings.Repeat(" ", width-len(first))
		for i, v := range rest {
			s += "   " + v + strings.Repeat(" ", cols[i]-len(v))
		}
		return strings.TrimRight(s, " ")
	}
	if d.title {
		fmt.Fprintf(w, "  %s:\n", d.base)
	} else {
		fmt.Fprintf(w, "  The overlays built on %s:\n", d.base)
	}
	fmt.Fprintln(w, line("", names))
	for _, row := range d.values {
		if len(row) == 1 {
			fmt.Fprintln(w, "    "+row[0])
			continue
		}
		fmt.Fprintln(w, line(row[0], row[1:]))
	}
}

// envReader is an environment that reads a file, and the file that is that
// environment's own: the one a change to reaches it alone.
type envReader struct{ env, own string }

// An EnvReader is an environment that reads a shared file, and the file that
// is that environment's own, relative to the root it was found from.
type EnvReader struct{ Env, Own string }

// EnvironmentsReading is environmentsReading for other packages, so that what
// adopts a folder's files and what tells the person a file is shared read the
// repository the same way.
func EnvironmentsReading(root, file string) []EnvReader {
	var out []EnvReader
	for _, r := range environmentsReading(root, file) {
		out = append(out, EnvReader{r.env, r.own})
	}
	return out
}

// environmentsReading says which environments read a file, from what the
// repository's files say: the overlays built on the Kustomize folder it is in,
// the Helm releases whose values it is, and the environments whose Terraform
// var files sit beside it. Paths are relative to root. One reader or none
// means the file is nobody's shared file.
func environmentsReading(root, file string) []envReader {
	file = filepath.ToSlash(filepath.Clean(file))
	var out []envReader
	switch {
	case strings.HasSuffix(file, ".tfvars"):
		out = tfvarsReaders(root, file)
	case isYAML(strings.ToLower(file)):
		out = kustomizeReaders(root, file)
		if len(out) == 0 {
			out = helmValuesReaders(root, file)
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// productionLast orders environments as a person reads them: the ones that
// are not production first, and otherwise as given.
func productionLast(rs []envReader) {
	sort.SliceStable(rs, func(i, j int) bool {
		return !productionPath(rs[i].env) && productionPath(rs[j].env)
	})
}

// kustomizeReaders are the overlays built on the folder a file is in, each
// with its own patch of the file's objects, or else its kustomization.
func kustomizeReaders(root, file string) []envReader {
	ks := kustomizations(root)
	overlays := overlaysReached(ks, []string{file})
	if len(overlays) < 2 {
		return nil
	}
	short := map[string]int{}
	for _, o := range overlays {
		short[filepath.Base(o)]++
	}
	changed := objectsIn(filepath.Join(root, file))
	var out []envReader
	for _, o := range overlays {
		env := filepath.Base(o)
		if short[env] > 1 {
			env = o
		}
		own := ""
		entries, _ := os.ReadDir(filepath.Join(root, o))
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !isYAML(strings.ToLower(name)) || slices.Contains(kustomizationNames, name) {
				continue
			}
			for obj := range objectsIn(filepath.Join(root, o, name)) {
				if changed[obj] {
					own = filepath.ToSlash(filepath.Join(o, name))
				}
			}
			if own != "" {
				break
			}
		}
		if own == "" {
			for _, n := range kustomizationNames {
				if _, err := os.Stat(filepath.Join(root, o, n)); err == nil {
					own = filepath.ToSlash(filepath.Join(o, n))
					break
				}
			}
		}
		out = append(out, envReader{env, own})
	}
	productionLast(out)
	return out
}

// objectsIn is the set of Kubernetes objects in a YAML file, as kind/name.
func objectsIn(path string) map[string]bool {
	out := map[string]bool{}
	data, err := os.ReadFile(path)
	if err != nil || len(data) > maxFile {
		return out
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var o inventoryObject
		if err := dec.Decode(&o); err != nil {
			break
		}
		if o.Kind != "" && o.Metadata.Name != "" {
			out[o.Kind+"/"+o.Metadata.Name] = true
		}
	}
	return out
}

// helmValuesReaders are the Helm releases, from Flux HelmReleases and Argo CD
// Applications, whose chart is in this repository and whose values the file
// is: the chart's own values.yaml, which every release of it reads, or a
// values file the release names. Each release's own file is the values file
// it alone names, or else the file that defines it.
func helmValuesReaders(root, file string) []envReader {
	type release struct {
		name, file string
		reads      []string
	}
	var rs []release
	readBy := map[string]int{}
	for _, r := range chartReleases(root) {
		if r.chart == "" {
			continue
		}
		reads := []string{filepath.ToSlash(filepath.Join(r.chart, "values.yaml"))}
		for _, f := range r.valueFiles {
			if !strings.HasPrefix(f, "$") {
				reads = append(reads, filepath.ToSlash(filepath.Join(r.chart, f)))
			}
		}
		for _, f := range reads {
			readBy[f]++
		}
		rs = append(rs, release{r.name, filepath.ToSlash(r.file), reads})
	}
	var out []envReader
	for _, r := range rs {
		if !slices.Contains(r.reads, file) {
			continue
		}
		own := r.file
		for _, f := range r.reads {
			if readBy[f] == 1 {
				own = f
				break
			}
		}
		out = append(out, envReader{r.name, own})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].env < out[j].env })
	productionLast(out)
	return out
}

var varFileFlag = regexp.MustCompile(`-var-file[= ]+["']?([^\s"']+)`)

// tfvarsReaders are the environments that read a Terraform var file, from
// the folder it is in. A README's terraform lines say which var files each
// environment is given: the last named is that environment's own, and the
// others are shared. Without them, a file Terraform loads by itself
// (terraform.tfvars, *.auto.tfvars) or one named common, shared, global,
// default or base is read by every environment whose own var file sits
// beside it. A var file passed by CI, a Makefile or a wrapper is not seen.
func tfvarsReaders(root, file string) []envReader {
	dir := filepath.Dir(file)
	entries, err := os.ReadDir(filepath.Join(root, dir))
	if err != nil {
		return nil
	}
	here := map[string]bool{}
	var readme string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".tfvars") {
			here[filepath.ToSlash(filepath.Join(dir, name))] = true
		}
		if strings.EqualFold(name, "README.md") {
			readme = filepath.Join(root, dir, name)
		}
	}
	if readme == "" {
		readme = filepath.Join(root, "README.md")
	}
	exists := func(rel string) bool {
		if here[rel] {
			return true
		}
		_, err := os.Stat(filepath.Join(root, rel))
		return err == nil && strings.HasSuffix(rel, ".tfvars")
	}
	envName := func(rel string) string { return strings.TrimSuffix(filepath.Base(rel), ".tfvars") }

	var out []envReader
	if b, err := os.ReadFile(readme); err == nil && len(b) <= maxFile {
		seen := map[string]bool{}
		for _, line := range strings.Split(string(b), "\n") {
			var files []string
			for _, m := range varFileFlag.FindAllStringSubmatch(line, -1) {
				rel := filepath.ToSlash(filepath.Join(dir, m[1]))
				if exists(rel) {
					files = append(files, rel)
				}
			}
			if len(files) < 2 {
				continue
			}
			own := files[len(files)-1]
			if seen[own] || !slices.Contains(files[:len(files)-1], file) && own != file {
				continue
			}
			seen[own] = true
			if own != file {
				out = append(out, envReader{envName(own), own})
			}
		}
		if len(seen) > 0 {
			return out
		}
	}
	shared := func(rel string) bool {
		base := filepath.Base(rel)
		switch strings.TrimSuffix(base, ".tfvars") {
		case "terraform", "common", "shared", "global", "default", "base":
			return true
		}
		return strings.HasSuffix(base, ".auto.tfvars")
	}
	if !shared(file) {
		return nil
	}
	for rel := range here {
		if !shared(rel) {
			out = append(out, envReader{envName(rel), rel})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].env < out[j].env })
	productionLast(out)
	return out
}
