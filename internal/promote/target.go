package promote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Target is a Kubernetes cluster whose Argo CD already has one Application per
// environment pulling that Space's Release from the hub. Rolling out never
// edits those Applications: publishing a Release is the whole delivery.
type Target struct {
	Kubectl     string `json:"kubectl"`
	Kubeconfig  string `json:"kubeconfig"`
	KubeContext string `json:"kubeContext"`
	// Registry is the hub's OCI endpoint as this machine reaches it. The pull
	// identity is read-only and is used to fetch what was published, separately
	// from the publish response.
	Oras           string `json:"oras"`
	Registry       string `json:"registry"`
	PullUser       string `json:"pullUser"`
	PullSecretFile string `json:"pullSecretFile"`
	// Where a hand-back goes: the customer's registry as this machine pushes
	// to it, and as the cluster's Argo CD pulls from it.
	HandbackPush   string `json:"handbackPush,omitempty"`
	HandbackSource string `json:"handbackSource,omitempty"`
	// An optional GET through the workload's Service.
	Service string `json:"service,omitempty"`
	Port    int    `json:"port,omitempty"`
	Path    string `json:"path,omitempty"`
}

type Origin struct {
	SpaceSlug   string `json:"spaceSlug"`
	UnitSlug    string `json:"unitSlug"`
	RevisionNum int    `json:"revisionNum"`
}

type Pod struct {
	UID     string `json:"uid"`
	Image   string `json:"image"`
	ImageID string `json:"imageID"`
	Ready   bool   `json:"ready"`
}

// Observation is what was seen after a Release, each fact from its own source.
type Observation struct {
	// From an independent pull of the published artifact.
	PulledDigest    string   `json:"pulledDigest"`
	PulledSHA256    string   `json:"pulledContentSHA256"`
	RevisionSHA256  string   `json:"hubRevisionSHA256"`
	Origins         []Origin `json:"origins"`
	ReleasedImages  []string `json:"releasedImages"`
	ArgoRepoURL     string   `json:"argoRepoURL"`
	ArgoTarget      string   `json:"argoTargetRevision"`
	ArgoSynced      string   `json:"argoSyncedRevision"`
	ArgoHealth      string   `json:"argoHealth"`
	Namespace       string   `json:"namespace"`
	Pods            []Pod    `json:"pods"`
	LiveOrigin      string   `json:"liveOriginAnnotation"`
	Live            any      `json:"live,omitempty"`
	ObservedAt      string   `json:"observedAt"`
	IndependentPull string   `json:"independentPull"`
}

func (t Target) run(input []byte, timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"PATH=/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin", "HOME=" + os.Getenv("HOME")}
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %s", filepath.Base(name), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func (t Target) kube(args ...string) ([]byte, error) {
	return t.run(nil, 2*time.Minute, t.Kubectl, append([]string{"--kubeconfig", t.Kubeconfig, "--context", t.KubeContext}, args...)...)
}

func (t Target) kubeJSON(args ...string) (map[string]any, error) {
	b, err := t.kube(append(args, "-o", "json")...)
	if err != nil {
		return nil, err
	}
	var v map[string]any
	return v, json.Unmarshal(b, &v)
}

func at(v any, keys ...string) any {
	for _, k := range keys {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	return v
}
func text(v any) string { s, _ := v.(string); return s }

func documents(data []byte) ([]map[string]any, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var out []map[string]any
	for {
		var doc map[string]any
		err := dec.Decode(&doc)
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if doc != nil {
			out = append(out, doc)
		}
	}
}

const originKey = "confighub.com/origin"

// canonical hashes configuration with the hub's own origin annotation removed,
// so a published artifact can be compared with the revision it names.
func canonical(docs []map[string]any) (string, []string) {
	origins := []string{}
	for _, d := range docs {
		meta, _ := d["metadata"].(map[string]any)
		ann, _ := meta["annotations"].(map[string]any)
		if o, ok := ann[originKey].(string); ok {
			origins = append(origins, o)
			delete(ann, originKey)
			if len(ann) == 0 {
				delete(meta, "annotations")
			}
		}
	}
	b, _ := json.Marshal(docs)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), origins
}

