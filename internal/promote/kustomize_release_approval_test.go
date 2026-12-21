package promote

import (
	"strings"
	"testing"
)

func TestKustomizeReturnRecordsApprovalForObservedRelease(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "fixture")
	const order = `{"ChangeOrder":{"ChangeOrderID":"approved-id","SpaceSlug":"app-base","Slug":"approved","ChangeWorkflow":{"AttestationPrerequisites":[{"FromUserIDs":["owner"]}]}}}`
	cub, _ := fake(t, "cub", map[string]string{
		"release list --space app-live": `[
			{"Release":{"ReleaseNum":3,"Published":true,"ManifestDigest":"sha256:later","ChangeOrderID":"later-id"}},
			{"Release":{"ReleaseNum":2,"Published":true,"ManifestDigest":"sha256:observed","ChangeOrderID":"approved-id"}},
			{"Release":{"ReleaseNum":4,"Published":false,"ManifestDigest":"sha256:observed","ChangeOrderID":"draft-id"}}
		]`,
		"changeorder get approved-id":               order,
		"changeorder get approved --space app-base": order,
		"user list": `[{"User":{"UserID":"owner","Username":"fixture-owner"}}]`,
		"attestation list --space app-base": `[
			{"Attestation":{"ChangeOrderID":"approved-id","Type":"Approval","Result":"Pass","UserID":"owner","Note":"Reviewed two replicas"}},
			{"Attestation":{"ChangeOrderID":"approved-id","Type":"Approval","Result":"Pass","UserID":"agent","Note":"Do not attribute this"}}
		]`,
	})
	c := hubOf(cub)
	for _, revision := range []string{"sha256:observed", "latest@sha256:observed"} {
		got := string(kustomizeReleaseApproval(c, []byte("Changes\n"), "app-live", revision))
		for _, want := range []string{"Release 2", "app-base/approved", "approved by fixture-owner: Reviewed two replicas"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: missing %q in %q", revision, want, got)
			}
		}
		if strings.Contains(got, "Do not attribute this") {
			t.Errorf("an ineligible approval was attributed: %q", got)
		}
	}
	if got := string(kustomizeReleaseApproval(c, []byte("Changes\n"), "app-live", "sha256:absent")); got != "Changes\n" {
		t.Errorf("a different release was attributed: %q", got)
	}
}
