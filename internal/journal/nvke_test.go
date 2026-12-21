package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// NVKE's request files have no apiVersion or kind; their values are named as
// nvkectl patch names them, the cluster's node pools as node pools.
func TestNVKERequestFiles(t *testing.T) {
	cluster := []byte(`name: c1
controlPlaneKubernetesVersion: "1.34.0"
etcdEncrypted: true
nodePools:
  - name: gpu
    desiredNodeCount: 4
    nodeNamePrefix: gpu
`)
	if k := Kind("cli/examples/cluster.yaml", cluster); k != "NVKE request" {
		t.Errorf("kind: %q", k)
	}
	got, ok := Flat("cluster.yaml", cluster)
	if !ok || got["Cluster/c1/controlPlaneKubernetesVersion"] != "1.34.0" || got["NodePool/c1:gpu/desiredNodeCount"] != "4" || got["Cluster/c1/etcdEncrypted"] != "true" {
		t.Errorf("cluster request: %v", got)
	}
	for k := range got {
		if strings.Contains(k, "nodePools") {
			t.Errorf("a node pool named inside the cluster: %s", k)
		}
	}
	// A node pool's own request names its cluster by ID: the cluster's name
	// once it has been seen, and the ID until then.
	t.Setenv("CUB_CONFIG", t.TempDir())
	pool := []byte(`{"name": "gpu", "clusterID": "d8c9", "desiredNodeCount": 6}`)
	if got, _ := Flat("nodepool.json", pool); got["NodePool/d8c9:gpu/desiredNodeCount"] != "6" {
		t.Errorf("node pool request, its cluster not seen: %v", got)
	}
	learnNVKE("nvkectl get clusters", "NAME   KUBERNETES VERSION   STATUS        ID     AGE\nc1     1.34.8               Provisioned   d8c9   2h\n")
	if got, _ := Flat("nodepool.json", pool); got["NodePool/c1:gpu/desiredNodeCount"] != "6" {
		t.Errorf("node pool request: %v", got)
	}
	before, after := cluster, []byte(strings.Replace(string(cluster), "desiredNodeCount: 4", "desiredNodeCount: 8", 1))
	if vs, ok := Diff("cluster.yaml", before, after); !ok || len(vs) != 1 || vs[0].Path != "NodePool/c1:gpu/desiredNodeCount" || vs[0].New != "8" {
		t.Errorf("diff: %v", vs)
	}
	// A Kubernetes resource is not mistaken for one.
	k8s := []byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x}\ndata: {desiredNodeCount: \"1\", clusterID: c}\n")
	if Kind("cm.yaml", k8s) != "Kubernetes" {
		t.Errorf("a ConfigMap read as an NVKE request")
	}
}

// A curl that writes to NVKE's API is a command that changes configuration,
// with the values its body sets; reads, and other APIs, are not; the
// credentials it carries are never kept.
func TestNVKECurl(t *testing.T) {
	cs := Commands(`curl -s -X PATCH http://localhost:30080/api/nodePools/7f3c -H 'Authorization: Bearer s3cr3t-token-value' -H 'Content-Type: application/json' -d '{"desiredNodeCount": 5}'`)
	if len(cs) != 1 || cs[0].Tool != "curl" || !cs[0].Changes || cs[0].Target != "localhost:30080" {
		t.Fatalf("PATCH: %+v", cs)
	}
	if len(cs[0].Values) != 1 || cs[0].Values[0].Path != "NodePool/7f3c/desiredNodeCount" || cs[0].Values[0].New != "5" {
		t.Errorf("values: %+v", cs[0].Values)
	}
	if strings.Contains(cs[0].Command, "s3cr3t") || !strings.Contains(cs[0].Command, "Authorization: "+credential) || !strings.Contains(cs[0].Command, "Content-Type: application/json") {
		t.Errorf("command kept as: %s", cs[0].Command)
	}

	body := `{"name":"c2","controlPlaneKubernetesVersion":"1.34.0","etcdEncrypted":true,"nodePools":[{"name":"cpu","desiredNodeCount":2}]}`
	cs = Commands(`curl -u admin:hunter22 --json '` + body + `' https://nvke.example.com/api/clusters`)
	if len(cs) != 1 || !cs[0].Changes || strings.Contains(cs[0].Command, "hunter22") {
		t.Fatalf("POST: %+v", cs)
	}
	paths := map[string]string{}
	for _, v := range cs[0].Values {
		paths[v.Path] = v.New
	}
	if paths["Cluster/c2/controlPlaneKubernetesVersion"] != "1.34.0" || paths["NodePool/c2:cpu/desiredNodeCount"] != "2" {
		t.Errorf("POST values: %v", paths)
	}

	for _, line := range []string{
		`curl http://localhost:30080/api/clusters`,
		`curl -X GET http://localhost:30080/api/nodePools/7f3c`,
		`curl -X POST https://example.com/api/orders -d '{"n": 1}'`,
	} {
		if cs := Commands(line); len(cs) != 0 {
			t.Errorf("%s: recorded as %+v", line, cs)
		}
	}
	cs = Commands(`curl -X PATCH http://localhost:30080/api/nodePools/7f3c --expand-header 'Authorization: Bearer lit3ral-t0ken' -d '{"desiredNodeCount": 6}'`)
	if len(cs) != 1 || strings.Contains(cs[0].Command, "lit3ral") {
		t.Errorf("--expand-header kept as: %+v", cs)
	}
	if cs := Commands(`curl -X DELETE http://localhost:30080/api/nodePools/7f3c`); len(cs) != 1 || !cs[0].Changes || len(cs[0].Values) != 0 {
		t.Errorf("DELETE: %+v", cs)
	}
}

