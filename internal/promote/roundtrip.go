package promote

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/terminal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// The round trip between Git and the hub, as two commands a person types:
// deploy-from-hub points the one Argo CD Application or Flux Kustomization that
// deploys a copy from Git at the hub's OCI address for it, and back-to-git
// writes the copy into that Git folder and puts the controller back as it was
// found. Both read the cluster with kubectl in the context named, and write
// into the hub, on the copy's Space, what they changed and how to put it back.

// deployedKey and backKey are the annotations on a copy's Space: what
// deploy-from-hub changed on the cluster, as JSON, and what back-to-git did.
const (
	deployedKey = "mini.confighub.com/deployed-from-hub"
	backKey     = "mini.confighub.com/back-to-git"
	// madeLabel marks the Flux objects deploy-from-hub makes, so that only
	// those are ever deleted.
	madeLabel = "mini.confighub.com/deployed-from-hub"
	// backTrailer ends each commit back-to-git makes, so that running it again
	// knows its own commit from someone else's.
	backTrailer = "Written-by: cub mini back-to-git "
)

// RoundTripWait is how long each command waits for the controller, and for
// the push back-to-git asks for.
var RoundTripWait = 4 * time.Minute

// pollEvery is how often a wait looks again.
var pollEvery = 3 * time.Second

type objRef struct{ Group, Kind, Namespace, Name string }

func (o objRef) String() string {
	if o.Namespace == "" {
		return strings.ToLower(o.Kind) + " " + o.Name
	}
	return strings.ToLower(o.Kind) + " " + o.Namespace + "/" + o.Name
}

func refOf(doc map[string]any) objRef {
	apiVersion, _ := doc["apiVersion"].(string)
	group := ""
	if i := strings.Index(apiVersion, "/"); i >= 0 {
		group = apiVersion[:i]
	}
	kind, _ := doc["kind"].(string)
	meta, _ := doc["metadata"].(map[string]any)
	name, _ := meta["name"].(string)
	ns, _ := meta["namespace"].(string)
	return objRef{group, kind, ns, name}
}

// sameObject matches two references. An object with no namespace on one side
// is placed by its controller's destination, so only its kind and name count.
func sameObject(a, b objRef) bool {
	if a.Group != b.Group || a.Kind != b.Kind || a.Name != b.Name {
		return false
	}
	return a.Namespace == b.Namespace || a.Namespace == "" || b.Namespace == ""
}

func holds(list []objRef, o objRef) bool {
	for _, x := range list {
		if sameObject(x, o) {
			return true
		}
	}
	return false
}

// deployer is one Argo CD Application or Flux Kustomization, and what it deploys.
type deployer struct {
	Controller string // argocd or flux
	Namespace  string
	Name       string
	// Git, for a Git source: the repository, the folder, the branch, and the
	// commit last deployed.
	GitURL, GitPath, Branch, Revision string
	// Hub names the Space it pulls from the hub's OCI address, if it does.
	Hub string
	// Other says what else it deploys from: a Helm chart, an OCI image, a
	// bucket, or several sources.
	Other     string
	Suspended bool
	Objects   []objRef
	// Destination is the namespace an object that names none goes to.
	Destination string
	// ManagedBy is the Argo CD Application that deploys this one, which
	// would set its source back.
	ManagedBy string
	// SourceRef is a Flux Kustomization's GitRepository, as NAMESPACE/NAME.
	SourceRef string
	// Unsupported names what it does that the hub's copy would not carry.
	Unsupported []string
	source      map[string]any
}

func (d deployer) kind() string {
	if d.Controller == "flux" {
		return "Kustomization"
	}
	return "Application"
}

func (d deployer) String() string {
	what := "Argo CD Application"
	if d.Controller == "flux" {
		what = "Flux Kustomization"
	}
	from := ""
	switch {
	case d.Hub != "":
		from = "from the hub's " + d.Hub
	case d.GitURL != "":
		from = "from " + d.GitURL + ", path " + d.GitPath
		if d.Branch != "" {
			from += ", at " + d.Branch
		}
	case d.Other != "":
		from = "from " + d.Other
	}
	s := fmt.Sprintf("%s %s/%s %s", what, d.Namespace, d.Name, from)
	if d.Suspended {
		s += " (suspended)"
	}
	return s
}

// kube runs kubectl against one context; KUBECONFIG, or --kubeconfig, says
// where the context is.
type kube struct{ Kubectl, Kubeconfig, Context string }

func (k kube) run(input []byte, args ...string) ([]byte, error) {
	bin := k.Kubectl
	if bin == "" {
		bin = "kubectl"
	}
	var full []string
	if k.Kubeconfig != "" {
		full = append(full, "--kubeconfig", k.Kubeconfig)
	}
	full = append(full, "--context", k.Context)
	full = append(full, args...)
	cmd := exec.Command(bin, full...)
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("kubectl %s: %s", strings.Join(args, " "), firstOf(strings.TrimSpace(stderr.String()), err.Error()))
	}
	return out, nil
}

func firstOf(s, otherwise string) string {
	if s == "" {
		return otherwise
	}
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func (k kube) object(args ...string) (map[string]any, error) {
	b, err := k.run(nil, append(args, "-o", "json")...)
	if err != nil {
		return nil, err
	}
	var v map[string]any
	return v, json.Unmarshal(b, &v)
}

// exists reads one object, or nil when there is none.
func (k kube) exists(args ...string) (map[string]any, error) {
	b, err := k.run(nil, append(args, "--ignore-not-found", "-o", "json")...)
	if err != nil || len(bytes.TrimSpace(b)) == 0 {
		return nil, err
	}
	var v map[string]any
	return v, json.Unmarshal(b, &v)
}

// items lists every object of a kind in every namespace. A kind the cluster
// does not have, such as a controller that is not installed, is none.
func (k kube) items(resource string) ([]map[string]any, error) {
	b, err := k.run(nil, "get", resource, "-A", "-o", "json")
	if err != nil {
		if strings.Contains(err.Error(), "doesn't have a resource type") || strings.Contains(err.Error(), "the server could not find the requested resource") {
			return nil, nil
		}
		return nil, err
	}
	var list struct{ Items []map[string]any }
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("decode %s: %w", resource, err)
	}
	return list.Items, nil
}

const (
	argoApps      = "applications.argoproj.io"
	fluxKusts     = "kustomizations.kustomize.toolkit.fluxcd.io"
	fluxGitRepos  = "gitrepositories.source.toolkit.fluxcd.io"
	fluxOCIRepos  = "ocirepositories.source.toolkit.fluxcd.io"
	ociSpaceInURL = "/space/"
)

// spaceInURL is the Space an OCI address of the hub names: .../space/SLUG,
// with any tag or digest left off.
func spaceInURL(u string) string {
	i := strings.LastIndex(u, ociSpaceInURL)
	if i < 0 || !strings.HasPrefix(u, "oci://") {
		return ""
	}
	s := u[i+len(ociSpaceInURL):]
	s, _, _ = strings.Cut(s, "@")
	s, _, _ = strings.Cut(s, ":")
	return strings.Trim(s, "/")
}

func str(v any, keys ...string) string { return text(at(v, keys...)) }

func list(v any, keys ...string) []any { l, _ := at(v, keys...).([]any); return l }

// readDeployers reads the cluster's Argo CD Applications and Flux
// Kustomizations, with what each deploys and from where.
func readDeployers(k kube, controller string) ([]deployer, error) {
	var out []deployer
	if controller != "flux" {
		apps, err := k.items(argoApps)
		if err != nil {
			return nil, err
		}
		for _, a := range apps {
			out = append(out, argoDeployer(a))
		}
	}
	if controller != "argocd" {
		kss, err := k.items(fluxKusts)
		if err != nil {
			return nil, err
		}
		if len(kss) > 0 {
			gits, err := k.items(fluxGitRepos)
			if err != nil {
				return nil, err
			}
			ocis, err := k.items(fluxOCIRepos)
			if err != nil {
				return nil, err
			}
			for _, ks := range kss {
				out = append(out, fluxDeployer(ks, gits, ocis))
			}
		}
	}
	return out, nil
}

func argoDeployer(a map[string]any) deployer {
	d := deployer{Controller: "argocd", Namespace: str(a, "metadata", "namespace"), Name: str(a, "metadata", "name"), Destination: str(a, "spec", "destination", "namespace")}
	// An Application another one deploys gets its source set back by it.
	if parent := str(a, "metadata", "annotations", "argocd.argoproj.io/tracking-id"); parent != "" {
		d.ManagedBy = parent
	}
	for _, r := range list(a, "status", "resources") {
		d.Objects = append(d.Objects, objRef{str(r, "group"), str(r, "kind"), str(r, "namespace"), str(r, "name")})
	}
	if len(list(a, "spec", "sources")) > 0 {
		d.Other = "several sources"
		return d
	}
	src, _ := at(a, "spec", "source").(map[string]any)
	d.source = src
	repo := str(src, "repoURL")
	switch {
	case spaceInURL(repo) != "":
		d.Hub = spaceInURL(repo)
	case str(src, "chart") != "":
		d.Other = "the Helm chart " + str(src, "chart") + " in " + repo
	case strings.HasPrefix(repo, "oci://"):
		d.Other = repo
	default:
		d.GitURL, d.GitPath, d.Branch = repo, path.Clean(strings.TrimPrefix(str(src, "path"), "./")), str(src, "targetRevision")
		if d.Branch == "" {
			d.Branch = "HEAD"
		}
		d.Revision = str(a, "status", "sync", "revision")
		for _, k := range []string{"helm", "kustomize", "directory", "plugin"} {
			if at(src, k) != nil {
				d.Unsupported = append(d.Unsupported, "source."+k)
			}
		}
		// Argo CD renders a folder with a kustomization.yaml with Kustomize
		// whether or not the Application names it, and reports that it did.
		if str(a, "status", "sourceType") == "Kustomize" && !contains(d.Unsupported, "source.kustomize") {
			d.Unsupported = append(d.Unsupported, "source.kustomize")
		}
	}
	return d
}

func fluxDeployer(ks map[string]any, gits, ocis []map[string]any) deployer {
	d := deployer{Controller: "flux", Namespace: str(ks, "metadata", "namespace"), Name: str(ks, "metadata", "name")}
	d.Suspended, _ = at(ks, "spec", "suspend").(bool)
	for _, e := range list(ks, "status", "inventory", "entries") {
		// Flux writes each entry as NAMESPACE_NAME_GROUP_KIND; a name has no "_".
		if p := strings.Split(str(e, "id"), "_"); len(p) == 4 {
			d.Objects = append(d.Objects, objRef{p[2], p[3], p[0], p[1]})
		}
	}
	refKind, refName, refNS := str(ks, "spec", "sourceRef", "kind"), str(ks, "spec", "sourceRef", "name"), str(ks, "spec", "sourceRef", "namespace")
	if refNS == "" {
		refNS = d.Namespace
	}
	find := func(in []map[string]any) map[string]any {
		for _, o := range in {
			if str(o, "metadata", "name") == refName && str(o, "metadata", "namespace") == refNS {
				return o
			}
		}
		return nil
	}
	switch refKind {
	case "GitRepository":
		g := find(gits)
		d.SourceRef = refNS + "/" + refName
		d.GitURL, d.GitPath = str(g, "spec", "url"), path.Clean(strings.TrimPrefix(str(ks, "spec", "path"), "./"))
		if d.GitPath == "." && str(ks, "spec", "path") == "" {
			d.GitPath = "."
		}
		d.Branch = str(g, "spec", "ref", "branch")
		if rev := str(ks, "status", "lastAppliedRevision"); strings.Contains(rev, "sha1:") {
			d.Revision = rev[strings.Index(rev, "sha1:")+len("sha1:"):]
		}
		for _, k := range []string{"postBuild", "patches", "images", "components", "namePrefix", "nameSuffix", "targetNamespace", "commonMetadata"} {
			if at(ks, "spec", k) != nil {
				d.Unsupported = append(d.Unsupported, "spec."+k)
			}
		}
	case "OCIRepository":
		u := str(find(ocis), "spec", "url")
		if s := spaceInURL(u); s != "" {
			d.Hub = s
		} else {
			d.Other = "the OCI repository " + u
		}
	default:
		d.Other = "a " + refKind + " " + refName
	}
	return d
}