// Pull fetches the published Release by digest with the read-only identity and
// returns its files.
func (t Target) Pull(space, digest string) (map[string][]byte, error) {
	dir, err := os.MkdirTemp("", "confighub-mini-release-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	secret, err := os.ReadFile(t.PullSecretFile)
	if err != nil {
		return nil, fmt.Errorf("pull identity unavailable: %w", err)
	}
	ref := t.Registry + "/space/" + space + "@" + digest
	if _, err = t.run(bytes.TrimSpace(secret), time.Minute, t.Oras, "pull", "--plain-http", "-u", t.PullUser, "--password-stdin", "-o", dir, ref); err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	archives, _ := filepath.Glob(filepath.Join(dir, "*.tar.gz"))
	for _, archive := range archives {
		out := filepath.Join(dir, "x-"+filepath.Base(archive))
		if err = os.Mkdir(out, 0700); err != nil {
			return nil, err
		}
		if _, err = t.run(nil, time.Minute, "/usr/bin/tar", "-xzf", archive, "-C", out); err != nil {
			return nil, err
		}
		entries, _ := os.ReadDir(out)
		for _, e := range entries {
			if e.Type().IsRegular() {
				if files[e.Name()], err = os.ReadFile(filepath.Join(out, e.Name())); err != nil {
					return nil, err
				}
			}
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("published artifact %s has no configuration", ref)
	}
	return files, nil
}

// Observe checks the delivery chain link by link: the artifact pulled by
// digest equals the hub revisions it names; Argo synced that digest; the Pods
// run the released images; and the workload answers.
func (t Target) Observe(a App, space string, rel Release) (Observation, error) {
	o := Observation{PulledDigest: rel.ManifestDigest, IndependentPull: "oras pull by digest as the read-only pull identity"}
	files, err := t.Pull(space, rel.ManifestDigest)
	if err != nil {
		return o, err
	}
	names := []string{}
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var pulled, recorded []map[string]any
	for _, n := range names {
		docs, err := documents(files[n])
		if err != nil {
			return o, err
		}
		pulled = append(pulled, docs...)
	}
	var origins []string
	o.PulledSHA256, origins = canonical(pulled)
	seen := map[string]bool{}
	for _, raw := range origins {
		var origin Origin
		if json.Unmarshal([]byte(raw), &origin) != nil || origin.SpaceSlug != space || origin.RevisionNum < 1 {
			return o, fmt.Errorf("published artifact names an unexpected origin")
		}
		key := fmt.Sprint(origin.UnitSlug, "/", origin.RevisionNum)
		if seen[key] {
			continue
		}
		seen[key] = true
		o.Origins = append(o.Origins, origin)
	}
	sort.Slice(o.Origins, func(i, j int) bool { return o.Origins[i].UnitSlug < o.Origins[j].UnitSlug })
	if len(o.Origins) != len(names) {
		return o, fmt.Errorf("published artifact does not name one revision per unit")
	}
	for _, origin := range o.Origins {
		data, err := a.hub().Run("revision", "data", origin.UnitSlug, fmt.Sprint(origin.RevisionNum), "--space", space)
		if err != nil {
			return o, err
		}
		docs, err := documents(data)
		if err != nil {
			return o, err
		}
		recorded = append(recorded, docs...)
	}
	o.RevisionSHA256, _ = canonical(recorded)
	if o.PulledSHA256 != o.RevisionSHA256 {
		return o, fmt.Errorf("published artifact differs from the hub revisions it names")
	}
	type workload struct {
		name   string
		labels map[string]any
		images []string
	}
	var workloads []workload
	for _, d := range pulled {
		if ns := text(at(d, "metadata", "namespace")); ns != "" {
			if o.Namespace != "" && o.Namespace != ns {
				return o, fmt.Errorf("release spans namespaces; this target checks one")
			}
			o.Namespace = ns
		}
		if d["kind"] == "Deployment" {
			w := workload{name: text(at(d, "metadata", "name"))}
			w.labels, _ = at(d, "spec", "selector", "matchLabels").(map[string]any)
			cs, _ := at(d, "spec", "template", "spec", "containers").([]any)
			for _, c := range cs {
				w.images = append(w.images, text(at(c, "image")))
			}
			o.ReleasedImages = append(o.ReleasedImages, w.images...)
			workloads = append(workloads, w)
		}
	}
	if o.Namespace == "" {
		return o, fmt.Errorf("release names no namespace")
	}
	deadline := time.Now().Add(5 * time.Minute)
	refreshed := time.Time{}
	for {
		if time.Since(refreshed) > 20*time.Second {
			_, _ = t.kube("-n", "argocd", "annotate", "application", space, "argocd.argoproj.io/refresh=hard", "--overwrite")
			refreshed = time.Now()
		}
		app, err := t.kubeJSON("-n", "argocd", "get", "application", space)
		if err == nil {
			o.ArgoRepoURL, o.ArgoTarget = text(at(app, "spec", "source", "repoURL")), text(at(app, "spec", "source", "targetRevision"))
			o.ArgoSynced, o.ArgoHealth = text(at(app, "status", "sync", "revision")), text(at(app, "status", "health", "status"))
			if o.ArgoSynced == rel.ManifestDigest && text(at(app, "status", "sync", "status")) == "Synced" && o.ArgoHealth == "Healthy" {
				break
			}
			err = fmt.Errorf("Argo has %s (%s, %s), not %s", o.ArgoSynced, text(at(app, "status", "sync", "status")), o.ArgoHealth, rel.ManifestDigest)
		}
		if time.Now().After(deadline) {
			return o, err
		}
		time.Sleep(3 * time.Second)
	}
	for _, w := range workloads {
		if _, err = t.kube("-n", o.Namespace, "rollout", "status", "deployment/"+w.name, "--timeout=180s"); err != nil {
			return o, err
		}
		live, err := t.kubeJSON("-n", o.Namespace, "get", "deployment", w.name)
		if err != nil {
			return o, err
		}
		o.LiveOrigin = text(at(live, "metadata", "annotations", originKey))
		selector := []string{}
		for k, v := range w.labels {
			selector = append(selector, k+"="+text(v))
		}
		sort.Strings(selector)
		// A replaced Pod can linger briefly after the rollout reports complete.
		for attempt := 0; ; attempt++ {
			pods, err := t.kubeJSON("-n", o.Namespace, "get", "pods", "-l", strings.Join(selector, ","))
			if err != nil {
				return o, err
			}
			current, stale := []Pod{}, false
			items, _ := pods["items"].([]any)
			for _, item := range items {
				if at(item, "metadata", "deletionTimestamp") != nil {
					continue
				}
				specs, _ := at(item, "spec", "containers").([]any)
				statuses, _ := at(item, "status", "containerStatuses").([]any)
				for i, c := range specs {
					p := Pod{UID: text(at(item, "metadata", "uid")), Image: text(at(c, "image"))}
					if i < len(statuses) {
						p.ImageID = text(at(statuses[i], "imageID"))
						p.Ready, _ = at(statuses[i], "ready").(bool)
					}
					if i >= len(w.images) || p.Image != w.images[i] || !p.Ready {
						stale = true
					}
					current = append(current, p)
				}
			}
			if len(current) > 0 && !stale {
				o.Pods = append(o.Pods, current...)
				break
			}
			if attempt > 40 {
				return o, fmt.Errorf("Pods of %s do not run the released images", w.name)
			}
			time.Sleep(3 * time.Second)
		}
	}
	if t.Service != "" {
		raw, err := t.kube("get", "--request-timeout=15s", "--raw", fmt.Sprintf("/api/v1/namespaces/%s/services/http:%s:%d/proxy%s", o.Namespace, t.Service, t.Port, t.Path))
		if err != nil {
			return o, err
		}
		if json.Unmarshal(raw, &o.Live) != nil {
			o.Live = string(raw)
		}
	}
	o.ObservedAt = time.Now().UTC().Format(time.RFC3339)
	return o, nil
}
