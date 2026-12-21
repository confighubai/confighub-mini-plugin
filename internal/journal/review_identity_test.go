package journal

import "testing"

func TestIdentifies(t *testing.T) {
	for _, c := range []struct {
		v    Value
		want bool
	}{
		{Value{Path: "Deployment/api/apiVersion", New: "apps/v1"}, true},
		{Value{Path: "Deployment/api/kind", New: "Deployment"}, true},
		{Value{Path: "Deployment/api/metadata.name", New: "api"}, true},
		{Value{Path: "Deployment/api/spec.template.spec.containers[api].name", New: "api"}, true},
		{Value{Path: "Deployment/api/spec.replicas", New: "6"}, false},
		{Value{Path: "Deployment/api/spec.template.spec.containers[api].resources.limits.memory", New: "512Mi"}, false},
		// A name that changes is a change.
		{Value{Path: "Deployment/api/metadata.name", Old: "api", New: "api2"}, false},
		{Value{Path: "Deployment/api/spec.template.spec.containers[api].env[LOG].name", New: "OTHER"}, false},
	} {
		if got := identifies(c.v); got != c.want {
			t.Errorf("identifies(%+v) = %v, want %v", c.v, got, c.want)
		}
	}
}
