package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// An Argo CD ApplicationSet makes one Application for each set of values its
// generators give, from a template. The inventory reads the generators it can
// follow from the files alone (a list, Git folders or files of this
// repository, and combinations of them), fills in the template for each, and
// says what each Application deploys. Clusters and the other generators are
// known only to Argo CD when it runs, so for them it says what they select,
// and matches the template's paths against the repository's folders.

// appSetGenerator is one generator of an ApplicationSet.
type appSetGenerator struct {
	Clusters *struct {
		Selector struct {
			MatchLabels      map[string]string `yaml:"matchLabels"`
			MatchExpressions []struct {
				Key, Operator string
				Values        []string
			} `yaml:"matchExpressions"`
		}
	}
	List *struct {
		Elements     []map[string]any
		ElementsYaml string `yaml:"elementsYaml"`
	}
	Git *struct {
		RepoURL     string `yaml:"repoURL"`
		Revision    string
		Directories []struct {
			Path    string
			Exclude bool
		}
		Files []struct {
			Path    string
			Exclude bool
		}
	}
	Matrix *struct{ Generators []appSetGenerator }
	Merge  *struct{ Generators []appSetGenerator }

	SCMProvider             *struct{} `yaml:"scmProvider"`
	PullRequest             *struct{} `yaml:"pullRequest"`
	ClusterDecisionResource *struct{} `yaml:"clusterDecisionResource"`
	Plugin                  *struct{} `yaml:"plugin"`
}

// generated is what generators give: the values for each Application they
// make, when the files say, and what they are in plain words.
type generated struct {
	says  string
	sets  []map[string]string
	known bool // false: the values are known only when Argo CD runs it
}

// appSetReader reads the ApplicationSets and Applications of one repository.
type appSetReader struct {
	root, origin string
	inv          *inventoryData
	all          []string // every folder and file of the repository, relative, read once
}

// planted is a fault a test plants, to see that the check it takes out is
// what makes the inventory right. It is empty outside tests.
var planted string

func plantedIs(fault string) bool { return planted == fault }

// here says whether a repository URL is this repository. With no origin,
// every URL is taken to be this repository's.
func (r *appSetReader) here(repo string) bool {
	if plantedIs("any-repo") {
		return true
	}
	return repo == "" || r.origin == "" || sameRepo(repo, r.origin)
}

// paths are every folder and file of the repository, relative to its root.
func (r *appSetReader) paths() []string {
	if r.all == nil {
		r.all = []string{}
		_ = filepath.Walk(r.root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return nil
			}
			if info.IsDir() {
				switch info.Name() {
				case ".git", "node_modules", ".cub-mini":
					return filepath.SkipDir
				}
			}
			if rel, _ := filepath.Rel(r.root, path); rel != "." && !strings.HasPrefix(filepath.Base(rel), ".") {
				r.all = append(r.all, filepath.ToSlash(rel))
			}
			return nil
		})
	}
	return r.all
}

