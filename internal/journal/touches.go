package journal

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// What a change to a workload touches, read from the repository: where it is
// deployed, the autoscalers, disruption budgets and quotas that apply to it,
// and who owns the file. A hold is a constraint the change breaks, worked out
// from the files: replicas an autoscaler will put back, a disruption budget no
// pod can be evicted under, more than the namespace's quota allows.
type touched struct {
	target, file, change string
	why                  *recorded
	reaches              []string
	lines                []touchLine
	owners               []string
}

type touchLine struct {
	text string
	hold string // why the change should wait, when it breaks the constraint
}

type k8sObject struct {
	kind, name, ns, file string
	doc                  map[string]any
}

var workloadValue = regexp.MustCompile(`^(Deployment|StatefulSet)/([^/]+)/(spec\.replicas|spec\.template\.spec\.containers.*\.resources\.requests\.(cpu|memory))$`)

// changeTouches works out what each workload a change reaches touches. tree is
// the repository as the change leaves it.
func changeTouches(tree string, files []reviewedFile) []touched {
	var objects []k8sObject
	var inv inventoryData
	read := false
	var out []touched
	for _, f := range files {
		byTarget := map[string][]reviewedValue{}
		var order []string
		for _, v := range f.values {
			m := workloadValue.FindStringSubmatch(v.Path)
			if m == nil {
				continue
			}
			t := m[1] + "/" + m[2]
			if byTarget[t] == nil {
				order = append(order, t)
			}
			byTarget[t] = append(byTarget[t], v)
		}
		if len(order) == 0 {
			continue
		}
		if !read {
			objects, inv, read = repoObjects(tree), readInventoryFiles(tree), true
		}
		for _, t := range order {
			kind, name, _ := strings.Cut(t, "/")
			vs := byTarget[t]
			tc := touched{target: t, file: f.name, why: vs[0].why}
			var parts []string
			for _, v := range vs {
				parts = append(parts, strings.TrimPrefix(v.Path, t+"/")+" "+change(v.Value))
			}
			tc.change = strings.Join(parts, ", ")
			w := workload(objects, kind, name, f.name)
			replicas := intAt(w.doc, 1, "spec", "replicas")
			for _, v := range vs {
				if strings.HasSuffix(v.Path, "spec.replicas") {
					if n, err := strconv.Atoi(v.New); err == nil {
						replicas = n
					}
				}
			}
			ns := w.ns
			dir := filepath.Dir(f.name)
			reached := overlaysReached(inv.users2ks(), []string{f.name})
			if ns == "" {
				ns = kustomizeNamespace(tree, dir)
				for _, o := range reached {
					if ns == "" {
						ns = kustomizeNamespace(tree, o)
					}
				}
			}
			if len(reached) == 0 {
				reached = []string{dir}
			}
			for _, o := range reached {
				tc.reaches = append(tc.reaches, o+", "+deployedLine(inv, o))
			}
			labels := stringMap(at(w.doc, "spec", "template", "metadata", "labels"))
			for _, o := range objects {
				if o.ns != "" && ns != "" && o.ns != ns {
					continue
				}
				switch o.kind {
				case "HorizontalPodAutoscaler":
					ref := at(o.doc, "spec", "scaleTargetRef")
					if str(at(ref, "kind")) != kind || str(at(ref, "name")) != name {
						continue
					}
					lo, hi := intAt(o.doc, 1, "spec", "minReplicas"), intAt(o.doc, 0, "spec", "maxReplicas")
					l := touchLine{text: fmt.Sprintf("HorizontalPodAutoscaler %s (%s) scales it between %d and %d replicas, whatever the file says", o.name, o.file, lo, hi)}
					if changesPath(vs, "spec.replicas") && (replicas < lo || (hi > 0 && replicas > hi)) {
						l.hold = fmt.Sprintf("%d replicas will not hold: HorizontalPodAutoscaler %s keeps %s between %d and %d. Change its minReplicas or maxReplicas instead.", replicas, o.name, name, lo, hi)
					}
					tc.lines = append(tc.lines, l)
				case "PodDisruptionBudget":
					sel := stringMap(at(o.doc, "spec", "selector", "matchLabels"))
					if len(sel) == 0 || !within(sel, labels) {
						continue
					}
					l := touchLine{}
					if v, ok := at(o.doc, "spec", "minAvailable").(int); ok {
						l.text = fmt.Sprintf("PodDisruptionBudget %s (%s) keeps %d of its pods running", o.name, o.file, v)
						if replicas <= v {
							l.hold = fmt.Sprintf("with %d replicas and PodDisruptionBudget %s keeping %d running, no pod can be evicted: draining a node or upgrading the cluster waits on it.", replicas, o.name, v)
						}
					} else if v, ok := at(o.doc, "spec", "maxUnavailable").(int); ok {
						l.text = fmt.Sprintf("PodDisruptionBudget %s (%s) lets %d of its pods be down at once", o.name, o.file, v)
						if v == 0 {
							l.hold = fmt.Sprintf("PodDisruptionBudget %s lets no pod of %s be evicted: draining a node or upgrading the cluster waits on it.", o.name, name)
						}
					} else {
						l.text = fmt.Sprintf("PodDisruptionBudget %s (%s) applies to its pods", o.name, o.file)
					}
					tc.lines = append(tc.lines, l)
				case "ResourceQuota":
					if o.ns == "" || ns == "" {
						continue
					}
					cpu, mem := podRequests(w.doc)
					for _, q := range []struct {
						key  string
						each float64
						unit string
					}{{"requests.cpu", cpu, "cpu"}, {"cpu", cpu, "cpu"}, {"requests.memory", mem, "memory"}, {"memory", mem, "memory"}, {"pods", 1, "pods"}} {
						hard, ok := quantity(str(at(o.doc, "spec", "hard", q.key)), q.unit)
						if !ok || q.each == 0 {
							continue
						}
						total := q.each * float64(replicas)
						l := touchLine{text: fmt.Sprintf("ResourceQuota %s (%s) allows %s %s in namespace %s; %d replicas ask for %s", o.name, o.file, showQuantity(hard, q.unit), q.key, ns, replicas, showQuantity(total, q.unit))}
						if total > hard {
							l.hold = fmt.Sprintf("%d replicas of %s ask for %s %s, and ResourceQuota %s allows %s in namespace %s for everything in it: the pods past it will not start.", replicas, name, showQuantity(total, q.unit), q.key, o.name, showQuantity(hard, q.unit), ns)
						}
						tc.lines = append(tc.lines, l)
					}
				}
			}
			tc.owners = codeOwners(tree, f.name)
			out = append(out, tc)
		}
	}
	return out
}

