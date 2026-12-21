package journal

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The record is sent to a collector as OTLP log events, once each, with the
// session's ID; the request only when prompts may be sent; a credential's
// values never.
func TestSendOtel(t *testing.T) {
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/logs" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Authorization") != "Bearer t" {
			t.Errorf("request: %s %s %v", r.Method, r.URL.Path, r.Header)
		}
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(b, &body); err != nil {
			t.Fatal(err)
		}
		rl := body["resourceLogs"].([]any)[0].(map[string]any)
		for _, r := range rl["scopeLogs"].([]any)[0].(map[string]any)["logRecords"].([]any) {
			got = append(got, r.(map[string]any))
		}
	}))
	defer srv.Close()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv(OtelEnv, "1")
	t.Setenv(OtelEndpointEnv, srv.URL)
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer t")
	t.Setenv("OTEL_LOG_USER_PROMPTS", "")
	s := session{dir: filepath.Join(Dir(), "p", "0cf7d7e0-1111"), project: "/work/shop"}
	now := time.Date(2026, 10, 26, 17, 33, 0, 0, time.UTC)
	for _, e := range []Entry{
		{At: now, What: "prompt", Text: "Friday's flash sale: give the api 4 replicas"},
		{At: now, What: "change", File: "k8s/api.yaml", Kind: "Kubernetes", Values: []Value{{Path: "Deployment/api/spec.replicas", Old: "2", New: "4"}}},
		{At: now, What: "change", File: ".env", Kind: "Settings file", Values: []Value{{Path: "API_KEY", Hidden: true}}},
		{At: now, What: "command", Command: &Command{Tool: "kubectl", Command: "kubectl scale deployment api --replicas=4", Target: "kind-shop", Changes: true,
			Values: []Value{{Path: "Deployment/api/spec.replicas", New: "4"}}}},
		{At: now, What: "reason", File: "k8s/api.yaml", Values: []Value{{Path: "Deployment/api/spec.replicas", Reason: "Friday's flash sale"}}},
	} {
		if err := s.add(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.sendOtel(); err != nil {
		t.Fatal(err)
	}
	attr := func(r map[string]any, k string) string {
		for _, a := range r["attributes"].([]any) {
			if a.(map[string]any)["key"] == k {
				return a.(map[string]any)["value"].(map[string]any)["stringValue"].(string)
			}
		}
		return ""
	}
	var names []string
	for _, r := range got {
		names = append(names, attr(r, "event.name"))
		if attr(r, "session.id") != "0cf7d7e0-1111" {
			t.Errorf("session.id: %q", attr(r, "session.id"))
		}
		if attr(r, "request") != "" {
			t.Errorf("the request was sent without OTEL_LOG_USER_PROMPTS")
		}
	}
	if want := "confighub.value_changed confighub.value_changed confighub.command confighub.value_changed confighub.reason"; strings.Join(names, " ") != want {
		t.Fatalf("events:\n got %s\nwant %s", strings.Join(names, " "), want)
	}
	if attr(got[0], "value.old") != "2" || attr(got[0], "value.new") != "4" || attr(got[0], "file.path") != "k8s/api.yaml" {
		t.Errorf("the change: %v", got[0])
	}
	if attr(got[1], "value.new") != "" || attr(got[1], "value.old") != "" {
		t.Errorf("a credential's value was sent: %v", got[1])
	}
	if attr(got[4], "reason") != "Friday's flash sale" {
		t.Errorf("the reason: %v", got[4])
	}
	// Sent once: the next turn sends only what is new.
	got = nil
	if err := s.sendOtel(); err != nil || len(got) != 0 {
		t.Fatalf("sent again: %v, %d events", err, len(got))
	}
	t.Setenv("OTEL_LOG_USER_PROMPTS", "1")
	if err := s.add(Entry{At: now, What: "change", File: "k8s/api.yaml", Values: []Value{{Path: "Deployment/api/spec.replicas", Old: "4", New: "1"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.sendOtel(); err != nil || len(got) != 1 || attr(got[0], "request") != "Friday's flash sale: give the api 4 replicas" {
		t.Fatalf("the next turn: %v, %v", err, got)
	}
}

// A collector that cannot be reached is sent the same events next time.
func TestSendOtelRetries(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv(OtelEnv, "1")
	t.Setenv(OtelEndpointEnv, "http://127.0.0.1:1")
	s := session{dir: filepath.Join(Dir(), "p", "s"), project: "/work"}
	if err := s.add(Entry{At: time.Now(), What: "change", File: "a.yaml", Values: []Value{{Path: "x", Old: "1", New: "2"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.sendOtel(); err == nil {
		t.Fatal("no error from a collector that is not there")
	}
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n++ }))
	defer srv.Close()
	t.Setenv(OtelEndpointEnv, srv.URL)
	if err := s.sendOtel(); err != nil || n != 1 {
		t.Fatalf("not sent once the collector is there: %v, %d", err, n)
	}
}

func TestOtelLogsURL(t *testing.T) {
	t.Setenv(OtelEndpointEnv, "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://collector:4317")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "grpc")
	if _, err := otelLogsURL(); err == nil || !strings.Contains(err.Error(), OtelEndpointEnv) {
		t.Errorf("grpc: %v", err)
	}
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/protobuf")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://collector:4318/")
	if u, _ := otelLogsURL(); u != "http://collector:4318/v1/logs" {
		t.Errorf("http: %s", u)
	}
}