// glob is the folders (dirs) or files of the repository a pattern matches,
// with * for one part of a path and ** for any number. Each match comes with
// what the pattern's wildcards matched.
func (r *appSetReader) glob(pattern string, dirs bool) [][2]string {
	pattern = strings.Trim(filepath.ToSlash(filepath.Clean(strings.TrimPrefix(pattern, "./"))), "/")
	var re strings.Builder
	re.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; {
		case strings.HasPrefix(pattern[i:], "**/"):
			re.WriteString("(?:(.*)/)?")
			i += 2
		case strings.HasPrefix(pattern[i:], "**"):
			re.WriteString("(.*)")
			i++
		case c == '*':
			re.WriteString("([^/]*)")
		case c == '?':
			re.WriteString("([^/])")
		default:
			re.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	re.WriteString("$")
	m, err := regexp.Compile(re.String())
	if err != nil {
		return nil
	}
	var out [][2]string
	for _, p := range r.paths() {
		got := m.FindStringSubmatch(p)
		if got == nil {
			continue
		}
		st, err := os.Stat(filepath.Join(r.root, p))
		if err != nil || st.IsDir() != dirs {
			continue
		}
		var parts []string
		for _, g := range got[1:] {
			if g != "" {
				parts = append(parts, g)
			}
		}
		out = append(out, [2]string{p, strings.Join(parts, "/")})
	}
	return out
}

// generate is what a list of generators gives: an Application for each set
// of values of each generator.
func (r *appSetReader) generate(gens []appSetGenerator) generated {
	out := generated{known: true}
	var says []string
	for _, g := range gens {
		one := r.generator(g)
		says = append(says, one.says)
		out.sets = append(out.sets, one.sets...)
		out.known = out.known && one.known
	}
	out.says = strings.Join(says, "; and ")
	if len(gens) == 0 {
		out.says, out.known = "with no generator", false
	}
	return out
}

func (r *appSetReader) generator(g appSetGenerator) generated {
	switch {
	case g.Clusters != nil:
		return generated{says: "for each cluster " + clusterSelector(g.Clusters.Selector.MatchLabels, g.Clusters.Selector.MatchExpressions)}
	case g.List != nil:
		if g.List.ElementsYaml != "" {
			return generated{says: "for each entry of a list it makes from other values when Argo CD runs it"}
		}
		var sets []map[string]string
		var names []string
		for _, e := range g.List.Elements {
			set := map[string]string{}
			flatten("", map[string]any(e), set)
			sets = append(sets, set)
			for _, k := range []string{"name", "cluster", "env", "environment", "stage"} {
				if set[k] != "" {
					names = append(names, set[k])
					break
				}
			}
		}
		says := fmt.Sprintf("for each of the %d entries of its list", len(sets))
		if len(sets) == 1 {
			says = "for the one entry of its list"
		}
		if len(names) == len(sets) && len(names) > 0 {
			says = "for each entry of its list: " + strings.Join(names, ", ")
		}
		return generated{says: says, sets: sets, known: !plantedIs("no-list")}
	case g.Git != nil && len(g.Git.Directories) > 0:
		return r.gitGenerator(g.Git.RepoURL, g.Git.Revision, "folder", true, g.Git.Directories)
	case g.Git != nil:
		return r.gitGenerator(g.Git.RepoURL, g.Git.Revision, "file", false, g.Git.Files)
	case g.Matrix != nil && len(g.Matrix.Generators) == 2:
		a, b := r.generator(g.Matrix.Generators[0]), r.generator(g.Matrix.Generators[1])
		out := generated{says: "for each combination of two generators (" + a.says + "; " + b.says + ")", known: a.known && b.known}
		for _, x := range a.sets {
			for _, y := range b.sets {
				set := map[string]string{}
				for k, v := range x {
					set[k] = v
				}
				for k, v := range y {
					set[k] = v
				}
				out.sets = append(out.sets, set)
			}
		}
		return out
	case g.Merge != nil:
		var says []string
		for _, c := range g.Merge.Generators {
			says = append(says, r.generator(c).says)
		}
		return generated{says: "for each set of values its merged generators give (" + strings.Join(says, "; ") + ")"}
	case g.SCMProvider != nil:
		return generated{says: "for each repository a Git hosting service lists when Argo CD runs it"}
	case g.PullRequest != nil:
		return generated{says: "for each open pull request, when Argo CD runs it"}
	case g.ClusterDecisionResource != nil:
		return generated{says: "for each cluster a decision resource in the cluster names"}
	case g.Plugin != nil:
		return generated{says: "for each set of values a generator plugin returns"}
	}
	return generated{says: "from a generator this inventory does not read"}
}

// clusterSelector says in words which clusters a selector picks.
func clusterSelector(labels map[string]string, exprs []struct {
	Key, Operator string
	Values        []string
}) string {
	var parts []string
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		parts = append(parts, k+"="+labels[k])
	}
	labeled := ""
	if len(parts) > 0 {
		labeled = "labeled " + strings.Join(parts, " and ")
	}
	var rules []string
	for _, e := range exprs {
		switch e.Operator {
		case "In":
			rules = append(rules, e.Key+" is one of "+strings.Join(e.Values, ", "))
		case "NotIn":
			rules = append(rules, e.Key+" is not "+strings.Join(e.Values, " or "))
		case "Exists":
			rules = append(rules, "it has a label "+e.Key)
		case "DoesNotExist":
			rules = append(rules, "it has no label "+e.Key)
		}
	}
	switch {
	case labeled != "" && len(rules) > 0:
		return labeled + ", where " + strings.Join(rules, " and ")
	case labeled != "":
		return labeled
	case len(rules) > 0:
		return "where " + strings.Join(rules, " and ")
	}
	return "Argo CD manages"
}

