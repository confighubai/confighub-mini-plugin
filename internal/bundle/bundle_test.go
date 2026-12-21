package bundle

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestBundleBuildIsDeterministicAndInspectVerifiesBlobs(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "app.yaml"), []byte("service: checkout\nreplicas: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "nested", "flags.json"), []byte(`{"darkMode":true,"rateLimit":250}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Hidden files and .git must be ignored so they don't affect the bundle or fail validation.
	if err := os.MkdirAll(filepath.Join(src, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, ".DS_Store"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}

	out1 := filepath.Join(t.TempDir(), "oci-1")
	out2 := filepath.Join(t.TempDir(), "oci-2")

	var buf1 bytes.Buffer
	if err := RunTo([]string{"build", src, "--out", out1, "--app", "checkout", "--tag", "v1.0.0", "--ref", "ghcr.io/acme/checkout-config"}, &buf1); err != nil {
		t.Fatalf("first build failed: %v", err)
	}

	// Alter source file mtimes before the second build to prove determinism ignores timestamps.
	future := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(filepath.Join(src, "app.yaml"), future, future); err != nil {
		t.Fatal(err)
	}

	var buf2 bytes.Buffer
	if err := RunTo([]string{"build", src, "--out", out2, "--app", "checkout", "--tag", "v1.0.0", "--ref", "ghcr.io/acme/checkout-config"}, &buf2); err != nil {
		t.Fatalf("second build failed: %v", err)
	}

	readIndex := func(dir string) ociIndex {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, "index.json"))
		if err != nil {
			t.Fatalf("read index.json: %v", err)
		}
		var idx ociIndex
		if err := json.Unmarshal(b, &idx); err != nil {
			t.Fatalf("parse index.json: %v", err)
		}
		if len(idx.Manifests) != 1 {
			t.Fatalf("expected 1 manifest, got %d", len(idx.Manifests))
		}
		return idx
	}

	idx1 := readIndex(out1)
	idx2 := readIndex(out2)

	if idx1.Manifests[0].Digest != idx2.Manifests[0].Digest {
		t.Fatalf("manifest digests differ across identical builds: %s vs %s", idx1.Manifests[0].Digest, idx2.Manifests[0].Digest)
	}
	if idx1.Manifests[0].Annotations["org.opencontainers.image.ref.name"] != "v1.0.0" {
		t.Fatalf("expected tag annotation v1.0.0, got %+v", idx1.Manifests[0].Annotations)
	}
	if !strings.Contains(buf1.String(), "ghcr.io/acme/checkout-config@"+idx1.Manifests[0].Digest) {
		t.Fatalf("build output missing pinned @sha256 PodSpec snippet:\n%s", buf1.String())
	}

	// Verify inspect succeeds on untampered OCI layout.
	var inspectOut bytes.Buffer
	if err := RunTo([]string{"inspect", out1}, &inspectOut); err != nil {
		t.Fatalf("inspect failed on valid bundle: %v", err)
	}
	for _, want := range []string{
		"✓ verified immutable OCI config bundle",
		idx1.Manifests[0].Digest,
		"app.yaml",
		"nested/flags.json",
		"v1.0.0",
	} {
		if !strings.Contains(inspectOut.String(), want) {
			t.Errorf("inspect output missing %q:\n%s", want, inspectOut.String())
		}
	}

	// Mutate 1 byte of a blob and assert inspect fails closed!
	blobsDir := filepath.Join(out1, "blobs", "sha256")
	entries, err := os.ReadDir(blobsDir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("read blobs: err=%v count=%d", err, len(entries))
	}
	tampered := filepath.Join(blobsDir, entries[0].Name())
	orig, err := os.ReadFile(tampered)
	if err != nil {
		t.Fatal(err)
	}
	orig[0] ^= 0xff
	if err := os.WriteFile(tampered, orig, 0o644); err != nil {
		t.Fatal(err)
	}

	var tamperedOut bytes.Buffer
	err = RunTo([]string{"inspect", out1}, &tamperedOut)
	if err == nil {
		t.Fatalf("expected inspect to fail closed after 1-byte blob mutation, got nil (output: %s)", tamperedOut.String())
	}
	if !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("expected digest mismatch error, got: %v", err)
	}
}

