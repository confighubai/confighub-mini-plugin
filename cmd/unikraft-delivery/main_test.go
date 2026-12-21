package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPendingOrderNeverInvokesProvider(t *testing.T) {
	dir := t.TempDir()
	link := fmt.Sprintf(`{"service":"ch-test","metro":"fra","image":"account/test@sha256:%s","endpoint":"https://ch-test.fra.unikraft.app/api/settings"}`, strings.Repeat("a", 64))
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(".confighub-unikraft.json", link)
	write("cub", "#!/bin/sh\nprintf '%s\\n' '{\"ChangeOrder\":{\"State\":\"New\"}}'\n")
	write("unikraft", "#!/bin/sh\ntouch \"$TRACE\"\n")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TRACE", filepath.Join(dir, "trace"))
	err := run([]string{"--dir", dir, "--space", "banner-live", "--order", "banner-base/green",
		"--context", "fixture", "--revision", "3", "apply"})
	if err == nil || !strings.Contains(err.Error(), "has not completed release") {
		t.Fatalf("expected pending-order refusal, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "trace")); !os.IsNotExist(err) {
		t.Fatalf("unexpected provider invocation: %v", err)
	}
}

func TestCompareReportsKeyWithoutValues(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{
		".confighub-unikraft.json": fmt.Sprintf(`{"service":"ch-test","metro":"fra","image":"account/test@sha256:%s","endpoint":"https://ch-test.fra.unikraft.app/api/settings"}`, strings.Repeat("a", 64)),
		"cub": `#!/bin/sh
shift 2
case "$1/$2" in
 changeorder/get) echo '{"ChangeOrder":{"State":"Released","Stage":"Completed","ChangeOrderID":"order","Promotions":[{"Stage":"live","SpaceIDs":["prod"]}],"ChangeWorkflow":{"Stages":[{"Name":"live","Prerequisites":["approval"]}],"AttestationPrerequisites":[{"Name":"approval","FromUserIDs":["owner"]}]}}}';;
 unit/get) echo '{"Unit":{"SpaceID":"prod","HeadRevisionID":"live3","HeadRevisionNum":3}}';;
 revision/list) echo '[{"Revision":{"RevisionID":"live3","RevisionNum":3}}]';;
 attestation/list) echo '[{"Attestation":{"AttestationID":"approval","ChangeOrderID":"order","Type":"Approval","Result":"Pass","UserID":"owner","Claims":{"confighub.com/change-order":"banner-base/green","confighub.com/read":"reviewed","confighub.com/read-against":"banner-live:app@2"}}}]';;
 revision/data) echo 'UNIKRAFT_BANNER=green';;
 *) exit 2;;
esac
`,
		"unikraft": "#!/bin/sh\n" + `case "$1/$2" in
 services/get) echo '[{"Name":"ch-test","Metro":"fra","Domains":[{"FQDN":"ch-test.fra.unikraft.app"}],"Instances":[{"UUID":"fixture"}]}]';;
 instances/get) printf '[{"UUID":"fixture","Image":"account/test@sha256:%064d","State":"running","Runtime":{"Env":{"APP_BANNER":"fixture-secret","CONFIGHUB_REVISION":"3"}}}]\n' 0 | tr 0 a;;
 *) echo "unexpected provider mutation" > "$TRACE"; exit 2;;
esac
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TRACE", filepath.Join(dir, "trace"))
	err := dispatch([]string{"--live", "--dir", dir, "--space", "banner-live", "--order", "banner-base/green",
		"--context", "fixture", "--revision", "3", "compare"})
	if err == nil || !strings.Contains(err.Error(), "UNIKRAFT_BANNER") || strings.Contains(err.Error(), "fixture-secret") || strings.Contains(err.Error(), "green") {
		t.Fatalf("compare must name the key without printing a value: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "trace")); !os.IsNotExist(err) {
		t.Fatalf("compare unexpectedly tried to change the provider: %v", err)
	}
}
