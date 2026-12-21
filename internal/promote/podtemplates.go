package promote

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// rollAnnotation on a base Space says that its uploads keep the annotations
// cub variant upload adds to pod templates, so that pods restart when a
// ConfigMap they use changes. The choice is the person's, made once with
// --roll-on-configmap, and later versions keep to it.
const rollAnnotation = "confighub-mini.roll-on-configmap"

// hashSegment is how a hash annotation's key starts in a path cub takes, with
// its dots written as ~1.
const hashSegment = "hash~1confighub~1com/"

// hashWrite is one hash annotation a Link of cub variant upload writes on a
// pod template: the Link, the Unit and resource it writes into, and the path.
type hashWrite struct {
	Link, UnitID, Type, Name, Path string
}

// KeepPodTemplates leaves the pod templates in a Space as the person's files
// have them. cub variant upload gives each pod template that uses a
// ConfigMap of the upload a hash.confighub.com/<configmap> annotation, filled
// with the ConfigMap's hash by a Link it makes, so that its pods restart
// when the ConfigMap changes. For an app taken over as it runs, that changes
// the pod template, and the pods restart at the first deploy from the hub or
// write back to Git with nobody having asked. So the Links are deleted and
// each annotation the files do not have is taken out with delete-path.
//
// files are the files uploaded, and reason the change description, by
// default keptReason. A Space whose person chose --roll-on-configmap keeps
// the annotations. It returns the workloads whose pod templates were kept as
// the files have them, as Kind/name.
func KeepPodTemplates(c cubclient.Client, space string, files []string, reason string) ([]string, error) {
	if reason == "" {
		reason = keptReason
	}
	writes, err := hashWrites(c, space)
	if err != nil || len(writes) == 0 {
		return nil, err
	}
	if sp, err := c.Object("Space", "space", "get", space); err == nil && cubclient.String(object(sp, "Annotations"), rollAnnotation) == "true" {
		return nil, nil
	}
	source := sourceDocs(files)
	units, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return nil, err
	}
	slugOf := map[string]string{}
	for _, r := range units {
		u := object(r, "Unit")
		slugOf[cubclient.String(u, "UnitID")] = cubclient.String(u, "Slug")
	}
	// The Links go first: one left in place would write its annotation again.
	deleted := map[string]bool{}
	for _, w := range writes {
		if deleted[w.Link] {
			continue
		}
		deleted[w.Link] = true
		if _, err := c.Run("link", "delete", w.Link, "--space", space); err != nil {
			return nil, fmt.Errorf("could not delete the Link %s that writes a ConfigMap's hash on a pod template: %v", w.Link, hubError(err))
		}
	}
	byUnit := map[string][]hashWrite{}
	for _, w := range writes {
		byUnit[w.UnitID] = append(byUnit[w.UnitID], w)
	}
	var ids []string
	for id := range byUnit {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var kept []string
	for _, id := range ids {
		unit := slugOf[id]
		if unit == "" {
			continue
		}
		// The Link may have filled the annotation already, or be about to, so
		// what the Unit holds is read twice: once to take the annotations out,
		// and once more to see that none came back.
		var done []string
		for try := 0; try < 2; try++ {
			data, err := c.Run("unit", "data", "--space", space, unit)
			if err != nil {
				return kept, hubError(err)
			}
			paths, names := extraHashPaths(data, byUnit[id], source)
			if len(paths) == 0 {
				break
			}
			done = names
			for _, p := range paths {
				args := []string{"function", "set", "--space", space, "--unit", unit, "--change-desc", reason, "--"}
				switch {
				case p.Value != "":
					args = append(args, "set-path", p.Path, p.Value)
				case p.Null:
					args = append(args, "set-path", p.Path, "null")
				default:
					args = append(args, "delete-path", p.Type, p.Path)
				}
				if _, err := c.Run(args...); err != nil {
					return kept, fmt.Errorf("could not keep the pod template of %s as your files have it: %v", p.Name, hubError(err))
				}
			}
		}
		kept = append(kept, done...)
	}
	sort.Strings(kept)
	return dedupe(kept), nil
}

// hashWrites lists the hash annotations the Links in a Space write on pod
// templates: the TransformPaths Links cub variant upload makes for them.
func hashWrites(c cubclient.Client, space string) ([]hashWrite, error) {
	links, err := rows(c, "link", "list", "--space", space, "--where", "UpdateType = 'TransformPaths'")
	if err != nil {
		return nil, err
	}
	var out []hashWrite
	for _, r := range links {
		l := object(r, "Link")
		paths, _ := l["DownstreamPaths"].([]any)
		for _, e := range paths {
			p, _ := e.(map[string]any)
			path := cubclient.String(p, "Path")
			if !strings.Contains(path, ".annotations."+hashSegment) {
				continue
			}
			res := object(p, "Resource")
			out = append(out, hashWrite{
				Link:   cubclient.String(l, "Slug"),
				UnitID: cubclient.String(l, "FromUnitID"),
				Type:   cubclient.String(res, "ResourceType"),
				Name:   cubclient.String(res, "ResourceName"),
				Path:   path,
			})
		}
	}
	return out, nil
}