// NVKE's API names a node pool by its ID, its files and nvkectl by its name.
// The answer to a write carries both, so a curl's values are named by the
// name, and why finds them with the file's and nvkectl's.
func TestNVKECurlNamedFromAnswer(t *testing.T) {
	line := `curl -s -X PATCH http://localhost:8080/api/nodePools/7f3c0b1e-0000-4000-8000-000000000001 -H 'Authorization: Bearer t0k' -d '{"desiredNodeCount": 6}'`
	answer := `{"id":"7f3c0b1e-0000-4000-8000-000000000001","clusterID":"c1","name":"gpu","desiredNodeCount":6,"nodeLabels":{"a":"b"}}`
	for _, stdout := range []string{answer, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n\r\n" + answer + "\n200"} {
		cs := Commands(line)
		if len(cs) != 1 {
			t.Fatalf("commands: %+v", cs)
		}
		nvkeNamed(&cs[0], stdout)
		if len(cs[0].Values) != 1 || cs[0].Values[0].Path != "NodePool/c1:gpu/desiredNodeCount" {
			t.Errorf("from %q: %+v", stdout, cs[0].Values)
		}
	}
	// No answer, an answer for another object, or one that is not JSON: the
	// ID stays.
	for _, stdout := range []string{"", `{"id":"other","name":"cpu"}`, "Accepted", "{not json"} {
		cs := Commands(line)
		nvkeNamed(&cs[0], stdout)
		if cs[0].Values[0].Path != "NodePool/7f3c0b1e-0000-4000-8000-000000000001/desiredNodeCount" {
			t.Errorf("from %q: %+v", stdout, cs[0].Values)
		}
	}
}

// Through the hook: a curl's answer, as Claude Code gives it, names the pool,
// so why shows the curl and an nvkectl patch as one value.
func TestNVKECurlNamedInHook(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	_ = os.MkdirAll(filepath.Join(xdg, "nvkectl"), 0o700)
	_ = os.WriteFile(filepath.Join(xdg, "nvkectl", "config.yaml"), []byte("sites:\n  local:\n    url: http://localhost:8080\n    kubeconfig: /x\ncurrent-site: local\n"), 0o600)
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "nvke1", proj
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "more GPUs for training"})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash",
		"tool_input":    map[string]any{"command": `curl -s -X PATCH http://localhost:8080/api/nodePools/7f3c -H 'Authorization: Bearer t0ken-v4lue' -d '{"desiredNodeCount": 6}'`},
		"tool_response": map[string]any{"stdout": `{"id":"7f3c","name":"gpu","clusterID":"c1","desiredNodeCount":6}`}})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": `nvkectl patch nodepool gpu --cluster c1 --patch 'desiredNodeCount: 4'`}})
	var out bytes.Buffer
	if err := Changes([]string{"--dir", proj, "--why", "desiredNodeCount"}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.Count(got, "NodePool/c1:gpu/desiredNodeCount, set by a command on localhost:8080") != 1 || strings.Contains(got, "7f3c/") || !strings.Contains(got, "nvkectl patch") || !strings.Contains(got, "curl") || strings.Contains(got, "t0ken-v4lue") {
		t.Errorf("why:\n%s", got)
	}
}

