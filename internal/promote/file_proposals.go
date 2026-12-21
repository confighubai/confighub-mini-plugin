package promote

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

const filePolicySource = "confighub.com/FileProposalSource"
const filePolicyHash = "confighub.com/FileProposalSourceHash"
const filePolicySpec = "confighub.com/FileProposalSpecSHA"

var fileSettingName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// fileReviewSpec composes native stages; it does not evaluate approvals. The
// original approval prerequisites, eligible users and age are retained. Other
// gates need an explicit native workflow design, not a guessed substitute for
// evidence from a running service.
func fileReviewSpec(source map[string]any, draft string) (map[string]any, error) {
	stages := list(source, "Stages")
	if len(stages) != 1 || len(list(stages[0], "Prerequisites")) == 0 {
		return nil, fmt.Errorf("file proposals need one native approval stage; this workflow needs owner review")
	}
	approvals := map[string]bool{}
	for _, p := range list(source, "AttestationPrerequisites") {
		typ := str(p, "Type")
		if (typ == "" || typ == "Approval") && len(list(p, "FromUserIDs")) > 0 {
			approvals[str(p, "Name")] = true
		}
	}
	hasApproval := false
	for _, prerequisite := range list(stages[0], "Prerequisites") {
		name := text(prerequisite)
		if name != "Validated" && !approvals[name] {
			return nil, fmt.Errorf("file proposals cannot substitute a draft for prerequisite %s", name)
		}
		hasApproval = hasApproval || approvals[name]
	}
	if !hasApproval {
		return nil, fmt.Errorf("file proposals require a named owner approval")
	}
	if str(source, "ChangeWorkflowID") == "" || str(source, "Hash") == "" {
		return nil, fmt.Errorf("the source workflow has no native identity or hash")
	}
	spec := map[string]any{}
	for _, key := range []string{"Final", "CustomPrerequisites", "AttestationPrerequisites"} {
		if value, ok := source[key]; ok {
			spec[key] = value
		}
	}
	liveStage := stages[0].(map[string]any)
	live := make(map[string]any, len(liveStage))
	for key, value := range liveStage {
		live[key] = value
	}
	prerequisites := append([]any(nil), list(live, "Prerequisites")...)
	validated := false
	for _, prerequisite := range prerequisites {
		validated = validated || text(prerequisite) == "Validated"
	}
	if !validated {
		live["Prerequisites"] = append(prerequisites, "Validated")
	}
	spec["Stages"] = []any{map[string]any{"Name": "file-draft", "WhereSpace": "Slug = '" + draft + "'"}, live}
	spec["Annotations"] = map[string]any{filePolicySource: str(source, "ChangeWorkflowID"), filePolicyHash: str(source, "Hash")}
	spec["Annotations"].(map[string]any)[filePolicySpec] = fileSpecHash(spec)
	return spec, nil
}

func fileSpecHash(spec map[string]any) string {
	data := map[string]any{}
	for _, key := range []string{"Stages", "Final", "CustomPrerequisites", "AttestationPrerequisites"} {
		if value, ok := spec[key]; ok {
			data[key] = value
		}
	}
	body, _ := json.Marshal(data)
	return cubclient.SHA(body)
}

func fileNames(app string) (draft, workflow, invocation string) {
	return app + "-file-proposals", app + "-file-review", app + "-file-settings"
}

