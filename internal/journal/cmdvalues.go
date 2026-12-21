package journal

import (
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// commandValues reads, out of a command's own arguments, the values it sets,
// named as the same values are in a file: kubectl scale deploy/api
// --replicas=5 sets Deployment/api/spec.replicas to 5. The value it replaced is
// not known, since the cluster is not asked. A command whose values cannot be
// read from its arguments, such as kubectl apply -f, sets none here; the file
// it applied is recorded as a file. stdin is the command before a pipe, whose
// output a service command such as vercel env add reads as the value.
func commandValues(tool string, args []string, stdin string) (vs []Value, secrets []string) {
	switch tool {
	case "kubectl":
		vs = kubectlValues(args)
	case "helm":
		vs = helmValues(args)
	case "nvkectl":
		vs = nvkectlValues(args)
	case "cub":
		vs = cubValues(args)
	default:
		vs = serviceValues(tool, args, stdin)
	}
	for i := range vs {
		v := &vs[i]
		// A value a service holds is judged by its own name, DATABASE_URL,
		// not by the service or the app it is in; taking one out keeps no
		// value, so there is nothing to hide.
		name, inService := serviceValueName(v.Path)
		if inService && v.New == "" && !v.Unknown && !v.Hidden {
			continue
		}
		if v.Hidden || Credential(name, v.New) {
			if v.New != "" {
				secrets = append(secrets, v.New)
			}
			v.New, v.Hidden, v.Unknown = "", true, false
		}
	}
	return vs, secrets
}

// parsed is a command's arguments sorted into the words that are not flags,
// and the flags with their values.
type parsed struct {
	plain []string
	flags map[string][]string
}

// parseArgs sorts arguments, given which flags take a value when it is not
// joined to them by "=".
func parseArgs(args []string, takes map[string]bool) parsed {
	p := parsed{flags: map[string][]string{}}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			p.plain = append(p.plain, a)
			continue
		}
		name, value, joined := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !joined && takes[name] && i+1 < len(args) {
			i++
			value = args[i]
		}
		p.flags[name] = append(p.flags[name], value)
	}
	return p
}

func (p parsed) flag(names ...string) string {
	for _, n := range names {
		if v := p.flags[n]; len(v) > 0 {
			return v[len(v)-1]
		}
	}
	return ""
}

var kubectlTakes = map[string]bool{"n": true, "namespace": true, "context": true, "kubeconfig": true, "cluster": true, "user": true,
	"f": true, "filename": true, "o": true, "output": true, "l": true, "selector": true, "replicas": true, "current-replicas": true,
	"resource-version": true, "c": true, "containers": true, "p": true, "patch": true, "patch-file": true, "type": true,
	"subresource": true, "field-manager": true, "timeout": true, "e": true, "env": true, "from": true, "prefix": true, "keys": true,
	"limits": true, "requests": true}

// resources reads the resources a kubectl command names, as deploy/api or as
// deployment api web, each as its kind and name, and the words after them.
func resources(words []string) (refs [][2]string, rest []string) {
	if len(words) == 0 {
		return nil, nil
	}
	if strings.Contains(words[0], "/") {
		i := 0
		for ; i < len(words) && strings.Contains(words[i], "/") && !strings.Contains(words[i], "="); i++ {
			kind, name, _ := strings.Cut(words[i], "/")
			refs = append(refs, [2]string{canonicalKind(kind), name})
		}
		return refs, words[i:]
	}
	kind := canonicalKind(words[0])
	i := 1
	for ; i < len(words) && !strings.Contains(words[i], "="); i++ {
		refs = append(refs, [2]string{kind, words[i]})
	}
	return refs, words[i:]
}

// canonicalKind is the kind a kubectl resource name stands for, as Deployment
// for deploy or deployments.apps; a kind it does not know keeps its own name,
// capitalized.
func canonicalKind(s string) string {
	s, _, _ = strings.Cut(s, ".")
	for kind, names := range kindNames {
		if regexp.MustCompile(`(?i)^(` + names + `)$`).MatchString(s) {
			return kind
		}
	}
	if strings.EqualFold(s, "pod") || strings.EqualFold(s, "pods") || strings.EqualFold(s, "po") {
		return "Pod"
	}
	return upper(strings.TrimSuffix(s, "s"))
}

