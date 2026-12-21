package journal

import (
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"os"
	"path/filepath"
	"strings"
)

func whyValueCard(w io.Writer, project, name string, ids []string, sets [][]Entry) {
	color := card.UseColor(w)
	fits := func(path string) bool { return path == name || fitsPath(name, path) }
	order, byValue := valueHistory(ids, sets, func(_, path string) bool { return fits(path) })
	clusterIDs, clusterSets := append([]string(nil), ids...), append([][]Entry(nil), sets...)
	for _, r := range clusterRecords(project) {
		clusterIDs, clusterSets = append(clusterIDs, r.id), append(clusterSets, r.entries)
	}
	byCommand, byCommandValue := commandHistory(clusterIDs, clusterSets, fits)
	// Fallback: case-insensitive exact or substring match so `/confighub:why cache`
	// finds `CACHE_SECONDS` or `CACHE_TTL_SECONDS`.
	if len(order) == 0 && len(byCommand) == 0 && strings.TrimSpace(name) != "" {
		needle := strings.ToLower(strings.TrimSpace(name))
		loose := func(path string) bool {
			return strings.Contains(strings.ToLower(path), needle)
		}
		order, byValue = valueHistory(ids, sets, func(_, path string) bool { return loose(path) })
		byCommand, byCommandValue = commandHistory(clusterIDs, clusterSets, loose)
	}
	if len(order) == 0 && len(byCommand) == 0 {
		allOrder, _ := latestValues(ids, sets)
		var lines []string
		if len(allOrder) > 0 {
			var keys []string
			seen := map[string]bool{}
			for _, k := range allOrder {
				_, path, _ := strings.Cut(k, "\x00")
				sk := shortPath(path)
				if sk != "" && !seen[sk] {
					seen[sk] = true
					keys = append(keys, sk)
					if len(keys) >= 6 {
						break
					}
				}
			}
			lines = append(lines, card.Branch(false)+"No recorded change matching "+name+" in this folder.")
			lines = append(lines, card.Branch(true)+"Recorded keys here: "+strings.Join(keys, ", "))
		} else {
			lines = append(lines, card.Branch(true)+"No recorded change to "+name+" in this folder yet.")
		}
		card.Render(w, "ConfigHub · Why "+name+" changed", lines, "recorded locally in ~/.confighub (offline, no hub needed) · /confighub:changes", color)
		return
	}

	inFiles := map[string]bool{}
	for _, k := range order {
		_, path, _ := strings.Cut(k, "\x00")
		inFiles[path] = true
	}
	var cmdOnly []string
	for _, k := range byCommand {
		_, path, _ := strings.Cut(k, "\x00")
		if !inFiles[path] {
			cmdOnly = append(cmdOnly, k)
		}
	}

	totalGroups := len(order) + len(cmdOnly)
	groupIdx := 0
	var lines []string

	for _, k := range order {
		file, path, _ := strings.Cut(k, "\x00")
		lastGroup := groupIdx == totalGroups-1
		groupIdx++

		now := "not read"
		if data, err := os.ReadFile(filepath.Join(project, file)); err == nil {
			if values, ok := Flat(file, data); ok {
				now = show(values[path])
				if Credential(path, values[path]) {
					now = "credential hidden"
				}
			}
		}
		lines = append(lines, card.Branch(lastGroup)+fmt.Sprintf("%s · %s (%s in the file now)", card.Bold(file, color), path, card.Green(now, color)))
		hits := byValue[k]
		prefix := "│   "
		if lastGroup {
			prefix = "    "
		}
		for j, h := range hits {
			lastHit := j == len(hits)-1
			change := fmt.Sprintf("%s %s %s", clipLine(wholeLine(show(h.old)), 32), card.Green("→", color), card.Green(clipLine(wholeLine(show(h.new)), 32), color))
			if h.hidden {
				change = "changed (credential hidden)"
			}
			lines = append(lines, card.SubBranch(lastGroup, false)+fmt.Sprintf("%s  %s", change, card.Dim("session "+h.session, color)))
			detail := h.explanation()
			if h.outside != "" {
				detail = "outside an agent session: " + h.outside
			}
			if lastHit {
				lines = append(lines, prefix+"└── "+card.Dim(clipLine(detail, 76), color))
			} else {
				lines = append(lines, prefix+"├── "+card.Dim(clipLine(detail, 76), color))
			}
		}
	}

	for _, k := range cmdOnly {
		where, path, _ := strings.Cut(k, "\x00")
		lastGroup := groupIdx == totalGroups-1
		groupIdx++

		whereLabel := ""
		if where != "" {
			whereLabel = " on " + where
		}
		lines = append(lines, card.Branch(lastGroup)+fmt.Sprintf("%s, set by a command%s, not in a file", card.Bold(path, color), whereLabel))
		hits := byCommandValue[k]
		prefix := "│   "
		if lastGroup {
			prefix = "    "
		}
		for j, h := range hits {
			lastHit := j == len(hits)-1
			val := setTo(Value{New: h.new, Hidden: h.hidden})
			lines = append(lines, card.SubBranch(lastGroup, false)+fmt.Sprintf("%s  %s", card.Green(val, color), card.Dim("session "+h.session, color)))
			detail := ""
			switch {
			case h.why != "":
				detail = "why: " + h.why
			case h.asked != "":
				detail = "asked: " + wholeLine(h.asked)
			}
			if detail != "" {
				if lastHit {
					lines = append(lines, prefix+"└── "+card.Dim(clipLine(detail, 76), color))
				} else {
					lines = append(lines, prefix+"├── "+card.Dim(clipLine(detail, 76), color))
				}
			}
		}
	}

	card.Render(w, "ConfigHub · Why "+name+" changed", lines, "stored locally in ~/.confighub · share: cub agent changes --export-md diff.md · /confighub:help", color)
}

func summarizeCard(w io.Writer, ids []string, sets [][]Entry) {
	color := card.UseColor(w)
	order, byValue := latestValues(ids, sets)
	if len(order) == 0 {
		card.Render(w, "ConfigHub · Recorded settings", []string{
			card.Branch(true) + "No recorded setting changes in this folder yet.",
		}, "ask Claude to edit any config setting with a reason to record it", color)
		return
	}
	var lines []string
	limit := min(len(order), 10)
	for i, k := range order[:limit] {
		file, path, _ := strings.Cut(k, "\x00")
		hits := byValue[k]
		last := hits[len(hits)-1]
		isLast := i == limit-1 && len(order) <= limit
		change := "value not recorded"
		switch {
		case last.hidden:
			change = "credential hidden"
		case last.old != "":
			change = fmt.Sprintf("%s %s %s", clipLine(wholeLine(last.old), 24), card.Green("→", color), card.Green(clipLine(wholeLine(show(last.new)), 24), color))
		case last.new != "":
			change = card.Green("set to "+clipLine(wholeLine(show(last.new)), 24), color)
		}
		lines = append(lines, card.Branch(isLast)+fmt.Sprintf("%s · %s: %s", card.Bold(file, color), path, change))
		lines = append(lines, card.SubBranch(isLast, true)+card.Dim(clipLine(last.explanation(), 76), color))
	}
	if len(order) > limit {
		lines = append(lines, card.Branch(true)+card.Dim(fmt.Sprintf("... and %d more (run cub agent changes --summary for all)", len(order)-limit), color))
	}
	card.Render(w, "ConfigHub · Recorded settings", lines, "stored in ~/.confighub · /confighub:why <KEY> · share: cub agent changes --export-md diff.md · /confighub:help", color)
}
