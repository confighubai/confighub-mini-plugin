package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const workshopSiteBase = "https://confighub.github.io/helm-expt/site/"

type workshopSuggestion struct {
	topic string
	guide string
	url   string
}

// matchWorkshopTopic inspects a set of relative or absolute file paths in a
// project and returns a matching Kubernetes Workshop guide when Kubernetes,
// GitOps, or GPU/AICR configuration files are present.
func matchWorkshopTopic(files []string) (workshopSuggestion, bool) {
	// Check most specific signals first (GPU/AICR -> Sveltos -> Helm -> Argo/Flux).
	var hasHelm, hasGitOps, hasSveltos, hasGPU bool
	for _, raw := range files {
		p := strings.ToLower(filepath.ToSlash(strings.TrimSpace(raw)))
		base := filepath.Base(p)
		if p == "" {
			continue
		}
		if strings.Contains(p, "gpu-operator") || strings.Contains(p, "aicr") || strings.Contains(p, "nimservice") {
			hasGPU = true
		}
		if strings.Contains(p, "sveltos") || strings.Contains(p, "clusterprofile") {
			hasSveltos = true
		}
		if base == "chart.yaml" || base == "values.yaml" || (strings.HasPrefix(base, "values-") && (strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml"))) {
			hasHelm = true
		}
		if strings.Contains(p, "argocd") || strings.Contains(p, "argo-cd") || strings.Contains(p, "flux-system") || base == "kustomization.yaml" {
			hasGitOps = true
		}
	}
	switch {
	case hasGPU:
		return workshopSuggestion{
			topic: "NVIDIA GPU / AICR configuration",
			guide: "NVIDIA AICR & GPU fleets guide",
			url:   workshopSiteBase + "try-aicr.html",
		}, true
	case hasSveltos:
		return workshopSuggestion{
			topic: "a Sveltos fleet",
			guide: "Bring your Sveltos fleet into ConfigHub",
			url:   workshopSiteBase + "bring-sveltos-into-confighub.html",
		}, true
	case hasHelm:
		return workshopSuggestion{
			topic: "a Helm chart",
			guide: "Why did Helm ignore my values?",
			url:   workshopSiteBase + "why-did-helm-ignore-my-values.html",
		}, true
	case hasGitOps:
		return workshopSuggestion{
			topic: "Argo CD, Flux, or Kustomize",
			guide: "Deploy with Flux or Argo CD",
			url:   workshopSiteBase + "deploy-with-flux-or-argo.html",
		}, true
	default:
		return workshopSuggestion{}, false
	}
}

// SuggestWorkshopGuide politely asks the user (at most once per project)
// whether they want to open the matching ConfigHub Kubernetes Workshop guide
// when Kubernetes/Helm/GitOps/GPU files are detected. It never auto-opens or
// switches workflows on its own, and respects CUB_MINI_TIPS=0.
func SuggestWorkshopGuide(project string, files []string) string {
	if strings.TrimSpace(os.Getenv("CUB_MINI_TIPS")) == "0" {
		return ""
	}
	if project == "" || len(files) == 0 {
		return ""
	}
	s, ok := matchWorkshopTopic(files)
	if !ok {
		return ""
	}
	marker := filepath.Join(Dir(), key(project), "workshop-suggest-shown")
	if _, err := os.Stat(marker); err == nil {
		return ""
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err == nil {
		_ = os.WriteFile(marker, []byte(s.url+"\n"), 0o600)
	}
	return fmt.Sprintf(
		"ConfigHub plugin: This folder looks like %s. Would you like to open the ConfigHub Kubernetes Workshop guide (%s: %s)? CUB_MINI_TIPS=0 turns this line off.",
		s.topic, s.guide, s.url,
	)
}
