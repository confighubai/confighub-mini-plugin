package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Drift is "cub mini drift": what runs on a cluster that Git does not say,
// read from the cluster alone. For each object the manifests in a folder
// describe, the live object is read with its managedFields, the record
// Kubernetes keeps of which manager set each field. A field set by something
// other than the GitOps tool or Kubernetes itself is listed with who set it,
// when, its value now and what Git says. It only reads: kubectl get.
func Drift(args []string, w io.Writer) error {
	flags := words.NewFlags("drift")
	dir := flags.String("dir", ".", "the folder of manifests Git deploys")
	kubeconfig := flags.String("kubeconfig", "", "the kubeconfig to read the cluster with")
	kubecontext := flags.String("context", "", "the kubeconfig context")
	more := flags.String("managers", "", "more field managers that deploy from Git, comma-separated")
	asJSON := flags.Bool("json", false, "the findings as JSON")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	if _, err := exec.LookPath("kubectl"); err != nil {
		return fmt.Errorf("kubectl is not installed here")
	}
	fromGit := map[string]bool{}
	for _, m := range strings.Split(*more, ",") {
		if m = strings.TrimSpace(m); m != "" {
			fromGit[m] = true
		}
	}
	kubectl := []string{}
	if *kubeconfig != "" {
		kubectl = append(kubectl, "--kubeconfig", *kubeconfig)
	}
	if *kubecontext != "" {
		kubectl = append(kubectl, "--context", *kubecontext)
	}
	objects := manifestObjects(*dir)
	var findings []driftFinding
	read := 0
	for _, o := range objects {
		args := append(append([]string{}, kubectl...), "get", o.kind, o.name, "-o", "json", "--show-managed-fields")
		if o.namespace != "" {
			args = append(args, "-n", o.namespace)
		}
		out, err := exec.Command("kubectl", args...).Output()
		if err != nil {
			findings = append(findings, driftFinding{Object: o.id(), File: o.file, Finding: "in Git, not on the cluster"})
			continue
		}
		read++
		var live map[string]any
		if json.Unmarshal(out, &live) != nil {
			continue
		}
		meta, _ := live["metadata"].(map[string]any)
		managed, _ := meta["managedFields"].([]any)
		for _, m := range managed {
			mf, _ := m.(map[string]any)
			manager, _ := mf["manager"].(string)
			if sub, _ := mf["subresource"].(string); sub == "status" {
				continue
			}
			by := managerKind(manager, fromGit)
			if by == "" {
				continue
			}
			fields, _ := mf["fieldsV1"].(map[string]any)
			var leaves []fieldLeaf
			walkManaged(fields, live, "", &leaves)
			for _, l := range leaves {
				if strings.HasPrefix(l.path, "metadata.annotations.kubectl.kubernetes.io/last-applied-configuration") || strings.HasPrefix(l.path, "metadata.managedFields") {
					continue
				}
				// The key of a list element, such as an env var's name, says which
				// element; its value is the one that matters.
				if head, last := splitLast(l.path); strings.HasSuffix(head, "]") && strings.Contains(head[strings.LastIndex(head, "[")+1:], last+"=") {
					continue
				}
				want, inGit := valueAt(o.doc, l.path)
				what := "not in Git"
				if inGit {
					if jsonText(want) == jsonText(l.value) {
						continue
					}
					what = "differs"
				}
				op, _ := mf["operation"].(string)
				when, _ := mf["time"].(string)
				f := driftFinding{Object: o.id(), File: o.file, Path: l.path, Finding: what, Manager: manager, By: by, Operation: op, When: when, Live: l.value}
				if inGit {
					f.Git = want
				}
				findings = append(findings, f)
			}
		}
	}
	if *asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", " ")
		return enc.Encode(map[string]any{"objectsRead": read, "findings": findings})
	}
	fmt.Fprintf(w, "%s read from the cluster, against %s.\n", words.Count(read, "object"), *dir)
	if len(findings) == 0 {
		fmt.Fprintln(w, "Nothing set on the cluster that Git does not say.")
		return nil
	}
	fmt.Fprintln(w)
	for _, f := range findings {
		if f.Path == "" {
			fmt.Fprintf(w, "  %s: %s (%s)\n", f.Object, f.Finding, f.File)
			continue
		}
		git := ""
		if f.Finding == "differs" {
			git = ", Git says " + jsonText(f.Git)
		}
		fmt.Fprintf(w, "  %s %s: %s, %s%s\n", f.Object, f.Path, jsonText(f.Live), f.Finding, git)
		fmt.Fprintf(w, "      set %s, %s (%s) at %s\n", f.By, f.Manager, f.Operation, f.When)
	}
	fmt.Fprintln(w, "\n\"not in Git\": Argo CD and Flux compare only what Git sets, so they report these objects Synced, and self-heal leaves the field as it is.")
	fmt.Fprintln(w, "\"differs\": a sync, or self-heal, sets it back to what Git says.")
	return nil
}

