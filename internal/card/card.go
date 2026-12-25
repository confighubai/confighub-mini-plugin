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
// optional dimmed footer line inside the box. Long lines are word-wrapped cleanly
// to keep every card readable in standard 80–90 column terminals and IDE panes.
func Render(w io.Writer, title string, lines []string, footer string, color bool) {
	const minWidth = 58
	const maxInner = 84

	var wrappedLines []string
	for _, l := range lines {
		wrappedLines = append(wrappedLines, wrapCardLine(l, maxInner)...)
	}
	var wrappedFooter []string
	if footer != "" {
		wrappedFooter = wrapPlainLine(footer, maxInner)
	}

	if VisibleWidth(title) > maxInner-3 {
		title = truncateVisible(title, maxInner-3)
	}

	inner := VisibleWidth(title) + 2
	for _, l := range wrappedLines {
		if n := VisibleWidth(l); n > inner {
			inner = n
		}
	}
	for _, fl := range wrappedFooter {
		if n := VisibleWidth(fl); n > inner {
			inner = n
		}
	}
	if inner < minWidth {
		inner = minWidth
	}
	if inner > maxInner {
		inner = maxInner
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

	for _, l := range wrappedLines {
		writeRow(l)
	}
	if len(wrappedFooter) > 0 {
		fmt.Fprintf(w, "%s\n", Cyan("├"+strings.Repeat("─", inner+2)+"┤", color))
		for _, fl := range wrappedFooter {
			writeRow(Dim(fl, color))
		}
	}

	fmt.Fprintf(w, "%s\n", Cyan("╰"+strings.Repeat("─", inner+2)+"╯", color))
}

func truncateVisible(s string, limit int) string {
	if VisibleWidth(s) <= limit {
		return s
	}
	plain := ansiSeq.ReplaceAllString(s, "")
	runes := []rune(plain)
	if limit <= 3 {
		return string(runes[:limit])
	}
	return string(runes[:limit-3]) + "..."
}

func wrapCardLine(line string, width int) []string {
	if VisibleWidth(line) <= width {
		return []string{line}
	}
	plain := ansiSeq.ReplaceAllString(line, "")
	contPrefix := "    "
	if strings.HasPrefix(plain, "├── ") || strings.HasPrefix(plain, "│   ") {
		contPrefix = "│   "
	}
	if len(plain) > 17 && (strings.HasPrefix(plain, "├── ") || strings.HasPrefix(plain, "└── ")) {
		contPrefix += "             "
	}
	return wrapPlainWithIndent(plain, width, contPrefix)
}

func wrapPlainLine(line string, width int) []string {
	if VisibleWidth(line) <= width {
		return []string{line}
	}
	return wrapPlainWithIndent(ansiSeq.ReplaceAllString(line, ""), width, "")
}

func wrapPlainWithIndent(plain string, width int, contIndent string) []string {
	if utf8.RuneCountInString(plain) <= width {
		return []string{plain}
	}
	var out []string
	cur := plain
	indentWidth := utf8.RuneCountInString(contIndent)
	if indentWidth >= width-16 {
		contIndent = "    "
		indentWidth = 4
	}
	first := true
	for utf8.RuneCountInString(cur) > width {
		runes := []rune(cur)
		cut := width
		minSplit := 12
		if !first && indentWidth+8 > minSplit {
			minSplit = indentWidth + 8
		}
		for i := width; i >= minSplit; i-- {
			if runes[i-1] == ' ' {
				cut = i
				break
			}
		}
		chunk := strings.TrimRight(string(runes[:cut]), " ")
		rest := strings.TrimLeft(string(runes[cut:]), " ")
		out = append(out, chunk)
		if rest == "" {
			cur = ""
			break
		}
		cur = contIndent + rest
		first = false
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
