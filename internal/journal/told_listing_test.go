package journal

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// A session scaled the api on the cluster and edited no file. A later session
// that looks at the namespace without naming the api, as agents often do
// before a sale (kubectl get deploy,hpa,pods), is still given that change,
// read from what kubectl listed: the hook input is Claude Code's own, a
// PostToolUse for Bash with kubectl's output. A listing without the api, and
// one of pods only, give nothing.
func TestToldOfAClusterChangeOnALookThatListsIt(t *testing.T) {
	deployTable := "NAME   READY   UP-TO-DATE   AVAILABLE   AGE\napi    4/4     4            4           2m\n"
	wide := "NAME                  READY   UP-TO-DATE   AVAILABLE   AGE   CONTAINERS   IMAGES                       SELECTOR\n" +
		"deployment.apps/api   4/4     4            4           2m    pause        registry.k8s.io/pause:3.10   app=api\n\n" +
		"NAME                       READY   STATUS    RESTARTS   AGE   IP           NODE                 NOMINATED NODE   READINESS GATES\n" +
		"pod/api-6d4cf56db6-2kx8p   1/1     Running   0          2m    10.244.0.5   told-control-plane   <none>           <none>\n"
	all := "NAME                           READY   STATUS    RESTARTS   AGE\npod/api-6d4cf56db6-2kx8p       1/1     Running   0          2m\n\n" +
		"NAME                  READY   UP-TO-DATE   AVAILABLE   AGE\ndeployment.apps/api   4/4     4            4           2m\n\n" +
		"NAME                             DESIRED   CURRENT   READY   AGE\nreplicaset.apps/api-6d4cf56db6   4         4         4       2m\n"
	everywhere := "NAMESPACE     NAME      READY   UP-TO-DATE   AVAILABLE   AGE\nkube-system   coredns   2/2     2            2           9m\nshop          api       4/4     4            4           2m\n"
	described := "Name:                   api\nNamespace:              shop\nReplicas:               4 desired | 4 updated | 4 total | 4 available | 0 unavailable\n"
	for _, c := range []struct {
		look, stdout string
		told         bool
	}{
		{"kubectl get deploy,hpa,pods -n shop -o wide", wide, true},
		{"kubectl get all -n shop", all, true},
		{"kubectl -n shop get deploy", deployTable, true},
		{"kubectl get deployments -A", everywhere, true},
		{"kubectl -n shop get deploy -o name", "deployment.apps/api\n", true},
		{"kubectl describe deployments -n shop", described, true},
		{"kubectl -n shop rollout status deployment/api", "deployment \"api\" successfully rolled out\n", true},
		{"kubectl -n shop get deploy", "NAME   READY   UP-TO-DATE   AVAILABLE   AGE\nweb    2/2     2            2           2m\n", false},
		{"kubectl -n shop get pods -o wide", "NAME                       READY   STATUS    RESTARTS   AGE\napi-6d4cf56db6-2kx8p   1/1     Running   0          2m\n", false},
	} {
		t.Run(c.look, func(t *testing.T) {
			proj := t.TempDir()
			t.Setenv("CUB_CONFIG", t.TempDir())
			t.Setenv("CLAUDE_PROJECT_DIR", proj)
			t.Setenv("KUBECONFIG", "/nonexistent")
			send := func(session string, ev map[string]any) string {
				ev["session_id"], ev["cwd"] = session, proj
				b, _ := json.Marshal(ev)
				var out bytes.Buffer
				Hook(bytes.NewReader(b), &out)
				return out.String()
			}
			bash := func(session, command, stdout string) string {
				in := map[string]any{"command": command, "description": "Look"}
				return send(session, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": in}) +
					send(session, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": in,
						"tool_response": map[string]any{"stdout": stdout, "stderr": "", "interrupted": false, "isImage": false}})
			}
			send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Friday's flash sale will quadruple traffic: scale the api deployment in namespace shop to 4 replicas."})
			bash("first", "kubectl scale deployment/api -n shop --replicas=4", "deployment.apps/api scaled\n")
			send("first", map[string]any{"hook_event_name": "Stop", "stop_hook_active": false})
			send("second", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Is the api deployment in namespace shop ready for Friday's flash sale?"})
			got := bash("second", c.look, c.stdout)
			told := strings.Contains(got, "kubectl scale deployment/api -n shop --replicas=4")
			if told != c.told {
				t.Errorf("told %v, want %v; the hook said:\n%s", told, c.told, got)
			}
			if again := bash("second", c.look, c.stdout); strings.Contains(again, "kubectl scale") {
				t.Errorf("told twice in one session:\n%s", again)
			}
		})
	}
}
