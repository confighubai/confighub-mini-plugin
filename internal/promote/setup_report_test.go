package promote

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// setupAnswers is a hub as adopt and require-approval --agent leave it: three
// copies, live behind an approval, and an agent's key that may change the
// base and staging and only read live.
func setupAnswers() map[string]string {
	perms := func(edit bool) string {
		p := `"View":{"UserIDs":{"bot-id":true}},"Manage":{"UserIDs":{"owner-id":true}}`
		if edit {
			p += `,"Edit":{"UserIDs":{"bot-id":true}}`
		}
		return `"Permissions":{` + p + `}`
	}
	return map[string]string{
		"component get api":                `{"Component":{"ComponentID":"api-id","Slug":"api","ChangeWorkflowRequired":true,"AllowedChangeWorkflowIDs":["rule-id","open-id"]}}`,
		"space list":                       `[{"Space":{"Slug":"api-base","ComponentID":"api-id","Labels":{"Variant":"base"},` + perms(true) + `}},{"Space":{"Slug":"api-staging","ComponentID":"api-id","Labels":{"Variant":"staging"},` + perms(true) + `}},{"Space":{"Slug":"api-live","ComponentID":"api-id","Labels":{"Variant":"live"},"ReleaseTargetID":"target-id",` + perms(false) + `}},{"Space":{"Slug":"other-live","ComponentID":"other-id","Labels":{"Variant":"live"}}}]`,
		"changeworkflow list":              `[{"ChangeWorkflow":{"ChangeWorkflowID":"rule-id","Slug":"api-live-approval","Hash":"h1","Stages":[{"Name":"live","Prerequisites":["approval"]}]},"Space":{"Slug":"workflows"}},{"ChangeWorkflow":{"ChangeWorkflowID":"open-id","Slug":"api-staging","Hash":"h2","Stages":[{"Name":"staging"}]},"Space":{"Slug":"workflows"}}]`,
		"serviceaccount list":              `[{"ServiceAccount":{"Slug":"bot","UserID":"bot-id"}}]`,
		"target list":                      `[{"Target":{"TargetID":"target-id","Slug":"target"},"Space":{"Slug":"cluster"}}]`,
		"unit list --space api-base":       `[{"Unit":{"Slug":"app"}}]`,
		"unit list --space api-staging":    `[{"Unit":{"Slug":"app","UpstreamUnitID":"base-unit"}}]`,
		"unit list --space api-live":       `[{"Unit":{"Slug":"app","UpstreamUnitID":"base-unit"}}]`,
		"unit blame app --space api-base":  `[]`,
		"unit blame app --space api-live":  `[{"ResourceType":"v1/ConfigMap","ResourceName":"api/config","Path":"data.RATE","Protected":true,"Value":"600"}]`,
		"unit blame app --space api-stagi": `[{"ResourceType":"v1/ConfigMap","ResourceName":"api/config","Path":"data.LOG","Protected":true,"Value":"debug"}]`,
	}
}

