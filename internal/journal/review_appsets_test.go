package journal

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// appSetRepo is a platform team's repository: a chart, and an ApplicationSet
// that deploys it to each cluster labeled ingress=enabled, with each
// cluster's own values from clusters/CLUSTER/ingress/values.yaml.
type appSetRepo struct {
	t    *testing.T
	root string
}

func newAppSetRepo(t *testing.T) *appSetRepo {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	r := &appSetRepo{t: t, root: t.TempDir()}
	t.Setenv("CUB_CONFIG", t.TempDir())
	r.git("init", "-q")
	r.git("remote", "add", "origin", "git@github.com:example/platform-gitops.git")
	r.write("catalog/ingress/Chart.yaml", "apiVersion: v2\nname: ingress\nversion: 1.4.0\n")
	r.write("catalog/ingress/values.yaml", "replicas: 1\nlogLevel: info\n")
	r.write("catalog/ingress/templates/deploy.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: ingress}\nspec:\n"+
		"  replicas: {{ .Values.replicas }}\n  template:\n    spec:\n      containers:\n      - name: ingress\n        image: nginx\n"+
		"        args: [\"--log-level={{ .Values.logLevel }}\"]\n")
	r.write("clusters/eu-west/ingress/values.yaml", "replicas: 2\n")
	r.write("clusters/us-east/ingress/values.yaml", "replicas: 4\n")
	r.write("appsets/ingress.yaml", `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata: {name: ingress, namespace: argocd}
spec:
  generators:
  - clusters: {selector: {matchLabels: {ingress: enabled}}}
  template:
    metadata: {name: '{{name}}-ingress'}
    spec:
      project: default
      sources:
      - {ref: values, repoURL: 'https://github.com/example/platform-gitops.git', targetRevision: main}
      - repoURL: https://github.com/example/platform-gitops.git
        path: catalog/ingress
        targetRevision: main
        helm: {valueFiles: [values.yaml, '$values/clusters/{{name}}/ingress/values.yaml']}
      destination: {name: '{{name}}', namespace: ingress}
`)
	r.git("add", "-A")
	r.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "start")
	return r
}

