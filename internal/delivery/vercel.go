package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// Vercel runs the vercel command for one linked folder, in one scope.
// Config is the optional directory of the delivery process's own Vercel
// sign-in; Bin is the vercel command, "vercel" when empty. ReadOnly lets it
// run only the commands that read the project, for a step that must change
// nothing on Vercel.
type Vercel struct {
	Dir, Scope, Config, Bin string
	ReadOnly                bool
}

// vercelReads are the vercel commands that read a project and write nothing
// to Vercel.
func vercelReads(args []string) bool {
	if len(args) < 2 {
		return false
	}
	switch args[0] + " " + args[1] {
	case "project inspect", "env ls", "env pull":
		return true
	}
	return false
}

func (v Vercel) run(out any, input string, args ...string) error {
	if v.ReadOnly && !vercelReads(args) && !plantedIs("read-only-off") {
		return fmt.Errorf("Vercel %s was not run: this step only reads Vercel", args[0])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	args = append(args, "--scope", v.Scope)
	if v.Config != "" {
		args = append(args, "--global-config", v.Config)
	}
	if out != nil {
		args = append(args, "--json")
	}
	bin := v.Bin
	if bin == "" {
		bin = "vercel"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = v.Dir
	cmd.Stdin = strings.NewReader(input)
	data, err := cmd.Output()
	if err != nil {
		// CLI output can contain environment values. Report the operation only.
		return fmt.Errorf("Vercel %s failed: %w", args[0], err)
	}
	if out != nil && decodeJSON(data, out) != nil {
		return fmt.Errorf("Vercel %s returned unexpected JSON", args[0])
	}
	return nil
}

// decodeJSON reads the JSON object the vercel command printed, after any
// lines of other text before it.
func decodeJSON(data []byte, out any) error {
	err := json.Unmarshal(data, out)
	if err == nil {
		return nil
	}
	for i := 0; i < len(data); i++ {
		if data[i] == '{' && (i == 0 || data[i-1] == '\n') {
			return json.Unmarshal(data[i:], out)
		}
	}
	return err
}

// unwrapped is the object that holds key: the one printed, or the one
// object inside it that does. The vercel command prints its answer at the
// top level in a person's terminal, and has been seen to wrap it in an
// agent's session, as {"status":"ok","deployment":{...}}.
func unwrapped(top map[string]json.RawMessage, key string) map[string]json.RawMessage {
	if _, ok := top[key]; ok {
		return top
	}
	var found map[string]json.RawMessage
	for _, raw := range top {
		var inner map[string]json.RawMessage
		if json.Unmarshal(raw, &inner) == nil {
			if _, ok := inner[key]; ok {
				if found != nil {
					return nil
				}
				found = inner
			}
		}
	}
	return found
}

// vercelEnvRow is one variable as vercel env ls lists it.
type vercelEnvRow struct {
	Key, Type, GitBranch string
	Target               []string
}

// envRows lists the project's variables for one environment, read from the
// top level of what vercel env ls prints or from the one object it is
// wrapped in.
func (v Vercel) envRows(projectID, environment string) ([]vercelEnvRow, error) {
	var top map[string]json.RawMessage
	if err := v.run(&top, "", "env", "ls", "--environment", environment, "--project", projectID); err != nil {
		return nil, err
	}
	holder := unwrapped(top, "envs")
	var rows []vercelEnvRow
	if holder == nil || json.Unmarshal(holder["envs"], &rows) != nil || rows == nil {
		return nil, errors.New("Vercel did not return an environment list")
	}
	return rows, nil
}

var vercelEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// VercelEnvName says whether a setting's name is one Vercel takes.
func VercelEnvName(name string) bool { return vercelEnvName.MatchString(name) }

// VercelNames reads a comma-separated list of the nonsecret settings a
// delivery manages.
func VercelNames(keys string) ([]string, error) {
	var names []string
	for _, key := range strings.Split(keys, ",") {
		if !vercelEnvName.MatchString(key) || journal.Credential(key, "") || slices.Contains(names, key) {
			return nil, errors.New("--keys must list unique nonsecret environment variable names")
		}
		names = append(names, key)
	}
	return names, nil
}

// vercelLiteral is the values delivered in the first version: literal ones.
// This avoids ambiguous dotenv escaping or interpolation between ConfigHub
// and the Vercel CLI.
var vercelLiteral = regexp.MustCompile(`^[A-Za-z0-9_.:/ -]+$`)

func vercelSelected(data []byte, names []string) (map[string]string, error) {
	all, ok := journal.Flat("app.env", data)
	if !ok {
		return nil, errors.New("approved revision is not an environment file")
	}
	values := make(map[string]string, len(names))
	for _, name := range names {
		value, ok := all[name]
		secret := strings.HasPrefix(value, "secret://") || journal.Credential(name, value)
		if !ok || !vercelLiteral.MatchString(value) || strings.TrimSpace(value) != value || (secret && !plantedIs("credential-sent")) {
			return nil, fmt.Errorf("approved setting %s is missing, empty, or unsupported", name)
		}
		values[name] = value
	}
	return values, nil
}

// VercelLink is what vercel link leaves in a folder: the project's ID, its
// team's or account's ID, and, from newer versions of the CLI, its name.
type VercelLink struct {
	ProjectID   string `json:"projectId"`
	OrgID       string `json:"orgId"`
	ProjectName string `json:"projectName"`
}

var vercelID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ReadVercelLink reads the folder's .vercel/project.json.
func ReadVercelLink(dir string) (VercelLink, error) {
	var link VercelLink
	data, err := os.ReadFile(filepath.Join(dir, ".vercel", "project.json"))
	if err != nil || len(data) > 64<<10 || json.Unmarshal(data, &link) != nil || !vercelID.MatchString(link.ProjectID) || !vercelID.MatchString(link.OrgID) {
		return VercelLink{}, errors.New("run vercel link in the app's folder first")
	}
	return link, nil
}

// VercelProject is the project as Vercel describes it.
type VercelProject struct {
	ID    string
	Name  string
	Owner struct{ Slug string }
}

// Inspect asks Vercel for the project, by its name or ID.
func (v Vercel) Inspect(project string) (VercelProject, error) {
	var top map[string]json.RawMessage
	if err := v.run(&top, "", "project", "inspect", project); err != nil {
		return VercelProject{}, err
	}
	var remote VercelProject
	holder := unwrapped(top, "id")
	if holder == nil {
		return VercelProject{}, errors.New("Vercel project inspect returned unexpected JSON")
	}
	raw, _ := json.Marshal(holder)
	if json.Unmarshal(raw, &remote) != nil {
		return VercelProject{}, errors.New("Vercel project inspect returned unexpected JSON")
	}
	return remote, nil
}

// LinkedProject is the ID of the project the folder is linked to, once
// Vercel says that project is the one named, in the scope given.
func (v Vercel) LinkedProject(project string) (string, error) {
	link, err := ReadVercelLink(v.Dir)
	if err != nil {
		return "", err
	}
	remote, err := v.Inspect(project)
	if err != nil {
		return "", err
	}
	if remote.ID != link.ProjectID || remote.Owner.Slug != v.Scope {
		return "", errors.New("the linked project does not match the requested Vercel project and scope")
	}
	return link.ProjectID, nil
}

// sensitiveText is what vercel env pull writes as the value of a variable
// Vercel will not show. It is never a value.
const sensitiveText = "[SENSITIVE]"

// Values reads the production values of the managed settings the project
// holds, and names those Vercel holds as sensitive, which it will not show:
// Vercel makes a variable sensitive by default, so a delivery replaces them.
// A managed setting that is shared, duplicated or tied to a Git branch is
// refused.
func (v Vercel) Values(projectID string, managed map[string]string) (map[string]string, []string, error) {
	rows, err := v.envRows(projectID, "production")
	if err != nil {
		return nil, nil, err
	}
	listed := map[string]int{}
	for _, row := range rows {
		if slices.Contains(row.Target, "production") {
			listed[row.Key]++
		}
	}
	result := map[string]string{}
	found := map[string]bool{}
	var hidden []string
	for _, row := range rows {
		if _, use := managed[row.Key]; !use || !slices.Contains(row.Target, "production") {
			continue
		}
		single := listed[row.Key] == 1 && row.GitBranch == "" && len(row.Target) == 1
		if row.Type == "sensitive" && (single || plantedIs("hidden-any-replaced")) {
			hidden = append(hidden, row.Key)
			continue
		}
		if !single || (row.Type != "plain" && row.Type != "encrypted") {
			return nil, nil, fmt.Errorf("Vercel setting %s is shared with another environment, listed twice, or tied to a Git branch; delivery refused", row.Key)
		}
		found[row.Key] = true
	}
	sort.Strings(hidden)
	if len(found) == 0 {
		return result, hidden, nil
	}
	// The list reports encryption metadata and may return ciphertext. Pull
	// the readable values into a private directory, then delete it.
	tmp, err := os.MkdirTemp("", "vercel-delivery-env-")
	if err != nil {
		return nil, nil, errors.New("cannot create private read-back directory")
	}
	defer os.RemoveAll(tmp)
	pulled := filepath.Join(tmp, ".env")
	if err := v.run(nil, "", "env", "pull", pulled, "--environment", "production", "--project", projectID, "--yes"); err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(pulled)
	if err != nil {
		return nil, nil, errors.New("cannot read Vercel's pulled environment")
	}
	values, ok := journal.Flat("app.env", data)
	if !ok {
		return nil, nil, errors.New("cannot parse Vercel's pulled environment")
	}
	for key := range found {
		value, ok := values[key]
		if !ok || value == sensitiveText || journal.Credential(key, value) {
			return nil, nil, fmt.Errorf("Vercel setting %s is unreadable or protected", key)
		}
		result[key] = value
	}
	return result, hidden, nil
}

// VercelReceipt is what one delivery to Vercel did.
type VercelReceipt struct {
	Project, Order, SHA256, Deployment string
	Revision                           int
	// Changed is the settings whose values this delivery wrote, and
	// Replaced those of them Vercel would not show before.
	Changed  []string `json:"-"`
	Replaced []string `json:"-"`
}

// VercelDeliver applies the named nonsecret settings of the approved
// revision released returns to the project's production environment, then
// stages a deployment and promotes it once the approval is read again. In
// compare mode it writes nothing, and a difference is a *Drift naming the
// settings.
func VercelDeliver(mode string, v Vercel, project, order string, revision int, names []string, released func() ([]byte, error)) (VercelReceipt, error) {
	if mode != "apply" && mode != "compare" {
		return VercelReceipt{}, errors.New("choose apply or compare")
	}
	snapshot, err := released()
	if err != nil {
		return VercelReceipt{}, err
	}
	desired, err := vercelSelected(snapshot, names)
	if err != nil {
		return VercelReceipt{}, err
	}
	unchanged := func(err error) error { return &HostError{Err: err, State: "Nothing was changed on Vercel."} }
	projectID, err := v.LinkedProject(project)
	if err != nil {
		return VercelReceipt{}, unchanged(err)
	}
	if mode == "apply" {
		lock, err := os.OpenFile(filepath.Join(v.Dir, ".vercel", "confighub-delivery.lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return VercelReceipt{}, unchanged(errors.New("cannot open the local delivery lock"))
		}
		defer lock.Close()
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return VercelReceipt{}, unchanged(errors.New("another delivery is running in this checkout"))
		}
		again, err := released()
		if (err != nil || !bytes.Equal(snapshot, again)) && !plantedIs("no-recheck") {
			return VercelReceipt{}, unchanged(errors.New("approval or production revision changed before writing project settings"))
		}
	}
	current, hidden, err := v.Values(projectID, desired)
	if err != nil {
		return VercelReceipt{}, unchanged(err)
	}
	var changed, differ []string
	for _, key := range names {
		if value, exists := current[key]; !exists || value != desired[key] {
			changed = append(changed, key)
			if !slices.Contains(hidden, key) {
				differ = append(differ, key)
			}
		}
	}
	if mode == "compare" {
		if len(changed) > 0 {
			return VercelReceipt{}, &Drift{Host: "Vercel's production", Keys: differ, Hidden: hidden}
		}
		return VercelReceipt{Project: projectID, Order: order, SHA256: cubclient.SHA(snapshot), Revision: revision}, nil
	}
	settingsOnly := func(err error) error {
		return &HostError{Err: err, State: "Vercel's project settings may hold some of the approved values; the deployment serving production was not changed."}
	}
	for i, key := range changed {
		err := v.run(nil, desired[key], "env", "add", key, "--environment", "production", "--project", projectID, "--type", "config", "--force", "--yes")
		if err != nil {
			if i == 0 {
				return VercelReceipt{}, unchanged(err)
			}
			return VercelReceipt{}, settingsOnly(err)
		}
	}
	updated, still, err := v.Values(projectID, desired)
	if err != nil || len(still) > 0 || !maps.Equal(updated, desired) {
		return VercelReceipt{}, settingsOnly(errors.New("Vercel project settings did not match the approved values after writing"))
	}
	// Recheck the approval and the live head after updating project settings,
	// before a new deployment is exposed to production traffic.
	// The vercel command prints the deployment at the top level in a
	// person's terminal, and inside "deployment" when it finds itself in an
	// agent's session. A delivery runs in either.
	type made struct{ ID, URL, ReadyState string }
	var deployment struct {
		made
		Deployment made
	}
	if err := v.run(&deployment, "", "deploy", "--prod", "--project", projectID, "--yes", "--force", "--skip-domain",
		"--meta", fmt.Sprintf("confighubRevision=%d", revision), "--meta", "confighubSnapshot="+cubclient.SHA(snapshot)); err != nil {
		return VercelReceipt{}, settingsOnly(err)
	}
	d := deployment.Deployment
	if d.ID == "" && !plantedIs("agent-shape-only") {
		d = deployment.made
	}
	if d.ID == "" || d.ReadyState != "READY" {
		return VercelReceipt{}, settingsOnly(errors.New("Vercel deployment did not report a ready ID"))
	}
	unpromoted := func(err error) error {
		return &HostError{Err: err, State: fmt.Sprintf("Vercel made deployment %s and did not promote it; production still serves the deployment it served before.", d.ID)}
	}
	again, err := released()
	if (err != nil || !bytes.Equal(snapshot, again)) && !plantedIs("no-recheck") {
		return VercelReceipt{}, unpromoted(errors.New("approval or production revision changed during deployment; deployment was left unpromoted"))
	}
	updated, still, err = v.Values(projectID, desired)
	if err != nil || len(still) > 0 || !maps.Equal(updated, desired) {
		return VercelReceipt{}, unpromoted(errors.New("Vercel project settings changed during deployment; deployment was left unpromoted"))
	}
	if err := v.run(nil, "", "promote", d.ID, "--yes"); err != nil {
		return VercelReceipt{}, unpromoted(fmt.Errorf("%w; inspect deployment %s before retrying", err, d.ID))
	}
	return VercelReceipt{Project: projectID, Order: order, SHA256: cubclient.SHA(snapshot), Deployment: d.ID, Revision: revision, Changed: changed, Replaced: hidden}, nil
}

// ProductionNames is the names of the settings the project holds for
// production, without their values, and which of them Vercel holds as
// sensitive and will not show.
func (v Vercel) ProductionNames(projectID string) (names, hidden map[string]bool, err error) {
	rows, err := v.envRows(projectID, "production")
	if err != nil {
		return nil, nil, err
	}
	names, hidden = map[string]bool{}, map[string]bool{}
	for _, row := range rows {
		if slices.Contains(row.Target, "production") {
			names[row.Key] = true
			if row.Type == "sensitive" {
				hidden[row.Key] = true
			}
		}
	}
	return names, hidden, nil
}

// Readable reads the project's variables for one environment, production or
// preview, as a delivery can manage them: each set for that environment
// alone, for every branch, once. It returns the values of the plain and
// encrypted ones whose value can be read back and is literal; the names of
// the sensitive ones, which Vercel makes by default and will not show; and
// how many others stay on Vercel as they are: shared, branch, duplicated or
// system variables, and values a delivery could not send. Only the names
// vercel env ls lists are taken from what env pull writes, which holds
// Vercel's own variables too. It runs only commands that read.
func (v Vercel) Readable(projectID, environment string) (map[string]string, []string, int, error) {
	v.ReadOnly = true
	rows, err := v.envRows(projectID, environment)
	if err != nil {
		return nil, nil, 0, err
	}
	seen := map[string]int{}
	for _, row := range rows {
		if slices.Contains(row.Target, environment) {
			seen[row.Key]++
		}
	}
	readable := map[string]bool{}
	var hidden []string
	left := 0
	for _, row := range rows {
		if !slices.Contains(row.Target, environment) {
			continue
		}
		single := seen[row.Key] == 1 && row.GitBranch == "" && len(row.Target) == 1 && vercelEnvName.MatchString(row.Key)
		switch {
		case single && row.Type == "sensitive":
			hidden = append(hidden, row.Key)
		case single && (row.Type == "plain" || row.Type == "encrypted"):
			readable[row.Key] = true
		default:
			left++
		}
	}
	sort.Strings(hidden)
	values := map[string]string{}
	if len(readable) == 0 {
		return values, hidden, left, nil
	}
	// The list may hold ciphertext. The readable values are pulled into a
	// private directory, which is deleted at once.
	tmp, err := os.MkdirTemp("", "vercel-start-env-")
	if err != nil {
		return nil, nil, 0, errors.New("cannot create a private folder to read Vercel's settings into")
	}
	defer os.RemoveAll(tmp)
	pulled := filepath.Join(tmp, ".env")
	if err := v.run(nil, "", "env", "pull", pulled, "--environment", environment, "--project", projectID, "--yes"); err != nil {
		return nil, nil, 0, err
	}
	data, err := os.ReadFile(pulled)
	if err != nil {
		return nil, nil, 0, errors.New("cannot read Vercel's pulled settings")
	}
	all, ok := journal.Flat("app.env", data)
	if !ok {
		return nil, nil, 0, errors.New("cannot parse Vercel's pulled settings")
	}
	for key := range readable {
		value, ok := all[key]
		switch {
		case ok && value == sensitiveText && !plantedIs("sensitive-text-read"):
			hidden = append(hidden, key)
		case !ok || !vercelLiteral.MatchString(value) || strings.TrimSpace(value) != value:
			left++
		default:
			values[key] = value
		}
	}
	sort.Strings(hidden)
	return values, hidden, left, nil
}
