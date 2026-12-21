package promote

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// envApp says production's settings are one env file, the kind a file
// proposal sets by its prepared, literal setter.
func envApp(c cubclient.Client, app string) bool {
	u, err := c.Object("Unit", "unit", "get", "--space", app+"-live", "app")
	return err == nil && cubclient.String(u, "ToolchainType") == "AppConfig/Env"
}

// fileSetter says production's own values are proposed by the env file's
// prepared, literal setter: an app adopted from env files, whose production
// is one AppConfig/Env Unit. Anything else, a tfvars app held as env text
// included, is proposed as the one function cub mini set would run.
func fileSetter(c cubclient.Client, app string) bool {
	return settingsFormat(c, app) == "env" && envApp(c, app)
}

// ownProposalsReady makes sure production's own values can be proposed: the
// draft and the review workflow that keeps production's approval rule. When
// they are missing, they are made, which only a sign-in that may set up the
// app's approval can do; an agent's key is told the person does it once.
func ownProposalsReady(c cubclient.Client, app string) error {
	_, review, _ := fileNames(app)
	policy, err := c.Object("ChangeWorkflow", "changeworkflow", "get", review, "--space", "workflows")
	if err != nil || str(policy, "Annotations", filePolicySource) == "" {
		if err := PrepareFileProposals(c, app); err != nil {
			return fmt.Errorf("the way to propose production's own values is not set up, and setting it up here failed: %w", hubError(err))
		}
	}
	return currentFilePolicy(c, app)
}

var whereOneUnit = regexp.MustCompile(`^Slug = '([A-Za-z0-9][A-Za-z0-9._-]*)'$`)

// whereResource is the resource filter for one resource, named as cub mini set
// names it: KIND/NAME or KIND/NAMESPACE/NAME.
func whereResource(resource string) string {
	parts := strings.Split(resource, "/")
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	switch len(parts) {
	case 2:
		return "kind = " + quote(parts[0]) + " AND metadata.name = " + quote(parts[1])
	case 3:
		return "kind = " + quote(parts[0]) + " AND metadata.namespace = " + quote(parts[1]) + " AND metadata.name = " + quote(parts[2])
	}
	return ""
}

// ownCall is the one function a proposal for production's own value runs,
// as its invocation holds it.
type ownCall struct {
	unit, toolchain, function, where string
	args                             []string
}

func (o ownCall) String() string {
	s := fmt.Sprintf("%s: runs %s %s", o.unit, o.function, strings.Join(o.args, " "))
	if o.where != "" {
		s += " on " + o.where
	}
	return strings.TrimSpace(s)
}

// dryRun is what the call would change in a Space now, one line a value.
func (o ownCall) dryRun(c cubclient.Client, space string) ([]string, error) {
	a := []string{"function", "do", "--space", space, "--unit", o.unit, "--toolchain", o.toolchain, "--dry-run", "-o", "mutations"}
	if o.where != "" {
		a = append(a, "--where-resource", o.where)
	}
	out, err := c.Run(append(append(a, "--", o.function), o.args...)...)
	if err != nil {
		return nil, hubError(err)
	}
	return mutationLines(o.unit, string(out)), nil
}

// mutationLines reads cub's -o mutations as one line a value changed:
// UNIT: PATH old → new, PATH new added, or PATH removed.
func mutationLines(unit, out string) []string {
	var lines []string
	op, path := "", ""
	for _, l := range strings.Split(ansi.ReplaceAllString(out, ""), "\n") {
		t := strings.TrimSpace(l)
		switch {
		case t == "":
		case strings.HasPrefix(t, "~ [") || strings.HasPrefix(t, "+ [") || strings.HasPrefix(t, "- ["):
			if i := strings.Index(t, "] "); i > 0 {
				op, path = t[3:i], t[i+2:]
			}
			if op == "Delete" {
				lines = append(lines, fmt.Sprintf("%s: %s removed", unit, path))
				op, path = "", ""
			}
		case path != "" && strings.Contains(t, " → "):
			lines = append(lines, fmt.Sprintf("%s: %s %s", unit, path, t))
			op, path = "", ""
		case path != "" && op == "Add":
			lines = append(lines, fmt.Sprintf("%s: %s %s added", unit, path, t))
			op, path = "", ""
		}
	}
	return lines
}

