package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

func TestApprovedPolicyDoesNotReplaceRuntimeSettings(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, body []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), body, 0700); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) []byte {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	original := []byte("TEMPORAL_ADDRESS=localhost:7233\nTASK_QUEUE=billing\n")
	write("app.env", original)
	write(".cub-mini-pull.json", []byte("untouched"))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FIX_DATA", "ACTIVITY_TIMEOUT_SECONDS=941\nACTIVITY_MAX_ATTEMPTS=972\nACTIVITY_INITIAL_RETRY_SECONDS=853\nPRIVATE_KEY=fixture-secret\n")
	write("cub", []byte(`#!/bin/sh
shift 2
case "$1/$2" in
 changeorder/get) echo '{"ChangeOrder":{"State":"Released","Stage":"Completed","ChangeOrderID":"order","Promotions":[{"Stage":"live","SpaceIDs":["prod"]}],"ChangeWorkflow":{"Stages":[{"Name":"live","Prerequisites":["approval"]}],"AttestationPrerequisites":[{"Name":"approval","FromUserIDs":["owner"]}]}}}';;
 unit/get) echo '{"Unit":{"SpaceID":"prod","HeadRevisionID":"live3","HeadRevisionNum":3}}';;
 revision/list) printf '[{"Revision":{"RevisionID":"%s","RevisionNum":3}}]\n' "$FIX_ASSOCIATED";;
 attestation/list) echo '[{"Attestation":{"AttestationID":"approval","ChangeOrderID":"order","Type":"Approval","Result":"Pass","UserID":"owner","Claims":{"confighub.com/change-order":"worker-base/change","confighub.com/read":"reviewed","confighub.com/read-against":"worker-live:app@2"}}}]';;
 revision/data) printf '%s' "$FIX_DATA";;
 *) exit 2;;
esac
`))
	args := []string{"--runtime", dir, "--space", "worker-live", "--context", "reader", "--order", "worker-base/change"}
	for _, test := range []struct{ revision, associated, problem string }{
		{"2", "live3", "not the production head"},
		{"3", "unrelated", "did not produce this revision"},
	} {
		t.Setenv("FIX_ASSOCIATED", test.associated)
		err := run(append(args, "--revision", test.revision, "apply"))
		if err == nil || !strings.Contains(err.Error(), test.problem) {
			t.Fatalf("expected %q, got %v", test.problem, err)
		}
		if _, err := os.Stat(filepath.Join(dir, policyFile)); !os.IsNotExist(err) {
			t.Fatalf("unapproved policy exists: %v", err)
		}
	}
	t.Setenv("FIX_ASSOCIATED", "live3")
	args = append(args, "--revision", "3")
	if err := run(append(args, "apply")); err != nil {
		t.Fatal(err)
	}
	approved := read(policyFile)
	var p policy
	if err := json.Unmarshal(approved, &p); err != nil {
		t.Fatal(err)
	}
	if p.Revision != 3 || p.SHA256 != cubclient.SHA([]byte(p.Settings)) || strings.Contains(p.Settings, "PRIVATE_KEY") {
		t.Fatal("the policy must contain only the approved Activity settings with their own receipt")
	}
	if !bytes.Equal(read("app.env"), original) || string(read(".cub-mini-pull.json")) != "untouched" {
		t.Fatal("delivery replaced the full worker environment or its pull receipt")
	}
	if err := run(append(args, "compare")); err != nil {
		t.Fatal(err)
	}
	p.Settings = strings.Replace(p.Settings, "972", "834", 1)
	changed, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	write(policyFile, changed)
	err = run(append(args, "compare"))
	if err == nil || !strings.Contains(err.Error(), "ACTIVITY_MAX_ATTEMPTS") || strings.Contains(err.Error(), "972") || strings.Contains(err.Error(), "834") {
		t.Fatalf("compare should name the changed key without values: %v", err)
	}
	write(policyFile, bytes.Replace(approved, []byte(p.SHA256), []byte("bad digest"), 1))
	if err := run(append(args, "compare")); err == nil || !strings.Contains(err.Error(), "receipt differs") {
		t.Fatalf("expected a bad receipt to be refused, got %v", err)
	}
}

func TestImportRefusesExistingSettings(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"app.env":         "ACTIVITY_TIMEOUT_SECONDS=30\nACTIVITY_MAX_ATTEMPTS=3\nACTIVITY_INITIAL_RETRY_SECONDS=2\n",
		".env.production": "EXISTING=1\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := run([]string{"--runtime", dir, "--dir", dir, "import"}); err == nil {
		t.Fatal("import must refuse to overwrite production settings")
	}
	if body, err := os.ReadFile(filepath.Join(dir, ".env.production")); err != nil || string(body) != files[".env.production"] {
		t.Fatalf("import changed production settings: %v", err)
	}
}
