package promote

import "testing"

func TestCommentAt(t *testing.T) {
	data := []byte(`apiVersion: nvidia.com/v1
kind: ClusterPolicy
metadata:
  name: cluster-policy
spec:
  driver:
    version: "580.95.05" # Customer: certified
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: op
  namespace: gpu
spec:
  template:
    spec:
      containers:
      - name: op
        resources:
          limits:
            memory: 1Gi # Elm runs 40 nodes
`)
	for _, tc := range []struct{ typ, res, path, want string }{
		{"nvidia.com/v1/ClusterPolicy", "/cluster-policy", "spec.driver.version", "Customer: certified"},
		{"apps/v1/Deployment", "gpu/op", "spec.template.spec.containers.?name=op.resources.limits.memory", "Elm runs 40 nodes"},
		{"apps/v1/Deployment", "gpu/op", "spec.template.spec.containers.0.resources.limits.memory", "Elm runs 40 nodes"},
		{"apps/v1/Deployment", "other/op", "spec.template.spec.containers.0.resources.limits.memory", ""},
	} {
		if got := commentAt(data, tc.typ, tc.res, tc.path); got != tc.want {
			t.Errorf("%s %s %s: got %q, want %q", tc.typ, tc.res, tc.path, got, tc.want)
		}
	}
}