// deploying keeps the deployers that deploy any of the copy's objects.
func deploying(all []deployer, objs []objRef) []deployer {
	var out []deployer
	for _, d := range all {
		for _, o := range objs {
			if holds(d.Objects, o) {
				out = append(out, d)
				break
			}
		}
	}
	return out
}

// chooseGit finds the one deployer that deploys the copy from Git today. It
// refuses when none does, when several do, or when something else deploys the
// copy as well, and says what it found.
func chooseGit(found []deployer, space string, objs []objRef) (deployer, error) {
	var git, hub, other []deployer
	for _, d := range found {
		switch {
		case d.Hub == space:
			hub = append(hub, d)
		case d.GitURL != "":
			git = append(git, d)
		default:
			other = append(other, d)
		}
	}
	names := func(ds []deployer) string {
		var s []string
		for _, d := range ds {
			s = append(s, "  "+d.String())
		}
		return strings.Join(s, "\n")
	}
	switch {
	case len(found) == 0:
		var o []string
		for _, x := range objs {
			o = append(o, x.String())
		}
		return deployer{}, fmt.Errorf("no Argo CD Application or Flux Kustomization on this cluster deploys %s (%s); nothing was changed", space, strings.Join(o, ", "))
	case len(hub) > 0 && len(git) == 0 && len(other) == 0:
		return hub[0], nil
	case len(git) == 0:
		return deployer{}, fmt.Errorf("nothing deploys %s from Git here; what deploys it:\n%s\nNothing was changed", space, names(found))
	case len(found) > 1:
		return deployer{}, fmt.Errorf("%d controllers deploy %s's objects; deploy-from-hub moves one, and changes nothing when there are several:\n%s", len(found), space, names(found))
	}
	return git[0], nil
}

// sameSet says what one list has that the other has not.
func objectDiff(managed, held []objRef) (onlyManaged, onlyHeld []objRef) {
	for _, m := range managed {
		if !holds(held, m) {
			onlyManaged = append(onlyManaged, m)
		}
	}
	for _, h := range held {
		if !holds(managed, h) {
			onlyHeld = append(onlyHeld, h)
		}
	}
	return
}

// templateDiffs names each value of the hub's pod template that differs from
// what runs. Only what the hub's copy sets is compared, since Kubernetes fills
// in the rest; a difference there means the switch would roll the pods.
func templateDiffs(want, live any, at string, out *[]string) {
	switch w := want.(type) {
	case map[string]any:
		l, _ := live.(map[string]any)
		for k, v := range w {
			p := k
			if at != "" {
				p = at + "." + k
			}
			if l == nil {
				*out = append(*out, p+" is "+jsonOf(v)+" in the hub, and not set on the cluster")
				continue
			}
			lv, ok := l[k]
			if !ok {
				*out = append(*out, p+" is "+jsonOf(v)+" in the hub, and not set on the cluster")
				continue
			}
			if samePodQuantity(at, v, lv) {
				continue
			}
			templateDiffs(v, lv, p, out)
		}
	case []any:
		l, _ := live.([]any)
		for i, v := range w {
			name := str(v, "name")
			var lv any
			label := strconv.Itoa(i)
			if name != "" {
				label = name
				for _, x := range l {
					if str(x, "name") == name {
						lv = x
					}
				}
			} else if i < len(l) {
				lv = l[i]
			}
			if lv == nil {
				*out = append(*out, at+"."+label+" is in the hub, and not on the cluster")
				continue
			}
			templateDiffs(v, lv, at+"."+label, out)
		}
	default:
		if scalarText(want) != scalarText(live) {
			*out = append(*out, at+" is "+jsonOf(want)+" in the hub, "+jsonOf(live)+" on the cluster")
		}
	}
}

func scalarText(v any) string {
	switch n := v.(type) {
	case int:
		return strconv.FormatFloat(float64(n), 'f', -1, 64)
	case int64:
		return strconv.FormatFloat(float64(n), 'f', -1, 64)
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

var workloadKinds = map[string]bool{"Deployment": true, "StatefulSet": true, "DaemonSet": true}

// workload is what shows that a workload kept running as it was: its uid, the
// ReplicaSets or revision its pods come from, and its pods.
type workload struct {
	Kind      string   `json:"kind"`
	Namespace string   `json:"namespace"`
	Name      string   `json:"name"`
	UID       string   `json:"uid"`
	Sets      []string `json:"sets"`
	Pods      []string `json:"pods"`
}

func (w workload) String() string {
	return strings.ToLower(w.Kind) + " " + w.Namespace + "/" + w.Name
}

func snapshot(k kube, objs []objRef, ns string) ([]workload, error) {
	var out []workload
	for _, o := range objs {
		if !workloadKinds[o.Kind] {
			continue
		}
		if o.Namespace == "" {
			o.Namespace = ns
		}
		live, err := k.object("get", strings.ToLower(o.Kind)+"."+o.Group, o.Name, "-n", o.Namespace)
		if err != nil {
			return nil, err
		}
		w := workload{Kind: o.Kind, Namespace: o.Namespace, Name: o.Name, UID: str(live, "metadata", "uid")}
		switch o.Kind {
		case "Deployment":
			rs, err := k.object("get", "replicasets.apps", "-n", o.Namespace)
			if err != nil {
				return nil, err
			}
			for _, r := range list(rs, "items") {
				owned := false
				for _, ref := range list(r, "metadata", "ownerReferences") {
					owned = owned || str(ref, "uid") == w.UID
				}
				if n, _ := at(r, "status", "replicas").(float64); owned && n > 0 {
					w.Sets = append(w.Sets, str(r, "metadata", "name"))
				}
			}
		case "StatefulSet":
			w.Sets = []string{str(live, "status", "currentRevision"), str(live, "status", "updateRevision")}
		case "DaemonSet":
			w.Sets = []string{fmt.Sprint(at(live, "metadata", "generation"))}
		}
		var selector []string
		labels, _ := at(live, "spec", "selector", "matchLabels").(map[string]any)
		for key, v := range labels {
			selector = append(selector, key+"="+text(v))
		}
		sort.Strings(selector)
		if len(selector) > 0 {
			pods, err := k.object("get", "pods", "-n", o.Namespace, "-l", strings.Join(selector, ","))
			if err != nil {
				return nil, err
			}
			for _, p := range list(pods, "items") {
				if at(p, "metadata", "deletionTimestamp") != nil || str(p, "status", "phase") == "Succeeded" || str(p, "status", "phase") == "Failed" {
					continue
				}
				w.Pods = append(w.Pods, str(p, "metadata", "name")+" "+str(p, "metadata", "uid"))
			}
		}
		sort.Strings(w.Sets)
		sort.Strings(w.Pods)
		out = append(out, w)
	}
	return out, nil
}

// unchanged says, for each workload, whether it is the same object with the
// same pods, in a line for the person.
func unchanged(before, after []workload) (bool, []string) {
	ok := true
	var lines []string
	for _, b := range before {
		var a *workload
		for i := range after {
			if after[i].Kind == b.Kind && after[i].Namespace == b.Namespace && after[i].Name == b.Name {
				a = &after[i]
			}
		}
		switch {
		case a == nil:
			ok = false
			lines = append(lines, b.String()+": gone")
		case a.UID != b.UID:
			ok = false
			lines = append(lines, fmt.Sprintf("%s: a new object, uid %s (it was %s)", b, short(a.UID), short(b.UID)))
		case strings.Join(a.Sets, " ") != strings.Join(b.Sets, " ") || strings.Join(a.Pods, " ") != strings.Join(b.Pods, " "):
			ok = false
			lines = append(lines, fmt.Sprintf("%s: the same uid, %s, but its pods changed: %s, now %s", b, short(b.UID), podNames(b.Pods), podNames(a.Pods)))
		default:
			lines = append(lines, fmt.Sprintf("%s: the same uid (%s…) and the same %s (%s): nothing restarted", b, short(b.UID), words.Count(len(b.Pods), "pod"), podNames(b.Pods)))
		}
	}
	return ok, lines
}

func short(uid string) string {
	s, _, _ := strings.Cut(uid, "-")
	return s
}

func podNames(pods []string) string {
	var n []string
	for _, p := range pods {
		name, _, _ := strings.Cut(p, " ")
		n = append(n, name)
	}
	if len(n) == 0 {
		return "none"
	}
	return strings.Join(n, ", ")
}

// deployRecord is what deploy-from-hub changed, kept on the copy's Space, so
// that back-to-git, or a person, can put it back.
type deployRecord struct {
	Controller  string         `json:"controller"`
	KubeContext string         `json:"kubeContext"`
	Namespace   string         `json:"namespace"`
	Name        string         `json:"name"`
	GitURL      string         `json:"gitURL"`
	GitPath     string         `json:"gitPath"`
	Branch      string         `json:"branch,omitempty"`
	Revision    string         `json:"revision,omitempty"`
	Source      map[string]any `json:"source,omitempty"`
	SourceRef   string         `json:"gitRepository,omitempty"`
	Suspended   bool           `json:"suspended"`
	Made        []string       `json:"made,omitempty"`
	OCI         string         `json:"oci"`
	Target      string         `json:"target"`
	At          string         `json:"at"`
	PutBack     string         `json:"putBack"`
	Workloads   []workload     `json:"workloads,omitempty"`
	Kustomize   bool           `json:"kustomize,omitempty"`
}

// object names what was changed, as NAMESPACE/KIND/NAME.
func (r deployRecord) object() string {
	kind := "Application"
	if r.Controller == "flux" {
		kind = "Kustomization"
	}
	return r.Namespace + "/" + kind + "/" + r.Name
}

type backRecord struct {
	At      string `json:"at"`
	Commit  string `json:"commit"`
	GitURL  string `json:"gitURL"`
	GitPath string `json:"gitPath"`
	Object  string `json:"object"`
	Context string `json:"kubeContext"`
}

// annotate writes annotations on a Space, a nil value removing one. A JSON
// value cannot go through "cub space update --annotation", which splits at
// commas, so the Space is patched with a JSON merge patch.
func annotate(c cubclient.Client, space string, values map[string]any, flags ...string) error {
	patch, _ := json.Marshal(map[string]any{"Annotations": values})
	args := append([]string{"space", "update", "--patch", space, "--from-stdin"}, flags...)
	_, err := c.Input(patch, args...)
	return hubError(err)
}

// clusterWiring is how a cluster reaches this hub: the hub's Target for it,
// read from the root that pulls the cluster's apps Space, and the OCI address
// the cluster pulls with.
type clusterWiring struct {
	Target, Controller, AppsSpace string
	// Argobot is set by cub when it installs a reporter for this target.
	Argobot bool
	// Prefix is the hub's OCI address as the cluster reaches it, up to /space/.
	Prefix string
	// Root is the root's OCIRepository, for a Flux cluster, whose credentials,
	// polling and TLS a deployment's own takes.
	Root map[string]any
}

func hubTargets(c cubclient.Client) (map[string]map[string]any, error) {
	listed, err := rows(c, "target", "list", "--space", "*")
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]any{}
	for _, r := range listed {
		t := object(r, "Target")
		out[cubclient.String(object(r, "Space"), "Slug")+"/"+cubclient.String(t, "Slug")] = t
	}
	return out, nil
}

// errNotAttached is a cluster that pulls nothing from this hub: no root on it
// pulls an apps Space of the hub's.
var errNotAttached = errors.New("this cluster pulls nothing from this hub: it is not attached to it; nothing was changed")

// wiring finds the hub's Target for the cluster: the one whose apps Space a
// root on the cluster pulls. A cluster that pulls nothing from this hub is not
// wired to it.
func wiring(c cubclient.Client, k kube, controller, want string) (clusterWiring, error) {
	targets, err := hubTargets(c)
	if err != nil {
		return clusterWiring{}, err
	}
	apps := map[string]string{}
	for slug, t := range targets {
		ann := object(t, "Annotations")
		if s := cubclient.String(ann, "confighub.com/apps-space"); s != "" {
			ctl := cubclient.String(ann, "confighub.com/cluster-controller")
			if ctl == "argo" {
				ctl = "argocd"
			}
			if controller == "" || ctl == controller {
				apps[s] = slug + " " + ctl
			}
		}
	}
	var found []clusterWiring
	if controller != "flux" {
		items, err := k.items(argoApps)
		if err != nil {
			return clusterWiring{}, err
		}
		for _, a := range items {
			u := str(a, "spec", "source", "repoURL")
			if t, ok := apps[spaceInURL(u)]; ok && strings.HasSuffix(t, " argocd") {
				found = append(found, clusterWiring{Target: strings.TrimSuffix(t, " argocd"), Controller: "argocd", AppsSpace: spaceInURL(u), Prefix: u[:strings.LastIndex(u, ociSpaceInURL)]})
			}
		}
	}
	if controller != "argocd" {
		items, err := k.items(fluxOCIRepos)
		if err != nil {
			return clusterWiring{}, err
		}
		for _, o := range items {
			u := str(o, "spec", "url")
			if t, ok := apps[spaceInURL(u)]; ok && strings.HasSuffix(t, " flux") {
				found = append(found, clusterWiring{Target: strings.TrimSuffix(t, " flux"), Controller: "flux", AppsSpace: spaceInURL(u), Prefix: u[:strings.LastIndex(u, ociSpaceInURL)], Root: o})
			}
		}
	}
	var keep []clusterWiring
	for _, w := range found {
		if want == "" || w.Target == want {
			keep = append(keep, w)
		}
	}
	switch {
	case len(keep) == 0 && want != "":
		return clusterWiring{}, fmt.Errorf("nothing on this cluster pulls from the target %s of this hub; nothing was changed", want)
	case len(keep) == 0:
		return clusterWiring{}, errNotAttached
	case len(keep) > 1:
		var t []string
		for _, w := range keep {
			t = append(t, w.Target)
		}
		return clusterWiring{}, fmt.Errorf("this cluster pulls from several targets of this hub (%s); say which with --target; nothing was changed", strings.Join(t, ", "))
	}
	keep[0].Argobot = cubclient.String(object(targets[keep[0].Target], "Annotations"), "confighub.com/cluster-argobot") == "true"
	return keep[0], nil
}

// heldObjects reads the copy's objects, and its documents by object, from the
// hub.
func heldObjects(c cubclient.Client, space string) ([]objRef, map[objRef]map[string]any, error) {
	units, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return nil, nil, err
	}
	var refs []objRef
	docs := map[objRef]map[string]any{}
	for _, u := range units {
		slug := cubclient.String(object(u, "Unit"), "Slug")
		data, err := c.Run("unit", "data", "--space", space, slug)
		if err != nil {
			return nil, nil, hubError(err)
		}
		ds, err := documents(data)
		if err != nil {
			return nil, nil, fmt.Errorf("%s/%s: %w", space, slug, err)
		}
		for _, d := range ds {
			r := refOf(d)
			if r.Kind == "" {
				continue
			}
			refs = append(refs, r)
			docs[r] = d
		}
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].String() < refs[j].String() })
	return refs, docs, nil
}

