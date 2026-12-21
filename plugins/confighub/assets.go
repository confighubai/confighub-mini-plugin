// Package pluginassets embeds the app workflow for hook-only Codex installs.
// Claude Code and packaged plugins read the same source files directly.
package pluginassets

import "embed"

// App is the workflow and its progressively loaded command reference.
//
//go:embed skills/app-with-confighub/SKILL.md skills/app-with-confighub/references/*.md
var App embed.FS
