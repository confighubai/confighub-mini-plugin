package journal

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

const k8sAnnotationPrefix = "confighub.com/reason-"

// sanitizeK8sAnnotationKey converts an arbitrary setting key (such as CACHE,
// db.pool_size, or spec/replicas) into a valid Kubernetes annotation name
// segment (<=63 chars, [a-z0-9._-], starting and ending with [a-z0-9]).
func sanitizeK8sAnnotationKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if r == '.' || r == '_' || r == '-' {
			if b.Len() > 0 && !prevDash {
				b.WriteRune(r)
				prevDash = r == '-'
			}
		} else if b.Len() > 0 && !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-._")
	if out == "" {
		out = "setting"
	}
	maxName := 63 - len("reason-")
	if len(out) > maxName {
		out = strings.TrimRight(out[:maxName], "-._")
		if out == "" {
			out = "setting"
		}
	}
	return k8sAnnotationPrefix + out
}

// buildK8sReasonAnnotations maps each latest recorded setting change that has
// a reason or prompt to a valid Kubernetes annotation key and safe value.
// Hidden/secret values are never included in annotation values.
func buildK8sReasonAnnotations(query string, ids []string, sets [][]Entry) map[string]string {
	var order []string
	var byValue map[string][]hit
	if query != "" {
		order, byValue = valueHistory(ids, sets, func(_, p string) bool { return p == query || fitsPath(query, p) })
	} else {
		order, byValue = latestFirst(ids, sets)
	}

	annotations := make(map[string]string)
	for _, k := range order {
		_, keyPath, _ := strings.Cut(k, "\x00")
		hs := byValue[k]
		// Pick the most recent hit that carries a reason or prompt.
		for i := len(hs) - 1; i >= 0; i-- {
			h := hs[i]
			reason := strings.TrimSpace(h.why)
			if reason == "" {
				reason = strings.TrimSpace(h.asked)
			}
			if reason == "" {
				continue
			}
			annKey := sanitizeK8sAnnotationKey(keyPath)
			if _, exists := annotations[annKey]; exists {
				break
			}
			// Collapse newlines to keep single-line YAML annotation values clean.
			reason = strings.Join(strings.Fields(reason), " ")
			if !h.hidden && h.old != "" && h.new != "" && h.old != h.new {
				annotations[annKey] = fmt.Sprintf("%s (%s -> %s)", reason, h.old, h.new)
			} else {
				annotations[annKey] = reason
			}
			break
		}
	}
	return annotations
}

// writeK8sAnnotations renders recorded reasons as a Kubernetes metadata.annotations
// YAML snippet so reasons carry cleanly into Kubernetes manifests (P14).
func writeK8sAnnotations(w io.Writer, query string, ids []string, sets [][]Entry) error {
	anns := buildK8sReasonAnnotations(query, ids, sets)
	if len(anns) == 0 {
		_, err := fmt.Fprintln(w, "metadata:\n  annotations: {}")
		return err
	}
	keys := make([]string, 0, len(anns))
	for k := range anns {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	if _, err := fmt.Fprintln(w, "metadata:\n  annotations:"); err != nil {
		return err
	}
	for _, k := range keys {
		if _, err := fmt.Fprintf(w, "    %s: %s\n", k, strconv.Quote(anns[k])); err != nil {
			return err
		}
	}
	return nil
}
