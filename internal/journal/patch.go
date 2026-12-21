package journal

import (
	"os"
	"path/filepath"
	"strings"
)

type patchHunk struct {
	anchor   string
	oldLines []string
	newLines []string
	eof      bool
}

// patchWrites predicts the resulting configuration file contents for a Codex
// apply_patch payload without modifying anything on disk. Files that cannot be
// read or whose hunks do not locate cleanly are skipped (fail-open).
func patchWrites(patch, cwd, project string) []pendingWrite {
	rawLines := strings.Split(strings.ReplaceAll(patch, "\r\n", "\n"), "\n")
	var out []pendingWrite

	resolve := func(p string) string {
		p = strings.TrimSpace(p)
		if p == "" {
			return ""
		}
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(cwd, p)
	}

	isDirective := func(s string) bool {
		return strings.HasPrefix(s, "*** Add File: ") ||
			strings.HasPrefix(s, "*** Update File: ") ||
			strings.HasPrefix(s, "*** Delete File: ") ||
			s == "*** End Patch"
	}

	for i := 0; i < len(rawLines); {
		line := rawLines[i]
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "*** End Patch":
			return out

		case strings.HasPrefix(trimmed, "*** Add File: "):
			path := resolve(strings.TrimPrefix(trimmed, "*** Add File: "))
			i++
			var added []string
			for i < len(rawLines) && !isDirective(strings.TrimSpace(rawLines[i])) {
				if strings.HasPrefix(rawLines[i], "+") {
					added = append(added, rawLines[i][1:])
				}
				i++
			}
			if path == "" {
				continue
			}
			rel := relPath(project, path)
			if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
				continue
			}
			body := strings.Join(added, "\n")
			if len(added) > 0 {
				body += "\n"
			}
			after := []byte(body)
			if Kind(rel, after) == "" {
				continue
			}
			out = append(out, pendingWrite{path: path, after: after})

		case strings.HasPrefix(trimmed, "*** Delete File: "):
			path := resolve(strings.TrimPrefix(trimmed, "*** Delete File: "))
			i++
			if path == "" {
				continue
			}
			rel := relPath(project, path)
			if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
				continue
			}
			out = append(out, pendingWrite{path: path, deleted: true})

		case strings.HasPrefix(trimmed, "*** Update File: "):
			path := resolve(strings.TrimPrefix(trimmed, "*** Update File: "))
			i++
			if i < len(rawLines) && strings.HasPrefix(strings.TrimSpace(rawLines[i]), "*** Move to: ") {
				// Keep the source path for pre-write comparison against what is currently on disk.
				i++
			}
			var hunks []patchHunk
			var cur *patchHunk
			flush := func() {
				if cur != nil {
					hunks = append(hunks, *cur)
					cur = nil
				}
			}
			for i < len(rawLines) && !isDirective(strings.TrimSpace(rawLines[i])) {
				l := rawLines[i]
				lt := strings.TrimSpace(l)
				switch {
				case strings.HasPrefix(l, "@@"):
					flush()
					anchor := strings.TrimSpace(strings.TrimPrefix(l, "@@"))
					if strings.HasPrefix(anchor, "-") && strings.HasSuffix(anchor, "@@") {
						anchor = ""
					}
					cur = &patchHunk{anchor: anchor}
				case lt == "*** End of File":
					if cur != nil {
						cur.eof = true
					}
				case len(l) == 0:
					if cur != nil {
						// Ignore a trailing empty line right before the next directive or end of input.
						if i+1 < len(rawLines) && !isDirective(strings.TrimSpace(rawLines[i+1])) {
							cur.oldLines = append(cur.oldLines, "")
							cur.newLines = append(cur.newLines, "")
						}
					}
				case l[0] == ' ' || l[0] == '-' || l[0] == '+':
					if cur == nil {
						cur = &patchHunk{}
					}
					switch l[0] {
					case ' ':
						cur.oldLines = append(cur.oldLines, l[1:])
						cur.newLines = append(cur.newLines, l[1:])
					case '-':
						cur.oldLines = append(cur.oldLines, l[1:])
					case '+':
						cur.newLines = append(cur.newLines, l[1:])
					}
				}
				i++
			}
			flush()
			if path == "" || len(hunks) == 0 {
				continue
			}
			rel := relPath(project, path)
			if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
				continue
			}
			current, err := os.ReadFile(path)
			if err != nil || len(current) > maxFile || Kind(rel, current) == "" {
				continue
			}
			if after, ok := applyPatchHunks(current, hunks); ok {
				out = append(out, pendingWrite{path: path, after: after})
			}

		default:
			i++
		}
	}
	return out
}