// gitGenerator gives a set of values for each folder or file of this
// repository its patterns match. Those of another repository are known only
// when Argo CD runs it.
func (r *appSetReader) gitGenerator(repo, revision, what string, dirs bool, patterns []struct {
	Path    string
	Exclude bool
}) generated {
	var shown []string
	for _, p := range patterns {
		if !p.Exclude {
			shown = append(shown, p.Path)
		}
	}
	says := "for each " + what + " matching " + strings.Join(shown, ", ")
	if !r.here(repo) {
		return generated{says: says + " in " + repo + ", another repository"}
	}
	if !dirs && plantedIs("no-files") {
		return generated{says: says}
	}
	if revision != "" && revision != "HEAD" {
		says += " at " + revision
	}
	excluded := map[string]bool{}
	var matched []string
	for _, p := range patterns {
		for _, m := range r.glob(p.Path, dirs) {
			if p.Exclude {
				excluded[m[0]] = true
			} else {
				matched = append(matched, m[0])
			}
		}
	}
	out := generated{says: says, known: true}
	for _, m := range matched {
		if excluded[m] {
			continue
		}
		dir := m
		set := map[string]string{}
		if !dirs {
			dir = filepath.ToSlash(filepath.Dir(m))
			if b, err := os.ReadFile(filepath.Join(r.root, m)); err == nil && len(b) <= maxFile {
				var v any
				if yaml.Unmarshal(b, &v) == nil {
					flatten("", v, set)
				}
			}
			set["path.filename"] = filepath.Base(m)
			set["path.filenameNormalized"] = normalized(filepath.Base(m))
		}
		for i, part := range strings.Split(dir, "/") {
			set[fmt.Sprintf("path[%d]", i)] = part
		}
		set["path"], set["path.path"] = dir, dir
		set["path.basename"] = filepath.Base(dir)
		set["path.basenameNormalized"] = normalized(filepath.Base(dir))
		out.sets = append(out.sets, set)
	}
	return out
}

var notInName = regexp.MustCompile(`[^a-z0-9-]+`)

// normalized is a name as Argo CD normalizes it for a Kubernetes name.
func normalized(s string) string { return notInName.ReplaceAllString(strings.ToLower(s), "-") }

// appSetAction is one action of an ApplicationSet template, in either of its
// template languages: {{name}} or {{ .name }}.
var appSetAction = regexp.MustCompile(`\{\{-?\s*(.*?)\s*-?\}\}`)

// fill is a template filled in with one Application's values, and the values
// it put in; false when an action is not a plain value of the set, such as
// a function.
func fill(s string, set map[string]string) (string, []string, bool) {
	ok := true
	var put []string
	out := appSetAction.ReplaceAllStringFunc(s, func(a string) string {
		key := strings.TrimPrefix(appSetAction.FindStringSubmatch(a)[1], ".")
		v, has := set[key]
		if !has {
			ok = false
			return a
		}
		put = append(put, v)
		return v
	})
	return out, put, ok
}

// pathPattern is a templated path with each action standing for one part of
// a path, and whether any of its parts is written out, so that it can only
// match some of the repository's folders.
func pathPattern(s string) (string, bool) {
	p := appSetAction.ReplaceAllString(strings.TrimPrefix(s, "./"), "*")
	for _, part := range strings.Split(p, "/") {
		if part != "" && part != "*" && part != "." {
			return p, true
		}
	}
	return p, false
}