// podSpec is where a kind keeps its containers.
func podSpec(kind string) string {
	switch kind {
	case "Pod":
		return "spec."
	case "CronJob":
		return "spec.jobTemplate.spec.template.spec."
	}
	return "spec.template.spec."
}

func kubectlValues(args []string) []Value {
	p := parseArgs(args, kubectlTakes)
	if len(p.plain) == 0 {
		return nil
	}
	var out []Value
	set := func(path, v string) { out = append(out, Value{Path: path, New: v}) }
	switch verb := p.plain[0]; {
	case verb == "scale":
		refs, _ := resources(p.plain[1:])
		// scale -f FILE names its resources in the file.
		for _, f := range p.flags["f"] {
			refs = append(refs, resourcesIn(f)...)
		}
		for _, f := range p.flags["filename"] {
			refs = append(refs, resourcesIn(f)...)
		}
		if n := p.flag("replicas"); n != "" {
			for _, r := range refs {
				set(r[0]+"/"+r[1]+"/spec.replicas", n)
			}
		}
	case verb == "set" && len(p.plain) > 1 && p.plain[1] == "image":
		refs, pairs := resources(p.plain[2:])
		for _, r := range refs {
			for _, pair := range pairs {
				if c, img, ok := strings.Cut(pair, "="); ok {
					set(r[0]+"/"+r[1]+"/"+podSpec(r[0])+"containers["+c+"].image", img)
				}
			}
		}
	case verb == "set" && len(p.plain) > 1 && p.plain[1] == "env":
		refs, pairs := resources(p.plain[2:])
		c := p.flag("c", "containers")
		if c == "" {
			c = "*"
		}
		for _, r := range refs {
			for _, pair := range pairs {
				path := func(k string) string {
					return r[0] + "/" + r[1] + "/" + podSpec(r[0]) + "containers[" + c + "].env[" + k + "].value"
				}
				if k, v, ok := strings.Cut(pair, "="); ok {
					set(path(k), v)
				} else if k, ok := strings.CutSuffix(pair, "-"); ok {
					set(path(k), "")
				}
			}
		}
	case verb == "set" && len(p.plain) > 1 && p.plain[1] == "resources":
		refs, _ := resources(p.plain[2:])
		c := p.flag("c", "containers")
		if c == "" {
			c = "*"
		}
		for _, r := range refs {
			for _, kind := range []string{"limits", "requests"} {
				for _, list := range p.flags[kind] {
					for _, pair := range strings.Split(list, ",") {
						if res, q, ok := strings.Cut(pair, "="); ok {
							set(r[0]+"/"+r[1]+"/"+podSpec(r[0])+"containers["+c+"].resources."+kind+"."+res, q)
						}
					}
				}
			}
		}
	case verb == "label" || verb == "annotate":
		field := "labels"
		if verb == "annotate" {
			field = "annotations"
		}
		refs, pairs := resources(p.plain[1:])
		for _, r := range refs {
			for _, pair := range pairs {
				if k, v, ok := strings.Cut(pair, "="); ok {
					set(r[0]+"/"+r[1]+"/metadata."+field+"."+quoteKey(k), v)
				} else if k, ok := strings.CutSuffix(pair, "-"); ok {
					set(r[0]+"/"+r[1]+"/metadata."+field+"."+quoteKey(k), "")
				}
			}
		}
	case verb == "patch":
		refs, _ := resources(p.plain[1:])
		doc := p.flag("p", "patch")
		for _, r := range refs {
			out = append(out, patchValues(r[0]+"/"+r[1]+"/", doc, p.flag("type") == "json")...)
		}
	}
	return out
}