type roundTripFlags struct {
	app, variant, controller, kubeContext, kubeconfig, target, repo, changeOrder string
	attach                                                                       string
	dry, push, stopHub, approve, yes                                             bool
	note                                                                         string
	wait                                                                         time.Duration
}

func parseRoundTrip(name string, args []string) (roundTripFlags, error) {
	var f roundTripFlags
	flags := words.NewFlags(name)
	flags.StringVar(&f.variant, "variant", "", "the copy, such as live (required)")
	flags.StringVar(&f.kubeContext, "kube-context", "", "the cluster's kubectl context; default kubectl's current one")
	flags.StringVar(&f.kubeconfig, "kubeconfig", "", "the kubeconfig file; default KUBECONFIG or kubectl's own")
	flags.BoolVar(&f.dry, "dry-run", false, "say what would change, and change nothing")
	flags.DurationVar(&f.wait, "wait", RoundTripWait, "how long to wait for the controller")
	flags.StringVar(&f.repo, "repo", "", "the Git checkout; required to verify a Kustomize overlay or return to Git")
	if name == "deploy-from-hub" {
		flags.StringVar(&f.changeOrder, "change-order", "", "the order pinning this exact copy, as BASE/ORDER; with --approve and none named, a copy behind an approval gets one made")
		flags.BoolVar(&f.approve, "approve", false, "approve the copy as it is now and switch delivery in this command; it shows what it would move and asks first")
		flags.BoolVar(&f.yes, "yes", false, "with --approve, approve after reading the cutover")
		flags.StringVar(&f.note, "note", "", "with --approve, why the owner approved the cutover")
		flags.StringVar(&f.controller, "controller", "", "argocd or flux; default whichever deploys the copy")
		flags.StringVar(&f.target, "target", "", "the hub's target for the cluster, as SPACE/TARGET; default the one the cluster pulls from")
		flags.StringVar(&f.attach, "attach", "", "when nothing on the cluster pulls from this hub yet, attach the cluster first under this name, with the controller that is there, leaving Argo CD's admin password out of what it prints")
	} else {
		flags.BoolVar(&f.push, "push", false, "push the commit, rather than wait for you to")
		flags.BoolVar(&f.stopHub, "stop-hub", false, "stop the hub once nothing deploys from it")
	}
	var pos []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return f, err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		pos, rest = append(pos, rest[0]), rest[1:]
	}
	usage := "cub mini deploy-from-hub APP --variant V [--controller argocd|flux] [--kube-context KUBE_CONTEXT]"
	if name == "back-to-git" {
		usage = "cub mini back-to-git APP --variant V --repo DIR [--push] [--stop-hub]"
	}
	switch {
	case name == "back-to-git" && len(pos) > 1:
		return f, fmt.Errorf("say which copy: %s", usage)
	case name != "back-to-git" && (len(pos) != 1 || f.variant == ""):
		return f, fmt.Errorf("say which copy: %s", usage)
	case f.controller != "" && f.controller != "argocd" && f.controller != "flux":
		return f, fmt.Errorf("--controller is argocd or flux")
	case f.attach != "" && !appName.MatchString(f.attach):
		return f, fmt.Errorf("--attach %s cannot name a cluster in the hub: use lowercase letters, digits and dashes, starting with a letter", f.attach)
	case !f.approve && (f.yes || f.note != ""):
		return f, fmt.Errorf("--yes and --note are for --approve")
	case name == "back-to-git" && f.repo == "":
		return f, fmt.Errorf("say where the Git checkout is: %s", usage)
	}
	if len(pos) == 1 {
		f.app = pos[0]
	}
	if f.kubeContext == "" && name == "deploy-from-hub" {
		current := []string{"config", "current-context"}
		if f.kubeconfig != "" {
			current = append([]string{"--kubeconfig", f.kubeconfig}, current...)
		}
		out, err := exec.Command("kubectl", current...).Output()
		if err != nil || strings.TrimSpace(string(out)) == "" {
			return f, fmt.Errorf("say which cluster: --kube-context KUBE_CONTEXT")
		}
		f.kubeContext = strings.TrimSpace(string(out))
	}
	return f, nil
}

// A return record can exist before the switch, if the owner was interrupted.
func recordedSource(k kube, space string, rec deployRecord) error {
	if k.Context != rec.KubeContext {
		return fmt.Errorf("%s's saved delivery is on %s; select that context to check it", space, rec.KubeContext)
	}
	switch rec.Controller {
	case "argocd":
		app, err := k.object("-n", rec.Namespace, "get", "application", rec.Name)
		if err != nil {
			return err
		}
		if str(app, "spec", "source", "repoURL") == rec.OCI {
			return nil
		}
	case "flux":
		original, err := k.object("-n", rec.Namespace, "get", "kustomization", rec.Name)
		if err != nil {
			return err
		}
		ns := "flux-system"
		for _, ref := range rec.Made {
			if parts := strings.Split(ref, "/"); len(parts) == 3 && parts[1] == "OCIRepository" {
				ns = parts[0]
			}
		}
		source, err := k.object("-n", ns, "get", "ocirepository", space)
		if err != nil {
			return err
		}
		if suspended, _ := at(original, "spec", "suspend").(bool); suspended && str(source, "spec", "url") == rec.OCI {
			return nil
		}
	}
	return fmt.Errorf("%s has a saved return record, but its controller does not pull %s; inspect the saved cutover before trying again", space, rec.OCI)
}

// DeployFromHub is cub mini deploy-from-hub: the one Argo CD Application or
// Flux Kustomization that deploys a copy from Git today is pointed at the
// hub's OCI address for that copy, the cluster is checked to run the same
// thing before and after, and the hub keeps what was changed and how to put it
// back. It is a production change: a person runs it, not an agent.
func DeployFromHub(cub string, args []string) error {
	return deployFromHub(cub, kube{}, os.Stdout, args)
}

func readAlongside[T any](read func() (T, error)) func() (T, error) {
	var value T
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		value, err = read()
	}()
	return func() (T, error) {
		<-done
		return value, err
	}
}