// PrepareFileProposals is owner setup for the opt-in WP8 experiment. The
// proposer later needs no owner configuration, workflow-edit or approval right.
// An existing policy is never silently changed during a file edit.
//
// For an app of any other kind, such as Kubernetes resources or a tfvars file,
// the draft holds a Unit for each of production's, and a proposal names the
// one function it runs, which the person reads as it is before approving.
func PrepareFileProposals(c cubclient.Client, app string) error {
	format := settingsFormat(c, app)
	draft, workflow, invocation := fileNames(app)
	source, err := c.Object("ChangeWorkflow", "changeworkflow", "get", app+"-live-approval", "--space", "workflows")
	if err != nil {
		return err
	}
	spec, err := fileReviewSpec(source, draft)
	if err != nil {
		return err
	}
	baseRules, err := c.Object("Space", "space", "get", app+"-base")
	if err != nil {
		return fmt.Errorf("could not read the app's validation rules: %w", err)
	}
	if existing, e := c.Object("ChangeWorkflow", "changeworkflow", "get", workflow, "--space", "workflows"); e == nil {
		if str(existing, "Annotations", filePolicySource) != str(source, "ChangeWorkflowID") || str(existing, "Annotations", filePolicySpec) == "" {
			return fmt.Errorf("an existing file-review workflow has no matching generated policy marker; it was preserved for owner review")
		}
		if str(existing, "Annotations", filePolicySpec) != "" && str(existing, "Annotations", filePolicySpec) != fileSpecHash(existing) {
			return fmt.Errorf("the owner changed the file-review workflow; it was preserved rather than overwritten")
		}
		if annotations, ok := existing["Annotations"].(map[string]any); ok {
			next := spec["Annotations"].(map[string]any)
			for key, value := range annotations {
				if _, generated := next[key]; !generated {
					next[key] = value
				}
			}
		}
	}
	body, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	if _, err = c.Input(body, "changeworkflow", "create", workflow, "--space", "workflows", "--from-stdin", "--allow-exists"); err != nil {
		return err
	}
	// Refresh is an explicit owner operation, preserving the original native
	// rule. The proposal path refuses a stale copy before writing anything.
	if _, err = c.Input(body, "changeworkflow", "update", workflow, "--space", "workflows", "--from-stdin"); err != nil {
		return err
	}
	env := format == "env" && envApp(c, app)
	commands := [][]string{
		{"space", "create", draft, "--allow-exists"},
		{"space", "update", draft, "--where-trigger", ruleSelector(baseRules, "WhereTrigger"), "--trigger-filter", ruleSelector(baseRules, "TriggerFilterID")},
	}
	if env {
		commands = append(commands,
			[]string{"unit", "create", "app", "--space", draft, "--upstream-unit", app + "-live/app", "--toolchain", "AppConfig/Env", "--allow-exists"},
			[]string{"invocation", "create", invocation, "AppConfig/Env", "--space", "workflows", "--allow-exists", "--parameter", "attributes", "--", "set-attributes", "template:{{.Params.attributes}}"})
	} else {
		units, err := rows(c, "unit", "list", "--space", app+"-live")
		if err != nil {
			return err
		}
		for _, r := range units {
			u := object(r, "Unit")
			slug := cubclient.String(u, "Slug")
			commands = append(commands, []string{"unit", "create", slug, "--space", draft, "--upstream-unit", app + "-live/" + slug, "--toolchain", cubclient.String(u, "ToolchainType"), "--allow-exists"})
		}
	}
	commands = append(commands, []string{"component", "update", "--patch", app, "--allowed-change-workflow", "workflows/" + workflow})
	for _, cmd := range commands {
		if _, err = c.Run(cmd...); err != nil {
			return err
		}
	}
	return nil
}

func fileProposalGrants(c cubclient.Client, app, who string) [][]string {
	draft, workflow, _ := fileNames(app)
	policy, err := c.Object("ChangeWorkflow", "changeworkflow", "get", workflow, "--space", "workflows")
	if err != nil || str(policy, "Annotations", filePolicySource) == "" {
		return nil
	}
	cmd := []string{"space", "update", draft}
	for _, right := range []string{"View", "ViewChildren", "Edit", "EditChildren", "Use", "UseChildren"} {
		cmd = append(cmd, "--permission", right+":"+who)
	}
	return [][]string{cmd}
}

func ruleSelector(space map[string]any, field string) string {
	if selector := str(space, field); selector != "" {
		return selector
	}
	return "-"
}

func currentFilePolicy(c cubclient.Client, app string) error {
	draft, workflow, _ := fileNames(app)
	policy, err := c.Object("ChangeWorkflow", "changeworkflow", "get", workflow, "--space", "workflows")
	if err != nil {
		return fmt.Errorf("owner setup is required for production file proposals: %w", err)
	}
	id := str(policy, "Annotations", filePolicySource)
	if id == "" {
		return fmt.Errorf("file workflow has no source policy; owner setup is required")
	}
	source, err := c.Object("ChangeWorkflow", "changeworkflow", "get", id, "--space", "workflows")
	if err != nil {
		return err
	}
	if str(source, "Hash") != str(policy, "Annotations", filePolicyHash) {
		return fmt.Errorf("the native approval rule changed; the owner must refresh file proposal setup before this edit can be proposed")
	}
	component, err := c.Object("Component", "component", "get", app)
	if err != nil {
		return err
	}
	allowed := false
	for _, v := range list(component, "AllowedChangeWorkflowIDs") {
		if text(v) == id {
			allowed = true
		}
	}
	reviewAllowed := false
	for _, value := range list(component, "AllowedChangeWorkflowIDs") {
		if text(value) == str(policy, "ChangeWorkflowID") {
			reviewAllowed = true
		}
	}
	if !reviewAllowed {
		return fmt.Errorf("the file-review workflow is not allowed; owner setup is incomplete")
	}
	if str(policy, "Annotations", filePolicySpec) == "" || str(policy, "Annotations", filePolicySpec) != fileSpecHash(policy) {
		return fmt.Errorf("the file-review rule changed; owner review is required before another file proposal")
	}
	want, err := fileReviewSpec(source, draft)
	if err != nil || fileSpecHash(want) != fileSpecHash(policy) {
		return fmt.Errorf("the file workflow needs the app's current native validation and approval rules; the owner must refresh file proposal setup")
	}
	baseRules, err := c.Object("Space", "space", "get", app+"-base")
	if err != nil {
		return fmt.Errorf("could not read the app's validation rules: %w", err)
	}
	draftRules, err := c.Object("Space", "space", "get", draft)
	if err != nil {
		return fmt.Errorf("could not read the file draft's validation rules: %w", err)
	}
	for _, field := range []string{"WhereTrigger", "TriggerFilterID"} {
		if ruleSelector(baseRules, field) != ruleSelector(draftRules, field) {
			return fmt.Errorf("the app's validation rules changed; the owner must refresh file proposal setup")
		}
	}
	if fileSetter(c, app) {
		if _, err := checkedFileProgram(c, app); err != nil {
			return err
		}
	}
	if !allowed {
		return fmt.Errorf("the source approval workflow is no longer allowed; the owner must refresh file proposal setup")
	}
	return nil
}

