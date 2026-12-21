package promote

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Handed is one environment's released configuration, copied to where the
// customer keeps things. It names the hub revisions it came from.
type Handed struct {
	Space       string   `json:"space"`
	ReleaseNum  int      `json:"releaseNum"`
	Digest      string   `json:"digest"`
	Artifact    string   `json:"artifact"`
	Application string   `json:"application"`
	Config      []string `json:"config"`
	Origins     []Origin `json:"origins"`
	ContentSHA  string   `json:"contentSHA256"`
}

// HandBack copies each environment's latest Release, byte for byte, to the
// customer's registry and writes the Argo Applications and readable
// configuration into a directory for the customer's Git. It writes nothing to
// the hub. After it, the hub is not needed to run or change the app.
func (a App) HandBack(dir string) ([]Handed, error) {
	t := a.Target
	if t == nil || t.HandbackPush == "" || t.HandbackSource == "" {
		return nil, fmt.Errorf("this app names no customer registry to hand back to")
	}
	if err := os.MkdirAll(filepath.Join(dir, "apps"), 0755); err != nil {
		return nil, err
	}
	auth, err := os.CreateTemp("", "confighub-mini-registry-*")
	if err != nil {
		return nil, err
	}
	auth.Close()
	defer os.Remove(auth.Name())
	if err = os.WriteFile(auth.Name(), []byte("{}"), 0600); err != nil {
		return nil, err
	}
	secret, err := os.ReadFile(t.PullSecretFile)
	if err != nil {
		return nil, fmt.Errorf("pull identity unavailable: %w", err)
	}
	if _, err = t.run([]byte(strings.TrimSpace(string(secret))), time.Minute, t.Oras, "login", "--plain-http", "--registry-config", auth.Name(), "-u", t.PullUser, "--password-stdin", t.Registry); err != nil {
		return nil, err
	}
	var out []Handed
	for _, space := range a.Stages {
		b, err := a.hub().Run("release", "list", "--space", space, "-o", "json")
		if err != nil {
			return out, hubError(err)
		}
		var rows []map[string]any
		if err = json.Unmarshal(b, &rows); err != nil {
			return out, err
		}
		h := Handed{Space: space}
		for _, row := range rows {
			r := row
			if nested, ok := row["Release"].(map[string]any); ok {
				r = nested
			}
			if n, _ := r["ReleaseNum"].(float64); int(n) > h.ReleaseNum {
				h.ReleaseNum, h.Digest = int(n), text(r["ManifestDigest"])
			}
		}
		if h.Digest == "" {
			return out, fmt.Errorf("%s has no Release to hand back", space)
		}
		from := t.Registry + "/space/" + space + "@" + h.Digest
		to := fmt.Sprintf("%s/%s:release-%d", t.HandbackPush, space, h.ReleaseNum)
		if _, err = t.run(nil, 2*time.Minute, t.Oras, "cp", "--from-plain-http", "--to-plain-http", "--from-registry-config", auth.Name(), from, to); err != nil {
			return out, err
		}
		// The copy must be the same artifact, not a rebuilt one.
		desc, err := t.run(nil, time.Minute, t.Oras, "manifest", "fetch", "--plain-http", "--descriptor", t.HandbackPush+"/"+space+"@"+h.Digest)
		if err != nil {
			return out, fmt.Errorf("the customer's registry does not hold %s: %w", h.Digest, err)
		}
		var d struct{ Digest string }
		if json.Unmarshal(desc, &d) != nil || d.Digest != h.Digest {
			return out, fmt.Errorf("the copy in the customer's registry has a different digest")
		}
		h.Artifact = t.HandbackSource + "/" + space + "@" + h.Digest
		files, err := t.Pull(space, h.Digest)
		if err != nil {
			return out, err
		}
		names := []string{}
		for n := range files {
			names = append(names, n)
		}
		sort.Strings(names)
		var all []map[string]any
		namespace := ""
		for _, n := range names {
			p := filepath.Join(dir, "config", space, n)
			if err = os.MkdirAll(filepath.Dir(p), 0755); err != nil {
				return out, err
			}
			if err = os.WriteFile(p, files[n], 0644); err != nil {
				return out, err
			}
			h.Config = append(h.Config, filepath.Join("config", space, n))
			docs, err := documents(files[n])
			if err != nil {
				return out, err
			}
			for _, doc := range docs {
				if ns := text(at(doc, "metadata", "namespace")); ns != "" {
					namespace = ns
				}
			}
			all = append(all, docs...)
		}
		var origins []string
		h.ContentSHA, origins = canonical(all)
		seen := map[string]bool{}
		for _, raw := range origins {
			var o Origin
			if json.Unmarshal([]byte(raw), &o) == nil && !seen[fmt.Sprint(o)] {
				seen[fmt.Sprint(o)] = true
				h.Origins = append(h.Origins, o)
			}
		}
		h.Application = filepath.Join("apps", space+".yaml")
		app := fmt.Sprintf(`apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: %s
  namespace: argocd
spec:
  project: default
  source:
    repoURL: %s/%s
    targetRevision: %s
    path: .
  destination:
    server: https://kubernetes.default.svc
    namespace: %s
  syncPolicy:
    automated:
      prune: true
      selfHeal: true
    syncOptions:
    - CreateNamespace=true
`, space, t.HandbackSource, space, h.Digest, namespace)
		if err = os.WriteFile(filepath.Join(dir, h.Application), []byte(app), 0644); err != nil {
			return out, err
		}
		out = append(out, h)
	}
	note := "# Handed back\n\nThese files and the artifacts they name are everything needed to run and change this app without the hub.\n\n" +
		"- `apps/` holds one Argo CD Application per environment. Each pulls its configuration by digest from your registry.\n" +
		"- `config/` holds the same configuration as readable files. The `confighub.com/origin` annotation names the hub revision each came from.\n\n" +
		"To change an environment: edit its configuration, push it to your registry as a new artifact, and put the new digest in its Application.\n" +
		"After this point the hub no longer protects your choices; the next provider version is yours to merge.\n\n"
	for _, h := range out {
		note += fmt.Sprintf("- %s: release %d, `%s`\n", h.Space, h.ReleaseNum, h.Artifact)
	}
	return out, os.WriteFile(filepath.Join(dir, "HANDBACK.md"), []byte(note), 0644)
}
