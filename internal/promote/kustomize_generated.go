package promote

import (
	"fmt"
	"sort"
	"strings"
)

// A ConfigMap that configMapGenerator makes is named by its generator and the
// hash of its contents, so the same ConfigMap has one name where the base
// renders it and another in each copy whose overlay changes it. An overlay's
// own fields name it as the base renders it, as adopt read them; a copy holds
// it under the name its own overlay rendered. These two are brought together
// here, by the generators this checkout declares and by nothing else.

// generatedAs is what each generator's ConfigMap is called among resources,
// as Kind/name. A generator that two of them could be from is left out: an
// ambiguous one is never guessed.
func generatedAs(resources, generators map[string]bool) map[string]string {
	out, twice := map[string]string{}, map[string]bool{}
	for r := range resources {
		name, ok := strings.CutPrefix(r, "ConfigMap/")
		if !ok {
			continue
		}
		for g := range generators {
			if suffix, ok := strings.CutPrefix(name, g+"-"); ok && generatedSuffix.MatchString(suffix) {
				if _, had := out[g]; had {
					twice[g] = true
				}
				out[g] = name
			}
		}
	}
	for g := range twice {
		delete(out, g)
	}
	return out
}

// copyNames makes what each copy holds comparable with what its overlay sets:
// a resource the copy holds under a name of its own, a generated ConfigMap
// or one its overlay's namePrefix or nameSuffix renames, is keyed in held as
// the base renders it. It returns, by copy, what the copy calls each such
// resource today, by the name the base renders: the name a change to it has
// to be set on.
func copyNames(k *kustomizeApp, held map[string]map[string]ownField) map[string]map[string]string {
	names := map[string]map[string]string{}
	docs, _ := documents(k.rendered)
	base := resourcesOf(manifestFields(docs))
	for copy, fields := range held {
		if copy == "base" {
			continue
		}
		names[copy] = renamedIn(k.renames[copy], k.generators, base, resourcesOf(fields))
		for b, own := range names[copy] {
			kind, name, _ := strings.Cut(b, "/")
			for key, f := range fields {
				if f.Kind == kind && f.Name == own {
					delete(fields, key)
					f.Name = name
					fields[fieldKey(f)] = f
				}
			}
		}
	}
	return names
}

// setArgsIn is setArgs for a copy that may hold the field's resource under a
// name of its own. Once the name itself is set, the copy holds the resource
// under the new one, and names says so for the fields that follow.
func setArgsIn(names map[string]string, component, variant, reason string, f ownField) []string {
	key := f.Kind + "/" + f.Name
	at := f
	if own, ok := names[key]; ok {
		at.Name = own
	}
	if f.Path == "metadata.name" && names != nil {
		names[key] = fmt.Sprint(f.Value)
	}
	return setArgs(component, variant, reason, at)
}

// renamedByGenerator names what a change to a generator in the base does: its
// ConfigMap, which every copy starts from, is rendered under a new name. It
// returns one line for each, and the resources the lines account for.
func renamedByGenerator(k *kustomizeApp, component string, have, want map[string]bool) (lines []string, accounted map[string]bool) {
	accounted = map[string]bool{}
	was, now := generatedAs(have, k.generators), generatedAs(want, k.generators)
	for g, old := range was {
		renamed, ok := now[g]
		if !ok || renamed == old {
			continue
		}
		accounted["ConfigMap/"+old], accounted["ConfigMap/"+renamed] = true, true
		lines = append(lines, fmt.Sprintf("ConfigMap/%s (configMapGenerator %s in %s now renders it as %s: Kustomize names a generated ConfigMap by its contents, and %s-base holds it under the name it had, so the new name is one resource added and one taken out)", old, g, k.base, renamed, component))
	}
	sort.Strings(lines)
	return lines, accounted
}