// applyPatchHunks applies parsed apply_patch hunks to current in memory.
// It returns (nil, false) if any hunk cannot be located.
func applyPatchHunks(current []byte, hunks []patchHunk) ([]byte, bool) {
	hadTrailingNL := len(current) > 0 && current[len(current)-1] == '\n'
	text := strings.ReplaceAll(string(current), "\r\n", "\n")
	if hadTrailingNL {
		text = strings.TrimSuffix(text, "\n")
	}
	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	}

	pos := 0
	for _, h := range hunks {
		if len(h.oldLines) == 0 && len(h.newLines) == 0 {
			continue
		}
		anchorIdx := -1
		if h.anchor != "" {
			anchorIdx = seekLines(lines, []string{h.anchor}, pos, false)
			if anchorIdx < 0 && pos > 0 {
				anchorIdx = seekLines(lines, []string{h.anchor}, 0, false)
			}
		}
		if len(h.oldLines) == 0 {
			insertAt := len(lines)
			if anchorIdx >= 0 {
				insertAt = anchorIdx + 1
			}
			next := make([]string, 0, len(lines)+len(h.newLines))
			next = append(next, lines[:insertAt]...)
			next = append(next, h.newLines...)
			next = append(next, lines[insertAt:]...)
			lines = next
			pos = insertAt + len(h.newLines)
			continue
		}
		idx := -1
		if anchorIdx >= 0 {
			idx = seekLines(lines, h.oldLines, anchorIdx, h.eof)
		}
		if idx < 0 {
			idx = seekLines(lines, h.oldLines, pos, h.eof)
		}
		if idx < 0 && pos > 0 {
			idx = seekLines(lines, h.oldLines, 0, h.eof)
		}
		if idx < 0 {
			return nil, false
		}
		next := make([]string, 0, len(lines)-len(h.oldLines)+len(h.newLines))
		next = append(next, lines[:idx]...)
		next = append(next, h.newLines...)
		next = append(next, lines[idx+len(h.oldLines):]...)
		lines = next
		pos = idx + len(h.newLines)
	}

	out := strings.Join(lines, "\n")
	if hadTrailingNL || len(lines) > 0 {
		out += "\n"
	}
	return []byte(out), true
}

// seekLines locates pattern in lines starting at start using Codex's
// three-pass matching strategy: exact, right-trimmed, then trimmed.
func seekLines(lines, pattern []string, start int, eof bool) int {
	n := len(pattern)
	if n == 0 || n > len(lines) || start > len(lines)-n {
		return -1
	}
	matchers := []func(a, b string) bool{
		func(a, b string) bool { return a == b },
		func(a, b string) bool { return strings.TrimRight(a, " \t") == strings.TrimRight(b, " \t") },
		func(a, b string) bool { return strings.TrimSpace(a) == strings.TrimSpace(b) },
	}
	for _, eq := range matchers {
		matchesAt := func(idx int) bool {
			for j := 0; j < n; j++ {
				if !eq(lines[idx+j], pattern[j]) {
					return false
				}
			}
			return true
		}
		if eof {
			endIdx := len(lines) - n
			if endIdx >= start && matchesAt(endIdx) {
				return endIdx
			}
		}
		for i := start; i <= len(lines)-n; i++ {
			if matchesAt(i) {
				return i
			}
		}
	}
	return -1
}
