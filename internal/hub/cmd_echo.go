package hub

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/card"
)

// EchoCommandLine prints the normalized canonical `cub <args...>` command line
// to w in distinct ANSI cyan (when color is enabled) or clean plain text so
// humans running CLI commands or watching an AI agent execute `cub ...` always
// see the exact command that ran.
//
// It stays strictly silent for machine/protocol streams (hook, mcp, share,
// --json, -o json, --export-md, help, version) and when CUB_NO_ECHO=1 or
// CUB_MINI_QUIET=1 is set.
func EchoCommandLine(args []string, w io.Writer) {
	if !shouldEchoCommand(args) {
		return
	}
	line := FormatCubCommand(args)
	if line == "" {
		return
	}
	color := card.UseColor(w)
	if color {
		fmt.Fprintf(w, "%s\n", card.Bold(card.Cyan("❯ "+line, true), true))
		return
	}
	fmt.Fprintf(w, "❯ %s\n", line)
}

// FormatCubCommand formats args as a copy-pasteable `cub ...` command string.
func FormatCubCommand(args []string) string {
	if len(args) == 0 {
		return ""
	}
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, "cub")
	for _, a := range args {
		parts = append(parts, quoteDisplayArg(a))
	}
	return strings.Join(parts, " ")
}

func quoteDisplayArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\n'\"\\$`!&|;()<>*?[]{}~") {
		return s
	}
	if !strings.ContainsAny(s, "\"\\$`\n") {
		return `"` + s + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shouldEchoCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if os.Getenv("CUB_NO_ECHO") == "1" || os.Getenv("CUB_MINI_QUIET") == "1" {
		return false
	}
	first := args[0]
	switch first {
	case "-h", "--help", "help", "-v", "--version", "version":
		return false
	}
	// Never pollute machine/JSON/protocol/stream-isolated subcommands.
	if len(args) >= 2 {
		sub := args[1]
		switch {
		case first == "mini" && (sub == "hook" || sub == "mcp"):
			return false
		case (first == "agent" || first == "env") && (sub == "mcp" || sub == "share" || sub == "hook"):
			return false
		case first == "local" && sub == "shim":
			return false
		}
	}
	for i, a := range args {
		switch a {
		case "-h", "--help", "--json", "--export-md", "--version":
			return false
		case "-o":
			if i+1 < len(args) && strings.EqualFold(args[i+1], "json") {
				return false
			}
		}
		if strings.HasPrefix(a, "--export-md=") || strings.HasPrefix(a, "-o=json") || strings.HasPrefix(a, "--output=json") {
			return false
		}
	}
	return true
}