func deployFromHub(cub string, k kube, w io.Writer, args []string) error {
	f, err := parseRoundTrip("deploy-from-hub", args)
	if err != nil {
		return err
	}
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	if !f.dry {
		if err := aPerson(c, "deploy-from-hub"); err != nil {
			return err
		}
	}
	k.Context, k.Kubeconfig = f.kubeContext, f.kubeconfig
	space := f.app + "-" + f.variant
	sp, err := c.Object("Space", "space", "get", space)
	if err != nil {
		return fmt.Errorf("the hub has no copy %s: %w. Take it in first, delivered to no cluster: cub mini upload FOLDER --variant %s --target none", space, hubError(err), f.variant)
	}
	if err := mayDeliverOf(c, space, sp, "nothing was changed"); err != nil {
		return err
	}
	var was deployRecord
	if readRecord(sp, deployedKey, &was) {
		if err := recordedSource(k, space, was); err != nil {
			return err
		}
		fmt.Fprintf(w, "%s already deploys from the hub: %s on %s was pointed at it on %s.\nTo put it back: %s\n", space, was.object(), was.KubeContext, was.At, was.PutBack)
		return nil
	}
	if cubclient.String(object(sp, "Annotations"), deployedKey) != "" {
		return fmt.Errorf("the saved delivery record for %s could not be read; nothing was changed", space)
	}
	readCluster := func() ([]deployer, error) { return readDeployers(k, f.controller) }
	cluster := readAlongside(readCluster)
	objs, docs, err := heldObjects(c, space)
	all, clusterErr := cluster()
	if err != nil {
		return err
	}
	if len(objs) == 0 {
		return fmt.Errorf("%s holds no objects; nothing was changed", space)
	}
	if clusterErr != nil {
		return clusterErr
	}
	d, err := chooseGit(deploying(all, objs), space, objs)
	if err != nil {
		return err
	}
	if d.Hub == space {
		fmt.Fprintf(w, "%s already deploys from the hub: %s. Nothing was changed.\n", space, d)
		return nil
	}
	if strings.Trim(cubclient.String(sp, "ReleaseTargetID"), "0-") != "" {
		return fmt.Errorf("the hub already delivers %s to a cluster of its own; deploy-from-hub moves a copy the hub keeps for Git, and %s deploys it from Git too. Nothing was changed", space, d)
	}
	fmt.Fprintf(w, "%s is deployed today by %s.\n", space, d)
	if d.ManagedBy != "" {
		return fmt.Errorf("%s/%s is itself deployed by %s, which would set its source back at its next sync; nothing was changed", d.Namespace, d.Name, d.ManagedBy)
	}
	// Kustomize needs an exact checkout and a tested return path. Other
	// controller-side renderers and transformations remain refused.
	kustomized := false
	if f.repo != "" || contains(d.Unsupported, "source.kustomize") {
		kustomized, err = verifyKustomizeCheckout(f.repo, d, docs)
		if err != nil {
			return err
		}
	}
	unsupported := d.Unsupported
	if kustomized {
		unsupported = nil
		for _, field := range d.Unsupported {
			if field != "source.kustomize" {
				unsupported = append(unsupported, field)
			}
		}
	}
	if len(unsupported) > 0 {
		return fmt.Errorf("it sets %s, which the hub's copy, plain files, would not carry; nothing was changed", strings.Join(unsupported, ", "))
	}
	onlyManaged, onlyHeld := objectDiff(d.Objects, objs)
	if len(onlyManaged)+len(onlyHeld) > 0 {
		var why []string
		for _, o := range onlyManaged {
			why = append(why, o.String()+" is deployed from Git, and not in the hub's copy")
		}
		for _, o := range onlyHeld {
			why = append(why, o.String()+" is in the hub's copy, and not deployed from Git")
		}
		return fmt.Errorf("the hub's copy does not hold what Git deploys, so the switch would add or leave behind objects:\n  %s\nNothing was changed", strings.Join(why, "\n  "))
	}
	ns := d.Destination
	var diffs []string
	for _, o := range objs {
		if !workloadKinds[o.Kind] {
			continue
		}
		if o.Namespace == "" {
			o.Namespace = ns
		}
		live, err := k.object("get", strings.ToLower(o.Kind)+"."+o.Group, o.Name, "-n", o.Namespace)
		if err != nil {
			return err
		}
		var found []string
		doc := docs[o]
		if doc == nil {
			for r, x := range docs {
				if sameObject(r, o) {
					doc = x
				}
			}
		}
		templateDiffs(at(doc, "spec", "template"), at(live, "spec", "template"), "spec.template", &found)
		for _, x := range found {
			diffs = append(diffs, o.String()+": "+x)
		}
	}
	if len(diffs) > 0 {
		return fmt.Errorf("the hub's copy would change the pod template of what runs, so the switch would restart pods:\n  %s\nSet it as it runs, or let it restart by changing it after the switch. Nothing was changed", strings.Join(diffs, "\n  "))
	}
	fmt.Fprintf(w, "  It deploys %s; the hub's copy holds the same, and its pod templates match what runs.\n", words.Count(len(objs), "object"))
	readPods := readAlongside(func() ([]workload, error) { return snapshot(k, objs, ns) })
	wire, err := wiring(c, k, d.Controller, f.target)
	before, snapshotErr := readPods()
	// A cluster that is not attached yet is attached by this command when the
	// person names it, once they have said yes; otherwise the one command
	// that attaches it and moves delivery is named.
	attachFirst := false
	if errors.Is(err, errNotAttached) && f.target == "" {
		if f.attach == "" {
			return notAttachedSaid(c, f, space)
		}
		attachFirst, err = true, nil
	}
	if err != nil {
		return err
	}
	if snapshotErr != nil {
		return snapshotErr
	}
	if f.changeOrder != "" {
		if err := verifySwitchOrder(c, space, f.changeOrder); err != nil {
			// An order that does not pin the copy is never taken. The
			// refusal says so, and gives the commands that move the copy.
			var unpinned notPinned
			if errors.As(err, &unpinned) {
				return fmt.Errorf("%s. deploy-from-hub publishes exactly what its change order pins, so this order cannot move %s. Nothing was changed.\n%s",
					unpinned.why, space, switchWithoutThisOrder(c, f, space))
			}
			return err
		}
	}
	// A copy behind an approval is published only by an approved change
	// order. Without one, --approve makes the order that pins the copy as it
	// is, once the person has said yes; without --approve, the one command
	// that does is named before anything is changed.
	makeOrder, workflow := false, ""
	if f.changeOrder == "" {
		if wf, err := approvalWorkflow(c, space); err == nil && wf != "" {
			workflow, makeOrder = wf, f.approve
		}
	}
	if f.approve && f.changeOrder == "" && workflow == "" {
		return fmt.Errorf("%s is behind no approval, so there is nothing to approve, and nothing was changed. Run the same line without --approve:\n  %s", space, switchAgain(f))
	}
	if workflow != "" && !f.approve {
		if f.dry {
			fmt.Fprintf(w, "%s is behind an approval, so moving its delivery needs a change order a person has approved. To make that order, approve it and move delivery in one command, run this in your own terminal; it shows what it would move and asks you first:\n  %s --approve\n", space, switchAgain(f))
		} else {
			return fmt.Errorf("%s is behind an approval, so moving its delivery needs a change order a person has approved. Nothing was changed. To make that order, approve it and move delivery in one command, run this in your own terminal; it shows what it would move and asks you first:\n  %s --approve", space, switchAgain(f))
		}
	}
	if f.dry {
		if attachFirst {
			fmt.Fprintf(w, "\nWould attach %s to the hub as %s, with the controller that is there, then deliver %s from it, publish its release, and then:\n", f.kubeContext, f.attach, space)
		} else {
			fmt.Fprintf(w, "\nWould deliver %s to %s, publish its release, and then:\n", space, wire.Target)
		}
		oci := wire.Prefix + ociSpaceInURL + space
		if attachFirst {
			oci = "the hub's address for " + space
		}
		if d.Controller == "argocd" {
			fmt.Fprintf(w, "  point Application %s/%s at %s (latest), in place of %s, path %s\n", d.Namespace, d.Name, oci, d.GitURL, d.GitPath)
		} else {
			fmt.Fprintf(w, "  suspend Kustomization %s/%s, and make an OCIRepository and a Kustomization %s pulling %s\n", d.Namespace, d.Name, space, oci)
		}
		fmt.Fprintf(w, "and record it on %s in the hub. Nothing was changed.\n", space)
		return nil
	}
	if f.approve {
		to := wire.Prefix + ociSpaceInURL + space
		if attachFirst {
			to = fmt.Sprintf("the hub, once %s is attached to it as %s", f.kubeContext, f.attach)
		}
		if makeOrder {
			fmt.Fprintf(w, "Review the revisions now held in %s, which a new change order will pin. Move delivery from %s to %s.\n", space, d.GitURL, to)
		} else {
			fmt.Fprintf(w, "Review %s, which pins the revisions now held in %s. Move delivery from %s to %s.\n", f.changeOrder, space, d.GitURL, to)
		}
		if !f.yes {
			ok, err := ask("Approve these revisions and switch delivery? [y/N] ")
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(w, "Nothing was approved or switched.")
				return nil
			}
		}
	}
	if attachFirst {
		if err := attachWithoutPassword(c, k, f.attach, d.Controller, w); err != nil {
			return fmt.Errorf("%s could not be attached to the hub as %s, so nothing was approved or switched: %w", f.kubeContext, f.attach, err)
		}
		if wire, err = wiring(c, k, d.Controller, ""); err != nil {
			return fmt.Errorf("%s was attached as %s, and still nothing on it pulls from this hub, so nothing was approved or switched: %w", f.kubeContext, f.attach, err)
		}
	}
	if makeOrder {
		order, err := makeSwitchOrder(c, space, workflow)
		if err != nil {
			return err
		}
		f.changeOrder = space + "/" + order
		fmt.Fprintf(w, "Made the change order %s, which pins %s as it is now.\n", f.changeOrder, space)
	}
	oci := wire.Prefix + ociSpaceInURL + space
	rec := deployRecord{Controller: d.Controller, KubeContext: f.kubeContext, Namespace: d.Namespace, Name: d.Name, GitURL: d.GitURL, GitPath: d.GitPath,
		Branch: d.Branch, Revision: d.Revision, Source: d.source, SourceRef: d.SourceRef, Suspended: d.Suspended, OCI: oci, Target: wire.Target,
		At: time.Now().UTC().Format(time.RFC3339), Workloads: before, Kustomize: kustomized,
		PutBack: backLine(roundTripFlags{app: f.app, variant: f.variant, repo: checkoutNamed(f.repo), kubeContext: f.kubeContext})}
	if d.Controller == "flux" {
		rec.Made = []string{wire.Namespace() + "/OCIRepository/" + space, wire.Namespace() + "/Kustomization/" + space}
	}
	recJSON, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	recordPatch, err := deliveryRecordPatch(sp, map[string]any{deployedKey: string(recJSON), backKey: nil})
	if err != nil {
		return fmt.Errorf("%s: %w; nothing was changed", space, err)
	}
	if f.approve {
		// The copy may have changed while the person was reading.
		cluster := readAlongside(readCluster)
		orderErr := verifySwitchOrder(c, space, f.changeOrder)
		deployers, clusterErr := cluster()
		if orderErr != nil {
			return orderErr
		}
		if clusterErr != nil {
			return clusterErr
		}
		current, err := chooseGit(deploying(deployers, objs), space, objs)
		if err != nil {
			return err
		}
		beforeSource, _ := json.Marshal(d)
		afterSource, _ := json.Marshal(current)
		beforeSpec, _ := json.Marshal(d.source)
		afterSpec, _ := json.Marshal(current.source)
		if !bytes.Equal(beforeSource, afterSource) || !bytes.Equal(beforeSpec, afterSpec) {
			return fmt.Errorf("the Git source changed during review; nothing was approved")
		}
		note := strings.TrimSpace(f.note)
		if note == "" {
			note = "Reviewed the exact revision and approved the move from Git to the hub"
		}
		if _, err := c.Run("variant", "approve", space, "--change-order", f.changeOrder, "--note", note); err != nil {
			return hubError(err)
		}
		fmt.Fprintf(w, "Approved %s.\n", f.changeOrder)
	}
	// Save the return record and target in the same native Space patch before
	// publishing or touching the controller. Restore both if publishing fails.
	previous := object(sp, "Annotations")
	restore := make(map[string]any, len(recordPatch))
	for key := range recordPatch {
		restore[key] = previous[key]
	}
	if err := annotate(c, space, recordPatch, "--release-target", wire.Target); err != nil {
		return fmt.Errorf("could not save the return to Git and target for %s; nothing was published: %w", space, err)
	}
	a := App{Cub: c.Cub, Config: c.Config, Context: c.Context}
	review := Review{}
	if f.changeOrder != "" {
		base, order, _ := strings.Cut(f.changeOrder, "/")
		a.Base, review.ChangeOrder = base, order
	}
	rel, err := a.Publish(review, space)
	if err != nil {
		return errors.Join(fmt.Errorf("the release of %s was not published, and nothing on the cluster was changed: %w", space, err),
			annotate(c, space, restore, "--release-target", "-"))
	}
	fmt.Fprintf(w, "Release %d of %s published for %s.\n", rel.ReleaseNum, space, wire.Target)
	switch d.Controller {
	case "argocd":
		patch, _ := json.Marshal([]map[string]any{{"op": "replace", "path": "/spec/source", "value": map[string]any{"repoURL": oci, "targetRevision": "latest", "path": "."}}})
		if _, err := k.run(nil, "-n", d.Namespace, "patch", "application", d.Name, "--type", "json", "-p", string(patch)); err != nil {
			return err
		}
		_, _ = k.run(nil, "-n", d.Namespace, "annotate", "--overwrite", "application", d.Name, "argocd.argoproj.io/refresh=hard")
		fmt.Fprintf(w, "Application %s/%s now pulls %s (latest); it pulled %s, path %s, at %s.\n", d.Namespace, d.Name, oci, d.GitURL, d.GitPath, d.Branch)
		if err := waitForCutover(f.wait, func() (bool, string) {
			app, err := k.object("-n", d.Namespace, "get", "application", d.Name)
			if err != nil {
				return false, err.Error()
			}
			sync, health, revision := str(app, "status", "sync", "status"), str(app, "status", "health", "status"), str(app, "status", "sync", "revision")
			return sync == "Synced" && health == "Healthy" && revision == rel.ManifestDigest, sync + "/" + health + " at " + revision
		}); err != nil {
			return fmt.Errorf("Argo CD has not synced release %d: %w. To put it back: %s", rel.ReleaseNum, err, rec.PutBack)
		}
		fmt.Fprintf(w, "  Synced and Healthy at release %d (%s).\n", rel.ReleaseNum, short12(rel.ManifestDigest))
	case "flux":
		// Patched as a field manager of its own: a parent Kustomization's
		// server-side apply takes back what kubectl's own managers set.
		if _, err := k.run(nil, "-n", d.Namespace, "patch", "kustomization", d.Name, "--type", "merge", "--field-manager", "cub-mini", "-p", `{"spec":{"suspend":true}}`); err != nil {
			return err
		}
		fmt.Fprintf(w, "Kustomization %s/%s suspended: it keeps what it applied, and applies nothing.\n", d.Namespace, d.Name)
		if _, err := k.run(fluxManifest(space, oci, wire), "apply", "--field-manager", "cub-mini", "-f", "-"); err != nil {
			return err
		}
		fmt.Fprintf(w, "OCIRepository and Kustomization %s/%s made, pulling %s (latest).\n", wire.Namespace(), space, oci)
		if err := waitForCutover(f.wait, func() (bool, string) {
			ks, err := k.object("-n", wire.Namespace(), "get", "kustomization", space)
			if err != nil {
				return false, err.Error()
			}
			ready, rev := readyCondition(ks), str(ks, "status", "lastAppliedRevision")
			return ready == "True" && strings.HasSuffix(rev, rel.ManifestDigest), "Ready " + ready + " at " + rev
		}); err != nil {
			return fmt.Errorf("Flux has not applied release %d: %w. To put it back: %s", rel.ReleaseNum, err, rec.PutBack)
		}
		fmt.Fprintf(w, "  Ready at release %d (%s).\n", rel.ReleaseNum, short12(rel.ManifestDigest))
	}
	var reportWait time.Duration
	if wire.Argobot || a.reporter(space) != "" {
		reportWait = 60 * time.Second
	}
	if live := reported(c, space, rel.ReleaseNum, reportWait); live != "" {
		fmt.Fprintf(w, "  argobot reports it to the hub: %s.\n", live)
	} else {
		fmt.Fprintln(w, "  Nothing has reported it to the hub yet.")
	}
	after, err := snapshot(k, objs, ns)
	if err != nil {
		return err
	}
	same, lines := unchanged(before, after)
	for _, l := range lines {
		fmt.Fprintln(w, "  "+l)
	}
	journal.CountFlow("M4")
	fmt.Fprintf(w, "The hub keeps, on %s, what was changed and how to put it back:\n  %s\n  Run it as it is: --push pushes the commit it makes, and without it nothing moves back until someone pushes.\n", space, rec.PutBack)
	if !same {
		return fmt.Errorf("what runs changed at the switch")
	}
	if f.approve {
		fmt.Fprintf(w, "For the full setup report: cub mini receipts %s --setup\n", f.app)
	} else {
		reportSetupAfterAction(w, c, f.app)
	}
	return nil
}

