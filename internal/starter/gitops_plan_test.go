package starter

import "testing"

func TestPlannerTargetChecksNamespaceAndPath(t *testing.T) {
	in := Inputs{
		KubeContext: "test", Source: "flux-system/app",
		GitOpsController: "flux", GitOpsPath: "apps/prod",
		Kubectl: func(...string) ([]byte, error) {
			return []byte(`{"items":[
				{"metadata":{"name":"app","namespace":"flux-system"},"spec":{"sourceRef":{"kind":"GitRepository"},"path":"./apps/prod"}},
				{"metadata":{"name":"app","namespace":"other"},"spec":{"sourceRef":{"kind":"GitRepository"},"path":"./apps/staging"}}
			]}`), nil
		},
	}
	if why, found := gitopsSource("flux", in); !found {
		t.Fatal(why)
	}
	in.GitOpsPath = "apps/staging"
	if why, found := gitopsSource("flux", in); found {
		t.Fatalf("matched a source with the wrong path: %s", why)
	}
}
