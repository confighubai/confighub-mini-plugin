package journal

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestSanitizeK8sAnnotationKey(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"CACHE", "confighub.com/reason-cache"},
		{"Deployment/api/spec.replicas", "confighub.com/reason-deployment-api-spec.replicas"},
		{"  DB_POOL_MAX  ", "confighub.com/reason-db_pool_max"},
		{"///", "confighub.com/reason-setting"},
	}
	for _, tc := range cases {
		if got := sanitizeK8sAnnotationKey(tc.in); got != tc.want {
			t.Errorf("sanitizeK8sAnnotationKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	longKey := sanitizeK8sAnnotationKey(strings.Repeat("a", 100))
	_, name, _ := strings.Cut(longKey, "/")
	if len(name) > 63 {
		t.Fatalf("annotation name exceeds 63 chars: len=%d (%q)", len(name), name)
	}
}

func TestWriteK8sAnnotationsCarriesReasonsAndRedactsSecrets(t *testing.T) {
	base := time.Date(2026, 11, 22, 15, 0, 0, 0, time.UTC)
	entries := []Entry{
		{
			At:   base,
			What: "prompt",
			Text: "Set CACHE=on for Saturday's sale and rotate API_SECRET",
		},
		{
			At:   base.Add(time.Second),
			What: "change",
			File: ".env",
			Values: []Value{
				{Path: "CACHE", Old: "off", New: "on"},
				{Path: "API_SECRET", Old: "old-secret-123", New: "new-secret-456", Hidden: true},
			},
		},
	}

	var buf bytes.Buffer
	if err := writeK8sAnnotations(&buf, "", []string{"sess-1"}, [][]Entry{entries}); err != nil {
		t.Fatalf("writeK8sAnnotations: %v", err)
	}
	got := buf.String()
	if !strings.Contains(got, "metadata:\n  annotations:\n") {
		t.Fatalf("missing metadata.annotations header:\n%s", got)
	}
	if !strings.Contains(got, `confighub.com/reason-cache: "Set CACHE=on for Saturday's sale and rotate API_SECRET (off -> on)"`) {
		t.Fatalf("expected CACHE reason with transition, got:\n%s", got)
	}
	if !strings.Contains(got, `confighub.com/reason-api_secret: "Set CACHE=on for Saturday's sale and rotate API_SECRET"`) {
		t.Fatalf("expected API_SECRET reason without secret values, got:\n%s", got)
	}
	if strings.Contains(got, "old-secret-123") || strings.Contains(got, "new-secret-456") {
		t.Fatalf("secret value leaked into Kubernetes annotations:\n%s", got)
	}
}
