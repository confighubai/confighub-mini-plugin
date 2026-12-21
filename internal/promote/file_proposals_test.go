package promote

import (
	"bytes"
	"encoding/json"
	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFileDraftRetainsTheNativeRuleAndRefusesOtherEvidence(t *testing.T) {
	source := map[string]any{
		"ChangeWorkflowID": "owner-rule", "Hash": "strict-hash",
		"Stages":                   []any{map[string]any{"Name": "live", "Prerequisites": []any{"approval"}}},
		"AttestationPrerequisites": []any{map[string]any{"Name": "approval", "FromUserIDs": []any{"owner"}, "MaxAge": "24h", "Count": 2}},
	}
	spec, err := fileReviewSpec(source, "api-file-proposals")
	if err != nil {
		t.Fatal(err)
	}
	if len(list(spec, "Stages")) != 2 || str(spec, "Annotations", filePolicyHash) != "strict-hash" {
		t.Fatalf("wrong native stages or policy binding: %v", spec)
	}
	rule := list(spec, "AttestationPrerequisites")[0]
	if str(rule, "MaxAge") != "24h" || rule.(map[string]any)["Count"] != 2 {
		t.Fatal("changed the expert rule")
	}
	source["Stages"] = []any{map[string]any{"Name": "live", "Prerequisites": []any{"Healthy"}}}
	if _, err = fileReviewSpec(source, "api-file-proposals"); err == nil {
		t.Fatal("a stored draft stood in for evidence from a running service")
	}
	source["Stages"] = []any{map[string]any{"Name": "live", "Prerequisites": []any{}}}
	if _, err = fileReviewSpec(source, "api-file-proposals"); err == nil {
		t.Fatal("an open workflow was called approval")
	}
}

func TestNativeFileProposalPreservesGateAndOwnValues(t *testing.T) {
	pkg := os.Getenv("PRD_LIVE_PACKAGE")
	if pkg == "" {
		t.Skip("set PRD_LIVE_PACKAGE for the isolated native file proposal check")
	}
	home, _ := os.UserHomeDir()
	work, err := os.MkdirTemp(home, ".confighub-prd-file-*")
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(work, "cfg")
	cub := filepath.Join(pkg, "bin/cub")
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("PATH", filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	run := func(args ...string) []byte {
		t.Helper()
		b, e := exec.Command(cub, args...).CombinedOutput()
		if e != nil {
			t.Fatalf("cub %v: %v\n%s", args, e, b)
		}
		return b
	}
	if b, e := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", cfg).CombinedOutput(); e != nil {
		t.Fatalf("plugin: %v %s", e, b)
	}
	t.Cleanup(func() {
		b, e := exec.Command(cub, "mini", "uninstall", "--name", "file-proposals", "--delete-data").CombinedOutput()
		if e != nil {
			t.Errorf("cleanup retained %s: %v %s", work, e, b)
		} else {
			os.RemoveAll(work)
		}
	})
	run("mini", "install", "--name", "file-proposals", "--use")
	raw := run("context", "get", "-o", "json")
	var ctx map[string]any
	if err = json.Unmarshal(raw, &ctx); err != nil {
		t.Fatal(err)
	}
	context := ctx["name"].(string)
	t.Setenv("CUB_CONTEXT", context)
	owner := cubclient.Client{Cub: cub, Config: cfg, Context: context}
	folder := filepath.Join(work, "api")
	os.Mkdir(folder, 0700)
	os.WriteFile(filepath.Join(folder, ".env"), []byte("PORT=8080\nLIMIT=60\n"), 0600)
	os.WriteFile(filepath.Join(folder, ".env.production"), []byte("PORT=8080\nLIMIT=120\n"), 0600)
	if err = Adopt(cub, []string{folder, "--name", "api"}); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(work, "unrelated.env")
	if err = os.WriteFile(unrelated, []byte("LIMIT=777\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = owner.Run("unit", "create", "unrelated", unrelated, "--space", "api-live", "--toolchain", "AppConfig/Env"); err != nil {
		t.Fatal(err)
	}
	if err = PrepareFileProposals(owner, "api"); err != nil {
		t.Fatal(err)
	}
	run("mini", "require-approval", "api", "--variant", "live", "--agent", "file-agent", "--dir", folder)
	for _, grant := range fileProposalGrants(owner, "api", "serviceaccount:file-agent") {
		if _, err = owner.Run(grant...); err != nil {
			t.Fatal(err)
		}
	}
	agent := cubclient.Client{Cub: cub, Config: cfg + "-agent-file-agent", Context: "file-agent"}
	read := func(c cubclient.Client, space string) map[string]string {
		t.Helper()
		b, e := c.Run("unit", "data", "app", "--space", space)
		if e != nil {
			t.Fatal(e)
		}
		return envValues(string(b))
	}
	if read(owner, "api-live")["LIMIT"] != "120" {
		t.Fatal("fixture is not the person's existing production value")
	}
	order, err := ProposeFileSetting(agent, "api", "LIMIT", "240", "Production file needs capacity for batch traffic")
	if err != nil {
		t.Fatal(err)
	}
	if order == "" || read(owner, "api-live")["LIMIT"] != "120" || read(owner, "api-file-proposals")["LIMIT"] != "240" {
		t.Fatal("the edit did not leave a pending draft and unchanged live")
	}
	if _, err = agent.Run("variant", "approve", "api-file-proposals", "--change-order", order, "--note", "Must refuse proposer approval"); err == nil {
		t.Fatal("proposer approved its change")
	}
	if _, err = owner.Run("variant", "promote", "api-live", "--change-order", order); err == nil {
		t.Fatal("owner could promote before approval")
	}
	if _, err = owner.Run("changeworkflow", "update", "api-live-approval", "--space", "workflows", "--attestation-prerequisite-max-age", "approval=24h"); err != nil {
		t.Fatal(err)
	}
	before, _ := owner.Run("unit", "get", "app", "--space", "api-file-proposals", "-o", "json")
	if _, err = ProposeFileSetting(agent, "api", "LIMIT", "360", "Must wait for the stricter native policy"); err == nil {
		t.Fatal("stale copied rule accepted a new file proposal")
	}
	after, _ := owner.Run("unit", "get", "app", "--space", "api-file-proposals", "-o", "json")
	if !bytes.Equal(before, after) {
		t.Fatal("stale rule refusal changed the draft")
	}
	if _, err = owner.Run("variant", "approve", "api-file-proposals", "--change-order", order, "--note", "Scripted owner approves the reviewed draft"); err != nil {
		t.Fatal(err)
	}
	if _, err = owner.Run("variant", "promote", "api-live", "--change-order", order); err != nil {
		t.Fatal(err)
	}
	if read(owner, "api-live")["LIMIT"] != "240" || read(owner, "api-base")["LIMIT"] != "60" || read(owner, "api-staging")["LIMIT"] != "60" {
		t.Fatal("copy-specific change leaked or failed")
	}
	other, err := owner.Run("unit", "data", "unrelated", "--space", "api-live")
	if err != nil || envValues(string(other))["LIMIT"] != "777" {
		t.Fatal("the file proposal changed a different unit in the live space")
	}
	if err = PrepareFileProposals(owner, "api"); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(folder, ".env.production"), []byte("PORT=8080\nLIMIT=360\nLOG_LEVEL=warn\n"), 0600)
	os.WriteFile(filepath.Join(folder, ".env.staging"), []byte("PORT=8080\nLIMIT=90\n"), 0600)
	oldCfg, oldContext := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	os.Setenv("CUB_CONFIG", agent.Config)
	os.Setenv("CUB_CONTEXT", agent.Context)
	err = Upload(cub, []string{folder, "--component", "api", "--change-desc", "The ordinary file edit proposes a higher live limit and changes staging now"})
	os.Setenv("CUB_CONFIG", oldCfg)
	os.Setenv("CUB_CONTEXT", oldContext)
	if err != nil {
		t.Fatal(err)
	}
	if read(owner, "api-live")["LIMIT"] != "240" || read(owner, "api-staging")["LIMIT"] != "90" {
		t.Fatal("file upload did not isolate staging and pending live")
	}
	orders, err := rows(owner, "changeorder", "list", "--space", "api-file-proposals")
	if err != nil || len(orders) != 2 {
		t.Fatalf("expected the first completed order and the new file proposal, got %d: %v", len(orders), err)
	}
	os.Setenv("CUB_CONFIG", agent.Config)
	os.Setenv("CUB_CONTEXT", agent.Context)
	err = Upload(cub, []string{folder, "--component", "api", "--change-desc", "Retry identical files"})
	os.Setenv("CUB_CONFIG", oldCfg)
	os.Setenv("CUB_CONTEXT", oldContext)
	if err != nil {
		t.Fatal(err)
	}
	again, err := rows(owner, "changeorder", "list", "--space", "api-file-proposals")
	if err != nil || len(again) != 2 {
		t.Fatal("an identical retry created another production proposal")
	}

	var latest string
	for _, row := range again {
		co := unwrapped(row, "ChangeOrder")
		if str(co, "State") == "New" || str(co, "State") == "InProgress" {
			latest = "api-file-proposals/" + str(co, "Slug")
		}
	}
	if latest == "" {
		t.Fatal("multi-setting file edit left no proposal")
	}
	if err = Approve(cub, []string{latest, "--yes", "--note", "Scripted owner approves both changed values"}); err != nil {
		t.Fatal(err)
	}
	live := read(owner, "api-live")
	if live["LIMIT"] != "360" || live["LOG_LEVEL"] != "warn" || read(owner, "api-staging")["LOG_LEVEL"] != "info" {
		t.Fatal("multi-setting proposal did not apply exactly its reviewed delta")
	}
	fields, err := rows(owner, "unit", "blame", "app", "--space", "api-live")
	if err != nil {
		t.Fatal(err)
	}
	protectedLog := false
	for _, field := range fields {
		if str(field, "Path") == "LOG_LEVEL" && field["Protected"] == true {
			protectedLog = true
		}
	}
	if !protectedLog {
		t.Fatal("the approved production file value was not kept as live's own")
	}

}