// patchValues reads a patch given inline, YAML or JSON, or a JSON patch's
// operations, as the values it sets.
func patchValues(prefix, doc string, jsonPatch bool) []Value {
	if strings.TrimSpace(doc) == "" {
		return nil
	}
	flat := map[string]string{}
	if jsonPatch {
		var ops []struct {
			Op    string `json:"op"`
			Path  string `json:"path"`
			Value any    `json:"value"`
		}
		if json.Unmarshal([]byte(doc), &ops) != nil {
			return nil
		}
		for _, op := range ops {
			var parts []string
			for _, s := range strings.Split(strings.TrimPrefix(op.Path, "/"), "/") {
				s = strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
				parts = append(parts, quoteKey(s))
			}
			path := strings.Join(parts, ".")
			switch op.Op {
			case "add", "replace":
				flatten(prefix+path, op.Value, flat)
			case "remove":
				flat[prefix+path] = ""
			}
		}
	} else {
		var v any
		if yaml.Unmarshal([]byte(doc), &v) != nil {
			return nil
		}
		if _, ok := v.(map[string]any); !ok {
			return nil
		}
		flatten(prefix, v, flat)
	}
	// An item of a list is named by its name: containers[api].name is how the
	// patch says which item, not a value it sets.
	for k, v := range flat {
		if strings.HasSuffix(k, "["+v+"].name") {
			delete(flat, k)
		}
	}
	keys := make([]string, 0, len(flat))
	for k := range flat {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []Value
	for _, k := range keys {
		out = append(out, Value{Path: k, New: flat[k]})
	}
	return out
}

var helmTakes = map[string]bool{"n": true, "namespace": true, "kube-context": true, "kubeconfig": true, "f": true, "values": true,
	"set": true, "set-string": true, "set-json": true, "set-file": true, "set-literal": true, "version": true, "timeout": true,
	"repo": true, "username": true, "password": true, "description": true, "post-renderer": true, "post-renderer-args": true,
	"o": true, "output": true, "history-max": true, "ca-file": true, "cert-file": true, "key-file": true, "keyring": true}

// helmValues reads --set and its kin on helm install and upgrade, as values of
// the release: Release/api/replicaCount.
func helmValues(args []string) []Value {
	p := parseArgs(args, helmTakes)
	if len(p.plain) < 2 || (p.plain[0] != "install" && p.plain[0] != "upgrade") {
		return nil
	}
	// With --generate-name, the release is named when it is made.
	if p.flags["generate-name"] != nil {
		return nil
	}
	release := p.plain[1]
	var out []Value
	for _, f := range []string{"set", "set-string", "set-literal", "set-json"} {
		for _, list := range p.flags[f] {
			pairs := []string{list}
			if f != "set-literal" && f != "set-json" {
				pairs = splitUnescaped(list, ',')
			}
			for _, pair := range pairs {
				if k, v, ok := strings.Cut(pair, "="); ok {
					out = append(out, Value{Path: "Release/" + release + "/" + k, New: v})
				}
			}
		}
	}
	return out
}

// splitUnescaped splits at a separator not escaped with a backslash, as helm
// reads --set a=1,b=2.
func splitUnescaped(s string, sep byte) []string {
	var out []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && i+1 < len(s):
			cur.WriteByte(s[i+1])
			i++
		case s[i] == sep:
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(s[i])
		}
	}
	return append(out, cur.String())
}

var nvkectlTakes = map[string]bool{"cluster": true, "c": true, "patch": true, "p": true, "patch-file": true, "f": true, "filename": true,
	"kubeconfig": true, "context": true, "o": true, "output": true, "n": true, "namespace": true, "site": true}

// nvkectlValues reads nvkectl patch, whose --patch is a YAML document of the
// fields it changes: nvkectl patch nodepool gpu --cluster c1 --patch
// 'desiredNodeCount: 5' sets NodePool/c1:gpu/desiredNodeCount to 5.
func nvkectlValues(args []string) []Value {
	p := parseArgs(args, nvkectlTakes)
	if len(p.plain) < 3 || p.plain[0] != "patch" {
		return nil
	}
	kind := map[string]string{"cluster": "Cluster", "nodepool": "NodePool"}[p.plain[1]]
	if kind == "" {
		return nil
	}
	name := p.plain[2]
	if kind == "NodePool" {
		name = poolName(p.flag("cluster", "c"), name)
	}
	return patchValues(kind+"/"+name+"/", p.flag("patch", "p"), false)
}

