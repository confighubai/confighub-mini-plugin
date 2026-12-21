package delivery

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

func TestBrowserApprovalCoversIdenticalReleasedBytes(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
shift 2
case "$1/$2/$3" in
changeorder/get/--space)
    printf '{"ChangeOrder":{"State":"Released","Stage":"Completed","ChangeOrderID":"order","Promotions":[{"Stage":"live","SpaceIDs":["prod"],"PromotedAt":"2026-11-14T08:00:00Z"}],"PromotionOverrides":%s,"ChangeWorkflow":{"Stages":[{"Name":"live","Prerequisites":["approval"]}],"AttestationPrerequisites":[{"Name":"approval","FromUserIDs":["owner"]}]}}}\n' "$FIX_OVERRIDE";;
unit/get/--space)
    echo '{"Unit":{"SpaceID":"prod","HeadRevisionID":"live3","HeadRevisionNum":3}}';;
revision/list/--space)
    if [ "$4" = "shop-live" ]; then
        printf '[{"Revision":{"RevisionID":"live3","RevisionNum":3,"DataHash":"%s"}}]\n' "$FIX_HASH"
    else
        printf '[{"Revision":{"RevisionID":"base4","RevisionNum":4,"DataHash":"%s","Attestations":{"%s":""}}}]\n' "$FIX_BASE_HASH" "$FIX_ASSOCIATION"
    fi;;
attestation/list/--space)
    printf '[{"Attestation":{"AttestationID":"approved","ChangeOrderID":"order","Type":"Approval","Result":"Pass","UserID":"owner","CreatedAt":"%s"}}%s]\n' "$FIX_CREATED" "$FIX_REVOKED";;
revision/data/app)
    printf '%s\n' "$FIX_VALUE";;
*) exit 2;;
esac
`
	if err := os.WriteFile(fake, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	const value = "SSM_MAX_RETRIES=2"
	hash := cubclient.SHA([]byte(value + "\n"))
	for _, tc := range []struct {
		name, changed, value string
	}{
		{name: "matching reviewed bytes"},
		{name: "different live content", changed: "FIX_BASE_HASH", value: "wrong"},
		{name: "unrelated association", changed: "FIX_ASSOCIATION", value: "unrelated"},
		{name: "approval after promotion", changed: "FIX_CREATED", value: "2026-11-14T09:00:00Z"},
		{name: "forced promotion", changed: "FIX_OVERRIDE", value: `[{"Stage":"live","SpaceIDs":["prod"]}]`},
		{name: "revoked", changed: "FIX_REVOKED", value: `,{"Attestation":{"AttestationID":"revocation","RevokedAttestationID":"approved"}}`},
		{name: "readback mismatch", changed: "FIX_VALUE", value: "SSM_MAX_RETRIES=99"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FIX_HASH", hash)
			t.Setenv("FIX_BASE_HASH", hash)
			t.Setenv("FIX_ASSOCIATION", "approved")
			t.Setenv("FIX_OVERRIDE", "[]")
			t.Setenv("FIX_CREATED", "2026-11-14T07:58:00Z")
			t.Setenv("FIX_VALUE", value)
			t.Setenv("FIX_REVOKED", "")
			if tc.changed != "" {
				t.Setenv(tc.changed, tc.value)
			}
			b, err := ReleasedData(cubclient.Client{Cub: fake, Context: "reader"}, "shop-live", "shop-base/retries-2", 3)
			if tc.changed == "" {
				if err != nil || string(b) != value+"\n" {
					t.Fatalf("approved browser delivery refused: %v", err)
				}
			} else if err == nil || len(b) != 0 {
				t.Fatal("delivered without matching browser approval")
			}
		})
	}
}
