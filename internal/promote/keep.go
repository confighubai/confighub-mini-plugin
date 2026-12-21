package promote

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// besideValue writes the reason beside each value a Space has at a path, in
// resources of any of the types named ("*" for any), and protects it when
// asked. Keeping what you run is the commonest reason to protect, and cub
// protects a path only when a function changes it, so a value that is already
// right needs set-protection instead; a change made with a function cub
// already protects needs only the reason. It returns the resources it found.
func besideValue(c cubclient.Client, space, onlyUnit string, types []string, path, value, reason, changeset string, protectIt bool) ([]string, error) {
	wanted := func(t string) bool {
		for _, w := range types {
			if w == "*" || w == t {
				return true
			}
		}
		return false
	}
	listed, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return nil, err
	}
	var kept []string
	for _, r := range listed {
		u := object(r, "Unit")
		slug, toolchain := cubclient.String(u, "Slug"), cubclient.String(u, "ToolchainType")
		settings := strings.HasPrefix(toolchain, "AppConfig/") && toolchain != "AppConfig/Text"
		if (onlyUnit != "" && slug != onlyUnit) || (!strings.HasPrefix(toolchain, "Kubernetes/") && !settings) {
			continue
		}
		data, err := c.Run("unit", "data", slug, "--space", space)
		if err != nil {
			return kept, hubError(err)
		}
		var docs []map[string]any
		switch toolchain {
		case "AppConfig/Env":
			docs = []map[string]any{envDocument(data)}
		case "AppConfig/YAML", "AppConfig/JSON":
			if docs, err = documents(data); err != nil {
				return kept, fmt.Errorf("%s/%s: %w", space, slug, err)
			}
		default:
			if settings {
				docs = []map[string]any{flatSettingsDocument(toolchain, slug, data)}
			} else if docs, err = documents(data); err != nil {
				return kept, fmt.Errorf("%s/%s: %w", space, slug, err)
			}
		}
		var protect, matched []string
		for _, doc := range docs {
			if settings {
				if doc == nil {
					continue
				}
				schema, name := "NoSchema", "NoName"
				if hub, _ := doc["configHub"].(map[string]any); hub != nil {
					if s, _ := hub["configSchema"].(string); s != "" {
						schema = s
					}
					if n, _ := hub["configName"].(string); n != "" {
						name = n
					}
				}
				if !wanted(schema) {
					continue
				}
				if got := atPath(doc, path); got == nil || fmt.Sprint(got) != value {
					continue
				}
				protect = append(protect, schema+":"+name+":"+path)
				matched = append(matched, schema)
				continue
			}
			apiVersion, _ := doc["apiVersion"].(string)
			kind, _ := doc["kind"].(string)
			if doc == nil || !wanted(apiVersion+"/"+kind) {
				continue
			}
			if got := atPath(doc, path); got == nil || fmt.Sprint(got) != value {
				continue
			}
			meta, _ := doc["metadata"].(map[string]any)
			ns, _ := meta["namespace"].(string)
			name, _ := meta["name"].(string)
			// A cluster-scoped resource is named with an empty namespace.
			protect = append(protect, apiVersion+"/"+kind+":"+ns+"/"+name+":"+path)
			matched = append(matched, apiVersion+"/"+kind)
		}
		if len(protect) == 0 {
			continue
		}
		if protectIt {
			args := []string{"unit", "set-protection", slug, "--space", space}
			for _, p := range protect {
				args = append(args, "--protect", p)
			}
			if _, err := c.Run(args...); err != nil {
				return kept, hubError(err)
			}
		}
		// cub keeps a reason only with a change. A comment beside the value is
		// a change, so the reason is recorded with it, and it travels with the
		// value: through later versions, in a copy, and in plain files. Not in an
		// env file, where many readers take a note after a value as part of it.
		done := map[string]bool{}
		for _, t := range matched {
			if done[t] || toolchain != "AppConfig/YAML" && toolchain != "AppConfig/TOML" && !strings.HasPrefix(toolchain, "Kubernetes/") {
				continue
			}
			done[t] = true
			if err := comment(c, space, slug, "", toolchain, t, path, reason, changeset); err != nil {
				return kept, err
			}
		}
		for _, p := range protect {
			kept = append(kept, slug+" "+strings.SplitN(p, ":", 2)[1])
		}
	}
	return kept, nil
}

