package journal

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// NVKE, NVIDIA's Kubernetes engine, keeps clusters and node pools as objects
// behind a REST API. They are written as request files with no apiVersion or
// kind, given to nvkectl or sent with curl. Their values are named as nvkectl
// patch names them, Cluster/NAME/FIELD and NodePool/CLUSTER:NAME/FIELD, so that
// why desiredNodeCount finds a change made in a file, by nvkectl and by curl
// alike. A node pool's name is only unique within its cluster: two clusters
// may each have a pool called worker.
//
// The API names a pool's cluster by its ID, where nvkectl and the files name
// it by its name. Which name an ID stands for is learned from what NVKE
// prints, and kept beside the records; a cluster not yet seen keeps its ID.

// nvkeNames are the names learned from NVKE's answers.
type nvkeNames struct {
	Clusters map[string]string `json:"clusters"` // cluster ID -> cluster name
	Pools    map[string]string `json:"pools"`    // node pool ID -> its cluster's name
}

func nvkeNamesFile() string { return filepath.Join(Dir(), "nvke-names.json") }

func loadNVKENames() nvkeNames {
	n := nvkeNames{Clusters: map[string]string{}, Pools: map[string]string{}}
	if data, err := os.ReadFile(nvkeNamesFile()); err == nil {
		_ = json.Unmarshal(data, &n)
	}
	if n.Clusters == nil {
		n.Clusters = map[string]string{}
	}
	if n.Pools == nil {
		n.Pools = map[string]string{}
	}
	return n
}

// cluster is the name of the cluster an ID stands for, or the ID itself.
func (n nvkeNames) cluster(id string) string {
	if name := n.Clusters[id]; name != "" {
		return name
	}
	return id
}

// poolOf is the name of the cluster a node pool is in: from its clusterID, or
// from the pool's own ID.
func (n nvkeNames) poolOf(poolID, clusterID string) string {
	if clusterID != "" {
		return n.cluster(clusterID)
	}
	return n.Pools[poolID]
}

// poolName names a node pool within its cluster, as CLUSTER:POOL.
func poolName(cluster, pool string) string {
	if cluster == "" {
		return pool
	}
	return cluster + ":" + pool
}

// nvkeObjects are the JSON objects in what a command printed, those nested in
// a list or under items, nodePools, clusters or data included.
func nvkeObjects(stdout string) []map[string]any {
	const most = 1 << 20
	if len(stdout) > most {
		stdout = stdout[:most]
	}
	var out []map[string]any
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case []any:
			for _, x := range t {
				walk(x)
			}
		case map[string]any:
			out = append(out, t)
			for _, k := range []string{"items", "nodePools", "clusters", "data"} {
				if x, ok := t[k]; ok {
					walk(x)
				}
			}
		}
	}
	for i := strings.IndexAny(stdout, "{["); i >= 0 && i < len(stdout); {
		dec := json.NewDecoder(strings.NewReader(stdout[i:]))
		var v any
		if dec.Decode(&v) == nil {
			walk(v)
			i += int(dec.InputOffset())
		} else {
			i++
		}
		next := strings.IndexAny(stdout[i:], "{[")
		if next < 0 {
			break
		}
		i += next
	}
	return out
}

// nvkeAsked reads what a command line asked NVKE for: the cluster it names,
// with nvkectl's --cluster or the API's ?clusterName=, and whether it lists
// clusters with nvkectl get clusters.
func nvkeAsked(line string) (cluster string, clusters bool) {
	for _, part := range commandsOf(line) {
		words := unwrap(shellWords(strings.TrimSpace(part)))
		if len(words) == 0 {
			continue
		}
		switch filepath.Base(words[0]) {
		case "curl":
			for _, w := range words[1:] {
				if u, err := url.Parse(w); err == nil && strings.Contains(u.Path, "/api/") {
					if c := u.Query().Get("clusterName"); c != "" {
						cluster = c
					}
				}
			}
		case "nvkectl":
			p := parseArgs(words[1:], nvkectlTakes)
			if c := p.flag("cluster", "c"); c != "" {
				cluster = c
			}
			if len(p.plain) >= 2 && p.plain[0] == "get" && strings.HasPrefix(p.plain[1], "cluster") {
				clusters = true
			}
		}
	}
	return cluster, clusters
}