func changesPath(vs []reviewedValue, suffix string) bool {
	for _, v := range vs {
		if strings.HasSuffix(v.Path, suffix) {
			return true
		}
	}
	return false
}

// users2ks is the repository's kustomizations, as overlaysReached takes them.
func (inv inventoryData) users2ks() map[string][]string {
	ks := map[string][]string{}
	for dir := range inv.kustomized {
		ks[dir] = nil
	}
	for base, users := range inv.users {
		for _, u := range users {
			ks[u] = append(ks[u], base)
		}
	}
	return ks
}

// workload is the changed object, filled in from another file that holds it
// whole when the change is a patch, as a Kustomize overlay's is.
func workload(objects []k8sObject, kind, name, file string) k8sObject {
	var here, whole k8sObject
	for _, o := range objects {
		if o.kind != kind || o.name != name {
			continue
		}
		if o.file == file {
			here = o
		}
		if whole.doc == nil && at(o.doc, "spec", "template", "spec", "containers") != nil {
			whole = o
		}
	}
	switch {
	case here.doc == nil:
		return whole
	case at(here.doc, "spec", "template", "spec", "containers") != nil || whole.doc == nil:
		return here
	}
	// The patch's values over the whole object's.
	merged := k8sObject{kind: kind, name: name, ns: here.ns, file: file, doc: whole.doc}
	if merged.ns == "" {
		merged.ns = whole.ns
	}
	if r, ok := at(here.doc, "spec", "replicas").(int); ok {
		spec, _ := whole.doc["spec"].(map[string]any)
		copied := map[string]any{}
		for k, v := range spec {
			copied[k] = v
		}
		copied["replicas"] = r
		doc := map[string]any{}
		for k, v := range whole.doc {
			doc[k] = v
		}
		doc["spec"] = copied
		merged.doc = doc
	}
	return merged
}

