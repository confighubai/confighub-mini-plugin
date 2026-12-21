package promote

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// ConfigHub v0.11 renamed a Component's ChangeWorkflowRequired to
// RequireChangeWorkflow, and cub's --change-workflow-required to
// --require-change-workflow. Its meaning did not change. A cub from v0.11
// still takes the old flag, but sends the new field whichever flag is given,
// and each server refuses the other's field ("patch contains invalid
// attributes"). No one flag serves both, so the write is picked by the
// server's version: on v0.11 and later, the flag; on an earlier server, such
// as an older organization's server, a merge patch of the old field through
// cub api, which does not check the patch against cub's own schema. Reads
// accept either name.

// requireWorkflowFlag is the cub flag that makes a Component take changes only
// by change order, on a server from ConfigHub v0.11 or later.
const requireWorkflowFlag = "--require-change-workflow"

// workflowRequired reports whether a Component, as cub prints it, takes
// changes only by change order, under the field's old name or its new one.
func workflowRequired(comp map[string]any) bool {
	for _, k := range []string{"RequireChangeWorkflow", "ChangeWorkflowRequired"} {
		if v, ok := comp[k].(bool); ok && v {
			return true
		}
	}
	return false
}

// requiredOn reports whether a Component on a hub takes changes only by
// change order. A cub from v0.11 drops the old field from what it prints, so
// on a server from before v0.11 the Component is read as the server gives it,
// through cub api. A Component that cannot be read that way is taken as
// requiring one: it is safer to look for an approval that is not there than
// to miss one that is.
func requiredOn(c cubclient.Client, comp map[string]any) bool {
	if workflowRequired(comp) {
		return true
	}
	if !beforeRename(c) {
		return false
	}
	b, err := c.Run("api", "GET", "component/"+cubclient.String(comp, "ComponentID"))
	if err != nil {
		return true
	}
	var raw map[string]any
	if json.Unmarshal(b, &raw) != nil {
		return true
	}
	if nested, ok := raw["Component"].(map[string]any); ok {
		raw = nested
	}
	return workflowRequired(raw)
}

// requireWorkflow makes a Component take changes only by change order, and
// allows the workflows named, as cub's --allowed-change-workflow takes them.
func requireWorkflow(c cubclient.Client, component string, allowed []string) error {
	if !beforeRename(c) {
		args := []string{"component", "update", "--patch", component, requireWorkflowFlag}
		if len(allowed) > 0 {
			args = append(args, "--allowed-change-workflow", strings.Join(allowed, ","))
		}
		_, err := c.Run(args...)
		return hubError(err)
	}
	if len(allowed) > 0 {
		if _, err := c.Run("component", "update", "--patch", component, "--allowed-change-workflow", strings.Join(allowed, ",")); err != nil {
			return hubError(err)
		}
	}
	comp, err := c.Object("Component", "component", "get", component)
	if err != nil {
		return hubError(err)
	}
	_, err = c.Input([]byte(`{"ChangeWorkflowRequired":true}`), "api", "PATCH", "component/"+cubclient.String(comp, "ComponentID"),
		"--content-type", "application/merge-patch+json", "--data", "-")
	return hubError(err)
}

var (
	serverVersions sync.Map // config and context → whether the server predates the rename
	serverVersion  = regexp.MustCompile(`(?s)Server Version:.*?Version:\s*v?(\d+)\.(\d+)\.`)
)

// beforeRename reports whether the hub runs a ConfigHub server from before
// v0.11, which names the field ChangeWorkflowRequired. A version that cannot
// be read, such as a development build's, is taken as v0.11 or later.
func beforeRename(c cubclient.Client) bool {
	key := c.Config + "\x00" + c.Context
	if v, ok := serverVersions.Load(key); ok {
		return v.(bool)
	}
	// cub version prints the server's version even when it exits non-zero
	// because cub and the server differ.
	out, _ := c.Run("version")
	before := false
	if m := serverVersion.FindSubmatch(out); m != nil {
		major, _ := strconv.Atoi(string(m[1]))
		minor, _ := strconv.Atoi(string(m[2]))
		before = major == 0 && minor < 11
	}
	serverVersions.Store(key, before)
	return before
}
