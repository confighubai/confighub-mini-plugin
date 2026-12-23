// Package card renders compact, cub-scout-inspired ASCII cards and trees
// designed for Claude Code, Codex, and standard developer terminals.
// It uses no TUI or interactive screen control—only plain UTF-8 box/tree
// glyphs with optional ANSI color (respecting NO_COLOR).
package card

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	red    = "\x1b[31m"
	cyan   = "\x1b[36m"
	green  = "\x1b[32m"
	yellow = "\x1b[33m"
)

var ansiSeq = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// UseColor reports whether ANSI color escapes should be emitted.
// It disables color when NO_COLOR is set, enables it when FORCE_COLOR or
// CLICOLOR_FORCE is set, and otherwise enables color when stdout is a TTY.
func UseColor(w io.Writer) bool {
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		return false
	}
	if os.Getenv("FORCE_COLOR") != "" || os.Getenv("CLICOLOR_FORCE") != "" {
		return true
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && (info.Mode()&os.ModeCharDevice) != 0
}

// VisibleWidth returns the display column count of s ignoring ANSI escapes.
func VisibleWidth(s string) int {
	return utf8.RuneCountInString(ansiSeq.ReplaceAllString(s, ""))
}

// Style helpers apply ANSI color only when enabled.
func Bold(s string, color bool) string {
	if !color {
		return s
	}
	return bold + s + reset
}

func Dim(s string, color bool) string {
	if !color {
		return s
	}
	return dim + s + reset
}

func Green(s string, color bool) string {
	if !color {
		return s
	}
	return green + s + reset
}

func Yellow(s string, color bool) string {
	if !color {
		return s
	}
	return yellow + s + reset
}

func Cyan(s string, color bool) string {
	if !color {
		return s
	}
	return cyan + s + reset
}

func Red(s string, color bool) string {
	if !color {
		return s
	}
	return red + s + reset
}

// BadgeOn renders a compact green "● ConfigHub ON" signal (plain Unicode when color is off).
func BadgeOn(color bool) string {
	return Green("● ConfigHub ON", color)
}

// BadgeOff renders a compact dim "○ ConfigHub OFF" signal (plain Unicode when color is off).
func BadgeOff(color bool) string {
	return Dim("○ ConfigHub OFF", color)
}

// BadgeHalted renders a compact red "⛔ ConfigHub HALTED" signal (plain Unicode when color is off).
func BadgeHalted(color bool) string {
	return Red("⛔ ConfigHub HALTED", color)
}

// Branch returns a tree connector ("├── " or "└── ").
func Branch(last bool) string {
	if last {
		return "└── "
	}
	return "├── "
}

// SubBranch returns a nested tree connector under a parent item.
func SubBranch(parentLast, last bool) string {
	prefix := "│   "
	if parentLast {
		prefix = "    "
	}
	return prefix + Branch(last)
}

// Render writes a rounded Unicode card with a header title, body lines, and an
// optional dimmed footer line inside the box.
func Render(w io.Writer, title string, lines []string, footer string, color bool) {
	const minWidth = 58

	inner := VisibleWidth(title) + 2
	for _, l := range lines {
		if n := VisibleWidth(l); n > inner {
			inner = n
		}
	}
	if footer != "" {
		if n := VisibleWidth(footer); n > inner {
			inner = n
		}
	}
	if inner < minWidth {
		inner = minWidth
	}

	// Top border: ╭─ <title> ───────╮
	titlePart := " " + title + " "
	dashCount := inner + 2 - 1 - VisibleWidth(titlePart)
	if dashCount < 2 {
		dashCount = 2
	}
	topLeft := Cyan("╭─", color)
	topTitle := Bold(titlePart, color)
	topRight := Cyan(strings.Repeat("─", dashCount)+"╮", color)
	fmt.Fprintf(w, "%s%s%s\n", topLeft, topTitle, topRight)

	bar := Cyan("│", color)
	writeRow := func(text string) {
		pad := inner - VisibleWidth(text)
		if pad < 0 {
			pad = 0
		}
		fmt.Fprintf(w, "%s %s%s %s\n", bar, text, strings.Repeat(" ", pad), bar)
	}

	for _, l := range lines {
		writeRow(l)
	}
	if footer != "" {
		fmt.Fprintf(w, "%s\n", Cyan("├"+strings.Repeat("─", inner+2)+"┤", color))
		writeRow(Dim(footer, color))
	}

	fmt.Fprintf(w, "%s\n", Cyan("╰"+strings.Repeat("─", inner+2)+"╯", color))
}
