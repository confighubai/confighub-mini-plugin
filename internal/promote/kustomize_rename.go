package promote

import (
	"regexp"
	"strings"
)

// An overlay that sets namePrefix or nameSuffix renders each resource of the
// base under a name of its own, and Kustomize changes each reference to it
// with it. A copy holds the base's resources, so it holds each under the
// overlay's name: the name is one more value the copy sets as its own, and so
// is each reference the overlay changes. What is paired here is only what the
// base holds: a resource whose name, with the overlay's prefix and suffix
// taken off, is not the base's stays a resource the overlay adds.

// renaming is the prefix and the suffix an overlay's own kustomizations put
// on the names of the base's resources.
type renaming struct{ prefix, suffix string }

func (r renaming) none() bool { return r.prefix == "" && r.suffix == "" }

// hashed is a name Kustomize ends with the hash of a generated resource's
// contents, after the prefix and the suffix.
var hashed = regexp.MustCompile(`^(.+)(-[a-z0-9]{10})$`)

// original is the name a resource of the base has, where the overlay renders
// it as name; or name itself, when the prefix and the suffix are not both
// there.
func (r renaming) original(name string) string {
	if r.none() {
		return name
	}
	strip := func(s string) (string, bool) {
		rest, ok := strings.CutPrefix(s, r.prefix)
		if !ok {
			return "", false
		}
		rest, ok = strings.CutSuffix(rest, r.suffix)
		return rest, ok && rest != ""
	}
	if m := hashed.FindStringSubmatch(name); m != nil {
		if rest, ok := strip(m[1]); ok {
			return rest + m[2]
		}
	}
	if rest, ok := strip(name); ok {
		return rest
	}
	return name
}

// overlayRenaming is the prefix and the suffix the overlay's kustomizations
// add over the base. Each level puts its own outside what it builds on, so
// prefixes are joined from the overlay inward and suffixes from inward out.
// overlayTree lists the overlay first, then what it builds on.
func overlayRenaming(root, overlay, base string) renaming {
	var r renaming
	for _, folder := range overlayTree(root, overlay, base) {
		k, _ := kustomizationIn(root, folder)
		p, _ := k["namePrefix"].(string)
		s, _ := k["nameSuffix"].(string)
		r.prefix += p
		r.suffix = s + r.suffix
	}
	return r
}

// renamedIn says, for each resource of the base a copy holds under another
// name, that name: by Kind/name as the base renders it. held is what the copy
// holds, by Kind/name; base is what the base renders.
func renamedIn(r renaming, generators map[string]bool, base, held map[string]bool) map[string]string {
	baseGenerated := generatedAs(base, generators)
	out, twice := map[string]string{}, map[string]bool{}
	for res := range held {
		kind, name, _ := strings.Cut(res, "/")
		was := r.original(name)
		b := ""
		switch {
		case base[kind+"/"+was]:
			b = was
		case kind == "ConfigMap":
			for g := range generators {
				if suffix, ok := strings.CutPrefix(was, g+"-"); (ok && generatedSuffix.MatchString(suffix)) || was == g {
					b = baseGenerated[g]
				}
			}
		}
		if b == "" || b == name {
			continue
		}
		key := kind + "/" + b
		if _, had := out[key]; had {
			twice[key] = true
		}
		out[key] = name
	}
	// Two resources a copy holds that could be one of the base's: neither is
	// guessed.
	for key := range twice {
		delete(out, key)
	}
	return out
}

// namesFromNote finds, for an upload, the resources a copy holds under the
// name its overlay rendered when the repository last matched the hub, where
// the overlay renames them otherwise now, as when its namePrefix changes: the
// note keeps each name the copy was given. held is keyed as copyNames keys it.
func namesFromNote(last map[string]map[string]string, held map[string]map[string]ownField, names map[string]map[string]string) {
	for copy, fields := range held {
		if copy == "base" || names[copy] == nil {
			continue
		}
		has := resourcesOf(fields)
		for key, own := range last[copy] {
			res, ok := strings.CutSuffix(key, "/metadata.name")
			if !ok || names[copy][res] != "" || has[res] {
				continue
			}
			kind, base, _ := strings.Cut(res, "/")
			if !has[kind+"/"+own] {
				continue
			}
			names[copy][res] = own
			for k, f := range fields {
				if f.Kind == kind && f.Name == own {
					delete(fields, k)
					f.Name = base
					fields[fieldKey(f)] = f
				}
			}
		}
	}
}