func (r *appSetRepo) write(name, text string) {
	p := filepath.Join(r.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *appSetRepo) git(args ...string) string {
	out, err := exec.Command("git", append([]string{"-C", r.root}, args...)...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *appSetRepo) review(base string) string {
	var out bytes.Buffer
	if err := Review([]string{"--dir", r.root, "--base", base, "--markdown"}, &out); err != nil {
		r.t.Fatal(err)
	}
	return out.String()
}

// section is the part of a review about one rendered release.
func section(text, title string) string {
	i := strings.Index(text, "\n`"+title+"`\n")
	if i < 0 {
		return ""
	}
	s := text[i+1:]
	if j := strings.Index(s[1:], "\n`"); j > 0 {
		s = s[:j+1]
	}
	return s
}

func TestReviewRendersEachClusterAnApplicationSetKeepsValuesFor(t *testing.T) {
	for _, fault := range []string{"", "review-no-appsets", "review-value-file-not-owned"} {
		t.Run("planted="+fault, func(t *testing.T) {
			planted = fault
			defer func() { planted = "" }()
			r := newAppSetRepo(t)
			base := r.git("rev-parse", "HEAD")
			// The chart's default reaches every cluster; us-east's own file, only us-east.
			r.write("catalog/ingress/values.yaml", "replicas: 1\nlogLevel: debug\n")
			r.write("clusters/us-east/ingress/values.yaml", "replicas: 6\n")
			text := r.review(base)

			eu := section(text, "ApplicationSet argocd/ingress: Application eu-west-ingress")
			us := section(text, "ApplicationSet argocd/ingress: Application us-east-ingress")
			ok := strings.Contains(eu, "--log-level=info → --log-level=debug") && !strings.Contains(eu, "spec.replicas") &&
				strings.Contains(us, "--log-level=info → --log-level=debug") && strings.Contains(us, "| `Deployment/ingress/spec.replicas` | 4 → 6 |") &&
				strings.Contains(us, "for us-east, whose values this repository keeps") && strings.Contains(us, "for each cluster labeled ingress=enabled")
			if fault == "" && !ok {
				t.Errorf("each cluster should render with its own values:\n%s", text)
			}
			if fault == "review-no-appsets" && ok {
				t.Errorf("with the ApplicationSets not read, the clusters should not render:\n%s", text)
			}

			// A change to one cluster's file reaches that cluster alone.
			r.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qam", "launch")
			base = r.git("rev-parse", "HEAD")
			r.write("clusters/eu-west/ingress/values.yaml", "replicas: 3\n")
			text = r.review(base)
			eu = section(text, "ApplicationSet argocd/ingress: Application eu-west-ingress")
			ok = strings.Contains(eu, "| `Deployment/ingress/spec.replicas` | 2 → 3 |") && !strings.Contains(text, "us-east-ingress")
			if fault == "" && !ok {
				t.Errorf("a cluster's own file should render that cluster alone:\n%s", text)
			}
			if fault == "review-value-file-not-owned" && ok {
				t.Errorf("with value files not taken as the Application's own, eu-west should not render:\n%s", text)
			}
		})
	}
}

func TestReviewRendersEachEntryOfAnApplicationSetList(t *testing.T) {
	r := newAppSetRepo(t)
	r.write("catalog/ingress/values-staging.yaml", "replicas: 1\n")
	r.write("catalog/ingress/values-prod.yaml", "replicas: 3\n")
	r.write("appsets/envs.yaml", `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata: {name: envs, namespace: argocd}
spec:
  goTemplate: true
  generators:
  - list:
      elements:
      - {env: staging}
      - {env: prod}
  template:
    metadata: {name: 'ingress-{{ .env }}'}
    spec:
      source:
        repoURL: https://github.com/example/platform-gitops.git
        path: catalog/ingress
        helm: {valueFiles: ['values-{{ .env }}.yaml']}
      destination: {namespace: 'ingress-{{ .env }}'}
`)
	r.git("add", "-A")
	r.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "envs")
	base := r.git("rev-parse", "HEAD")
	r.write("catalog/ingress/values-prod.yaml", "replicas: 5\n")
	text := r.review(base)
	if !strings.Contains(section(text, "ApplicationSet argocd/envs: Application ingress-prod"), "| `Deployment/ingress/spec.replicas` | 3 → 5 |") {
		t.Errorf("prod should render 5 replicas:\n%s", text)
	}
	if s := section(text, "ApplicationSet argocd/envs: Application ingress-staging"); s != "" && strings.Contains(s, "spec.replicas") {
		t.Errorf("staging's replicas did not change:\n%s", text)
	}
	if strings.Contains(text, "whose values this repository keeps") {
		t.Errorf("a list says its entries itself:\n%s", text)
	}
}

func TestReviewRendersAnApplicationWithValuesFromItsOtherSource(t *testing.T) {
	for _, fault := range []string{"", "review-no-ref"} {
		t.Run("planted="+fault, func(t *testing.T) {
			planted = fault
			defer func() { planted = "" }()
			r := newAppSetRepo(t)
			r.write("argocd/us-east-ingress.yaml", `apiVersion: argoproj.io/v1alpha1
kind: Application
metadata: {name: us-east-ingress, namespace: argocd}
spec:
  sources:
  - {ref: values, repoURL: 'https://github.com/example/platform-gitops', targetRevision: main}
  - repoURL: https://github.com/example/platform-gitops.git
    path: catalog/ingress
    helm: {valueFiles: ['$values/clusters/us-east/ingress/values.yaml']}
  destination: {namespace: ingress}
`)
			r.git("add", "-A")
			r.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "app")
			base := r.git("rev-parse", "HEAD")
			r.write("clusters/us-east/ingress/values.yaml", "replicas: 7\n")
			text := r.review(base)
			ok := strings.Contains(section(text, "Application argocd/us-east-ingress"), "| `Deployment/ingress/spec.replicas` | 4 → 7 |")
			if fault == "" && !ok {
				t.Errorf("the Application should render with its other source's value file:\n%s", text)
			}
			if fault != "" && ok {
				t.Errorf("with the ref not followed, the Application should not render:\n%s", text)
			}
		})
	}
}