// ownOrderPreview reads a proposal for production's own value that is not
// the env file's prepared setter: it names one function, run on one Unit,
// and what it changes is read by running that function as a dry run where
// the order would take it now, never from what the proposer wrote about it.
func ownOrderPreview(c cubclient.Client, co map[string]any, app, space string) ([]string, error) {
	draft, _, _ := fileNames(app)
	m := whereOneUnit.FindStringSubmatch(str(co, "WhereUnit"))
	if m == nil || str(co, "UnitFilterID") != "" || len(object(co, "Parameters")) != 0 {
		return nil, fmt.Errorf("a proposal for production's own value must run on one Unit, with no parameters; owner review is required")
	}
	inv, err := c.Object("Invocation", "invocation", "get", str(co, "InvocationID"), "--space", draft)
	if err != nil {
		return nil, fmt.Errorf("a proposal for production's own value must run an invocation kept in %s: %v", draft, hubError(err))
	}
	fns := list(inv, "FunctionInvocations")
	if len(fns) != 1 || str(inv, "ChannelID") != "" {
		return nil, fmt.Errorf("a proposal for production's own value must run one function; owner review is required")
	}
	fn := fns[0].(map[string]any)
	if len(list(fn, "Clearance")) != 0 || len(object(fn, "Guards")) != 0 {
		return nil, fmt.Errorf("the proposal's function has additional execution policy; owner review is required")
	}
	call := ownCall{unit: m[1], toolchain: str(inv, "ToolchainType"), function: str(fn, "FunctionName"), where: str(fn, "WhereResource")}
	for _, a := range list(fn, "Arguments") {
		if str(a, "Evaluator") != "" {
			return nil, fmt.Errorf("the proposal's function computes an argument; owner review is required")
		}
		call.args = append(call.args, fmt.Sprint(at(a, "Value")))
	}
	if space == draft {
		return []string{call.String()}, nil
	}
	lines, err := call.dryRun(c, space)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return []string{"nothing: it would change no value"}, nil
	}
	return lines, nil
}

// proposeOwnChange proposes one function run on production's own Unit, for
// an app of any kind: the draft takes production's current data, the change
// is made there under a change order of the review workflow, and production
// takes it, protected, only once the person approves that order.
func proposeOwnChange(c cubclient.Client, app string, call ownCall, reason string) (string, []string, error) {
	draft, review, _ := fileNames(app)
	live := app + "-live"
	lines, err := call.dryRun(c, live)
	if err != nil {
		return "", nil, err
	}
	if len(lines) == 0 {
		return "", nil, nil
	}
	if _, err := c.Run("unit", "create", call.unit, "--space", draft, "--upstream-unit", live+"/"+call.unit, "--toolchain", call.toolchain, "--allow-exists"); err != nil {
		return "", nil, hubError(err)
	}
	data, err := c.Run("unit", "data", call.unit, "--space", live)
	if err != nil {
		return "", nil, hubError(err)
	}
	unit, err := c.Object("Unit", "unit", "get", call.unit, "--space", draft)
	if err != nil {
		return "", nil, hubError(err)
	}
	if _, err := c.Input(data, "unit", "update", call.unit, "-", "--space", draft, "--if-match", str(unit, "DataHash"), "--change-desc", "Production's current "+call.unit+", for a proposal"); err != nil && !strings.Contains(err.Error(), "no change") {
		return "", nil, hubError(err)
	}
	name := fmt.Sprintf("own-%d", time.Now().UnixNano())
	inv := []string{"invocation", "create", "--space", draft}
	if call.where != "" {
		inv = append(inv, "--set", "FunctionInvocations.0.WhereResource="+call.where)
	}
	inv = append(append(inv, name, call.toolchain, "--", call.function), call.args...)
	if _, err := c.Run(inv...); err != nil {
		return "", nil, hubError(err)
	}
	order := draft + "/" + name
	if _, err := c.Run("changeorder", "create", name, "--space", draft, "--update-type", "Invoke", "--invocation", draft+"/"+name,
		"--where-unit", "Slug = '"+call.unit+"'", "--in-scope-space", draft+","+live, "--change-workflow", "workflows/"+review, "--description", reason); err != nil {
		return "", nil, hubError(err)
	}
	if _, err := c.Run("variant", "promote", draft, "--change-order", order); err != nil {
		return order, nil, hubError(err)
	}
	return order, lines, nil
}

// ownProposalSaid is what a proposal for production's own value says: what
// it changes, that production waits, and the person's approve line.
func ownProposalSaid(order string, lines []string) string {
	for i, l := range lines {
		lines[i] = plainLine(l)
	}
	return fmt.Sprintf("ConfigHub: proposed for production's own settings:\n  %s\nProduction keeps its current values until you approve it. To see the change and approve it, in a terminal:\n  %s mini approve %s\n",
		strings.Join(lines, "\n  "), personCub(), order)
}