func TestBundleValidateBlocksSecretsAndBadSyntax(t *testing.T) {
	secretCases := []struct {
		name   string
		secret string
	}{
		{"stripe_sk", "sk_" + "live_51RealSecretValueDoNotEcho9999"},
		{"stripe_rk", "rk_" + "live_51RestrictedSecretValue8888"},
		{"stripe_pk", "pk_" + "live_51PublishableLiveKey7777"},
		{"stripe_whsec", "whsec_live_WebhookSecretValue6666"},
		{"github_pat", "ghp_AbCdEfGhIjKlMnOpQrStUvWxYz123456"},
		{"aws_akia", "AKIAIOSFODNN7EXAMPLE"},
		{"pem_key", "-----BEGIN RSA PRIVATE KEY-----"},
	}

	for _, tc := range secretCases {
		t.Run("secret_"+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			content := fmt.Sprintf("app: demo\n# line 2\ntoken: %s\n", tc.secret)
			if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err := RunTo([]string{"validate", dir}, &out)
			if err == nil {
				t.Fatalf("expected validate to refuse %s, got nil", tc.name)
			}
			msg := err.Error()
			if !strings.Contains(msg, "config.yaml:3:") {
				t.Errorf("error should name offending file and line 3, got: %s", msg)
			}
			if strings.Contains(msg, tc.secret) || strings.Contains(out.String(), tc.secret) {
				t.Errorf("secret value MUST NOT be echoed in error or output! err=%q out=%q", msg, out.String())
			}

			// Also verify build fails closed on secrets and writes nothing to --out.
			ociOut := filepath.Join(t.TempDir(), "should-not-exist")
			if buildErr := RunTo([]string{"build", dir, "--out", ociOut}, &out); buildErr == nil {
				t.Fatalf("expected build to fail closed on secret %s", tc.name)
			}
			if _, statErr := os.Stat(ociOut); !os.IsNotExist(statErr) {
				t.Errorf("build should not create output dir %s when validation fails", ociOut)
			}
		})
	}

	t.Run("malformed_json", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "broken.json"), []byte(`{"key": [1, 2,}`), 0o644); err != nil {
			t.Fatal(err)
		}
		err := RunTo([]string{"validate", dir}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "broken.json") || !strings.Contains(err.Error(), "invalid JSON") {
			t.Fatalf("expected invalid JSON error naming broken.json, got: %v", err)
		}
	})

	t.Run("malformed_yaml", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "broken.yaml"), []byte("app:\n  ports: [8080, 9090\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		err := RunTo([]string{"validate", dir}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "broken.yaml") || !strings.Contains(err.Error(), "invalid YAML") {
			t.Fatalf("expected invalid YAML error naming broken.yaml, got: %v", err)
		}
	})

	t.Run("failing_validate_cmd_flag", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "ok.yaml"), []byte("port: 8080\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		err := RunTo([]string{"validate", dir, "--validate-cmd", `echo "policy violated: port must be 443" >&2; exit 2`}, &bytes.Buffer{})
		if err == nil {
			t.Fatal("expected validate to fail closed on non-zero validate-cmd")
		}
		if !strings.Contains(err.Error(), "policy violated: port must be 443") {
			t.Fatalf("expected stderr to be included in error, got: %v", err)
		}
	})

	t.Run("validate_cmd_from_bundle_config", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "ok.yaml"), []byte("replicas: 2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		meta := "app: demo\nmount_path: /etc/demo\nvalidate_cmd: 'test -d \"$CONFIG_DIR\" && test -f \"$CONFIG_FILE\" && echo \"schema check failed\" >&2 && exit 1'\n"
		if err := os.WriteFile(filepath.Join(dir, bundleConfigFile), []byte(meta), 0o644); err != nil {
			t.Fatal(err)
		}
		err := RunTo([]string{"validate", dir}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "schema check failed") {
			t.Fatalf("expected .confighub-bundle.yaml validate_cmd failure with stderr, got: %v", err)
		}
	})
}