type driftFinding struct {
	Object    string `json:"object"`
	File      string `json:"file"`
	Path      string `json:"path,omitempty"`
	Finding   string `json:"finding"`
	Manager   string `json:"manager,omitempty"`
	By        string `json:"by,omitempty"`
	Operation string `json:"operation,omitempty"`
	When      string `json:"when,omitempty"`
	Live      any    `json:"live,omitempty"`
	Git       any    `json:"git,omitempty"`
}

// Field managers, named as ConfigHub's own classification names them
// (k8sutil/mfclass in the ConfigHub SDK): those that deploy from Git, and the
// controllers that write fields of their own.
var (
	gitOpsManagers = map[string]bool{
		"argocd-controller": true, "argocd-application-controller": true,
		"helm-controller": true, "kustomize-controller": true, "flux": true,
		"application/apply-patch": true, "sveltos": true, "before-first-apply": true,
	}
	controllerManagers = map[string]string{
		"horizontal-pod-autoscaler-controller": "HPA", "vpa-recommender": "VPA", "vpa-updater": "VPA",
		"istio-pilot": "Istio", "istiod": "Istio", "istio-galley": "Istio", "linkerd-destination": "Linkerd",
		"cluster-autoscaler": "Cluster Autoscaler", "descheduler": "Descheduler",
		"ingress-nginx-controller": "NGINX Ingress", "traefik": "Traefik",
		"cert-manager-certificates-trigger": "cert-manager", "cert-manager-certificates-issuing": "cert-manager",
		"cert-manager-certificates-key-manager": "cert-manager", "cert-manager-certificates-request-manager": "cert-manager",
		"cert-manager-certificates-readiness": "cert-manager", "cert-manager-orders": "cert-manager",
		"cert-manager-challenges": "cert-manager", "cert-manager-ingress-shim": "cert-manager", "cert-manager-controller": "cert-manager",
		"external-secrets": "External Secrets", "sealed-secrets-controller": "Sealed Secrets",
		"operator-sdk": "Operator SDK", "kopf": "Kopf",
	}
	kubernetesManagers = map[string]bool{
		"endpoint-controller": true, "endpointslice-controller": true, "service-controller": true,
		"deployment-controller": true, "replicaset-controller": true, "daemonset-controller": true,
		"statefulset-controller": true, "job-controller": true, "cronjob-controller": true,
		"pv-protection-controller": true, "pvc-protection-controller": true, "attach-detach-controller": true,
		"persistentvolume-controller": true, "node-controller": true, "taint-controller": true,
		"scheduler": true, "kube-scheduler": true, "node-lifecycle-controller": true,
		"kube-controller-manager": true, "kube-apiserver": true, "kubelet": true,
	}
)

// managerKind says who a field manager is, in the audit's words, or "" for
// one whose fields are expected: the GitOps tool, and Kubernetes itself.
func managerKind(manager string, fromGit map[string]bool) string {
	switch {
	case gitOpsManagers[manager] || fromGit[manager] || kubernetesManagers[manager]:
		return ""
	case controllerManagers[manager] != "":
		return "by a controller, " + controllerManagers[manager]
	case strings.HasPrefix(manager, "kubectl"):
		return "by hand"
	case manager == "helm" || manager == "tanka":
		return "by hand, with " + manager
	}
	return "by a script or tool"
}

type manifestObject struct {
	kind, namespace, name, file string
	doc                         map[string]any
}

func (o manifestObject) id() string {
	if o.namespace == "" {
		return o.kind + " " + o.name
	}
	return o.kind + " " + o.namespace + "/" + o.name
}

