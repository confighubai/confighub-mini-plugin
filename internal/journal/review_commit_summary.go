package journal

import (
	"fmt"
	"io"
	"strings"
)

// writeCommitSummary writes a short, host-agnostic 3-6 line plain-text summary
// of configuration changes and their reasons for a commit message, PR/MR
// description (GitHub, GitLab, Gitea, Bitbucket), or Entire checkpoint.
// Code-only changes write nothing; credentials are always scrubbed unless
// commit-summary-leaks-credential is planted.
func writeCommitSummary(w io.Writer, files []reviewedFile, overlays []renderedOverlay) {
	var items []string
	for _, f := range files {
		if f.removed {
			items = append(items, fmt.Sprintf("%s: removed", f.name))
			continue
		}
		if len(f.values) == 0 {
			items = append(items, fmt.Sprintf("%s: changed", f.name))
			continue
		}
		for _, v := range f.values {
			var line string
			switch {
			case v.Hidden && !plantedIs("commit-summary-leaks-credential"):
				line = fmt.Sprintf("%s: %s (redacted)", f.name, v.Path)
			case v.Hidden:
				line = fmt.Sprintf("%s: %s=%s", f.name, v.Path, v.New)
			case v.Old == "":
				line = fmt.Sprintf("%s: %s=%s", f.name, v.Path, v.New)
			case v.New == "":
				line = fmt.Sprintf("%s: %s removed", f.name, v.Path)
			default:
				line = fmt.Sprintf("%s: %s %s -> %s", f.name, v.Path, v.Old, v.New)
			}
			why := whyText(v)
			if why != "" && why != "no record" {
				if !plantedIs("commit-summary-leaks-credential") {
					why = Scrub(why)
				}
				line += " (" + why + ")"
			}
			if !plantedIs("commit-summary-leaks-credential") {
				line = Scrub(line)
			}
			items = append(items, line)
		}
	}
	for _, o := range overlays {
		if o.err != "" || len(o.values) == 0 {
			continue
		}
		for _, v := range o.values {
			line := fmt.Sprintf("%s (%s): %s %s -> %s", o.dir, o.renderer, v.Path, v.Old, v.New)
			if !plantedIs("commit-summary-leaks-credential") {
				line = Scrub(line)
			}
			items = append(items, line)
		}
	}
	if len(items) == 0 {
		return
	}
	fmt.Fprintln(w, "Config changes (ConfigHub):")
	const maxItems = 4
	shown := items
	extra := 0
	if len(shown) > maxItems {
		extra = len(shown) - maxItems
		shown = shown[:maxItems]
	}
	for _, item := range shown {
		fmt.Fprintf(w, "- %s\n", strings.TrimSpace(item))
	}
	if extra > 0 {
		fmt.Fprintf(w, "- ... and %d more (run `cub mini review` for all)\n", extra)
	}
	fmt.Fprintf(w, "Why & history: ask your agent \"what changed in config and why?\" or run `cub mini changes` (%s)\n", PluginURL)
}
