package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCommandValues(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	for line, want := range map[string][]Value{
		"kubectl -n shop scale deploy/api --replicas=5":                                                              {{Path: "Deployment/api/spec.replicas", New: "5"}},
		"kubectl scale --replicas 3 deployment api web":                                                              {{Path: "Deployment/api/spec.replicas", New: "3"}, {Path: "Deployment/web/spec.replicas", New: "3"}},
		"kubectl scale sts/db --replicas=2":                                                                          {{Path: "StatefulSet/db/spec.replicas", New: "2"}},
		"kubectl set image deployment/api api=shop/api:1.4.2":                                                        {{Path: "Deployment/api/spec.template.spec.containers[api].image", New: "shop/api:1.4.2"}},
		"kubectl set image cronjob/report report=r:2":                                                                {{Path: "CronJob/report/spec.jobTemplate.spec.template.spec.containers[report].image", New: "r:2"}},
		"kubectl set env deploy/api -c api LOG_LEVEL=debug":                                                          {{Path: "Deployment/api/spec.template.spec.containers[api].env[LOG_LEVEL].value", New: "debug"}},
		"kubectl set env deploy/api CACHE-":                                                                          {{Path: "Deployment/api/spec.template.spec.containers[*].env[CACHE].value"}},
		"kubectl set env deploy/api DB_PASSWORD=hunter2":                                                             {{Path: "Deployment/api/spec.template.spec.containers[*].env[DB_PASSWORD].value", Hidden: true}},
		"kubectl label deploy/api tier=web":                                                                          {{Path: "Deployment/api/metadata.labels.tier", New: "web"}},
		"kubectl annotate svc api team.example.com/owner=pay":                                                        {{Path: `Service/api/metadata.annotations."team.example.com/owner"`, New: "pay"}},
		`kubectl patch deploy api -p '{"spec":{"replicas":4}}'`:                                                      {{Path: "Deployment/api/spec.replicas", New: "4"}},
		`kubectl patch deploy/api --type=json -p '[{"op":"replace","path":"/spec/replicas","value":6}]'`:             {{Path: "Deployment/api/spec.replicas", New: "6"}},
		`kubectl patch deploy api -p '{"spec":{"template":{"spec":{"containers":[{"name":"api","image":"a:2"}]}}}}'`: {{Path: "Deployment/api/spec.template.spec.containers[api].image", New: "a:2"}},
		"helm upgrade --install api ./chart -n shop --set replicaCount=4,image.tag=1.4":                              {{Path: "Release/api/replicaCount", New: "4"}, {Path: "Release/api/image.tag", New: "1.4"}},
		"helm upgrade api ./chart --set-string 'podLabels.team=pay\\,ops'":                                           {{Path: "Release/api/podLabels.team", New: "pay,ops"}},
		"helm install --generate-name ./chart --set a=1":                                                             nil,
		"helm upgrade api ./chart --set auth.password=s3cret":                                                        {{Path: "Release/api/auth.password", Hidden: true}},
		"nvkectl patch nodepool gpu --cluster c1 --patch 'desiredNodeCount: 5'":                                      {{Path: "NodePool/c1:gpu/desiredNodeCount", New: "5"}},
		`nvkectl patch cluster c1 --patch 'controlPlaneKubernetesVersion: "1.34.0"'`:                                 {{Path: "Cluster/c1/controlPlaneKubernetesVersion", New: "1.34.0"}},
		"kubectl apply -f k8s/":                                                                                      nil,
		"kubectl get deploy api --replicas=9":                                                                        nil,
	} {
		var got []Value
		for _, c := range Commands(line) {
			got = append(got, c.Values...)
		}
		sortValues(got)
		sortValues(want)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", line, got, want)
		}
	}
}

func sortValues(vs []Value) {
	for i := 1; i < len(vs); i++ {
		for j := i; j > 0 && vs[j].Path < vs[j-1].Path; j-- {
			vs[j], vs[j-1] = vs[j-1], vs[j]
		}
	}
}

func TestNvkectlIsRecorded(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	cs := Commands("nvkectl get clusters && nvkectl patch nodepool gpu --cluster c1 --patch 'desiredNodeCount: 5'")
	if len(cs) != 2 || cs[0].Changes || !cs[1].Changes {
		t.Fatalf("got %+v", cs)
	}
}

// A value only a command set, with no file in the folder, is found by why,
// with the request the command was run for.
func TestWhyFindsAValueOnlyACommandSet(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	_ = os.MkdirAll(filepath.Join(proj, "docs"), 0o755)
	send := func(id string, ev map[string]any) {
		ev["session_id"], ev["cwd"] = id, proj
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	send("s1", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "The sale starts in an hour: give the gpu pool five nodes."})
	send("s1", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "nvkectl patch nodepool gpu --cluster c1 --patch 'desiredNodeCount: 5'"}})
	send("s2", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "The sale is over; back to two."})
	send("s2", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "nvkectl patch nodepool gpu --cluster c1 --patch 'desiredNodeCount: 2'"}})
	var out bytes.Buffer
	_ = Changes([]string{"--dir", proj, "--why", "desiredNodeCount"}, &out)
	got := out.String()
	for _, want := range []string{"NodePool/c1:gpu/desiredNodeCount, set by a command, not in a file", "set to 5", "give the gpu pool five nodes", "set to 2", "back to two"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Index(got, "set to 5") > strings.Index(got, "set to 2") {
		t.Errorf("not oldest first:\n%s", got)
	}
	out.Reset()
	_ = Changes([]string{"--dir", proj}, &out)
	if !strings.Contains(out.String(), "NodePool/c1:gpu/desiredNodeCount") || !strings.Contains(out.String(), "set to 2") {
		t.Errorf("the session's changes:\n%s", out.String())
	}
}

// Codex's session IDs begin with the time, so two sessions minutes apart
// share their first eight characters; they are told apart.
func TestShortTellsTimeOrderedSessionsApart(t *testing.T) {
	a, b := short("01a164cf-6687-7c90-a3bf-b6561ce2305b"), short("01a164cf-92e9-7903-9123-629dd83ebb41")
	if a == b || a != "01a164cf-6687" {
		t.Errorf("got %q and %q", a, b)
	}
	if got := short("1e8c6961-07a1-4b2c-9d3e-5f6a7b8c9d0e"); got != "1e8c6961" {
		t.Errorf("a random ID: got %q", got)
	}
}

// kubectl scale -f FILE scales what the file names.
func TestScaleFromAFile(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "api.yaml"), []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"), 0o644)
	cwd, _ := os.Getwd()
	defer os.Chdir(cwd)
	_ = os.Chdir(dir)
	cs := Commands("kubectl -n shop scale -f api.yaml --replicas=4")
	if len(cs) != 1 || len(cs[0].Values) != 1 || cs[0].Values[0].Path != "Deployment/api/spec.replicas" || cs[0].Values[0].New != "4" {
		t.Errorf("got %+v", cs)
	}
}
