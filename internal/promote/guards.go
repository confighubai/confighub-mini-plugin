package promote

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// isFieldProtected reports whether a blame field carries a local override
// protection that upstream merges must keep: either legacy Protected=true
// (ConfigHub v0.11.1) or an Override guard in Guards (ConfigHub v0.11.6+).
func isFieldProtected(protected bool, guards map[string]string) bool {
	return protected || guards["Override"] != ""
}

// isBlameMapProtected reports whether a dynamically decoded blame row carries
// a local override via legacy Protected=true or Guards["Override"].
func isBlameMapProtected(row map[string]any) bool {
	if protected, _ := row["Protected"].(bool); protected {
		return true
	}
	guards, _ := row["Guards"].(map[string]any)
	if len(guards) == 0 {
		return false
	}
	override, _ := guards["Override"].(string)
	return override != ""
}

// protectedEntry identifies one protected path (or resource-wide entry when
// Path is empty) on a Unit across legacy Protected=true and v0.11.6+ Override guards.
type protectedEntry struct {
	ResourceType             string
	ResourceName             string
	ResourceNameWithoutScope string
	Path                     string
}

type pathAnnotationResource struct {
	Resource struct {
		ResourceType             string
		ResourceName             string
		ResourceNameWithoutScope string
	}
	ResourceAnnotations map[string]map[string]string
	PathAnnotationMap   map[string]map[string]map[string]string
}

type mutationResource struct {
	Resource struct {
		ResourceType             string
		ResourceName             string
		ResourceNameWithoutScope string
	}
	PathMutationMap map[string]struct{ Protected bool }
}

func unitProtectedEntries(c cubclient.Client, spaceID, spaceSlug, unitID, unitSlug string, unitObj map[string]any) (entries []protectedEntry, resourceCount int, err error) {
	var resources []mutationResource
	if spaceID != "" && unitID != "" {
		raw, rerr := c.Run("api", "GET", "space/"+spaceID+"/unit/"+unitID+"/mutation_sources")
		if rerr != nil {
			return nil, 0, hubError(rerr)
		}
		var env struct {
			MutationSources []mutationResource
		}
		if jerr := json.Unmarshal(raw, &env); jerr != nil {
			return nil, 0, fmt.Errorf("decode what %s/%s keeps as its own: %w", spaceSlug, unitSlug, jerr)
		}
		resources = env.MutationSources
	} else {
		raw, rerr := c.Run("unit", "mutation-sources", unitSlug, "--space", spaceSlug, "-o", "json")
		if rerr != nil {
			return nil, 0, hubError(rerr)
		}
		if jerr := json.Unmarshal(raw, &resources); jerr != nil {
			return nil, 0, fmt.Errorf("what %s/%s keeps as its own could not be read", spaceSlug, unitSlug)
		}
	}

	seen := map[protectedEntry]bool{}
	add := func(rt, rn, rnCore, path string) {
		if rnCore == "" && rn != "" {
			if _, after, ok := strings.Cut(rn, "/"); ok {
				rnCore = after
			} else {
				rnCore = rn
			}
		}
		e := protectedEntry{
			ResourceType:             rt,
			ResourceName:             rn,
			ResourceNameWithoutScope: rnCore,
			Path:                     path,
		}
		if !seen[e] {
			seen[e] = true
			entries = append(entries, e)
		}
	}

	for _, r := range resources {
		for path, m := range r.PathMutationMap {
			if m.Protected {
				add(r.Resource.ResourceType, r.Resource.ResourceName, r.Resource.ResourceNameWithoutScope, path)
			}
		}
	}

	if unitObj == nil && spaceSlug != "" && unitSlug != "" {
		if u, uerr := c.Object("Unit", "unit", "get", "--space", spaceSlug, unitSlug); uerr == nil {
			unitObj = u
		}
	}
	if unitObj != nil && unitObj["PathAnnotations"] != nil {
		if rawPA, merr := json.Marshal(unitObj["PathAnnotations"]); merr == nil {
			var pa []pathAnnotationResource
			if json.Unmarshal(rawPA, &pa) == nil {
				for _, entry := range pa {
					if entry.ResourceAnnotations["Guard"]["Override"] != "" {
						add(entry.Resource.ResourceType, entry.Resource.ResourceName, entry.Resource.ResourceNameWithoutScope, "")
					}
					for path, kinds := range entry.PathAnnotationMap {
						if kinds["Guard"]["Override"] != "" {
							add(entry.Resource.ResourceType, entry.Resource.ResourceName, entry.Resource.ResourceNameWithoutScope, path)
						}
					}
				}
			}
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].ResourceType != entries[j].ResourceType {
			return entries[i].ResourceType < entries[j].ResourceType
		}
		if entries[i].ResourceName != entries[j].ResourceName {
			return entries[i].ResourceName < entries[j].ResourceName
		}
		return entries[i].Path < entries[j].Path
	})
	return entries, len(resources), nil
}

func unitProtectedPaths(c cubclient.Client, spaceID, spaceSlug, unitID, unitSlug string, unitObj map[string]any) (map[string]bool, error) {
	entries, _, err := unitProtectedEntries(c, spaceID, spaceSlug, unitID, unitSlug, unitObj)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(entries))
	for _, e := range entries {
		if e.Path != "" {
			out[e.Path] = true
		}
	}
	return out, nil
}