// sourceDoc is one resource of the files as uploaded, by kind and name.
type sourceDoc struct {
	namespace string
	doc       map[string]any
}

func sourceDocs(files []string) map[string][]sourceDoc {
	out := map[string][]sourceDoc{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		docs, err := documents(data)
		if err != nil {
			continue
		}
		for _, d := range docs {
			kind, name := kindName(d)
			ns, _ := at(d, "metadata", "namespace").(string)
			out[kind+"/"+name] = append(out[kind+"/"+name], sourceDoc{ns, d})
		}
	}
	return out
}

// sourceFor finds the resource in the files: by kind and name, and by
// namespace when the files name several.
func sourceFor(source map[string][]sourceDoc, kind, name, namespace string) map[string]any {
	found := source[kind+"/"+name]
	for _, s := range found {
		if s.namespace == namespace {
			return s.doc
		}
	}
	for _, s := range found {
		if s.namespace == "" {
			return s.doc
		}
	}
	if len(found) == 1 {
		return found[0].doc
	}
	return nil
}

// deletePath is one path to take out of a resource, or, with Null, to set to
// null, or, with Value, to set to that YAML, as the files have it.
type deletePath struct {
	Type, Path, Name string
	Null             bool
	Value            string
}

// extraHashPaths is what to change in a Unit's data so that each pod
// template the writes name holds the hash annotations the files hold, with
// their values, and no others. Each added key is taken out; when it was the
// only annotation and the files' pod template has no annotations, so is the
// map, and with it each map above that the files do not have and that would
// be left empty, such as a pod template's metadata. What the files hold as
// null is set back to null, as charts often render "annotations: null". It
// also names each workload changed, as Kind/name.
func extraHashPaths(data []byte, writes []hashWrite, source map[string][]sourceDoc) ([]deletePath, []string) {
	docs, err := documents(data)
	if err != nil {
		return nil, nil
	}
	var out []deletePath
	var names []string
	seen := map[string]bool{}
	for _, d := range docs {
		kind, name := kindName(d)
		ns, _ := at(d, "metadata", "namespace").(string)
		var mine []hashWrite
		for _, w := range writes {
			_, wname, _ := strings.Cut(w.Name, "/")
			if wname == "" {
				wname = w.Name
			}
			if strings.HasSuffix(w.Type, "/"+kind) && wname == name {
				mine = append(mine, w)
			}
		}
		if len(mine) == 0 {
			continue
		}
		src := sourceFor(source, kind, name, ns)
		byParent := map[string][]string{}
		var parents []string
		for _, w := range mine {
			i := strings.LastIndex(w.Path, "."+hashSegment)
			parent, key := w.Path[:i], unescapeSegment(w.Path[i+1:])
			if _, ok := byParent[parent]; !ok {
				parents = append(parents, parent)
			}
			byParent[parent] = append(byParent[parent], key)
		}
		sort.Strings(parents)
		typ := mine[0].Type
		for _, parent := range parents {
			held, _ := valueAt(d, parent).(map[string]any)
			if held == nil {
				continue
			}
			var srcMap map[string]any
			if src != nil {
				srcMap, _ = valueAt(src, parent).(map[string]any)
			}
			var extra, differ []string
			for k, v := range held {
				if !strings.HasPrefix(k, "hash.confighub.com/") {
					continue
				}
				sv, ok := srcMap[k]
				switch {
				case !ok:
					extra = append(extra, k)
				case !reflect.DeepEqual(sv, v):
					differ = append(differ, k)
				}
			}
			if len(extra) == 0 && len(differ) == 0 {
				continue
			}
			sort.Strings(extra)
			sort.Strings(differ)
			if len(extra) > 0 && len(extra) == len(held) && srcMap == nil {
				path, null := emptiedPath(d, src, parent)
				out = append(out, deletePath{Type: typ, Path: path, Name: kind + "/" + name, Null: null})
			} else {
				for _, k := range extra {
					out = append(out, deletePath{Type: typ, Path: parent + "." + escapeSegment(k), Name: kind + "/" + name})
				}
			}
			// A hash the files hold, which the Link wrote over before it was
			// deleted, is set back to the files' value.
			for _, k := range differ {
				b, err := json.Marshal(srcMap[k])
				if err != nil {
					continue
				}
				out = append(out, deletePath{Type: typ, Path: parent + "." + escapeSegment(k), Name: kind + "/" + name, Value: string(b)})
			}
			if !seen[kind+"/"+name] {
				seen[kind+"/"+name] = true
				names = append(names, kind+"/"+name)
			}
		}
	}
	return out, names
}

