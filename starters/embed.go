// Package starters embeds the curated secret-free ConfigHub starter YAML
// manifests so Stage-Zero users can inspect and apply starters offline with
// `cub agent starter list` and `cub agent starter <name>` from any directory.
package starters

import "embed"

// BuiltinFS contains all shipped starter YAML manifests at the root of the FS.
//
//go:embed *.yaml
var BuiltinFS embed.FS