// ProposeFileSetting stages one immutable native invocation, then stops at
// the native live gate. It never approves, promotes live or uses an owner key.
// A draft is a review artifact, not a service observed running that setting.
func ProposeFileSetting(c cubclient.Client, app, key, value, why string) (string, error) {
	return ProposeFileSettings(c, app, map[string]string{key: value}, why)
}

// ProposeFileSettings uses the existing literal attribute-list setter. One
// immutable parameter holds the complete delta, so a multi-value file edit is
// one reviewed native change rather than several independently applied orders.
func ProposeFileSettings(c cubclient.Client, app string, values map[string]string, why string) (string, error) {
	if !appName.MatchString(app) || len(values) == 0 || strings.TrimSpace(why) == "" {
		return "", fmt.Errorf("file proposal requires an app, settings and their reason")
	}
	for key, value := range values {
		if !fileSettingName.MatchString(key) || secretSetting(key, value) {
			return "", fmt.Errorf("file proposal requires non-secret settings or validated secret references")
		}
	}
	if err := currentFilePolicy(c, app); err != nil {
		return "", err
	}
	draft, workflow, invocation := fileNames(app)
	live, err := c.Run("unit", "data", "app", "--space", app+"-live")
	if err != nil {
		return "", err
	}
	actual := envValues(string(live))
	attributes := []map[string]any{}
	for _, key := range sortedKeys(values) {
		if old, exists := actual[key]; exists && old == values[key] {
			continue
		}
		attributes = append(attributes, map[string]any{"ResourceType": "*", "AttributeName": key, "Path": key, "DataType": "string", "Value": values[key]})
	}
	if len(attributes) == 0 {
		return "", nil
	}
	parameter, err := json.Marshal(attributes)
	if err != nil {
		return "", err
	}
	unit, err := c.Object("Unit", "unit", "get", "app", "--space", draft)
	if err != nil {
		return "", err
	}
	hash := str(unit, "DataHash")
	if hash == "" {
		return "", fmt.Errorf("the draft has no native data hash")
	}
	if _, err = c.Input(live, "unit", "update", "app", "-", "--space", draft, "--if-match", hash, "--change-desc", "Prepare the current live settings for a file proposal"); err != nil {
		return "", err
	}
	name := fmt.Sprintf("file-%d", time.Now().UnixNano())
	order := draft + "/" + name
	if _, err = c.Run("changeorder", "create", name, "--space", draft, "--update-type", "Invoke", "--invocation", "workflows/"+invocation, "--param", "attributes="+string(parameter), "--where-unit", "Slug = 'app'", "--in-scope-space", draft+","+app+"-live", "--change-workflow", "workflows/"+workflow, "--description", why); err != nil {
		return "", err
	}
	if _, err = c.Run("variant", "promote", draft, "--change-order", order); err != nil {
		return order, err
	}
	prepared, err := c.Run("unit", "data", "app", "--space", draft)
	if err != nil {
		return order, err
	}
	expected := envValues(string(live))
	for key, value := range values {
		expected[key] = value
	}
	got := envValues(string(prepared))
	if len(got) != len(expected) {
		return order, fmt.Errorf("file draft does not match the requested settings; nothing was approved or promoted live")
	}
	for key, value := range expected {
		if actual, ok := got[key]; !ok || actual != value {
			return order, fmt.Errorf("file draft does not match the requested settings; nothing was approved or promoted live")
		}
	}
	return order, nil
}