// emptiedPath is what to take out when the annotations map at path would be
// left empty and the files have none there: the map, or the highest map
// above it that the files do not have either and that holds nothing else.
// It says whether the files hold that path as null, to be set to null
// rather than taken out.
func emptiedPath(doc, src map[string]any, path string) (string, bool) {
	if src == nil {
		return path, false
	}
	if v, ok := lookupPath(src, path); ok {
		return path, v == nil
	}
	for {
		i := strings.LastIndex(path, ".")
		if i < 0 {
			return path, false
		}
		up := path[:i]
		if held, _ := valueAt(doc, up).(map[string]any); len(held) != 1 {
			return path, false
		}
		v, ok := lookupPath(src, up)
		if ok && v != nil {
			return path, false
		}
		path = up
		if ok {
			return path, true
		}
	}
}

func escapeSegment(s string) string { return strings.ReplaceAll(s, ".", "~1") }

func unescapeSegment(s string) string { return strings.ReplaceAll(s, "~1", ".") }

func pathSegments(path string) []string {
	parts := strings.Split(path, ".")
	for i := range parts {
		parts[i] = unescapeSegment(parts[i])
	}
	return parts
}

func valueAt(doc map[string]any, path string) any {
	v, _ := lookupPath(doc, path)
	return v
}

// lookupPath reads a path of map keys, saying whether the last key is there,
// even with no value.
func lookupPath(doc map[string]any, path string) (any, bool) {
	var v any = doc
	for _, k := range pathSegments(path) {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		if v, ok = m[k]; !ok {
			return nil, false
		}
	}
	return v, true
}

func dedupe(in []string) []string {
	var out []string
	for i, s := range in {
		if i == 0 || s != in[i-1] {
			out = append(out, s)
		}
	}
	return out
}

// keptLine is the one line said when pod templates were kept as the files
// have them: what ConfigHub's annotation would have done, and how to have it.
func keptLine(kept []string) string {
	return fmt.Sprintf("Pod templates kept as your files have them (%s), so nothing restarts: a change to a ConfigMap they use does not restart their pods by itself. To have it do so, upload again with --roll-on-configmap.", strings.Join(kept, ", "))
}

// keptReason is the change description of taking an annotation out.
const keptReason = "Pod template as the uploaded files have it: without the ConfigMap hash annotation cub variant upload adds, so its pods do not restart"

// hashGetter is the name a hash Link gives the ConfigMap's hash, as cub
// variant upload names it.
const hashGetter = "configMapHash"

// rollOnConfigMap is --roll-on-configmap: the Space keeps the annotations
// cub variant upload adds from now on, and each workload whose annotations
// cub mini took out gets them again, made as cub variant upload makes them:
// set-configmap-hash-annotations for each ConfigMap of the Space it is linked
// to, and a TransformPaths Link that fills each with the ConfigMap's hash. It
// returns the workloads given them again, as Kind/name.
func rollOnConfigMap(c cubclient.Client, space, reason string) ([]string, error) {
	if _, err := c.Run("space", "update", "--patch", space, "--annotation", rollAnnotation+"=true"); err != nil {
		return nil, hubError(err)
	}
	units, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return nil, err
	}
	type res struct{ slug, typ, name string }
	byID := map[string]res{}
	configMaps := map[string]res{}
	for _, r := range units {
		u := object(r, "Unit")
		id := cubclient.String(u, "UnitID")
		provided, _ := u["ProvidedPaths"].([]any)
		for _, e := range provided {
			p, _ := e.(map[string]any)
			if cubclient.String(p, "Path") != "metadata.name" {
				continue
			}
			x := res{cubclient.String(u, "Slug"), cubclient.String(p, "ResourceType"), cubclient.String(p, "ResourceName")}
			byID[id] = x
			if x.typ == "v1/ConfigMap" {
				configMaps[id] = x
			}
		}
	}
	links, err := rows(c, "link", "list", "--space", space)
	if err != nil {
		return nil, err
	}
	hashLink := map[string]string{} // the hash Link of each from>to pair that has one
	uses := map[string][]string{}
	for _, r := range links {
		l := object(r, "Link")
		from, to := cubclient.String(l, "FromUnitID"), cubclient.String(l, "ToUnitID")
		switch cubclient.String(l, "UpdateType") {
		case "TransformPaths":
			hashLink[from+">"+to] = cubclient.String(l, "Slug")
		case "NeedsProvides":
			if _, ok := configMaps[to]; ok && cubclient.String(l, "ToSpaceID") == cubclient.String(l, "SpaceID") {
				uses[from] = append(uses[from], to)
			}
		}
	}
	var froms []string
	for f := range uses {
		froms = append(froms, f)
	}
	sort.Strings(froms)
	var rolled []string
	for _, from := range froms {
		w, ok := byID[from]
		if !ok {
			continue
		}
		// Annotations already there are kept as they are; one taken out is
		// added again holding a placeholder, which its Link then fills.
		tos := uses[from]
		args := []string{"function", "set", "--space", space, "--unit", w.slug, "--change-desc", reason, "--", "set-configmap-hash-annotations"}
		for _, to := range tos {
			args = append(args, nameOnly(configMaps[to].name))
		}
		if _, err := c.Run(args...); err != nil {
			return rolled, fmt.Errorf("could not give %s its ConfigMap hash annotations: %v", w.slug, hubError(err))
		}
		data, err := c.Run("unit", "data", "--space", space, w.slug)
		if err != nil {
			return rolled, hubError(err)
		}
		docs, err := documents(data)
		if err != nil || len(docs) == 0 {
			continue
		}
		made := false
		for _, to := range tos {
			cm := configMaps[to]
			paths := placeholderPaths(docs[0], "hash.confighub.com/"+nameOnly(cm.name), "", nil)
			if len(paths) == 0 {
				continue
			}
			if err := fillHash(c, space, hashLink[from+">"+to], w.slug, cm.slug, w.typ, w.name, paths); err != nil {
				return rolled, err
			}
			made = true
		}
		if made {
			kind := w.typ[strings.LastIndex(w.typ, "/")+1:]
			rolled = append(rolled, kind+"/"+nameOnly(w.name))
		}
	}
	return rolled, nil
}