// valueFilesRead is one value file a template names, and the files of this
// repository it is for each Application.
type valueFilesRead struct {
	template string
	found    [][2]string // file, then what the template's values were for it
	other    string      // the other repository it is in
}

// appSet reads one ApplicationSet: records what it deploys and the value
// files it reads, and returns the lines that say so.
func (r *appSetReader) appSet(o inventoryObject, file string) (string, []string) {
	gen := r.generate(o.Spec.Generators)
	what := "Argo CD ApplicationSet " + named(o)
	by := deployer{what: what, file: file, note: gen.says}
	srcs := o.Spec.Template.Spec.Sources
	if plantedIs("no-sources") {
		srcs = nil
	}
	if s := o.Spec.Template.Spec.Source; s != nil && !plantedIs("no-source") {
		srcs = append([]argoInvSource{*s}, srcs...)
	}
	refs := map[string]string{}
	for _, s := range srcs {
		if s.Ref != "" {
			refs["$"+s.Ref] = s.RepoURL
		}
	}
	head := named(o) + ": one Application " + gen.says + " (" + file + ")"
	if plantedIs("no-generator") {
		by.note = ""
	}
	var lines []string
	for _, s := range srcs {
		switch {
		case s.Chart != "":
			lines = append(lines, strings.TrimSpace("chart "+s.Chart+" "+s.TargetRevision)+" from "+s.RepoURL)
		case s.Path != "":
			lines = append(lines, r.appSetPath(gen, s, by)...)
		default:
			continue
		}
		if s.Helm == nil {
			continue
		}
		for _, vf := range s.Helm.ValueFiles {
			if line := r.appSetValues(gen, s, vf, refs, by); line != "" {
				lines = append(lines, line)
			}
		}
	}
	return head, lines
}

// appSetPath records the folders of this repository a source's path is for
// each Application, and says what they are.
func (r *appSetReader) appSetPath(gen generated, s argoInvSource, by deployer) []string {
	at := ""
	if s.TargetRevision != "" && s.TargetRevision != "HEAD" {
		at = ", at " + s.TargetRevision
	}
	templatedPath := appSetAction.MatchString(s.Path) || appSetAction.MatchString(s.RepoURL)
	if !templatedPath || (gen.known && len(gen.sets) > 0) {
		var here, other []string
		ok := true
		sets := gen.sets
		if !templatedPath {
			sets = []map[string]string{{}}
		}
		for _, set := range sets {
			p, _, okPath := fill(s.Path, set)
			repo, _, okRepo := fill(s.RepoURL, set)
			if !okPath || !okRepo {
				ok = false
				break
			}
			p = filepath.ToSlash(filepath.Clean(strings.TrimPrefix(p, "./")))
			if !r.here(repo) {
				other = appendNew(other, p+" in "+repo)
				continue
			}
			here = appendNew(here, p)
		}
		if ok {
			var lines []string
			for _, p := range here {
				r.inv.deployedBy[p] = append(r.inv.deployedBy[p], by)
			}
			if len(here) > 0 {
				lines = append(lines, "deploys "+listShort(here, 6)+" in this repository"+at)
			}
			if len(other) > 0 {
				lines = append(lines, "deploys "+listShort(other, 3)+", another repository"+at+", so nothing of this one")
			}
			if len(here)+len(other) == 0 {
				lines = append(lines, "deploys "+s.Path+at+"; the generator gives no Application from the files here")
			}
			return lines
		}
	}
	// A templated URL is taken to be this repository's, as Applications'
	// are, since a template usually fills in its own.
	if !appSetAction.MatchString(s.RepoURL) && !r.here(s.RepoURL) {
		return []string{"deploys " + s.Path + " in " + s.RepoURL + ", another repository" + at + ", so nothing of this one"}
	}
	pattern, bounded := pathPattern(s.Path)
	if !bounded {
		r.inv.unknownPaths = append(r.inv.unknownPaths, deployer{what: by.what, file: by.file, note: "whose path " + s.Path + " is made only when Argo CD runs it"})
		return []string{"deploys " + s.Path + at + ": the path is made when Argo CD runs it, and the files do not say what it is"}
	}
	var found []string
	for _, m := range r.glob(pattern, true) {
		if plantedIs("no-glob") {
			break
		}
		found = append(found, m[0])
		maybe := by
		maybe.note = "whose path " + s.Path + " Argo CD fills in when it runs"
		r.inv.maybeBy[m[0]] = append(r.inv.maybeBy[m[0]], maybe)
	}
	line := "deploys " + s.Path + at + ", filled in when Argo CD runs it"
	if len(found) > 0 {
		return []string{line + "; in this repository that can be " + listShort(found, 6)}
	}
	return []string{line + "; no folder of this repository matches it"}
}