// What an agent looked at in NVKE: the node pools nvkectl get names or
// prints, and those in the API's JSON.
func TestNVKELookedUp(t *testing.T) {
	table := "NAME     CLUSTER      DESIRED   K8S VERSION   CP      STATUS   ID\ncp       my-cluster   1         1.34.8        true    Ready    a1\nworker   my-cluster   2         1.34.8        false   Ready    b2\n"
	for _, c := range []struct {
		line, stdout, want string
	}{
		{"nvkectl get nodepools --cluster my-cluster", table, "NodePool/my-cluster:cp NodePool/my-cluster:worker"},
		{"nvkectl get nodepools", table + "worker   my-cluster-2   1         1.34.8        false   Ready    c3\n", "NodePool/my-cluster:cp NodePool/my-cluster:worker NodePool/my-cluster-2:worker"},
		{"nvkectl get nodepool worker -c my-cluster -o json", `{"id":"b2","name":"worker","desiredNodeCount":2,"clusterID":"c"}`, "NodePool/my-cluster:worker"},
		{"curl -s http://localhost:8080/api/nodePools/b2 -H 'Authorization: Bearer x'", `{"id":"b2","name":"worker","desiredNodeCount":2}`, "NodePool/worker"},
		{"curl -s 'http://localhost:8080/api/nodePools?clusterName=my-cluster'", `[{"id":"b2","name":"worker","desiredNodeCount":2,"clusterID":"c"}]`, "NodePool/my-cluster:worker"},
		{"curl -s http://localhost:8080/api/clusters", `[{"id":"c","name":"my-cluster","controlPlaneKubernetesVersion":"1.34.8"}]`, "Cluster/my-cluster"},
		{"curl -s https://example.com/api/things", `{"name":"x","desiredNodeCount":1}`, ""},
		{"cat notes.txt", table, ""},
	} {
		if got := strings.Join(nvkeLookedUp(c.line, c.stdout), " "); got != c.want {
			t.Errorf("%s: %q, want %q", c.line, got, c.want)
		}
	}
	if vs := nvkectlValues([]string{"patch", "nodepool", "worker", "-c", "my-cluster", "-p", "desiredNodeCount: 3"}); len(vs) != 1 || vs[0].Path != "NodePool/my-cluster:worker/desiredNodeCount" || vs[0].New != "3" {
		t.Errorf("nvkectl patch with -c and -p: %+v", vs)
	}
}

// An agent that looks at the node pools is given what an earlier session
// changed on one, by curl or by nvkectl.
func TestNVKEHistoryOnRead(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	send := func(session string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = session, proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send("s1", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Our training job needs more GPUs"})
	send("s1", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash",
		"tool_input":    map[string]any{"command": `curl -s "http://localhost:8080/api/nodePools?clusterName=my-cluster" -H "Authorization: Bearer $NVKE_TOKEN"`},
		"tool_response": map[string]any{"stdout": `[{"id":"b2","name":"worker","clusterID":"c","desiredNodeCount":1}]`}})
	send("s1", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash",
		"tool_input":    map[string]any{"command": `curl -s -X PATCH http://localhost:8080/api/nodePools/b2 -H "Authorization: Bearer $NVKE_TOKEN" -d '{"desiredNodeCount": 3}'`},
		"tool_response": map[string]any{"stdout": `{"id":"b2","name":"worker","clusterID":"c","desiredNodeCount":3}`}})
	send("s2", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "The run is over"})
	send("s2", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": `nvkectl patch nodepool worker --cluster my-cluster --patch 'desiredNodeCount: 1'`}})
	send("s3", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Is the pool sized for a 2-node job?"})
	got := send("s3", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash",
		"tool_input":    map[string]any{"command": "nvkectl get nodepools --cluster my-cluster"},
		"tool_response": map[string]any{"stdout": "NAME     CLUSTER      DESIRED   ID\nworker   my-cluster   1         b2\n"}})
	for _, want := range []string{"NodePool/my-cluster:worker", "set to 3", "set to 1", "Our training job needs more GPUs", "The run is over", "nvkectl patch nodepool worker"} {
		if !strings.Contains(got, want) {
			t.Errorf("the history lacks %q:\n%s", want, got)
		}
	}
}