// learnNVKE keeps the cluster names a command's output gives for IDs: from
// nvkectl get clusters, as a table or JSON; from the API's clusters; from node
// pools listed for a cluster named in the request, as ?clusterName= or
// nvkectl's --cluster; and from nvkectl's table of node pools, whose CLUSTER
// column names each pool's cluster.
func learnNVKE(line, stdout string) {
	if stdout == "" || !(strings.Contains(line, "nvkectl") || strings.Contains(line, "/api/")) {
		return
	}
	n := loadNVKENames()
	changed := false
	set := func(m map[string]string, k, v string) {
		if k != "" && v != "" && !strings.ContainsAny(v, "/:") && m[k] != v {
			m[k] = v
			changed = true
		}
	}
	named, clusters := nvkeAsked(line)
	for _, o := range nvkeObjects(stdout) {
		id, _ := o["id"].(string)
		name, _ := o["name"].(string)
		cid, _ := o["clusterID"].(string)
		_, pool := o["desiredNodeCount"]
		_, cluster := o["controlPlaneKubernetesVersion"]
		switch {
		case cluster:
			set(n.Clusters, id, name)
		case pool && cid != "":
			set(n.Clusters, cid, named)
			if c := n.Clusters[cid]; c != "" {
				set(n.Pools, id, c)
			}
		}
	}
	// nvkectl's tables: columns start where their headings do.
	var cols map[string]int
	for _, l := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(l, "NAME ") {
			cols = map[string]int{}
			for _, h := range []string{"NAME", "CLUSTER", "ID"} {
				if i := regexp.MustCompile(`(^|\s)` + h + `(\s|$)`).FindStringIndex(l); i != nil {
					cols[h] = i[0]
					if i[0] > 0 {
						cols[h]++
					}
				}
			}
			continue
		}
		at := func(h string) string {
			i, ok := cols[h]
			if !ok || i >= len(l) {
				return ""
			}
			f := strings.Fields(l[i:])
			if len(f) == 0 {
				return ""
			}
			return f[0]
		}
		if cols == nil || at("ID") == "" {
			continue
		}
		if _, ok := cols["CLUSTER"]; ok {
			set(n.Pools, at("ID"), at("CLUSTER"))
		} else if clusters {
			set(n.Clusters, at("ID"), at("NAME"))
		}
	}
	if !changed {
		return
	}
	data, err := json.Marshal(n)
	if err != nil {
		return
	}
	_ = os.MkdirAll(Dir(), 0o700)
	tmp := nvkeNamesFile() + "." + strconv.Itoa(os.Getpid())
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, nvkeNamesFile())
	}
}

// nvkeRequest says which NVKE request a document is, by the fields only that
// request has: "cluster", "nodepool" or "".
func nvkeRequest(m map[string]any) string {
	if _, k := m["kind"]; k {
		return ""
	}
	has := func(k string) bool { _, ok := m[k]; return ok }
	switch {
	case has("controlPlaneKubernetesVersion") && has("etcdEncrypted"):
		return "cluster"
	case has("desiredNodeCount") && has("clusterID"):
		return "nodepool"
	}
	return ""
}

// nvkeFields says whether a file looks like an NVKE request, by the fields
// that only such a request has.
func nvkeFields(data []byte) bool {
	has := func(k string) bool { return bytes.Contains(data, []byte(k)) }
	return !has("apiVersion") && (has("controlPlaneKubernetesVersion") && has("etcdEncrypted") || has("desiredNodeCount") && has("clusterID"))
}

// flattenNVKE names an NVKE request's values. A cluster request's node pools
// are named as node pools, within the cluster, so a pool's desiredNodeCount has
// the same name in the cluster's file as in the pool's own.
func flattenNVKE(m map[string]any, out map[string]string) bool {
	name, _ := m["name"].(string)
	switch nvkeRequest(m) {
	case "cluster":
		rest := map[string]any{}
		for k, v := range m {
			if k != "nodePools" {
				rest[k] = v
			}
		}
		flatten("Cluster/"+name+"/", rest, out)
		pools, _ := m["nodePools"].([]any)
		for i, p := range pools {
			pm, ok := p.(map[string]any)
			if !ok {
				continue
			}
			pn, _ := pm["name"].(string)
			if pn == "" {
				pn = strconv.Itoa(i)
			}
			flatten("NodePool/"+poolName(name, pn)+"/", pm, out)
		}
		return true
	case "nodepool":
		cid, _ := m["clusterID"].(string)
		flatten("NodePool/"+poolName(loadNVKENames().cluster(cid), name)+"/", m, out)
		return true
	}
	return false
}

// The REST paths whose writes change an NVKE cluster or node pool.
var nvkePath = regexp.MustCompile(`/api/(clusters|nodePools)(?:/([^/?#]+))?/?$`)

