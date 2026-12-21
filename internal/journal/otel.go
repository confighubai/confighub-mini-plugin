package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// OtelEnv turns on sending what the record keeps to an OpenTelemetry
// collector, as log events, at the end of each turn. It is off unless set, as
// the other levels are.
const OtelEnv = "CUB_MINI_OTEL"

// OtelEndpointEnv is the collector's OTLP/HTTP address, such as
// http://localhost:4318. Without it, the standard OTEL_EXPORTER_OTLP_* settings
// Claude Code's own telemetry uses are read, when they name HTTP.
const OtelEndpointEnv = "CUB_MINI_OTEL_ENDPOINT"

func sendingOtel() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(OtelEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// otelLogsURL is where the logs go: the plugin's own setting, then the
// standard ones. OTLP over gRPC is not spoken; a collector's HTTP receiver,
// usually on port 4318, takes the same events.
func otelLogsURL() (string, error) {
	if u := strings.TrimSpace(os.Getenv(OtelEndpointEnv)); u != "" {
		return strings.TrimRight(u, "/") + "/v1/logs", nil
	}
	if u := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT")); u != "" {
		return u, nil
	}
	protocol := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_LOGS_PROTOCOL"))
	if protocol == "" {
		protocol = strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL"))
	}
	if u := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")); u != "" {
		if protocol == "grpc" {
			return "", fmt.Errorf("OTEL_EXPORTER_OTLP_PROTOCOL is grpc, and the record is sent over OTLP/HTTP: set %s to the collector's HTTP address, such as http://localhost:4318", OtelEndpointEnv)
		}
		return strings.TrimRight(u, "/") + "/v1/logs", nil
	}
	return "", fmt.Errorf("%s is on, but no collector is named: set %s, such as http://localhost:4318", OtelEnv, OtelEndpointEnv)
}

// otelHeaders reads OTEL_EXPORTER_OTLP_HEADERS (and its logs form), key=value
// pairs separated by commas, as a collector that needs a token is given one.
func otelHeaders() map[string]string {
	h := map[string]string{}
	for _, name := range []string{"OTEL_EXPORTER_OTLP_HEADERS", "OTEL_EXPORTER_OTLP_LOGS_HEADERS"} {
		for _, pair := range strings.Split(os.Getenv(name), ",") {
			k, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
			if ok && k != "" {
				h[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}
	return h
}

// sendOtel sends the entries the collector has not had yet: each value
// changed, each command that changed something, and each reason given. The
// count already sent is kept beside the record, so that a collector that
// cannot be reached is sent the same events at the next turn's end.
func (s session) sendOtel() error {
	if !sendingOtel() {
		return nil
	}
	url, err := otelLogsURL()
	if err != nil {
		return err
	}
	es := s.entries()
	mark := filepath.Join(s.dir, "otel-sent")
	sent := 0
	if b, err := os.ReadFile(mark); err == nil {
		sent, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if sent >= len(es) {
		return nil
	}
	records := otelRecords(filepath.Base(s.dir), s.project, es, sent)
	if len(records) > 0 {
		body, _ := json.Marshal(map[string]any{"resourceLogs": []any{map[string]any{
			"resource": map[string]any{"attributes": attrs(map[string]string{
				"service.name": "confighub-plugin", "session.id": filepath.Base(s.dir),
			})},
			"scopeLogs": []any{map[string]any{
				"scope":      map[string]any{"name": "confighub"},
				"logRecords": records,
			}},
		}}})
		req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range otelHeaders() {
			req.Header.Set(k, v)
		}
		resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
		if err != nil {
			return fmt.Errorf("sending the record to %s: %w", url, err)
		}
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("sending the record to %s: %s", url, resp.Status)
		}
	}
	return os.WriteFile(mark, []byte(strconv.Itoa(len(es))), 0o600)
}

// otelRecords turns entries from index from on into OTLP log records, with
// the session's ID as Claude Code's own events carry it, so that the two can be
// joined. The request is sent only when OTEL_LOG_USER_PROMPTS=1, as Claude Code
// sends prompts; a credential's values were never kept, so are never sent.
func otelRecords(sessionID, project string, es []Entry, from int) []any {
	withPrompts := os.Getenv("OTEL_LOG_USER_PROMPTS") == "1"
	request := ""
	var records []any
	for i, e := range es {
		if e.What == "prompt" {
			request = e.Text
		}
		if i < from {
			continue
		}
		base := map[string]string{"session.id": sessionID, "project": project}
		if e.Agent != "" {
			base["agent"] = e.Agent
		}
		if withPrompts && request != "" {
			base["request"] = request
		}
		emit := func(name, body string, extra map[string]string) {
			a := map[string]string{"event.name": name}
			for k, v := range base {
				a[k] = v
			}
			for k, v := range extra {
				if v != "" {
					a[k] = v
				}
			}
			records = append(records, map[string]any{
				"timeUnixNano": strconv.FormatInt(e.At.UnixNano(), 10),
				"severityText": "INFO", "severityNumber": 9,
				"body":       map[string]any{"stringValue": body},
				"attributes": attrs(a),
			})
		}
		switch e.What {
		case "change":
			for _, v := range e.Values {
				old, new := v.Old, v.New
				if v.Hidden {
					old, new = "", ""
				}
				emit("confighub.value_changed", fmt.Sprintf("%s %s → %s in %s", v.Path, show(old), show(new), e.File), map[string]string{
					"file.path": e.File, "config.kind": e.Kind, "config.path": v.Path,
					"value.old": old, "value.new": new, "reason": v.Reason, "changed_outside": e.Outside,
				})
			}
			if e.Whole && len(e.Values) == 0 {
				emit("confighub.file_changed", e.File+" changed", map[string]string{"file.path": e.File, "config.kind": e.Kind, "changed_outside": e.Outside})
			}
		case "command":
			if c := e.Command; c != nil && c.Changes {
				emit("confighub.command", c.Command, map[string]string{"tool": c.Tool, "target": c.Target, "via": c.Via, "failed": strconv.FormatBool(c.Failed)})
				for _, v := range c.Values {
					emit("confighub.value_changed", fmt.Sprintf("%s set to %s by %s", v.Path, show(v.New), c.Tool), map[string]string{
						"file.path": onTheCluster, "config.path": v.Path, "value.new": v.New, "target": c.Target,
					})
				}
			}
		case "usage":
			if u := e.Usage; u != nil {
				emit("confighub.model_use", usageLine(*u), map[string]string{
					"model": strings.Join(u.Models, ","), "calls": strconv.Itoa(u.Calls),
					"tokens.input": strconv.FormatInt(u.Input, 10), "tokens.cache_write": strconv.FormatInt(u.CacheWrite, 10),
					"tokens.cache_read": strconv.FormatInt(u.CacheRead, 10), "tokens.output": strconv.FormatInt(u.Output, 10),
				})
			}
		case "reason":
			for _, v := range e.Values {
				emit("confighub.reason", v.Path+": "+v.Reason, map[string]string{"file.path": e.File, "config.path": v.Path, "reason": v.Reason})
			}
		}
	}
	return records
}

func attrs(m map[string]string) []any {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]any{"key": k, "value": map[string]any{"stringValue": m[k]}})
	}
	return out
}