// checkoutNamed is the checkout as the way back names it: the folder the
// person gave, by its full path, so that the line runs from anywhere; DIR
// when none was given.
func checkoutNamed(repo string) string {
	if repo == "" {
		return "DIR"
	}
	if abs, err := filepath.Abs(repo); err == nil {
		return abs
	}
	return repo
}

// switchOrderSteps are the commands a person runs to move a copy behind an
// approval: ask for the switch with a change order that pins the copy as it
// is, approve it, and run the switch with it. They are cub's own.
func switchOrderSteps(f roundTripFlags, space, workflow string) string {
	// An order of this name that was given and refused is still there, so the
	// next one takes the next name.
	name := "switch-to-hub"
	if m := switchOrderName.FindStringSubmatch(strings.TrimPrefix(f.changeOrder, space+"/")); m != nil && strings.HasPrefix(f.changeOrder, space+"/") {
		n, _ := strconv.Atoi(m[1])
		if n < 1 {
			n = 1
		}
		name = fmt.Sprintf("switch-to-hub-%d", n+1)
	}
	return fmt.Sprintf("The person runs these three, in their own terminal. The order pins %[1]s as it is now, which is what runs today:\n"+
		"  cub changeorder create %[4]s --space %[1]s --in-scope-space %[1]s --change-workflow workflows/%[2]s --description \"Deliver %[1]s from the hub, as it runs today\"\n"+
		"  cub variant approve %[1]s --change-order %[1]s/%[4]s --note \"WHY\"\n"+
		"  %[3]s --change-order %[1]s/%[4]s", space, workflow, switchAgain(f), name)
}

var switchOrderName = regexp.MustCompile(`^switch-to-hub(?:-(\d+))?$`)

// switchAgain is the switch as the person ran it, without a change order.
func switchAgain(f roundTripFlags) string {
	again := fmt.Sprintf("cub mini deploy-from-hub %s --variant %s", f.app, f.variant)
	if f.repo != "" {
		again += " --repo " + f.repo
	}
	if f.kubeContext != "" {
		again += " --kube-context " + f.kubeContext
	}
	if f.attach != "" {
		again += " --attach " + f.attach
	}
	return again
}

// notAttachedSaid is the refusal for a cluster that pulls nothing from this
// hub: the one command that attaches it and moves delivery, which leaves Argo
// CD's admin password out of what it prints. It named cub cluster attach
// before, which prints the password, and agents passed that on.
func notAttachedSaid(c cubclient.Client, f roundTripFlags, space string) error {
	f.attach = clusterNameFor(f.kubeContext)
	line := switchAgain(f)
	if f.changeOrder != "" {
		line += " --change-order " + f.changeOrder + " --approve"
	} else if wf, err := approvalWorkflow(c, space); err == nil && wf != "" {
		line += " --approve"
	}
	return fmt.Errorf("%s is not attached to this hub, so nothing on it can pull %s from the hub. Nothing was changed. To attach it and move delivery in one command, run this in your own terminal; it leaves Argo CD's admin password out of what it prints:\n  %s", f.kubeContext, space, line)
}

// clusterNameFor is a name for a cluster in the hub, from its kube context:
// kind-dev is dev.
func clusterNameFor(kubeContext string) string {
	name := strings.ToLower(strings.TrimPrefix(kubeContext, "kind-"))
	name = regexp.MustCompile(`[^a-z0-9-]+`).ReplaceAllString(name, "-")
	name = strings.Trim(name, "-")
	if len(name) > 40 {
		name = strings.Trim(name[:40], "-")
	}
	if !appName.MatchString(name) {
		return "cluster"
	}
	return name
}

// makeSwitchOrder makes the change order that pins a copy behind an
// approval as it is now, for the person who has just said yes to moving its
// delivery. A name an earlier order has is not taken again.
func makeSwitchOrder(c cubclient.Client, space, workflow string) (string, error) {
	for n := 1; n <= 20; n++ {
		name := "switch-to-hub"
		if n > 1 {
			name = fmt.Sprintf("switch-to-hub-%d", n)
		}
		if _, err := c.Run("changeorder", "get", name, "--space", space); err == nil {
			continue
		}
		if _, err := c.Run("changeorder", "create", name, "--space", space, "--in-scope-space", space, "--change-workflow", "workflows/"+workflow,
			"--description", "Deliver "+space+" from the hub, as it runs today"); err != nil {
			return "", fmt.Errorf("the change order that moves %s could not be made, so nothing was approved or switched: %w", space, hubError(err))
		}
		return name, nil
	}
	return "", fmt.Errorf("%s has twenty change orders named switch-to-hub already, so nothing was approved or switched", space)
}

// switchWithoutThisOrder is what moves a copy whose given change order does
// not pin it: for a copy behind an approval, the three commands that make,
// approve and use an order that does; for any other, the switch with no order.
func switchWithoutThisOrder(c cubclient.Client, f roundTripFlags, space string) string {
	workflow, err := approvalWorkflow(c, space)
	switch {
	case err != nil:
		return fmt.Sprintf("What %s needs, with the commands for it:\n  %s --dry-run", space, switchAgain(f))
	case workflow == "":
		return fmt.Sprintf("%s is behind no approval, so it needs no change order:\n  %s", space, switchAgain(f))
	}
	return switchOrderSteps(f, space, workflow)
}

// notPinned is why a change order cannot move a copy's delivery: the order
// does not hold every Unit of the copy at the revision it has now.
type notPinned struct{ why string }

func (e notPinned) Error() string { return e.why + "; nothing was changed" }

// A publish by ChangeOrder uses its release tag rather than head. Check every
// releasable Unit is at that exact boundary before changing delivery. Native
// publication still checks the workflow and its approvals; this grants none.
func verifySwitchOrder(c cubclient.Client, space, order string) error {
	base, name, ok := strings.Cut(order, "/")
	if !ok || base == "" || name == "" || strings.Contains(name, "/") {
		return fmt.Errorf("--change-order must name BASE/ORDER")
	}
	co, err := c.Object("ChangeOrder", "changeorder", "get", name, "--space", base)
	if err != nil {
		return hubError(err)
	}
	tag := cubclient.String(co, "ReleaseTagID")
	if tag == "" {
		return notPinned{fmt.Sprintf("%s does not pin %s as it is now: the order has no release boundary, so it holds no revision of the copy", order, space)}
	}
	units, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return err
	}
	for _, row := range units {
		u := object(row, "Unit")
		if yes, _ := u["Unreleasable"].(bool); yes {
			continue
		}
		slug := cubclient.String(u, "Slug")
		revisions, err := rows(c, "revision", "list", slug, "--space", space, "--tag", tag)
		if err != nil {
			return err
		}
		latest := 0
		for _, row := range revisions {
			if n := cubclient.Number(object(row, "Revision"), "RevisionNum"); n > latest {
				latest = n
			}
		}
		if head := cubclient.Number(u, "HeadRevisionNum"); latest == 0 || latest != head {
			holds := "holds no revision of it"
			if latest != 0 {
				holds = fmt.Sprintf("pins revision %d", latest)
			}
			return notPinned{fmt.Sprintf("%s does not pin %s as it is now: %s/%s is at revision %d, and the order %s", order, space, space, slug, head, holds)}
		}
	}
	return nil
}