func TestBundleHandlesMultiFileOver1MiB(t *testing.T) {
	src := t.TempDir()
	dashDir := filepath.Join(src, "dashboards")
	if err := os.MkdirAll(dashDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Generate 20 Grafana-style JSON dashboards totaling > 1.2 MiB (beating etcd's 1 MiB ConfigMap limit).
	const (
		numDashboards = 20
		panelsPerDash = 45
	)
	var totalBytes int64
	for i := 0; i < numDashboards; i++ {
		panels := make([]map[string]any, 0, panelsPerDash)
		for p := 0; p < panelsPerDash; p++ {
			panels = append(panels, map[string]any{
				"id":          p + 1,
				"title":       fmt.Sprintf("Service %02d Latency Panel %02d (p50/p95/p99)", i, p),
				"type":        "timeseries",
				"description": strings.Repeat(fmt.Sprintf("observability-metric-series-%02d-%02d ", i, p), 35),
				"targets": []map[string]any{
					{
						"expr":         fmt.Sprintf(`histogram_quantile(0.99, sum(rate(http_request_duration_seconds_bucket{service="svc-%02d",panel="%02d"}[5m])) by (le))`, i, p),
						"legendFormat": "{{service}} p99",
					},
				},
			})
		}
		dashboard := map[string]any{
			"uid":           fmt.Sprintf("grafana-dash-%02d", i),
			"title":         fmt.Sprintf("Production Dashboard %02d", i),
			"schemaVersion": 39,
			"tags":          []string{"production", "immutable-oci-bundle"},
			"panels":        panels,
		}
		raw, err := json.Marshal(dashboard)
		if err != nil {
			t.Fatal(err)
		}
		totalBytes += int64(len(raw))
		name := filepath.Join(dashDir, fmt.Sprintf("dashboard-%02d.json", i))
		if err := os.WriteFile(name, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if totalBytes <= 1258291 { // 1.2 MiB
		t.Fatalf("test setup error: total dashboard bytes = %d, want > 1.2 MiB (1258291)", totalBytes)
	}

	ociOut := filepath.Join(t.TempDir(), "grafana-oci")
	var buildOut bytes.Buffer
	if err := RunTo([]string{"build", src, "--out", ociOut, "--app", "grafana-dashboards", "--tag", "v2026"}, &buildOut); err != nil {
		t.Fatalf("build >1.2 MiB bundle failed: %v", err)
	}
	if !strings.Contains(buildOut.String(), fmt.Sprintf("%d (%d bytes raw", numDashboards, totalBytes)) {
		t.Errorf("build summary missing expected file count/size:\n%s", buildOut.String())
	}

	var inspectOut bytes.Buffer
	if err := RunTo([]string{"inspect", ociOut}, &inspectOut); err != nil {
		t.Fatalf("inspect >1.2 MiB bundle failed: %v", err)
	}
	outStr := inspectOut.String()
	if !strings.Contains(outStr, "✓ verified immutable OCI config bundle") {
		t.Fatalf("inspect output missing verification checkmark:\n%s", outStr)
	}
	for i := 0; i < numDashboards; i++ {
		want := fmt.Sprintf("dashboards/dashboard-%02d.json", i)
		if !strings.Contains(outStr, want) {
			t.Errorf("inspect output missing %s", want)
		}
	}
}

func TestBundlePodspecHasPSSAndImageVolume(t *testing.T) {
	ref := "ghcr.io/acme/payments-config@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	var out bytes.Buffer
	if err := RunTo([]string{"podspec", "--ref", ref, "--app", "payments", "--mount", "/etc/payments"}, &out); err != nil {
		t.Fatalf("podspec failed: %v", err)
	}
	yamlText := out.String()

	// Ensure emitted YAML is structurally valid.
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(yamlText), &doc); err != nil {
		t.Fatalf("emitted podspec is not valid YAML: %v\n%s", err, yamlText)
	}
	if doc["kind"] != "Deployment" {
		t.Errorf("expected kind Deployment, got %v", doc["kind"])
	}

	for _, want := range []string{
		"reference: " + ref,
		"pullPolicy: IfNotPresent",
		"mountPath: /etc/payments",
		"readOnly: true",
		"runAsNonRoot: true",
		"readOnlyRootFilesystem: true",
		"allowPrivilegeEscalation: false",
		"capabilities:",
		"drop:",
		"- ALL",
	} {
		if !strings.Contains(yamlText, want) {
			t.Errorf("podspec missing required field %q:\n%s", want, yamlText)
		}
	}

	// Verify --ref is required (fail closed).
	if err := RunTo([]string{"podspec"}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected podspec without --ref to fail closed")
	}
}

func TestBundleInitAndForce(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "billing-cfg")
	var out bytes.Buffer
	if err := RunTo([]string{"init", "--dir", dir, "--app", "billing"}, &out); err != nil {
		t.Fatalf("bundle init failed: %v", err)
	}

	appBytes, err := os.ReadFile(filepath.Join(dir, "billing.yaml"))
	if err != nil {
		t.Fatalf("expected billing.yaml: %v", err)
	}
	metaBytes, err := os.ReadFile(filepath.Join(dir, bundleConfigFile))
	if err != nil {
		t.Fatalf("expected .confighub-bundle.yaml: %v", err)
	}
	for _, want := range []string{"app: billing", "mount_path: /etc/billing", "- billing.yaml", "validate_cmd:"} {
		if !strings.Contains(string(metaBytes), want) {
			t.Errorf(".confighub-bundle.yaml missing %q:\n%s", want, string(metaBytes))
		}
	}
	if !strings.Contains(string(appBytes), "name: billing") {
		t.Errorf("billing.yaml unexpected content:\n%s", string(appBytes))
	}

	// Refuses to overwrite without --force.
	if err := RunTo([]string{"init", "--dir", dir, "--app", "billing"}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected bundle init without --force to refuse overwriting existing files")
	}
	// Overwrites cleanly with --force.
	if err := RunTo([]string{"init", "--dir", dir, "--app", "billing", "--force"}, &bytes.Buffer{}); err != nil {
		t.Fatalf("bundle init --force failed: %v", err)
	}
	// Starter bundle passes validate cleanly.
	if err := RunTo([]string{"validate", dir}, &bytes.Buffer{}); err != nil {
		t.Fatalf("validate on initialized bundle failed: %v", err)
	}
}
