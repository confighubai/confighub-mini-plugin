package journal

import (
	"strings"
	"testing"
)

func TestMatchWorkshopTopic(t *testing.T) {
	cases := []struct {
		name    string
		files   []string
		wantOK  bool
		wantURL string
	}{
		{"plain env app", []string{".env", "package.json", "server.js"}, false, ""},
		{"helm chart", []string{"charts/api/Chart.yaml", "charts/api/values.yaml"}, true, "why-did-helm-ignore-my-values.html"},
		{"gitops kustomize", []string{"deploy/overlays/prod/kustomization.yaml"}, true, "deploy-with-flux-or-argo.html"},
		{"sveltos fleet", []string{"fleet/clusterprofile-prod.yaml"}, true, "bring-sveltos-into-confighub.html"},
		{"gpu aicr takes precedence over helm", []string{"gpu-operator/Chart.yaml", "gpu-operator/values.yaml"}, true, "try-aicr.html"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, ok := matchWorkshopTopic(tc.files)
			if ok != tc.wantOK {
				t.Fatalf("ok=%v, want %v", ok, tc.wantOK)
			}
			if ok && !strings.HasSuffix(s.url, tc.wantURL) {
				t.Fatalf("url=%q, want suffix %q", s.url, tc.wantURL)
			}
		})
	}
}

func TestSuggestWorkshopGuideOnceAndOptOut(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("CUB_CONFIG", tmp)
	t.Setenv("CUB_MINI_TIPS", "")

	files := []string{"Chart.yaml", "values.yaml"}
	first := SuggestWorkshopGuide("/tmp/my-helm-app", files)
	if !strings.Contains(first, "Would you like to open the ConfigHub Kubernetes Workshop guide") {
		t.Fatalf("expected polite opt-in question, got %q", first)
	}
	if !strings.Contains(first, "why-did-helm-ignore-my-values.html") {
		t.Fatalf("expected Helm guide URL, got %q", first)
	}

	// Second call for the same project must return "" (once per project).
	if second := SuggestWorkshopGuide("/tmp/my-helm-app", files); second != "" {
		t.Fatalf("expected second suggestion to be suppressed, got %q", second)
	}

	// CUB_MINI_TIPS=0 suppresses even on a brand-new project.
	t.Setenv("CUB_MINI_TIPS", "0")
	if off := SuggestWorkshopGuide("/tmp/other-helm-app", files); off != "" {
		t.Fatalf("expected empty string with CUB_MINI_TIPS=0, got %q", off)
	}
}