func short12(digest string) string {
	d := strings.TrimPrefix(digest, "sha256:")
	if len(d) > 12 {
		d = d[:12]
	}
	return d
}

// Namespace is where a Flux cluster's own objects are: the root's namespace.
func (w clusterWiring) Namespace() string {
	if ns := str(w.Root, "metadata", "namespace"); ns != "" {
		return ns
	}
	return "flux-system"
}

// fluxManifest is an OCIRepository pulling the copy's latest Release, with the
// root's credentials, polling and TLS, and a Kustomization that applies it, as
// "cub variant create --target" makes for a Flux cluster. It does not prune, so
// deleting it later leaves what it applied running.
func fluxManifest(space, oci string, w clusterWiring) []byte {
	interval := str(w.Root, "spec", "interval")
	if interval == "" {
		interval = "10m0s"
	}
	insecure, _ := at(w.Root, "spec", "insecure").(bool)
	secret := str(w.Root, "spec", "secretRef", "name")
	secretRef := ""
	if secret != "" {
		secretRef = "\n  secretRef:\n    name: " + secret
	}
	return fmt.Appendf(nil, `apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: %[1]s
  namespace: %[2]s
  labels:
    %[3]s: %[1]s
spec:
  interval: %[4]s
  url: %[5]s
  ref:
    tag: latest
  insecure: %[6]t%[7]s
---
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata:
  name: %[1]s
  namespace: %[2]s
  labels:
    %[3]s: %[1]s
spec:
  interval: 10m0s
  retryInterval: 1m0s
  timeout: 2m0s
  sourceRef:
    kind: OCIRepository
    name: %[1]s
  path: "."
  prune: false
  wait: true
`, space, w.Namespace(), madeLabel, interval, oci, insecure, secretRef)
}

func readyCondition(o map[string]any) string {
	for _, c := range list(o, "status", "conditions") {
		if str(c, "type") == "Ready" {
			return str(c, "status")
		}
	}
	return ""
}

func waitFor(d time.Duration, ok func() (bool, string)) error {
	return waitForWithInitialPoll(d, pollEvery, ok)
}

func waitForCutover(d time.Duration, ok func() (bool, string)) error {
	return waitForWithInitialPoll(d, min(pollEvery, 200*time.Millisecond), ok)
}

func waitForWithInitialPoll(d, initial time.Duration, ok func() (bool, string)) error {
	start := time.Now()
	deadline := start.Add(d)
	last := ""
	for {
		done, status := ok()
		if done {
			return nil
		}
		last = status
		now := time.Now()
		if !now.Before(deadline) {
			return fmt.Errorf("after %s, %s", d, last)
		}
		pause := pollEvery
		// The source just changed. Catch fast reconciliation promptly,
		// then keep the normal cadence on a slow cluster.
		if now.Sub(start) < 10*time.Second {
			pause = initial
		}
		time.Sleep(min(pause, deadline.Sub(now)))
	}
}

// reported checks what the hub was told of a Release running. It checks once
// when no reporter is expected, and otherwise waits up to d for the report.
func reported(c cubclient.Client, space string, num int, d time.Duration) string {
	got := ""
	check := func() (bool, string) {
		o, err := c.Object("Release", "release", "get", strconv.Itoa(num), "--space", space)
		if err != nil {
			return false, ""
		}
		live, _ := o["LiveStatus"].(map[string]any)
		sync, _ := live["Sync"].(string)
		health, _ := live["Health"].(string)
		if sync == "Synced" && health == "Healthy" {
			got = sync + "/" + health
			if who, _ := live["Reporter"].(string); who != "" && who != "argobot" {
				got += ", by " + who
			}
			return true, ""
		}
		return false, ""
	}
	if d > 0 {
		_ = waitFor(d, check)
	} else {
		check()
	}
	return got
}

// findMoved fills in the app and the copy back-to-git is about when either
// is left out: from the folder's app, and from the copies the hub records as
// moved by deploy-from-hub. Only a copy that deploys from the hub can go back,
// so where one fits, it is the one; where several do, each is named with its
// line.
func findMoved(c cubclient.Client, f *roundTripFlags) error {
	if f.app != "" && f.variant != "" {
		return nil
	}
	if f.app == "" {
		for _, dir := range []string{f.repo, "."} {
			if note, ok := journal.ReadAdoptedNote(dir); ok && note.Name != "" {
				f.app = note.Name
				break
			}
		}
	}
	spaces, err := rows(c, "space", "list")
	if err != nil {
		return fmt.Errorf("say which copy: cub mini back-to-git APP --variant V --repo DIR --push (the hub could not be read to find it: %v)", err)
	}
	type copyOf struct{ app, variant string }
	var fits []copyOf
	for _, r := range spaces {
		sp := object(r, "Space")
		if cubclient.String(object(sp, "Annotations"), deployedKey) == "" {
			continue
		}
		slug, variant := cubclient.String(sp, "Slug"), cubclient.String(object(sp, "Labels"), "Variant")
		if variant == "" || !strings.HasSuffix(slug, "-"+variant) {
			continue
		}
		app := strings.TrimSuffix(slug, "-"+variant)
		if (f.app == "" || f.app == app) && (f.variant == "" || f.variant == variant) {
			fits = append(fits, copyOf{app, variant})
		}
	}
	switch len(fits) {
	case 1:
		f.app, f.variant = fits[0].app, fits[0].variant
		return nil
	case 0:
		return fmt.Errorf("say which copy: cub mini back-to-git APP --variant V --repo DIR --push; the hub records no copy deployed from it that fits")
	}
	var lines []string
	for _, m := range fits {
		g := *f
		g.app, g.variant = m.app, m.variant
		lines = append(lines, "  "+backLine(g))
	}
	return fmt.Errorf("say which copy; these deploy from the hub:\n%s", strings.Join(lines, "\n"))
}

// wroteSaid names what back-to-git wrote into the folder, CHANGES.md once,
// last.
func wroteSaid(written []string, folder string) string {
	var others []string
	for _, f := range written {
		if f != "CHANGES.md" {
			others = append(others, f)
		}
	}
	if len(others) == 0 {
		return "Wrote CHANGES.md into " + folder
	}
	return fmt.Sprintf("Wrote %s and CHANGES.md into %s", strings.Join(others, ", "), folder)
}

// backLine is the one line that moves a copy back to Git: it names the app,
// the copy, the checkout and the cluster, and pushes the commit it makes.
func backLine(f roundTripFlags) string {
	line := fmt.Sprintf("cub mini back-to-git %s --variant %s --repo %s", f.app, f.variant, f.repo)
	if f.kubeContext != "" {
		line += " --kube-context " + f.kubeContext
	}
	return line + " --push"
}

// aTerminal says whether a person is at the command's terminal.
var aTerminal = terminal.Stdin

// awaitPush has the remote take the commit back-to-git made: it pushes with
// --push, and otherwise waits for someone to push it.
func awaitPush(w io.Writer, f roundTripFlags, rec deployRecord, repo, remote, branch, commit string, person bool) error {
	if f.push {
		if out, err := exec.Command("git", "-C", repo, "push", "-q", remote, "HEAD:refs/heads/"+branch).CombinedOutput(); err != nil {
			return fmt.Errorf("git push: %s. The commit is made; push it, and run this again", strings.TrimSpace(string(out)))
		}
		fmt.Fprintln(w, "Pushed.")
	} else if !pushed(repo, remote, branch, commit) {
		// Nobody pushes for an agent or a script: waiting minutes for that
		// only hides what is missing. They are told at once, with the line.
		if !person {
			return fmt.Errorf("the commit %s is made in %s, and %s does not have it. Nothing on the cluster was changed. Without --push this command waits for a person to push; to push and move delivery back in one step, run:\n  %s", short7(commit), repo, rec.GitURL, backLine(f))
		}
		fmt.Fprintf(w, "Push it, so that %s has it:\n  git -C %s push %s %s\nWaiting for the push… (or stop this and run %s)\n", rec.GitURL, repo, remote, branch, backLine(f))
	}
	if err := waitFor(f.wait, func() (bool, string) {
		return pushed(repo, remote, branch, commit), "the commit is not on the remote yet"
	}); err != nil {
		return fmt.Errorf("%s does not have commit %s yet (%w). Nothing on the cluster was changed; once it is pushed, run this again", rec.GitURL, short7(commit), err)
	}
	return nil
}

// BackToGit is cub mini back-to-git: the copy is written into the Git folder
// its controller deployed from, with the list of what was changed in the hub
// and why, and committed there; once the controller's Git source has the
// commit, the controller is put back exactly as deploy-from-hub found it, the
// same pods are checked to keep running, and the hub keeps that it was. It
// reports whether the hub may be stopped, which only --stop-hub asks for: when
// nothing deploys from it any more.
func BackToGit(cub string, args []string) (bool, error) {
	return backToGit(cub, kube{}, os.Stdout, args)
}

