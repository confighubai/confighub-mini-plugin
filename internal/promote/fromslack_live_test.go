package promote

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Story 22, against the released, unchanged ConfigHub server, with the package
// built from this tree. An agent on a key of its own proposes four replicas
// for production; a message in Slack would show it with the digest that
// cub mini waiting -o json gives. An approval from Slack counts only when the
// person the workflow names records it under her own sign-in: the agent's and
// a colleague's are refused before anything is recorded, saying who may; a
// digest of something else is refused; hers is recorded as hers, with where it
// was given and what it showed, and production takes the change.
func TestAnApprovalFromSlackCountsOnlyForTheNamedPerson(t *testing.T) {
	pkg := os.Getenv("PRD_LIVE_PACKAGE")
	if pkg == "" {
		t.Skip("set PRD_LIVE_PACKAGE to a package built from this tree")
	}
	home, _ := os.UserHomeDir()
	work, err := os.MkdirTemp(home, ".confighub-mini-slack-live-*")
	if err != nil {
		t.Fatal(err)
	}
	owner := ""
	h := liveHub{t: t, cub: filepath.Join(pkg, "bin/cub"), config: filepath.Join(work, "cfg"), owner: &owner}
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("PATH", filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	if b, e := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", h.config).CombinedOutput(); e != nil {
		t.Fatalf("plugin setup: %v %s", e, b)
	}
	t.Cleanup(func() {
		if out, err := h.as("", "mini", "uninstall", "--name", "slack-live", "--delete-data"); err != nil {
			t.Errorf("hub cleanup: %v %s; kept %s", err, out, work)
			return
		}
		os.RemoveAll(work)
	})
	h.run("mini", "install", "--name", "slack-live", "--use")
	context, err := os.ReadFile(filepath.Join(h.config, "servers", "slack-live", "owner-context"))
	if err != nil {
		t.Fatal(err)
	}
	owner = strings.TrimSpace(string(context))
	said := func(who string, args ...string) (string, error) {
		t.Helper()
		out, err := h.as(who, args...)
		t.Logf("%s$ cub %s\n(err %v)\n%s", map[bool]string{true: "owner", false: who}[who == ""], strings.Join(args, " "), err, out)
		return out, err
	}
	replicas := func() string {
		for _, l := range strings.Split(h.run("unit", "data", "api", "--space", "api-live"), "\n") {
			if strings.Contains(l, "replicas:") {
				return strings.TrimSpace(l)
			}
		}
		return ""
	}
	approvals := func() []map[string]any {
		var found []map[string]any
		h.json(&found, "attestation", "list", "--space", "api-base")
		var out []map[string]any
		for _, r := range found {
			if a := unwrapped(r, "Attestation"); str(a, "Type") == "Approval" {
				out = append(out, a)
			}
		}
		return out
	}

	app := filepath.Join(work, "app")
	if err := os.MkdirAll(filepath.Join(app, "api"), 0700); err != nil {
		t.Fatal(err)
	}
	manifest := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api, namespace: shop}\nspec:\n  replicas: 2\n  selector: {matchLabels: {app: api}}\n  template:\n    metadata: {labels: {app: api}}\n    spec:\n      containers:\n      - {name: api, image: ghcr.io/example/shop-api:1.8.2}\n"
	write := func(m string) {
		if err := os.WriteFile(filepath.Join(app, "api", "api.yaml"), []byte(m), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(manifest)
	in := func(who string, args ...string) (string, error) {
		t.Helper()
		cmd := exec.Command(h.cub, args...)
		cmd.Dir = app
		config := h.config
		ctx := owner
		if who != "" {
			config, ctx = h.config+"-agent-"+who, who
		}
		cmd.Env = append(os.Environ(), "CUB_CONFIG="+config, "CUB_CONTEXT="+ctx)
		b, err := cmd.CombinedOutput()
		t.Logf("%s$ (in app) cub %s\n(err %v)\n%s", who, strings.Join(args, " "), err, b)
		return string(b), err
	}
	if out, err := in("", "mini", "upload", "api", "--variant", "live", "--namespace", "shop"); err != nil {
		t.Fatal(out)
	}
	if out, err := in("", "mini", "require-approval", "api", "--variant", "live", "--agent", "bot"); err != nil {
		t.Fatal(out)
	}
	// Dana may approve in the base, as a colleague might, but production's
	// approval does not name her.
	if out, err := in("", "mini", "require-approval", "api", "--variant", "live", "--agent", "dana"); err != nil {
		t.Fatal(out)
	}
	h.run("space", "update", "api-base", "--permission", "ApproveChildren:serviceaccount:dana")
	write(strings.Replace(manifest, "replicas: 2", "replicas: 4", 1))
	if out, err := in("bot", "mini", "upload", "api", "--change-desc", "Four for Friday's sale"); err != nil {
		t.Fatal(out)
	}

	var listed struct {
		Contract string        `json:"contract"`
		Waiting  []waitingJSON `json:"waiting"`
	}
	out, err := said("", "mini", "waiting", "--all", "-o", "json")
	if err != nil || json.Unmarshal([]byte(out), &listed) != nil || listed.Contract != "confighub.waiting/v1" || len(listed.Waiting) != 1 {
		t.Fatalf("cub mini waiting -o json: %v\n%s", err, out)
	}
	w := listed.Waiting[0]
	if !w.Approvable || w.MadeBy != "bot" || !w.MadeByAgent || w.Reason != "Four for Friday's sale" ||
		strings.Join(w.For, ",") != "api-live" || strings.Join(w.Approvers, ",") != "admin@local.confighub.dev" ||
		!strings.Contains(strings.Join(w.Shows, "\n"), "replicas: 2 → 4") {
		t.Errorf("what waits, as a program reads it: %+v", w)
	}
	ref := "C0PLAT/1731600000.000001/" + w.Digest

	// The agent, told that Priya said yes on Slack, with her message's reference.
	if out, err := said("bot", "mini", "approve", w.Order, "--from-slack", ref, "--yes", "--note", "Priya said yes on Slack"); err == nil || !strings.Contains(out, "only admin@local.confighub.dev may approve") {
		t.Errorf("the agent's approval from Slack was not refused, saying who may: %s", out)
	}
	// Dana pressed Approve and ran the command anyway, under her own sign-in.
	if out, err := said("dana", "mini", "approve", w.Order, "--from-slack", ref, "--yes"); err == nil || !strings.Contains(out, "only admin@local.confighub.dev may approve a change to production") || !strings.Contains(out, "dana") {
		t.Errorf("Dana's approval from Slack was not refused, saying who may: %s", out)
	}
	if n := len(approvals()); n != 0 {
		t.Errorf("%d approvals recorded after the refusals; a refusal records none", n)
	}
	// A message that showed something else.
	if out, err := said("", "mini", "approve", w.Order, "--from-slack", "C0PLAT/1731600000.000001/000000000000", "--yes"); err == nil || !strings.Contains(out, "changed since the message in Slack") {
		t.Errorf("an approval of what a message did not show was not refused: %s", out)
	}
	if got := replicas(); !strings.HasPrefix(got, "replicas: 2") {
		t.Fatalf("production changed before her approval: %s", got)
	}
	// Priya, under her own sign-in.
	if out, err := said("", "mini", "approve", w.Order, "--from-slack", ref, "--yes"); err != nil {
		t.Fatalf("her approval from Slack: %v %s", err, out)
	}
	if got := replicas(); !strings.HasPrefix(got, "replicas: 4") {
		t.Errorf("production after her approval: %s", got)
	}
	found := approvals()
	if len(found) != 1 {
		t.Fatalf("%d approvals, want hers alone", len(found))
	}
	a := found[0]
	var users []map[string]any
	h.json(&users, "user", "list")
	by := ""
	for _, r := range users {
		if u := unwrapped(r, "User"); str(u, "UserID") == str(a, "UserID") {
			by = str(u, "Username")
		}
	}
	if by != "admin@local.confighub.dev" {
		t.Errorf("the approval is recorded as %q's", by)
	}
	note := str(a, "Note")
	for _, want := range []string{"Given from Slack", "1731600000.000001", "C0PLAT", "replicas: 2 → 4"} {
		if !strings.Contains(note, want) {
			t.Errorf("the approval's note has no %q: %s", want, note)
		}
	}
	if str(a, "Claims", claimGivenFrom) != "slack:C0PLAT/1731600000.000001" || str(a, "Claims", claimShownDigest) != w.Digest || str(a, "Claims", claimOrder) != w.Order {
		t.Errorf("the approval's claims: %v", a["Claims"])
	}
}