func nameOnly(resourceName string) string {
	return resourceName[strings.LastIndex(resourceName, "/")+1:]
}

// placeholderPaths finds where a document holds the key with a placeholder
// value, as paths cub takes.
func placeholderPaths(v any, key, at string, out []string) []string {
	m, ok := v.(map[string]any)
	if !ok {
		return out
	}
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p := strings.ReplaceAll(k, ".", "~1")
		if at != "" {
			p = at + "." + p
		}
		if s, ok := m[k].(string); ok && k == key && strings.HasPrefix(s, "confighubplaceholder") {
			out = append(out, p)
			continue
		}
		out = placeholderPaths(m[k], key, p, out)
	}
	return out
}

// fillHash fills a pod template's ConfigMap hash annotations by resolving
// their Link, made first as cub variant upload makes it when there is none.
func fillHash(c cubclient.Client, space, slug, from, to, typ, name string, paths []string) error {
	if slug != "" {
		return resolveHash(c, space, from, slug)
	}
	resource := map[string]any{"ResourceType": typ, "ResourceName": name, "ResourceNameWithoutScope": nameOnly(name)}
	var downstream []map[string]any
	for _, p := range paths {
		downstream = append(downstream, map[string]any{"Path": p, "Resource": resource, "Expression": "{{.Params." + hashGetter + "}}",
			"Evaluator": "template", "Parameters": []string{hashGetter}, "DataType": "string"})
	}
	def := map[string]any{
		"UpdateType": "TransformPaths",
		"AutoUpdate": true,
		"UpstreamGetters": []map[string]any{{"Name": hashGetter, "FunctionInvocation": map[string]any{"FunctionName": "get-hash",
			"Arguments": []map[string]any{{"ParameterName": "path", "Value": "data"}, {"ParameterName": "path", "Value": "binaryData"}}}}},
		"DownstreamPaths": downstream,
	}
	b, err := json.Marshal(def)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "cub-mini-hash-link-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		return err
	}
	f.Close()
	slug = from + "-to-" + to
	if len(slug) > 90 {
		slug = slug[:90]
	}
	slug = strings.TrimRight(slug, "-") + "-hash"
	if _, err := c.Run("link", "create", "--space", space, slug, from, to, "--update-type", "TransformPaths", "--filename", f.Name(), "--auto-update"); err != nil {
		return fmt.Errorf("could not make the Link that fills %s's ConfigMap hash: %v", from, hubError(err))
	}
	return resolveHash(c, space, from, slug)
}

func resolveHash(c cubclient.Client, space, unit, link string) error {
	if _, err := c.Run("unit", "update", "--space", space, unit, "--patch", "--resolve", "Link:"+link, "--change-desc", "The ConfigMap's hash, so the pods restart when it changes"); err != nil {
		return fmt.Errorf("could not fill %s's ConfigMap hash: %v", unit, hubError(err))
	}
	return nil
}