func backToGit(cub string, k kube, w io.Writer, args []string) (bool, error) {
	f, err := parseRoundTrip("back-to-git", args)
	if err != nil {
		return false, err
	}
	c, err := hubClient(cub)
	if err != nil {
		return false, err
	}
	if err := findMoved(c, &f); err != nil {
		return false, err
	}
	if !f.dry {
		if err := aPerson(c, "back-to-git"); err != nil {
			return false, err
		}
	}
	space := f.app + "-" + f.variant
	sp, err := c.Object("Space", "space", "get", space)
	if err != nil {
		return false, fmt.Errorf("the hub has no copy %s: %w", space, hubError(err))
	}
	var rec deployRecord
	if !readRecord(sp, deployedKey, &rec) {
		if cubclient.String(object(sp, "Annotations"), deployedKey) != "" {
			return false, fmt.Errorf("the saved delivery record for %s could not be read; nothing was changed", space)
		}
		var back backRecord
		if readRecord(sp, backKey, &back) {
			fmt.Fprintf(w, "%s is already back on Git: %s/%s deploys it from commit %s, since %s.\n", space, back.Object, back.Context, short7(back.Commit), back.At)
			return f.stopHub && mayStop(c, w), nil
		}
		return false, fmt.Errorf("the hub has no record that cub mini deploy-from-hub moved %s, so there is nothing of it to put back", space)
	}
	if f.kubeContext == "" {
		f.kubeContext = rec.KubeContext
	}
	k.Context, k.Kubeconfig = f.kubeContext, f.kubeconfig
	fmt.Fprintf(w, "%s deploys from the hub since %s: %s on %s, which deployed it from %s, path %s.\n", space, rec.At, rec.object(), rec.KubeContext, rec.GitURL, rec.GitPath)

	// The controller is as deploy-from-hub left it, or nothing is changed.
	var deployedRevision string
	switch rec.Controller {
	case "argocd":
		app, err := k.object("-n", rec.Namespace, "get", "application", rec.Name)
		if err != nil {
			return false, err
		}
		if u := str(app, "spec", "source", "repoURL"); u != rec.OCI {
			return false, fmt.Errorf("Application %s/%s pulls %s, not the hub's %s as deploy-from-hub left it; someone changed it since, so it is left as it is", rec.Namespace, rec.Name, u, rec.OCI)
		}
		deployedRevision = str(app, "status", "sync", "revision")
	case "flux":
		ks, err := k.object("-n", rec.Namespace, "get", "kustomization", rec.Name)
		if err != nil {
			return false, err
		}
		if s, _ := at(ks, "spec", "suspend").(bool); !s {
			return false, fmt.Errorf("Kustomization %s/%s is not suspended, as deploy-from-hub left it; someone changed it since, so it is left as it is", rec.Namespace, rec.Name)
		}
		if rec.Kustomize {
			for _, made := range rec.Made {
				parts := strings.Split(made, "/")
				if len(parts) == 3 && parts[1] == "Kustomization" {
					active, err := k.object("-n", parts[0], "get", "kustomization", parts[2])
					if err == nil {
						deployedRevision = str(active, "status", "lastAppliedRevision")
					}
					break
				}
			}
		}
	}

	repo, err := gitTop(f.repo)
	if err != nil {
		return false, err
	}
	remote, err := sameRepository(repo, rec)
	if err != nil {
		return false, err
	}
	branch := rec.Branch
	if branch == "" || branch == "HEAD" {
		b, _ := git(repo, "rev-parse", "--abbrev-ref", "HEAD")
		branch = strings.TrimSpace(b)
	}
	folder := filepath.Join(repo, filepath.FromSlash(rec.GitPath))
	if _, err := os.Stat(filepath.Join(folder, "kustomization.yaml")); err == nil && !rec.Kustomize {
		return false, fmt.Errorf("%s is a Kustomize folder: the hub's copy, rendered files, would not take its place. Write it out with cub mini copy %s --variant %s --to-dir DIR, and put the changes into the overlays by hand", folder, f.app, f.variant)
	}
	if dirty, err := git(repo, "status", "--porcelain", "--", rec.GitPath); err != nil {
		return false, err
	} else if strings.TrimSpace(dirty) != "" {
		return false, fmt.Errorf("%s has changes not committed in %s; commit or set them aside first", repo, rec.GitPath)
	}
	if err := noCommitsSince(repo, rec, space); err != nil {
		return false, err
	}

	// The copy, as cub mini copy --to-dir writes it.
	tmp, err := os.MkdirTemp("", "back-to-git-*")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	b, ok, err := readHub(c, c.Context, "", []string{f.app}, []string{f.variant})
	if err != nil {
		return false, err
	}
	if !ok {
		return false, fmt.Errorf("the hub has no Component %s", f.app)
	}
	if err := writeDir(io.Discard, c, b, filepath.Join(tmp, "out"), "this hub", false); err != nil {
		return false, err
	}
	files, err := filepath.Glob(filepath.Join(tmp, "out", space, "*.yaml"))
	if err != nil || len(files) == 0 {
		return false, fmt.Errorf("the copy %s wrote no files", space)
	}
	changes, err := os.ReadFile(filepath.Join(tmp, "out", "CHANGES.md"))
	if err != nil {
		return false, err
	}
	var written, removed []string
	if rec.Kustomize {
		changes = kustomizeReleaseApproval(c, changes, space, deployedRevision)
		written, err = returnKustomize(repo, rec, files, changes, f.dry)
		if err != nil {
			return false, err
		}
	}
	if f.dry {
		fmt.Fprintf(w, "\nWould write %s and CHANGES.md into %s, commit it there, and, once %s has the commit, put %s back as it was. Nothing was changed.\n", words.Count(len(files), "file"), folder, rec.GitURL, rec.object())
		return false, nil
	}
	if !rec.Kustomize {
		written, removed, err = replaceFolder(folder, files, changes)
	}
	if err != nil {
		return false, err
	}
	commit, made, err := commitFolder(repo, rec.GitPath, f.app, space)
	if err != nil {
		return false, err
	}
	if made {
		fmt.Fprint(w, wroteSaid(written, rec.GitPath))
		if len(removed) > 0 {
			fmt.Fprintf(w, ", and removed %s, whose objects the copy's files now hold", strings.Join(removed, ", "))
		}
		fmt.Fprintf(w, "; committed %s.\n", short7(commit))
	} else {
		fmt.Fprintf(w, "%s already holds the copy, at commit %s.\n", rec.GitPath, short7(commit))
	}

	if err := awaitPush(w, f, rec, repo, remote, branch, commit, aTerminal()); err != nil {
		return false, err
	}

	back, err := json.Marshal(backRecord{At: time.Now().UTC().Format(time.RFC3339), Commit: commit, GitURL: rec.GitURL, GitPath: rec.GitPath, Object: rec.object(), Context: rec.KubeContext})
	if err != nil {
		return false, err
	}
	returnPatch, err := deliveryRecordPatch(sp, map[string]any{deployedKey: nil, backKey: string(back)})
	if err != nil {
		return false, err
	}
	var objs []objRef
	for _, wl := range rec.Workloads {
		objs = append(objs, objRef{"apps", wl.Kind, wl.Namespace, wl.Name})
	}
	before, err := snapshot(k, objs, "")
	if err != nil {
		return false, err
	}
	switch rec.Controller {
	case "argocd":
		patch, _ := json.Marshal([]map[string]any{{"op": "replace", "path": "/spec/source", "value": rec.Source}})
		if _, err := k.run(nil, "-n", rec.Namespace, "patch", "application", rec.Name, "--type", "json", "-p", string(patch)); err != nil {
			return false, err
		}
		_, _ = k.run(nil, "-n", rec.Namespace, "annotate", "--overwrite", "application", rec.Name, "argocd.argoproj.io/refresh=hard")
		fmt.Fprintf(w, "Application %s/%s pulls %s, path %s, at %s again, as it did before the hub.\n", rec.Namespace, rec.Name, rec.GitURL, rec.GitPath, rec.Branch)
		if err := waitFor(f.wait, func() (bool, string) {
			app, err := k.object("-n", rec.Namespace, "get", "application", rec.Name)
			if err != nil {
				return false, err.Error()
			}
			sync, health, revision := str(app, "status", "sync", "status"), str(app, "status", "health", "status"), str(app, "status", "sync", "revision")
			return sync == "Synced" && health == "Healthy" && revision == commit, sync + "/" + health + " at " + revision
		}); err != nil {
			return false, fmt.Errorf("Argo CD has not synced commit %s: %w", short7(commit), err)
		}
		fmt.Fprintf(w, "  Synced and Healthy at %s.\n", short7(commit))
	case "flux":
		gns, gname, _ := strings.Cut(rec.SourceRef, "/")
		if err := waitFor(f.wait, func() (bool, string) {
			_, _ = k.run(nil, "-n", gns, "annotate", "--overwrite", "gitrepository", gname, "reconcile.fluxcd.io/requestedAt="+strconv.FormatInt(time.Now().UnixNano(), 10))
			g, err := k.object("-n", gns, "get", "gitrepository", gname)
			if err != nil {
				return false, err.Error()
			}
			rev := str(g, "status", "artifact", "revision")
			return strings.HasSuffix(rev, "sha1:"+commit), "it has " + rev
		}); err != nil {
			return false, fmt.Errorf("GitRepository %s has not fetched commit %s: %w. Nothing on the cluster was changed", rec.SourceRef, short7(commit), err)
		}
		fmt.Fprintf(w, "GitRepository %s has fetched %s.\n", rec.SourceRef, short7(commit))
		// The hub's objects go first, and do not prune, so what they applied
		// stays; resumed before the fetch, the Kustomization would apply what
		// Git had before the hub.
		for _, m := range []string{"Kustomization", "OCIRepository"} {
			ns := ""
			for _, made := range rec.Made {
				if p := strings.Split(made, "/"); len(p) == 3 && p[1] == m {
					ns = p[0]
				}
			}
			if ns == "" {
				continue
			}
			o, err := k.exists("-n", ns, "get", strings.ToLower(m), space)
			if err != nil {
				return false, err
			}
			if o == nil {
				continue
			}
			if str(o, "metadata", "labels", madeLabel) != space {
				return false, fmt.Errorf("%s %s/%s was not made by deploy-from-hub; it is left as it is", m, ns, space)
			}
			if _, err := k.run(nil, "-n", ns, "delete", strings.ToLower(m), space, "--wait=true"); err != nil {
				return false, err
			}
		}
		fmt.Fprintf(w, "The hub's OCIRepository and Kustomization %s deleted; what they applied keeps running.\n", space)
		suspend := "false"
		if rec.Suspended {
			suspend = "true"
		}
		if _, err := k.run(nil, "-n", rec.Namespace, "patch", "kustomization", rec.Name, "--type", "merge", "--field-manager", "cub-mini", "-p", `{"spec":{"suspend":`+suspend+`}}`); err != nil {
			return false, err
		}
		_, _ = k.run(nil, "-n", rec.Namespace, "annotate", "--overwrite", "kustomization", rec.Name, "reconcile.fluxcd.io/requestedAt="+strconv.FormatInt(time.Now().UnixNano(), 10))
		fmt.Fprintf(w, "Kustomization %s/%s resumed, as it was before the hub.\n", rec.Namespace, rec.Name)
		if err := waitFor(f.wait, func() (bool, string) {
			ks, err := k.object("-n", rec.Namespace, "get", "kustomization", rec.Name)
			if err != nil {
				return false, err.Error()
			}
			ready, rev := readyCondition(ks), str(ks, "status", "lastAppliedRevision")
			return ready == "True" && strings.HasSuffix(rev, "sha1:"+commit), "Ready " + ready + " at " + rev
		}); err != nil {
			return false, fmt.Errorf("Flux has not applied commit %s: %w", short7(commit), err)
		}
		fmt.Fprintf(w, "  Ready at %s.\n", short7(commit))
	}
	if _, err := c.Run("space", "update", "--patch", space, "--release-target", "-"); err != nil {
		return false, hubError(err)
	}
	if err := annotate(c, space, returnPatch); err != nil {
		return false, err
	}
	fmt.Fprintf(w, "The hub no longer delivers %s, and keeps on it that Git does, from commit %s.\n", space, short7(commit))
	after, err := snapshot(k, objs, "")
	if err != nil {
		return false, err
	}
	same, lines := unchanged(before, after)
	for _, l := range lines {
		fmt.Fprintln(w, "  "+l)
	}
	journal.CountFlow("M4")
	if !same {
		return false, fmt.Errorf("what runs changed at the hand-back")
	}
	return f.stopHub && mayStop(c, w), nil
}

func short7(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

func gitTop(dir string) (string, error) {
	out, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("%s is not a Git checkout: %w", dir, err)
	}
	return strings.TrimSpace(out), nil
}

// repoName is the last part of a repository's address, without .git, which is
// the same however a machine or a cluster reaches it.
func repoName(u string) string {
	u = strings.TrimSuffix(strings.TrimRight(u, "/"), ".git")
	if i := strings.LastIndexAny(u, "/:"); i >= 0 {
		u = u[i+1:]
	}
	return u
}