func TestReviewTakesTheReasonFromThePullRequestsCommit(t *testing.T) {
	for _, fault := range []string{"", "review-no-commit-reason", "review-no-shared-reason"} {
		t.Run("planted="+fault, func(t *testing.T) {
			planted = fault
			defer func() { planted = "" }()
			r := newAppSetRepo(t)
			base := r.git("rev-parse", "HEAD")
			r.write("catalog/ingress/values.yaml", "replicas: 1\nlogLevel: debug\n")
			r.write("clusters/us-east/ingress/values.yaml", "replicas: 6\n")
			r.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qam", "us-east launch: 6 replicas, debug logs while we watch it")
			commit := r.git("rev-parse", "--short", "HEAD")
			var out bytes.Buffer
			if err := Review([]string{"--dir", r.root, "--base", base, "--head", "HEAD", "--markdown"}, &out); err != nil {
				t.Fatal(err)
			}
			text := out.String()
			why := "commit " + commit + ": us-east launch: 6 replicas, debug logs while we watch it"
			inFile := strings.Contains(text, "| `replicas` | 4 → 6 | "+why+" |") && strings.Contains(text, "from the message of the commit that changed it")
			us := section(text, "ApplicationSet argocd/ingress: Application us-east-ingress")
			inRender := strings.Contains(us, "--log-level=info → --log-level=debug | "+why+" |")
			switch fault {
			case "":
				if !inFile || !inRender {
					t.Errorf("each changed value should take the commit's reason:\n%s", text)
				}
			case "review-no-commit-reason":
				if inFile {
					t.Errorf("with commits not read, no reason should be given:\n%s", text)
				}
			case "review-no-shared-reason":
				if inRender {
					t.Errorf("with the shared reason not used, the chart's argument has none:\n%s", text)
				}
			}
		})
	}
}

func TestReviewBuildsAChartsLibraryDependency(t *testing.T) {
	for _, fault := range []string{"", "review-no-dependency-build"} {
		t.Run("planted="+fault, func(t *testing.T) {
			planted = fault
			defer func() { planted = "" }()
			r := newAppSetRepo(t)
			r.write("catalog/lib/Chart.yaml", "apiVersion: v2\nname: lib\ntype: library\nversion: 0.1.0\n")
			r.write("catalog/ingress/Chart.yaml", "apiVersion: v2\nname: ingress\nversion: 1.4.0\ndependencies:\n- {name: lib, repository: \"file://../lib\", version: 0.1.0}\n")
			r.git("add", "-A")
			r.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "lib")
			base := r.git("rev-parse", "HEAD")
			r.write("clusters/us-east/ingress/values.yaml", "replicas: 6\n")
			r.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qam", "launch")
			var out bytes.Buffer
			if err := Review([]string{"--dir", r.root, "--base", base, "--head", "HEAD", "--markdown"}, &out); err != nil {
				t.Fatal(err)
			}
			text := out.String()
			ok := strings.Contains(section(text, "ApplicationSet argocd/ingress: Application us-east-ingress"), "| `Deployment/ingress/spec.replicas` | 4 → 6 |")
			if fault == "" && !ok {
				t.Errorf("the chart should render with its library built:\n%s", text)
			}
			if fault != "" && ok {
				t.Errorf("with dependencies not built, the chart should not render:\n%s", text)
			}
			if s := r.git("status", "--short"); s != "" {
				t.Errorf("the review changed the repository: %s", s)
			}
		})
	}
}