// curlCommand reads a curl command that writes to NVKE's REST API: its method,
// where it went, and the values its JSON body sets. A curl that only reads, or
// goes anywhere else, is not a command that changes configuration, and is left
// out. The Authorization header, and a user and password given with -u, are
// never kept.
func curlCommand(words []string) (Command, bool) {
	method, rawURL, body := "", "", ""
	data := false
	for i := 1; i < len(words); i++ {
		w := words[i]
		next := func() string {
			if i+1 < len(words) {
				i++
				return words[i]
			}
			return ""
		}
		switch {
		case w == "-X" || w == "--request":
			method = strings.ToUpper(next())
		case strings.HasPrefix(w, "-X") && len(w) > 2:
			method = strings.ToUpper(w[2:])
		case w == "-d" || w == "--data" || w == "--data-raw" || w == "--data-binary" || w == "--json":
			body, data = next(), true
		case strings.HasPrefix(w, "--data=") || strings.HasPrefix(w, "--json="):
			_, body, _ = strings.Cut(w, "=")
			data = true
		case w == "-H" || w == "--header" || w == "--expand-header" || w == "--variable" || w == "-u" || w == "--user" || w == "-o" || w == "--output" || w == "-w" || w == "--write-out":
			next()
		case strings.HasPrefix(w, "http://") || strings.HasPrefix(w, "https://"):
			rawURL = w
		case !strings.HasPrefix(w, "-") && rawURL == "" && strings.Contains(w, "/api/"):
			rawURL = w
		}
	}
	if method == "" {
		if data {
			method = "POST"
		} else {
			method = "GET"
		}
	}
	u, err := url.Parse(rawURL)
	if err != nil || rawURL == "" {
		return Command{}, false
	}
	m := nvkePath.FindStringSubmatch(u.Path)
	if m == nil || method == "GET" || method == "HEAD" {
		return Command{}, false
	}
	c := Command{Tool: "curl", Command: curlShown(words), Target: u.Host, Changes: true}
	kind := map[string]string{"clusters": "Cluster", "nodePools": "NodePool"}[m[1]]
	var doc map[string]any
	if body != "" && !strings.HasPrefix(body, "@") && json.Unmarshal([]byte(body), &doc) == nil {
		id := m[2]
		if id == "" {
			id, _ = doc["name"].(string)
		}
		vals := map[string]string{}
		if method == "POST" && m[2] == "" && nvkeRequest(doc) != "" {
			flattenNVKE(doc, vals)
		} else {
			flatten(kind+"/"+id+"/", doc, vals)
		}
		for _, v := range Compare(map[string]string{}, vals) {
			c.Values = append(c.Values, v)
		}
	}
	if method == "DELETE" {
		c.Values = nil
	}
	return c, true
}

// curlShown is the command as it is kept: what a header such as
// Authorization carries, and a user and password given with -u, left out.
func curlShown(words []string) string {
	var out []string
	for i := 0; i < len(words); i++ {
		w := words[i]
		switch {
		case (w == "-H" || w == "--header" || w == "--expand-header") && i+1 < len(words):
			name, _, _ := strings.Cut(words[i+1], ":")
			if Secret(strings.ToLower(name)) || strings.EqualFold(name, "cookie") {
				out = append(out, w, "'"+name+": "+credential+"'")
			} else {
				out = append(out, w, "'"+words[i+1]+"'")
			}
			i++
		case (w == "-u" || w == "--user") && i+1 < len(words):
			out = append(out, w, credential)
			i++
		case strings.Contains(w, " ") || strings.Contains(w, "{"):
			out = append(out, "'"+w+"'")
		default:
			out = append(out, w)
		}
	}
	return scrub(strings.Join(out, " "), nil)
}

// nvkeNamed names the values of a curl to NVKE's API by the object's name, as
// its files and nvkectl name them, in place of the ID in the request's path:
// a cluster by its name, a node pool by its cluster's and its own. NVKE
// answers a write with the object, so the name is read from what the command
// printed: an object there whose id is the one in the path. Without one, as
// when the answer went to a file or through jq, a cluster's name is the one
// learned for its ID, and a node pool keeps its ID.
func nvkeNamed(c *Command, stdout string) {
	if c.Tool != "curl" || len(c.Values) == 0 {
		return
	}
	known := loadNVKENames()
	names := map[string]string{} // id -> name
	for _, o := range nvkeObjects(stdout) {
		id, _ := o["id"].(string)
		name, _ := o["name"].(string)
		if id == "" || name == "" || strings.ContainsAny(name, "/:") {
			continue
		}
		if _, pool := o["desiredNodeCount"]; pool {
			cid, _ := o["clusterID"].(string)
			name = poolName(known.poolOf(id, cid), name)
		}
		names[id] = name
	}
	for k, v := range c.Values {
		kind, rest, ok := strings.Cut(v.Path, "/")
		if !ok || (kind != "Cluster" && kind != "NodePool") {
			continue
		}
		id, field, ok := strings.Cut(rest, "/")
		name := names[id]
		if name == "" && kind == "Cluster" && known.Clusters[id] != "" {
			name = known.Clusters[id]
		}
		if ok && name != "" {
			c.Values[k].Path = kind + "/" + name + "/" + field
		}
	}
}