// sameRepository refuses a checkout that is not of the repository the
// controller deployed from: it must have the commit last deployed, a remote of
// the same name, and the branch deployed checked out.
func sameRepository(repo string, rec deployRecord) (string, error) {
	if rec.Revision != "" {
		if _, err := git(repo, "cat-file", "-e", rec.Revision+"^{commit}"); err != nil {
			return "", fmt.Errorf("%s does not have commit %s, which %s deployed from %s; is it a checkout of that repository? git fetch first", repo, short7(rec.Revision), rec.object(), rec.GitURL)
		}
	}
	// The branch's own remote first, then any of the same name.
	var names []string
	if up, err := git(repo, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err == nil {
		r, _, _ := strings.Cut(strings.TrimSpace(up), "/")
		names = append(names, r)
	}
	remotes, _ := git(repo, "remote")
	names = append(names, strings.Fields(remotes)...)
	remote := ""
	for _, r := range names {
		u, _ := git(repo, "remote", "get-url", r)
		if remote == "" && repoName(strings.TrimSpace(u)) == repoName(rec.GitURL) {
			remote = r
		}
	}
	if remote == "" {
		return "", fmt.Errorf("no remote of %s is %s, which %s deploys from; nothing was changed", repo, rec.GitURL, rec.object())
	}
	if rec.Branch != "" && rec.Branch != "HEAD" {
		branch, _ := git(repo, "rev-parse", "--abbrev-ref", "HEAD")
		if b := strings.TrimSpace(branch); b != rec.Branch {
			return "", fmt.Errorf("%s has %s checked out; %s deploys %s. Check out %s first", repo, b, rec.object(), rec.Branch, rec.Branch)
		}
	}
	return remote, nil
}

// noCommitsSince refuses when people committed to the folder since the hub
// took it over: the copy would write over their change. A commit this command
// made is its own.
func noCommitsSince(repo string, rec deployRecord, space string) error {
	if rec.Revision == "" {
		return nil
	}
	out, err := git(repo, "log", "--format=%H%x00%s%x00%b%x01", rec.Revision+"..HEAD", "--", rec.GitPath)
	if err != nil {
		return err
	}
	var theirs []string
	for _, entry := range strings.Split(out, "\x01") {
		p := strings.Split(strings.TrimSpace(entry), "\x00")
		if len(p) < 3 || p[0] == "" {
			continue
		}
		if !strings.Contains(p[2], backTrailer+space) {
			theirs = append(theirs, short7(p[0])+" "+p[1])
		}
	}
	if len(theirs) > 0 {
		return fmt.Errorf("people committed to %s since the hub took it over, and the copy would write over it:\n  %s\nTake those changes into the hub first, with cub mini set and their reasons, or revert them; then run this again. Nothing was changed", rec.GitPath, strings.Join(theirs, "\n  "))
	}
	return nil
}

// replaceFolder writes the copy's files and CHANGES.md into the folder. A
// YAML file there that the copy does not write is removed when the copy's
// files hold all it held, which would otherwise be deployed twice; one that
// holds only what the hub does not, such as a Secret, is left as it is.
func replaceFolder(folder string, files []string, changes []byte) (written, removed []string, err error) {
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return nil, nil, err
	}
	keep := map[string]bool{"CHANGES.md": true}
	var copied []objRef
	for _, f := range files {
		keep[filepath.Base(f)] = true
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, nil, err
		}
		docs, err := documents(b)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
		for _, d := range docs {
			copied = append(copied, refOf(d))
		}
	}
	entries, _ := os.ReadDir(folder)
	var drop []string
	for _, e := range entries {
		n := e.Name()
		if !e.Type().IsRegular() || !(strings.HasSuffix(n, ".yaml") || strings.HasSuffix(n, ".yml")) || keep[n] {
			continue
		}
		b, err := os.ReadFile(filepath.Join(folder, n))
		if err != nil {
			return nil, nil, err
		}
		docs, err := documents(b)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", n, err)
		}
		in, out := 0, 0
		for _, d := range docs {
			if holds(copied, refOf(d)) {
				in++
			} else {
				out++
			}
		}
		switch {
		case in > 0 && out > 0:
			return nil, nil, fmt.Errorf("%s holds objects the copy writes and objects the hub does not hold; split it, or take it out of the folder, and run this again. Nothing was written", filepath.Join(folder, n))
		case in > 0:
			drop = append(drop, n)
		}
	}
	for _, n := range drop {
		if err := os.Remove(filepath.Join(folder, n)); err != nil {
			return nil, nil, err
		}
		removed = append(removed, n)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, nil, err
		}
		if err := os.WriteFile(filepath.Join(folder, filepath.Base(f)), b, 0o644); err != nil {
			return nil, nil, err
		}
		written = append(written, filepath.Base(f))
	}
	return written, removed, os.WriteFile(filepath.Join(folder, "CHANGES.md"), changes, 0o644)
}

// commitFolder commits the folder, and nothing else in the checkout. With
// nothing to commit, the folder's last commit is the one.
func commitFolder(repo, folder, app, space string) (string, bool, error) {
	if _, err := git(repo, "add", "-A", "--", folder); err != nil {
		return "", false, err
	}
	made := false
	if out, _ := git(repo, "status", "--porcelain", "--", folder); strings.TrimSpace(out) != "" {
		msg := fmt.Sprintf("%s as the hub holds it, with every change and its reason (%s)\n\nThe copy %s, written by cub mini back-to-git from the hub that deployed it.\n\n%s%s\n", app, path.Join(folder, "CHANGES.md"), space, backTrailer, space)
		cmd := exec.Command("git", "-C", repo, "commit", "-q", "-F", "-", "--", folder)
		cmd.Stdin = strings.NewReader(msg)
		if out, err := cmd.CombinedOutput(); err != nil {
			return "", false, fmt.Errorf("git commit: %s", strings.TrimSpace(string(out)))
		}
		made = true
	}
	out, err := git(repo, "log", "-1", "--format=%H", "--", folder)
	return strings.TrimSpace(out), made, err
}

// pushed says whether the remote's branch has the commit.
func pushed(repo, remote, branch, commit string) bool {
	out, err := git(repo, "ls-remote", remote, "refs/heads/"+branch)
	if err != nil {
		return false
	}
	head, _, _ := strings.Cut(strings.TrimSpace(out), "\t")
	if head == commit {
		return true
	}
	if _, err := git(repo, "cat-file", "-e", head+"^{commit}"); err != nil {
		return false
	}
	_, err = git(repo, "merge-base", "--is-ancestor", commit, head)
	return err == nil
}

// copyDelivery is how a copy reaches a cluster, as the hub records it.
type copyDelivery struct {
	Space, From, Detail string
}

// deliveries reads, for each copy in the hub, whether a cluster deploys it
// from the hub or from Git. The cluster's own wiring, its apps Space and
// argobot, is not a copy.
func deliveries(c cubclient.Client, app string) ([]copyDelivery, error) {
	spaces, err := rows(c, "space", "list")
	if err != nil {
		return nil, err
	}
	targets, err := hubTargets(c)
	if err != nil {
		return nil, err
	}
	byID := map[string]string{}
	for slug, t := range targets {
		byID[cubclient.String(t, "TargetID")] = slug
	}
	components, err := readComponents(c)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for slug, cc := range components {
		names[cc.ID] = slug
	}
	var out []copyDelivery
	for _, r := range spaces {
		sp := object(r, "Space")
		labels := object(sp, "Labels")
		variant := cubclient.String(labels, "Variant")
		component := names[cubclient.String(sp, "ComponentID")]
		if component == "" {
			component = cubclient.String(labels, "Component")
		}
		slug := cubclient.String(sp, "Slug")
		// argobot is the cluster's own wiring, delivered by the hub as a copy.
		if variant == "" || variant == "base" || strings.HasPrefix(component, "argobot") || (app != "" && component != app) {
			continue
		}
		d := copyDelivery{Space: slug}
		var rec deployRecord
		var back backRecord
		target := strings.Trim(cubclient.String(sp, "ReleaseTargetID"), "0-")
		switch {
		case readRecord(sp, deployedKey, &rec):
			d.From = "the hub"
			d.Detail = fmt.Sprintf("%s on %s, since %s; it deployed from %s, path %s. %s puts it back", rec.object(), rec.KubeContext, rec.At, rec.GitURL, rec.GitPath, rec.PutBack)
		case target != "":
			d.From = "the hub"
			d.Detail = "delivered to " + byID[cubclient.String(sp, "ReleaseTargetID")]
		case readRecord(sp, backKey, &back):
			d.From = "Git"
			d.Detail = fmt.Sprintf("%s on %s, from commit %s of %s, path %s, since %s", back.Object, back.Context, short7(back.Commit), back.GitURL, back.GitPath, back.At)
		default:
			d.From = "not the hub"
			d.Detail = "stored in the hub; not linked to a host or cluster target yet (use cub mini deliver or cub mini copy --to-dir)"
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Space < out[j].Space })
	return out, nil
}

// mayStop says whether no copy deploys from the hub any more, and names the
// ones that still do: the hub is the only source for them, and is not stopped.
func mayStop(c cubclient.Client, w io.Writer) bool {
	ds, err := deliveries(c, "")
	if err != nil {
		fmt.Fprintf(w, "The hub keeps running: what deploys from it could not be read (%v).\n", err)
		return false
	}
	var still []string
	for _, d := range ds {
		if d.From == "the hub" {
			still = append(still, d.Space)
		}
	}
	if len(still) > 0 {
		fmt.Fprintf(w, "The hub keeps running: it is the source of %s.\n", strings.Join(still, ", "))
		return false
	}
	return true
}

// Deployed is cub mini status: for each copy, whether a cluster deploys it
// from the hub or from Git, as the hub records it. It only reads the hub.
func Deployed(cub string, args []string) error {
	flags := words.NewFlags("status")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	app := ""
	if flags.NArg() > 0 {
		app = flags.Arg(0)
	}
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	ds, err := deliveries(c, app)
	if err != nil {
		return err
	}
	shown := 0
	for _, d := range ds {
		shown++
		fmt.Printf("%-24s from %-12s %s\n", d.Space, d.From, d.Detail)
	}
	if shown == 0 {
		fmt.Println("No copy here: cub mini upload or cub mini adopt makes one.")
	}
	return nil
}

// aPerson refuses a hub context that signs in with a service account's key,
// such as the one cub mini require-approval --agent gives an agent: which
// source a production cluster deploys from is a person's change. A dry run,
// which changes nothing, is not asked.
func aPerson(c cubclient.Client, command string) error {
	me, err := c.Run("context", "get", "-o", "json")
	if err != nil {
		return hubError(err)
	}
	var ctx struct {
		Coordinate struct {
			User string `json:"user"`
		} `json:"coordinate"`
	}
	_ = json.Unmarshal(me, &ctx)
	user := ctx.Coordinate.User
	agent := ""
	if strings.HasSuffix(user, "@serviceaccount.confighub.dev") || strings.HasPrefix(user, "confighub:serviceaccount:") {
		agent = user
	}
	// The hub's own list of its service accounts names the agent.
	if accounts, err := serviceAccounts(c); err == nil {
		for _, sa := range accounts {
			if id := sa.userID; id != "" && strings.Contains(user, id) {
				agent = sa.slug
			}
		}
	}
	if agent == "" {
		return nil
	}
	return fmt.Errorf("cub mini %s changes which source a cluster deploys from, so a person runs it, and you are signed in to the hub as %s, a service account such as an agent's key. Nothing was changed. A person runs it in their own terminal; --dry-run shows what it would do", command, agent)
}