// shellWords splits a command into its words as a shell does for quotes:
// 'a b' and "a b" are one word, without their quotes. Variables and
// substitutions are left as they are written.
func shellWords(s string) []string {
	var out []string
	var cur strings.Builder
	in, quote := false, byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else if c == '\\' && quote == '"' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
			} else {
				cur.WriteByte(c)
			}
		case c == '\'' || c == '"':
			quote, in = c, true
		case c == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
			in = true
		case c == ' ' || c == '\t' || c == '\n':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteByte(c)
			in = true
		}
	}
	if in {
		out = append(out, cur.String())
	}
	return out
}

// resourcesIn reads the Kubernetes resources a manifest names, each as its
// kind and name, from a file the command was given, relative to the folder
// the command ran in. A file it cannot read names none.
func resourcesIn(path string) [][2]string {
	data, err := os.ReadFile(path)
	if err != nil || len(data) > maxFile {
		return nil
	}
	values, ok := Flat(path, data)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	var out [][2]string
	for k := range values {
		parts := strings.SplitN(k, "/", 3)
		if len(parts) == 3 && !seen[parts[0]+"/"+parts[1]] {
			seen[parts[0]+"/"+parts[1]] = true
			out = append(out, [2]string{parts[0], parts[1]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0]+out[i][1] < out[j][0]+out[j][1] })
	return out
}

var cubTakes = map[string]bool{"space": true, "unit": true, "variant": true, "change-desc": true, "toolchain": true, "context": true,
	"component": true, "description": true, "in-scope-space": true, "change-workflow": true, "note": true, "where": true, "from": true,
	"dir": true, "restart": true, "timer": true, "agent": true, "aborted-reason": true, "o": true, "output": true}

// cubValues reads the values a cub command sets in the hub from its arguments:
// cub mini set COMPONENT KEY=VALUE, with --change-desc as the reason, and cub
// function set with set-string-path and the like, or set-replicas.
func cubValues(args []string) []Value {
	p := parseArgs(args, cubTakes)
	reason := p.flag("change-desc")
	if len(p.plain) < 2 {
		return nil
	}
	var vs []Value
	switch p.plain[0] + " " + p.plain[1] {
	case "mini set":
		if len(p.plain) < 4 {
			return nil
		}
		rest := p.plain[3:]
		// The function form: set-string-path RESOURCE-TYPE PATH VALUE, or PATH VALUE.
		if f := rest[0]; strings.HasPrefix(f, "set-") && strings.HasSuffix(f, "-path") {
			switch len(rest) {
			case 4:
				return []Value{{Path: rest[2], New: rest[3], Reason: reason}}
			case 3:
				return []Value{{Path: rest[1], New: rest[2], Reason: reason}}
			}
			return nil
		}
		if len(rest) == 2 && !strings.Contains(rest[0], "=") {
			return []Value{{Path: rest[0], New: rest[1], Reason: reason}}
		}
		for _, kv := range rest {
			if k, v, ok := strings.Cut(kv, "="); ok {
				vs = append(vs, Value{Path: k, New: v, Reason: reason})
			}
		}
	case "function set", "function do":
		for i := 2; i < len(p.plain); i++ {
			f := p.plain[i]
			switch {
			case strings.HasPrefix(f, "set-") && strings.HasSuffix(f, "-path") && i+3 < len(p.plain):
				// set-string-path RESOURCE-TYPE PATH VALUE, as the hub wants it
				return []Value{{Path: p.plain[i+2], New: p.plain[i+3], Reason: reason}}
			case strings.HasPrefix(f, "set-") && strings.HasSuffix(f, "-path") && i+2 < len(p.plain):
				return []Value{{Path: p.plain[i+1], New: p.plain[i+2], Reason: reason}}
			case f == "set-replicas" && i+1 < len(p.plain):
				return []Value{{Path: "replicas", New: p.plain[i+1], Reason: reason}}
			}
		}
	}
	return vs
}
