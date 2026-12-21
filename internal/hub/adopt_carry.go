package hub

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// copyRecordForAdopt is a test seam around copyRecord so adopt-time auto-carry
// can be verified without spinning up a live hub.
var copyRecordForAdopt = copyRecord

// adoptTargetDir extracts the folder argument passed to `cub repo adopt` (or
// defaults to the current working directory).
func adoptTargetDir(adoptArgs []string) string {
	valueFlags := map[string]bool{
		"--name":        true,
		"--live":        true,
		"--staging":     true,
		"--agent":       true,
		"--from":        true,
		"--note":        true,
		"--change-desc": true,
		"--context":     true,
		"--space":       true,
		"--variant":     true,
	}
	for i := 0; i < len(adoptArgs); i++ {
		a := adoptArgs[i]
		if a == "--" {
			if i+1 < len(adoptArgs) {
				return adoptArgs[i+1]
			}
			break
		}
		if strings.HasPrefix(a, "-") {
			if !strings.Contains(a, "=") && valueFlags[a] {
				i++
			}
			continue
		}
		return a
	}
	cwd, _ := os.Getwd()
	return cwd
}

// hasUncopiedLocalRecord reports whether project has any keepable local agent
// config changes (or MCP changes) not yet copied into ctx.
func hasUncopiedLocalRecord(project, ctx string) bool {
	for _, f := range journal.RecordHistory(project) {
		if ok, _ := journal.Keepable(f.KeepFile); !ok {
			continue
		}
		through := journal.CopiedThrough(project, ctx, componentFor(project, f.File))
		for _, st := range f.Steps {
			if st.At.After(through) {
				return true
			}
		}
	}
	return len(journal.MCPChanges(project)) > 0
}

// carryLocalRecordAfterAdopt automatically imports uncopied local agent change
// records from ~/.confighub/agent-changes into the active hub immediately after
// a successful `cub repo adopt`, eliminating the need for a separate
// `cub local to-hub` command during Zero Hub -> Local/Cloud Hub upgrades.
//
// When there is no uncopied local record for the adopted folder (or on
// --dry-run / --help), it returns silently with zero output.
func carryLocalRecordAfterAdopt(cub string, adoptArgs []string, out io.Writer) {
	if hasHelpFlag(adoptArgs) || hasArg(adoptArgs, "--dry-run") {
		return
	}
	cfg := os.Getenv("CUB_CONFIG")
	ctx := os.Getenv("CUB_CONTEXT")
	if cfg == "" || ctx == "" {
		return
	}
	dir := adoptTargetDir(adoptArgs)
	if dir == "" {
		return
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	project := journal.Project(dir)
	if !hasUncopiedLocalRecord(project, ctx) {
		return
	}
	if err := copyRecordForAdopt(cub, []string{"--from-record", "--dir", project}); err != nil {
		fmt.Fprintf(out, "Note: could not auto-carry local agent history into %s (%v); run `cub local to-hub --yes` to retry.\n", ctx, err)
		return
	}
	fmt.Fprintf(out, "Carried local agent change history into %s.\n", ctx)
}