// envDocument reads an env file as the one resource cub sees in it: each
// KEY=VALUE line a key, and configHub.configName, which names the resource,
// under configHub.
func envDocument(data []byte) map[string]any {
	doc := map[string]any{}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || strings.HasPrefix(k, "#") {
			continue
		}
		if name, ok := strings.CutPrefix(k, "configHub."); ok {
			hub, _ := doc["configHub"].(map[string]any)
			if hub == nil {
				hub = map[string]any{}
				doc["configHub"] = hub
			}
			hub[name] = v
			continue
		}
		doc[k] = v
	}
	return doc
}

// atPath reads a path as cub writes it: keys, list positions such as
// containers.0, and list items picked by a field, such as containers.?name=app.
// Anything else reads as nothing, and so is not protected here.
func atPath(doc map[string]any, path string) any {
	var cur any = doc
	for _, seg := range strings.Split(path, ".") {
		// A dot inside a key, as in a label nvidia.com/gpu.pool, is written ~1.
		seg = strings.ReplaceAll(seg, "~1", ".")
		switch v := cur.(type) {
		case map[string]any:
			cur = v[seg]
		case []any:
			cur = nil
			if i, err := strconv.Atoi(seg); err == nil && i >= 0 && i < len(v) {
				cur = v[i]
			} else if key, want, ok := strings.Cut(strings.TrimPrefix(seg, "?"), "="); ok && strings.HasPrefix(seg, "?") {
				for _, item := range v {
					if m, _ := item.(map[string]any); m != nil && fmt.Sprint(m[key]) == want {
						cur = item
						break
					}
				}
			}
		default:
			return nil
		}
	}
	return cur
}

// comment writes a reason beside a value, as a YAML comment, and records it as
// the reason for that change. The comment is protected like the value it sits
// beside, so a later version keeps the reason along with the value, rather than
// putting its own reason beside a value it did not set.
func comment(c cubclient.Client, space, unit, resource, toolchain, typ, path, reason, changeset string) error {
	args := []string{"function", "set", "--space", space, "--toolchain", toolchain, "--protect", "--change-desc", reason}
	if resource != "" {
		args = append(args, "--resource", resource)
	}
	if changeset != "" {
		args = append(args, "--changeset", changeset)
	}
	if unit != "" {
		args = append(args, "--unit", unit)
	}
	_, err := c.Run(append(args, "--", "set-path-comment", typ, path, reason)...)
	return hubError(err)
}

// flatSettingsDocument turns a flat AppConfig/* Unit (TOML, INI, Properties)
// into a nested map so atPath and configHub metadata lookups work uniformly.
func flatSettingsDocument(toolchain, slug string, data []byte) map[string]any {
	doc := map[string]any{}
	for k, v := range settingsValues(toolchain, slug, data) {
		parts := strings.Split(k, ".")
		cur := doc
		for i, seg := range parts {
			if i == len(parts)-1 {
				cur[seg] = v
				break
			}
			next, ok := cur[seg].(map[string]any)
			if !ok {
				next = map[string]any{}
				cur[seg] = next
			}
			cur = next
		}
	}
	return doc
}

// commentable says whether a change names one value whose reason can sit
// beside it: a path function on Kubernetes resources, or on a YAML or TOML
// settings file (formats with native # comments).
func commentable(function, toolchain string, args []string) bool {
	switch function {
	case "set-string-path", "set-bool-path", "set-int-path":
		if toolchain == "AppConfig/YAML" || toolchain == "AppConfig/TOML" {
			return len(args) == 3
		}
		return len(args) == 3 && strings.HasPrefix(toolchain, "Kubernetes/") && args[0] != "*"
	}
	return false
}