// repoObjects are the Kubernetes objects in the repository's YAML files, a
// chart's templates aside.
func repoObjects(root string) []k8sObject {
	var out []k8sObject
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
		if !isYAML(strings.ToLower(path)) || info.Size() > maxFile || inChartTemplates(path) {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		dec := yaml.NewDecoder(bytes.NewReader(data))
		for {
			var doc map[string]any
			if err := dec.Decode(&doc); err != nil {
				if err == io.EOF {
					break
				}
				if _, shape := err.(*yaml.TypeError); shape {
					continue // a document of another shape, such as a list
				}
				break
			}
			kind, name := str(doc["kind"]), str(at(doc, "metadata", "name"))
			if kind != "" && name != "" {
				out = append(out, k8sObject{kind: kind, name: name, ns: str(at(doc, "metadata", "namespace")), file: filepath.ToSlash(rel), doc: doc})
			}
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].file < out[j].file })
	return out
}

// kustomizeNamespace is the namespace the kustomization in dir sets, or "".
func kustomizeNamespace(root, dir string) string {
	for _, n := range kustomizationNames {
		b, err := os.ReadFile(filepath.Join(root, dir, n))
		if err != nil {
			continue
		}
		var k struct {
			Namespace string `yaml:"namespace"`
		}
		_ = yaml.Unmarshal(b, &k)
		return k.Namespace
	}
	return ""
}

func at(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int:
		return strconv.Itoa(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

// intAt is the whole number at path, or def when there is none, as
// Kubernetes takes a missing replicas or minReplicas to be 1.
func intAt(v any, def int, path ...string) int {
	if n, ok := at(v, path...).(int); ok {
		return n
	}
	return def
}

func stringMap(v any) map[string]string {
	m, _ := v.(map[string]any)
	out := map[string]string{}
	for k, x := range m {
		out[k] = str(x)
	}
	return out
}

func within(sel, labels map[string]string) bool {
	for k, v := range sel {
		if labels[k] != v {
			return false
		}
	}
	return true
}

// podRequests is what one pod asks for: CPU in cores, memory in bytes.
func podRequests(doc map[string]any) (cpu, mem float64) {
	cs, _ := at(doc, "spec", "template", "spec", "containers").([]any)
	for _, c := range cs {
		if v, ok := quantity(str(at(c, "resources", "requests", "cpu")), "cpu"); ok {
			cpu += v
		}
		if v, ok := quantity(str(at(c, "resources", "requests", "memory")), "memory"); ok {
			mem += v
		}
	}
	return cpu, mem
}

var quantityRE = regexp.MustCompile(`^([0-9.]+)([a-zA-Z]*)$`)

// quantity reads a Kubernetes quantity: CPU in cores, memory in bytes, pods as a count.
func quantity(s, unit string) (float64, bool) {
	m := quantityRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	mult := map[string]float64{"": 1, "m": 0.001, "k": 1e3, "M": 1e6, "G": 1e9, "T": 1e12, "Ki": 1 << 10, "Mi": 1 << 20, "Gi": 1 << 30, "Ti": 1 << 40}
	f, ok := mult[m[2]]
	if !ok || (unit == "pods" && m[2] != "") {
		return 0, false
	}
	return n * f, true
}

func showQuantity(v float64, unit string) string {
	switch unit {
	case "cpu":
		if v < 1 {
			return fmt.Sprintf("%dm", int(math.Round(v*1000)))
		}
		return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
	case "memory":
		if v >= 1<<30 {
			return strconv.FormatFloat(math.Round(v/(1<<30)*10)/10, 'f', -1, 64) + "Gi"
		}
		return strconv.FormatFloat(math.Round(v/(1<<20)), 'f', -1, 64) + "Mi"
	}
	return strconv.Itoa(int(v))
}

// codeOwners are the owners CODEOWNERS gives a file: its last matching line.
func codeOwners(root, file string) []string {
	for _, p := range []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"} {
		b, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			continue
		}
		var owners []string
		for _, line := range strings.Split(string(b), "\n") {
			fs := strings.Fields(strings.SplitN(line, "#", 2)[0])
			if len(fs) < 1 {
				continue
			}
			if ownersMatch(fs[0], filepath.ToSlash(file)) {
				owners = fs[1:]
			}
		}
		return owners
	}
	return nil
}