// appSetValues records the value files of this repository a source reads,
// through another source's ref or from its own folder, and says what they are.
func (r *appSetReader) appSetValues(gen generated, s argoInvSource, vf string, refs map[string]string, by deployer) string {
	read := valueFilesRead{template: vf}
	path := vf
	if strings.HasPrefix(vf, "$") {
		ref, rest, _ := strings.Cut(vf, "/")
		repo, has := refs[ref]
		if plantedIs("no-ref") {
			return ""
		}
		if !has {
			return "with values from " + vf + ", from a source this ApplicationSet does not have"
		}
		if !appSetAction.MatchString(repo) && !r.here(repo) {
			return "with values from " + rest + " in " + repo + ", another repository"
		}
		path, read.template = rest, rest
	} else {
		if appSetAction.MatchString(s.Path) || !r.here(s.RepoURL) {
			return ""
		}
		// The chart's own values.yaml is part of the chart.
		if filepath.Clean(vf) == "values.yaml" {
			return ""
		}
		path = filepath.Join(s.Path, vf)
		read.template = filepath.ToSlash(path)
	}
	if appSetAction.MatchString(path) && gen.known && len(gen.sets) > 0 {
		for _, set := range gen.sets {
			p, put, ok := fill(path, set)
			if !ok {
				read.found = nil
				break
			}
			p = filepath.ToSlash(filepath.Clean(p))
			if st, err := os.Stat(filepath.Join(r.root, p)); err == nil && !st.IsDir() {
				read.found = append(read.found, [2]string{p, strings.Join(put, "/")})
			}
		}
	} else if pattern, bounded := pathPattern(path); bounded {
		read.found = r.glob(pattern, false)
	}
	for _, f := range read.found {
		dir := filepath.ToSlash(filepath.Dir(f[0]))
		v := by
		v.note = ""
		if f[1] != "" {
			v.note = "where " + strings.Join(appSetAction.FindAllString(path, -1), "/") + " is " + f[1]
		}
		r.inv.valuesFor[dir] = append(r.inv.valuesFor[dir], v)
		r.inv.valueFiles[dir] = appendNew(r.inv.valueFiles[dir], filepath.Base(f[0]))
	}
	r.inv.valueReads = append(r.inv.valueReads, appSetValueRead{by: by, read: read})
	line := "with values from " + read.template
	switch {
	case len(read.found) == 0:
		return line + ": no such file in this repository"
	case !appSetAction.MatchString(path):
		return line
	}
	var whos []string
	for _, f := range read.found {
		whos = append(whos, f[1])
	}
	return line + ", kept here for " + listShort(whos, 6)
}

type appSetValueRead struct {
	by   deployer
	read valueFilesRead
}