func TestSetupReportIsAvailableFromReceiptsWithoutWriting(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "owner")
	cub, log := fake(t, "cub", setupAnswers())
	if err := Receipts(cub, []string{"api", "--setup"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	for _, verb := range []string{" update ", " create ", " publish ", " approve "} {
		if strings.Contains(string(b), verb) {
			t.Fatal("reading a setup report wrote the hub: " + string(b))
		}
	}
}

// Each default is said with why it was chosen and the plain cub command that
// changes it: the copies, production behind approval, the agent's key, each
// copy's own values, and delivery.
func TestSetupReportSaysWhyEachDefaultWasChosen(t *testing.T) {
	cub, _ := fake(t, "cub", setupAnswers())
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
	report, err := readSetupReport(c, "api")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := printSetupReport(&out, report, false); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, part := range []string{"Copies:", "Approval:", "Agent keys:", "Own values:", "Delivery:"} {
		_, rest, found := strings.Cut(text, "  "+part)
		if !found {
			t.Fatalf("the report has no %q part:\n%s", part, text)
		}
		// Its own part ends where the next part starts.
		for _, next := range []string{"\n  Copies:", "\n  Approval:", "\n  Agent keys:", "\n  Own values:", "\n  Delivery:", "\n  This report"} {
			if i := strings.Index(rest, next); i >= 0 {
				rest = rest[:i]
			}
		}
		if !strings.Contains(rest, "\n    Why: ") {
			t.Errorf("%s does not say why the default was chosen:\n%s", part, rest)
		}
		if !strings.Contains(rest, "\n    Change it: cub ") {
			t.Errorf("%s does not give the plain cub command that changes it:\n%s", part, rest)
		}
	}
	for _, want := range []string{
		"api-live takes a change only by a change order under workflows/api-live-approval",
		"bot may change api-base and api-staging; it reads api-live and cannot write it",
		"api-live keeps 1 value as its own",
		"api-live is delivered to cluster/target",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the report does not say %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "other-live") {
		t.Errorf("the report names another app's copy:\n%s", text)
	}
}

// A key that can write the copy behind approval is said plainly, not counted
// as an agent key that cannot.
func TestSetupReportNamesAnAgentKeyThatCanWriteProduction(t *testing.T) {
	answers := setupAnswers()
	answers["space list"] = strings.Replace(answers["space list"], `"ReleaseTargetID":"target-id","Permissions":{"View":{"UserIDs":{"bot-id":true}}`, `"ReleaseTargetID":"target-id","Permissions":{"Edit":{"UserIDs":{"bot-id":true}},"View":{"UserIDs":{"bot-id":true}}`, 1)
	cub, _ := fake(t, "cub", answers)
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
	report, err := readSetupReport(c, "api")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	_ = printSetupReport(&out, report, false)
	if !strings.Contains(out.String(), "bot can write api-live, which is behind an approval") {
		t.Fatalf("a key that can write production is not named:\n%s", out.String())
	}
}

func TestAppNamedReadsTheAppAsEachCommandDoes(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		command string
		args    []string
		want    string
	}{
		{"set", []string{"orders", "replicas", "2", "--variant", "staging", "--change-desc", "why"}, "orders"},
		{"set", []string{"--change-desc", "why", "orders", "LIMIT=3"}, "orders"},
		{"set", []string{"orders", "replicas", "2", "--dry-run"}, ""},
		{"require-approval", []string{"orders", "--variant", "live"}, "orders"},
		{"upload", []string{dir, "--component", "shop", "--change-desc", "why"}, "shop"},
		{"upload", []string{dir + "/notes", "--change-desc", "why"}, "notes"},
		{"upload", nil, ""},
	} {
		if got := AppNamed(c.command, c.args); got != c.want {
			t.Errorf("%s %v: app %q, want %q", c.command, c.args, got, c.want)
		}
	}
}

func TestAKeptChangeIsSaidInWordsAPersonReads(t *testing.T) {
	for want, k := range map[string]keptChange{
		"the approval rule workflows/orders-live-approval":                {Kind: "rule", Rule: "workflows/orders-live-approval"},
		"orders-staging's own value: Deployment orders spec.replicas = 4": {Kind: "value", Space: "orders-staging", Type: "apps/v1/Deployment", Resource: "orders-staging/orders", Path: "spec.replicas", Value: "4", Protected: true},
		"the pattern, orders-base: ConfigMap config data.LEVEL = info":    {Kind: "pattern", Space: "orders-base", Type: "v1/ConfigMap", Resource: "/config", Path: "data.LEVEL", Value: "info"},
	} {
		if k.String() != want {
			t.Errorf("said %q, want %q", k.String(), want)
		}
	}
	if setHere("CloneUnit") || setHere("UpgradeUnit") || !setHere("Invoke") {
		t.Error("a value carried from another Unit is told apart from one set here by its source")
	}
}
