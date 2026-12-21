package promote

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
)

func TestPodTemplateComparesResourceQuantitiesAsKubernetesDoes(t *testing.T) {
	template := func(cpu any, label string) map[string]any {
		return map[string]any{
			"metadata": map[string]any{"labels": map[string]any{"example": label}},
			"spec": map[string]any{"containers": []any{
				map[string]any{"name": "api", "resources": map[string]any{
					"limits": map[string]any{"cpu": cpu},
				}},
			}},
		}
	}
	var diffs []string
	templateDiffs(template(0.5, "500m"), template("500m", "500m"), "spec.template", &diffs)
	if len(diffs) != 0 {
		t.Fatalf("equivalent CPU limits would restart pods: %v", diffs)
	}
	templateDiffs(template(0.5, "0.5"), template("600m", "500m"), "spec.template", &diffs)
	if len(diffs) != 2 {
		t.Fatalf("a real CPU change and a label change must both be reported: %v", diffs)
	}
	text := strings.Join(diffs, "\n")
	for _, field := range []string{"resources.limits.cpu", "metadata.labels.example"} {
		if !strings.Contains(text, field) {
			t.Errorf("missing change to %s: %v", field, diffs)
		}
	}
}

// The quantities are read as the Kubernetes library reads them: each pair is
// the same value to one exactly when it is to the other.
func TestQuantitiesReadAsKubernetesReadsThem(t *testing.T) {
	quantities := []string{
		"0", "0.0", "+0", "-0", "-", "+", ".", "500m", "0.5", ".5", "5.", "1", "1.0", "1000m", "1k", "1e3", "1E3", "1e+3", "1000",
		"1Ki", "1024", "1.5Ki", "1536", "1Mi", "1024Ki", "1048576", "1Gi", "1073741824", "1G", "1e9", "1.5Gi", "1536Mi",
		"100m", "0.1", "1e-1", "1n", "0.000000001", "0.0000000001", "0.0000000011", "2n", "1u", "1000n", "0.001m", "1e-9", "1e-10",
		"-500m", "-0.5", "-1Ki", "-1024", "8Ei", "9223372036854775807", "9223372036854775808", "10Ei",
		"1P", "1e15", "1E", "1e18", "1Pi", "1Ti", "128974848", "129e6", "129M", "123Mi", "00.50", "0500m", "1.G", "Ki", "m",
		"", "1x", "1Kix", "1ke3", "e", "1e", "1ee3", "1 ", " 1", "1.2.3", "abc", "1i", "1K", "1KI", "1kb", "1e3.5", "--1",
	}
	for _, a := range quantities {
		qa, errA := resource.ParseQuantity(a)
		va, okA := quantityValue(a)
		if okA != (errA == nil) {
			t.Errorf("%q: read %v here, %v by Kubernetes", a, okA, errA)
			continue
		}
		for _, b := range quantities {
			qb, errB := resource.ParseQuantity(b)
			vb, okB := quantityValue(b)
			if !okA || !okB || errB != nil {
				continue
			}
			if same, want := va.Cmp(vb) == 0, qa.Cmp(qb) == 0; same != want {
				t.Errorf("%q and %q: the same %v here, %v by Kubernetes", a, b, same, want)
			}
		}
	}
}