// validateFileOrder reads the native gate on the tagged draft revision.
// The native promotion checks it again when applying to production.
func validateFileOrder(c cubclient.Client, orderID, draft, target string) error {
	body, _ := json.Marshal(map[string]any{"DryRun": true, "WhereSpace": "Slug = '" + target + "'", "ChangeOrderID": orderID})
	out, err := c.Input(body, "api", "POST", "promote", "--data", "-")
	var preview struct {
		Stages []struct {
			Gates []struct {
				Prerequisite, SpaceSlug, Message string
				Satisfied                        bool
			}
		}
	}
	if json.Unmarshal(out, &preview) != nil {
		return fmt.Errorf("could not read the file proposal's native validation: %v", err)
	}
	for _, stage := range preview.Stages {
		for _, gate := range stage.Gates {
			if gate.Prerequisite == "Validated" && gate.SpaceSlug == draft {
				if !gate.Satisfied {
					return fmt.Errorf("the team's rules stop this file proposal: %s", gate.Message)
				}
				return nil
			}
		}
	}
	return fmt.Errorf("the hub reported no validation result for the file proposal")
}

func FileProposalsReady(c cubclient.Client, app string) bool { return currentFilePolicy(c, app) == nil }

// fileOrderPreview reads the immutable native parameters. It never substitutes
// a merge preview for an invocation, which can deliberately change own values.
func fileOrderPreview(c cubclient.Client, co map[string]any, space string) ([]string, error) {
	base := str(co, "SpaceSlug")
	app := strings.TrimSuffix(base, "-file-proposals")
	if app == base || str(co, "UpdateType") != "Invoke" {
		return nil, fmt.Errorf("not a file proposal")
	}
	draft, _, _ := fileNames(app)
	if space != draft && space != app+"-live" {
		return nil, fmt.Errorf("file proposal has an unexpected target")
	}
	program, err := checkedFileProgram(c, app)
	if err != nil || str(program, "InvocationID") != str(co, "InvocationID") {
		// Not the env file's prepared setter: a change cub mini set proposed
		// for production's own value of any other kind, read as it runs.
		return ownOrderPreview(c, co, app, space)
	}
	if str(co, "WhereUnit") != "Slug = 'app'" || str(co, "UnitFilterID") != "" {
		return nil, fmt.Errorf("file proposal must select only its app unit; owner review is required")
	}
	if len(object(co, "Parameters")) != 1 {
		return nil, fmt.Errorf("file proposal has unexpected parameters")
	}
	var attributes []map[string]any
	if err := json.Unmarshal([]byte(str(co, "Parameters", "attributes")), &attributes); err != nil || len(attributes) == 0 {
		return nil, fmt.Errorf("file proposal has no literal settings delta")
	}
	body, err := c.Run("unit", "data", "app", "--space", space)
	if err != nil {
		return nil, err
	}
	actual := envValues(string(body))
	var lines []string
	seen := map[string]bool{}
	for _, a := range attributes {
		key, value := str(a, "Path"), str(a, "Value")
		_, isString := a["Value"].(string)
		if len(a) != 5 || !isString || !fileSettingName.MatchString(key) || seen[key] || str(a, "ResourceType") != "*" || str(a, "AttributeName") != key || str(a, "DataType") != "string" || secretSetting(key, value) {
			return nil, fmt.Errorf("file proposal contains an unsupported attribute")
		}
		seen[key] = true
		if actual[key] != value {
			lines = append(lines, fmt.Sprintf("app: %s=%s → %s=%s", key, actual[key], key, value))
		}
	}
	if len(lines) == 0 {
		return []string{"nothing: it would change no value"}, nil
	}
	return lines, nil
}

func checkedFileProgram(c cubclient.Client, app string) (map[string]any, error) {
	_, _, invocation := fileNames(app)
	program, err := c.Object("Invocation", "invocation", "get", invocation, "--space", "workflows")
	if err != nil || str(program, "ToolchainType") != "AppConfig/Env" {
		return nil, fmt.Errorf("file proposal does not use its prepared native invocation")
	}
	functions := list(program, "FunctionInvocations")
	if len(functions) != 1 || str(functions[0], "FunctionName") != "set-attributes" {
		return nil, fmt.Errorf("file invocation changed; owner review is required")
	}
	function := functions[0].(map[string]any)
	if str(program, "ChannelID") != "" || str(function, "WhereResource") != "" || len(list(function, "Clearance")) != 0 || len(object(function, "Guards")) != 0 {
		return nil, fmt.Errorf("file invocation has additional execution policy; owner review is required")
	}
	args := list(functions[0].(map[string]any), "Arguments")
	if len(args) != 1 || str(args[0], "ParameterName") != "attribute-list" || str(args[0], "Value") != "{{.Params.attributes}}" || str(args[0], "Evaluator") != "template" {
		return nil, fmt.Errorf("file invocation arguments changed; owner review is required")
	}

	return program, nil
}
