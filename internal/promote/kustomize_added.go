package promote

import (
	"encoding/json"
	"fmt"
	"strings"
)

// A resource an overlay adds, one the base does not hold, is part of that
// copy alone: adopt puts it in the copy's Unit whole, with cub's
// upsert-resources, as one of the copy's own fields. The base's later
// versions do not have it, so a change to the base leaves it as it is. An
// upload compares it value by value, as the rest of the copy, and sets what
// the overlay changes in it; a resource an overlay adds that the copy does
// not hold is named by upload, which sets values and adds no resource.

// addedResource is the field that is a whole resource an overlay adds: its
// path is empty, and its value is the resource as the overlay renders it.
func addedResource(typ string, doc map[string]any) ownField {
	kind, name := kindName(doc)
	return ownField{Type: typ, Kind: kind, Name: name, Value: doc}
}

func isAdded(f ownField) bool {
	_, whole := f.Value.(map[string]any)
	return f.Path == "" && f.Kind != "" && whole
}

// addedArgs is the function and its argument that put an added resource in a
// copy's Unit.
func addedArgs(f ownField) []string {
	doc := f.Value.(map[string]any)
	meta, _ := doc["metadata"].(map[string]any)
	ns, _ := meta["namespace"].(string)
	// JSON is YAML, on one line.
	body := jsonText(doc)
	list, _ := json.Marshal([]map[string]string{{"ResourceType": f.Type, "ResourceName": ns + "/" + f.Name, "ResourceNameWithoutScope": f.Name, "ResourceBody": body}})
	return []string{"upsert-resources", string(list)}
}

// addedFields is an added resource value by value, as an upload compares it
// with what the copy holds. Its namespace is the copy's, which the namespace
// field carries.
func addedFields(f ownField) []ownField {
	values := map[string]any{}
	leaves(f.Value, "", values)
	var out []ownField
	for path, v := range values {
		if hubOwnField(path) || path == "metadata.namespace" {
			continue
		}
		out = append(out, ownField{Type: f.Type, Kind: f.Kind, Name: f.Name, Path: path, Value: v})
	}
	return out
}

// notHeldAdded takes out of what an upload compares each resource an
// overlay adds that its copy does not hold, as in an app adopted before adopt
// carried them, or one the overlay began to add since: an upload sets values
// and adds no resource, so it names each, as it did before, and goes on.
func notHeldAdded(k *kustomizeApp, held map[string]map[string]ownField) {
	for copy, o := range k.own {
		has := resourcesOf(held[copy])
		var kept []ownField
		for _, f := range o.Fields {
			if isAdded(f) && !has[f.Kind+"/"+f.Name] {
				k.notCarried = append(k.notCarried, fmt.Sprintf("%s adds %s/%s, which stays in the repository", o.Dir, f.Kind, f.Name))
				continue
			}
			kept = append(kept, f)
		}
		o.Fields = kept
		k.own[copy] = o
	}
}

func addedLabel(f ownField) string {
	return "adds " + f.Kind + "/" + strings.TrimSpace(f.Name)
}