// nvkectlSite names where an nvkectl command went: the host of its site's
// URL, as a curl to the same API is named, so that why shows a value set both
// ways as one. The site is the one given with --site, or nvkectl's current
// one, read from its configuration file.
func nvkectlSite(site string) string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".config")
	}
	data, err := os.ReadFile(filepath.Join(dir, "nvkectl", "config.yaml"))
	if err != nil {
		return ""
	}
	var cfg struct {
		Sites map[string]struct {
			URL string `yaml:"url"`
		} `yaml:"sites"`
		Current string `yaml:"current-site"`
	}
	if yaml.Unmarshal(data, &cfg) != nil {
		return ""
	}
	if site == "" {
		site = cfg.Current
	}
	if u, err := url.Parse(cfg.Sites[site].URL); err == nil && u.Host != "" {
		return u.Host
	}
	return ""
}

// valuesOn says whether a command set a value of the object a prefix such as
// NodePool/gpu/ names.
func valuesOn(c Command, prefix string) bool {
	for _, v := range c.Values {
		if strings.HasPrefix(v.Path, prefix) {
			return true
		}
	}
	return false
}

// nvkeLookedUp names the NVKE objects a command looked at, as
// NodePool/CLUSTER:NAME and Cluster/NAME: those nvkectl get names, and those in
// what it printed, a table of nvkectl's or the JSON of NVKE's API, so that an
// agent that looks at a node pool is given what earlier sessions changed on it.
func nvkeLookedUp(line, stdout string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(kind, name string) {
		if name != "" && !strings.Contains(name, "/") && !seen[kind+"/"+name] {
			seen[kind+"/"+name] = true
			out = append(out, kind+"/"+name)
		}
	}
	kinds := map[string]string{"nodepool": "NodePool", "nodepools": "NodePool", "cluster": "Cluster", "clusters": "Cluster"}
	known := loadNVKENames()
	named, _ := nvkeAsked(line)
	api := false
	for _, part := range commandsOf(line) {
		words := unwrap(shellWords(strings.TrimSpace(part)))
		if len(words) == 0 {
			continue
		}
		switch filepath.Base(words[0]) {
		case "curl":
			for _, w := range words[1:] {
				if u, err := url.Parse(w); err == nil && regexp.MustCompile(`/api/(clusters|nodePools)\b`).MatchString(u.Path) {
					api = true
				}
			}
		case "nvkectl":
			p := parseArgs(words[1:], nvkectlTakes)
			if len(p.plain) < 2 || p.plain[0] != "get" || kinds[p.plain[1]] == "" {
				continue
			}
			kind := kinds[p.plain[1]]
			cluster := p.flag("cluster", "c")
			for _, n := range p.plain[2:] {
				if kind == "NodePool" {
					n = poolName(cluster, n)
				}
				add(kind, n)
			}
			if len(p.plain) == 2 {
				// A table: the names are its first column, and a node pool's
				// cluster is in its CLUSTER column.
				header, at := false, -1
				for _, l := range strings.Split(stdout, "\n") {
					f := strings.Fields(l)
					switch {
					case len(f) > 0 && f[0] == "NAME":
						header, at = true, strings.Index(l, " CLUSTER ")
						if at >= 0 {
							at++
						}
					case header && len(f) > 0:
						name := f[0]
						if kind == "NodePool" {
							c := cluster
							if at > 0 && at < len(l) {
								if cf := strings.Fields(l[at:]); len(cf) > 0 {
									c = cf[0]
								}
							}
							name = poolName(c, name)
						}
						add(kind, name)
					}
				}
			}
			api = true
		}
	}
	if !api {
		return out
	}
	// JSON, from the API or nvkectl -o json: a node pool or a cluster by the
	// fields only it has.
	for _, o := range nvkeObjects(stdout) {
		name, _ := o["name"].(string)
		_, pool := o["desiredNodeCount"]
		_, cluster := o["controlPlaneKubernetesVersion"]
		switch {
		case pool && !strings.Contains(name, ":"):
			id, _ := o["id"].(string)
			cid, _ := o["clusterID"].(string)
			c := known.poolOf(id, cid)
			if named != "" && (c == "" || c == cid) {
				c = named
			}
			add("NodePool", poolName(c, name))
		case cluster:
			add("Cluster", name)
		}
	}
	return out
}