// ownersMatch says whether a CODEOWNERS pattern, written as .gitignore's are,
// matches a file.
func ownersMatch(pattern, file string) bool {
	anchored := strings.HasPrefix(pattern, "/") || strings.Contains(strings.TrimSuffix(pattern, "/"), "/")
	p := strings.TrimPrefix(pattern, "/")
	dirOnly := strings.HasSuffix(p, "/")
	p = strings.TrimSuffix(p, "/")
	var re strings.Builder
	for i := 0; i < len(p); i++ {
		switch {
		case strings.HasPrefix(p[i:], "**/"):
			re.WriteString("(.*/)?")
			i += 2
		case strings.HasPrefix(p[i:], "**"):
			re.WriteString(".*")
			i++
		case p[i] == '*':
			re.WriteString("[^/]*")
		case p[i] == '?':
			re.WriteString("[^/]")
		default:
			re.WriteString(regexp.QuoteMeta(p[i : i+1]))
		}
	}
	expr := re.String()
	if !anchored {
		expr = "(.*/)?" + expr
	}
	if dirOnly {
		expr += "/.*"
	} else {
		expr += "(/.*)?"
	}
	ok, _ := regexp.MatchString("^"+expr+"$", file)
	return ok
}

// writeTouches prints what each changed workload touches, with the holds first.
func writeTouches(w io.Writer, ts []touched, markdown bool) {
	if len(ts) == 0 {
		return
	}
	var holds []string
	for _, t := range ts {
		for _, l := range t.lines {
			if l.hold != "" {
				holds = append(holds, l.hold)
			}
		}
	}
	code := func(s string) string {
		if markdown {
			return "`" + s + "`"
		}
		return s
	}
	if markdown {
		fmt.Fprintln(w, "\n#### What this change touches")
	} else {
		fmt.Fprintln(w, "\nWhat this change touches")
	}
	for _, h := range holds {
		if markdown {
			fmt.Fprintf(w, "\n> **HOLD.** %s\n", h)
		} else {
			fmt.Fprintf(w, "  HOLD. %s\n", h)
		}
	}
	for _, t := range ts {
		if markdown {
			fmt.Fprintf(w, "\n%s in %s: %s\n", code(t.target), code(t.file), t.change)
		} else {
			fmt.Fprintf(w, "\n  %s in %s: %s\n", t.target, t.file, t.change)
		}
		item := func(format string, a ...any) {
			if markdown {
				fmt.Fprintf(w, "- "+format+"\n", a...)
			} else {
				fmt.Fprintf(w, "      "+format+"\n", a...)
			}
		}
		if markdown {
			fmt.Fprintln(w)
		}
		if t.why != nil {
			switch {
			case t.why.reason != "":
				item("why: %s", t.why.reason)
			case t.why.asked != "" && !markdown:
				item("asked: %s", oneLine(t.why.asked))
			}
		}
		for _, r := range t.reaches {
			item("reaches %s", r)
		}
		for _, l := range t.lines {
			mark := "applies"
			if l.hold != "" {
				mark = "HOLD"
			}
			item("%s: %s", mark, l.text)
		}
		if len(t.lines) == 0 {
			item("no autoscaler, disruption budget or quota in this repository applies to it")
		}
		if len(t.owners) > 0 {
			item("owners: %s (CODEOWNERS)", strings.Join(t.owners, ", "))
		}
	}
}