// manifestObjects are the Kubernetes objects the YAML and JSON files in a
// folder describe.
func manifestObjects(root string) []manifestObject {
	var out []manifestObject
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() && (info.Name() == ".git" || info.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if info.IsDir() || !(strings.HasSuffix(path, ".yaml") || strings.HasSuffix(path, ".yml") || strings.HasSuffix(path, ".json")) {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		dec := yaml.NewDecoder(bytes.NewReader(b))
		for {
			var d map[string]any
			if err := dec.Decode(&d); err != nil {
				if err == io.EOF {
					break
				}
				break
			}
			kind, _ := d["kind"].(string)
			meta, _ := d["metadata"].(map[string]any)
			name, _ := meta["name"].(string)
			if kind == "" || name == "" {
				continue
			}
			ns, _ := meta["namespace"].(string)
			out = append(out, manifestObject{kind, ns, name, rel, d})
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].id() < out[j].id() })
	return out
}

type fieldLeaf struct {
	path  string
	value any
}

// walkManaged lists each leaf field in a managedFields fieldsV1 tree, as a
// readable path and its live value.
func walkManaged(fields map[string]any, live any, path string, out *[]fieldLeaf) {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if key == "." {
			continue
		}
		sub, _ := fields[key].(map[string]any)
		kind, rest, _ := strings.Cut(key, ":")
		var v any
		var p string
		switch kind {
		case "f":
			if m, ok := live.(map[string]any); ok {
				v = m[rest]
			}
			p = rest
			if path != "" {
				p = path + "." + rest
			}
		case "k":
			var sel map[string]any
			_ = json.Unmarshal([]byte(rest), &sel)
			if list, ok := live.([]any); ok {
				for _, x := range list {
					if m, ok := x.(map[string]any); ok && matches(m, sel) {
						v = m
						break
					}
				}
			}
			var label []string
			for _, k := range sortedKeys(sel) {
				label = append(label, fmt.Sprintf("%s=%v", k, sel[k]))
			}
			p = path + "[" + strings.Join(label, ",") + "]"
		case "v":
			_ = json.Unmarshal([]byte(rest), &v)
			p = path + "[" + rest + "]"
		default:
			continue
		}
		children := 0
		for k := range sub {
			if k != "." {
				children++
			}
		}
		if children > 0 {
			walkManaged(sub, v, p, out)
		} else {
			*out = append(*out, fieldLeaf{p, v})
		}
	}
}

func matches(m, sel map[string]any) bool {
	for k, v := range sel {
		if fmt.Sprint(m[k]) != fmt.Sprint(v) {
			return false
		}
	}
	return true
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// valueAt is the value at a readable path in a manifest, and whether it is there.
func valueAt(obj any, path string) (any, bool) {
	cur := obj
	for _, part := range driftPathParts(path) {
		if strings.HasPrefix(part, "[") {
			inner := part[1 : len(part)-1]
			list, ok := cur.([]any)
			if !ok {
				return nil, false
			}
			var found any
			if strings.Contains(inner, "=") {
				sel := map[string]any{}
				for _, kv := range strings.Split(inner, ",") {
					k, v, _ := strings.Cut(kv, "=")
					sel[k] = v
				}
				for _, x := range list {
					if m, ok := x.(map[string]any); ok && matches(m, sel) {
						found = x
						break
					}
				}
			} else {
				var want any
				_ = json.Unmarshal([]byte(inner), &want)
				for _, x := range list {
					if jsonText(x) == jsonText(want) {
						found = x
						break
					}
				}
			}
			if found == nil {
				return nil, false
			}
			cur = found
			continue
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		v, ok := m[part]
		if !ok {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

func driftPathParts(path string) []string {
	var parts []string
	cur, depth := "", 0
	for _, ch := range path {
		switch {
		case ch == '[' && depth == 0:
			if cur != "" {
				parts = append(parts, cur)
			}
			cur, depth = "[", 1
		case ch == ']' && depth == 1:
			parts = append(parts, cur+"]")
			cur, depth = "", 0
		case ch == '.' && depth == 0:
			if cur != "" {
				parts = append(parts, cur)
			}
			cur = ""
		default:
			cur += string(ch)
		}
	}
	if cur != "" {
		parts = append(parts, cur)
	}
	return parts
}

func splitLast(path string) (string, string) {
	i := strings.LastIndex(path, ".")
	if i < 0 {
		return "", path
	}
	return path[:i], path[i+1:]
}

// jsonText is a value as JSON, so that a YAML 2 and a JSON 2.0 compare equal.
func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