// Two clusters may each have a node pool called worker. A change to one is not
// a change to the other: why shows them apart, and an agent that looks at
// one cluster's pools is not told what was changed on the other's.
func TestNVKEPoolsOfTwoClusters(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	send := func(session string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = session, proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	// As nvkectl prints them.
	clusters := "NAME           KUBERNETES VERSION   CNI              STATUS        ID                                     AGE\n" +
		"my-cluster-2   1.34.8               ovn-kubernetes   Provisioned   13698fca-c35c-4827-ab91-8750d3367697   2h\n" +
		"my-cluster     1.34.8               ovn-kubernetes   Provisioned   d8c92475-bd3a-4707-9487-733e53862ab8   2h\n"
	pools := "NAME     CLUSTER        DESIRED   K8S VERSION   CP      STATUS        ID\n" +
		"worker   my-cluster     1         1.34.8        false   Provisioned   91b2ec70-907a-407f-9afa-24fa772eba5f\n" +
		"worker   my-cluster-2   1         1.34.8        false   Provisioned   af7f3b34-52c6-4a5a-a820-4c1fe5d1f02e\n"
	send("s1", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Training needs a second GPU node on my-cluster"})
	send("s1", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": "nvkectl get clusters"}, "tool_response": map[string]any{"stdout": clusters}})
	send("s1", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": "nvkectl patch nodepool worker --cluster my-cluster --patch 'desiredNodeCount: 2'"}})
	// The API names the pool by its ID; its answer names the cluster by ID.
	send("s2", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Inference on my-cluster-2 needs three nodes"})
	send("s2", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash",
		"tool_input":    map[string]any{"command": `curl -s -X PATCH http://localhost:8080/api/nodePools/af7f3b34-52c6-4a5a-a820-4c1fe5d1f02e -H "Authorization: Bearer $NVKE_TOKEN" -d '{"desiredNodeCount": 3}'`},
		"tool_response": map[string]any{"stdout": `{"id":"af7f3b34-52c6-4a5a-a820-4c1fe5d1f02e","clusterID":"13698fca-c35c-4827-ab91-8750d3367697","name":"worker","desiredNodeCount":3}`}})

	var out bytes.Buffer
	if err := Changes([]string{"--dir", proj, "--why", "desiredNodeCount"}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	one, two := strings.Index(got, "NodePool/my-cluster:worker/desiredNodeCount"), strings.Index(got, "NodePool/my-cluster-2:worker/desiredNodeCount")
	if one < 0 || two < 0 || strings.Contains(got, "NodePool/worker/") || strings.Contains(got, "NodePool/af7f3b34") {
		t.Fatalf("why:\n%s", got)
	}
	// Each value has its own change, and only that one.
	first, second := got[:max(one, two)], got[max(one, two):]
	if one > two {
		first, second = second, first
	}
	if strings.Contains(first, "set to 3") == strings.Contains(first, "set to 2") || strings.Contains(second, "set to 3") == strings.Contains(second, "set to 2") {
		t.Errorf("the two pools' changes mixed:\n%s", got)
	}

	// Looking at my-cluster-2's pools gives its change, not my-cluster's.
	send("s3", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Is my-cluster-2 sized right?"})
	said := send("s3", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": "nvkectl get nodepools --cluster my-cluster-2"}, "tool_response": map[string]any{"stdout": "NAME     CLUSTER        DESIRED   ID\nworker   my-cluster-2   3         af7f3b34-52c6-4a5a-a820-4c1fe5d1f02e\n"}})
	if !strings.Contains(said, "set to 3") || strings.Contains(said, "set to 2") || strings.Contains(said, "second GPU node") {
		t.Errorf("history for my-cluster-2:\n%s", said)
	}
	// And the names were learned from what nvkectl printed.
	n := loadNVKENames()
	if n.Clusters["d8c92475-bd3a-4707-9487-733e53862ab8"] != "my-cluster" || n.Clusters["13698fca-c35c-4827-ab91-8750d3367697"] != "my-cluster-2" {
		t.Errorf("names: %+v", n)
	}
	send("s3", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": "nvkectl get nodepools"}, "tool_response": map[string]any{"stdout": pools}})
	if n := loadNVKENames(); n.Pools["91b2ec70-907a-407f-9afa-24fa772eba5f"] != "my-cluster" || n.Pools["af7f3b34-52c6-4a5a-a820-4c1fe5d1f02e"] != "my-cluster-2" {
		t.Errorf("pools: %+v", n.Pools)
	}
}