// argoValueFiles records the value files of this repository an Argo CD
// Application's sources read, through another of its sources' ref or from
// its chart's folder, so that their folders are not said to be deployed by
// nothing.
func (r *appSetReader) argoValueFiles(srcs []argoInvSource, by deployer) {
	refs := map[string]string{}
	for _, s := range srcs {
		if s.Ref != "" {
			refs["$"+s.Ref] = s.RepoURL
		}
	}
	for _, s := range srcs {
		if s.Helm == nil || s.Path == "" && s.Chart == "" {
			continue
		}
		for _, vf := range s.Helm.ValueFiles {
			path := ""
			if strings.HasPrefix(vf, "$") {
				ref, rest, _ := strings.Cut(vf, "/")
				if repo, has := refs[ref]; has && !plantedIs("no-ref") && (strings.Contains(repo, templated) || r.here(repo)) {
					path = rest
				}
			} else if s.Path != "" && r.here(s.RepoURL) {
				path = filepath.Join(s.Path, vf)
			}
			if path == "" || strings.Contains(path, templated) {
				continue
			}
			path = filepath.ToSlash(filepath.Clean(path))
			if st, err := os.Stat(filepath.Join(r.root, path)); err == nil && !st.IsDir() {
				dir := filepath.ToSlash(filepath.Dir(path))
				r.inv.valuesFor[dir] = append(r.inv.valuesFor[dir], by)
				r.inv.valueFiles[dir] = appendNew(r.inv.valueFiles[dir], filepath.Base(path))
			}
		}
	}
}

// valueDifferences are the values that differ between the files one value
// file of an ApplicationSet is for each Application, as the differences
// between environments are for overlays.
func valueDifferences(root string, reads []appSetValueRead) []envDifference {
	var out []envDifference
	for _, vr := range reads {
		if len(vr.read.found) < 2 {
			continue
		}
		vals := map[string]map[string]string{}
		var names []string
		for _, f := range vr.read.found {
			b, err := os.ReadFile(filepath.Join(root, f[0]))
			if err != nil || len(b) > maxFile {
				continue
			}
			v, ok := Flat(f[0], b)
			if !ok || f[1] == "" || vals[f[1]] != nil {
				continue
			}
			vals[f[1]] = v
			names = append(names, f[1])
		}
		if len(names) < 2 {
			continue
		}
		if diff := differing(vals, names); len(diff) > 0 {
			out = append(out, envDifference{
				base:  vr.read.template + ", read by " + strings.TrimPrefix(vr.by.what, "Argo CD "),
				title: true, envs: names, values: diff})
		}
	}
	return out
}

// libraryLine says how a chart that nothing deploys reaches a cluster: built
// into the charts of this repository that depend on it.
func libraryLine(inv inventoryData, dir string) string {
	users := inv.chartUsers[dir]
	if len(users) == 0 || plantedIs("no-library") {
		return ""
	}
	sort.Strings(users)
	// Charts beside it are named by their folder alone.
	var names []string
	for _, u := range users {
		if filepath.Dir(u) == filepath.Dir(dir) {
			u = filepath.Base(u)
		}
		names = append(names, u)
	}
	if inv.library[dir] {
		if len(names) == 1 {
			return "a library chart: Helm builds it into " + names[0] + ", the one chart here that depends on it, and never deploys it alone"
		}
		if len(names) > 3 {
			names = names[:3]
		}
		return fmt.Sprintf("a library chart: Helm builds it into the %d charts here that depend on it, such as %s, and never deploys it alone",
			len(users), strings.Join(names[:len(names)-1], ", ")+" and "+names[len(names)-1])
	}
	return "deployed through the charts that depend on it: " + listShort(names, 3)
}

// listShort is a list, cut after n with how many more there are.
func listShort(items []string, n int) string {
	if len(items) > n {
		return strings.Join(items[:n], ", ") + fmt.Sprintf(" and %d more", len(items)-n)
	}
	return strings.Join(items, ", ")
}

func appendNew(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

// chartDependencies records, for each chart of this repository, the charts
// that take it as a dependency from a folder of the repository, and whether
// it is a library chart.
func chartDependencies(inv *inventoryData, dir string, data []byte) {
	var c struct {
		Type         string
		Dependencies []struct{ Repository string }
	}
	if yaml.Unmarshal(data, &c) != nil {
		return
	}
	if c.Type == "library" {
		inv.library[dir] = true
	}
	for _, d := range c.Dependencies {
		if rest, ok := strings.CutPrefix(d.Repository, "file://"); ok {
			dep := filepath.ToSlash(filepath.Clean(filepath.Join(dir, rest)))
			inv.chartUsers[dep] = append(inv.chartUsers[dep], dir)
		}
	}
}
