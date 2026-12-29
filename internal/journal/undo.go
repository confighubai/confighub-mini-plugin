package journal

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// Undo reverts the latest recorded config setting change(s) in config files
// without running git reset or touching code files. Flags may appear before
// or after positional arguments (e.g. `cub agent undo DB_MAX_CONNS --dry-run`).
func Undo(args []string, w io.Writer) error {
	flags := words.NewFlags("undo")
	dir := flags.String("dir", "", "the folder (default: current directory)")
	dryRun := flags.Bool("dry-run", false, "show what would be reverted without writing the file")
	allConfig := flags.Bool("all-config", false, "revert the latest recorded change across all modified config settings")
	cardFlag := flags.Bool("card", true, "render output as a compact ASCII card")
	var positional []string
	for rest := args; len(rest) > 0; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		rem := flags.Args()
		if len(rem) == 0 {
			break
		}
		positional = append(positional, rem[0])
		rest = rem[1:]
	}
	cwd := *dir
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	project := Project(cwd)
	target := ""
	if len(positional) > 0 {
		target = strings.TrimSpace(positional[0])
	}

	var ids []string
	var sets [][]Entry
	for _, r := range records(project, false) {
		ids, sets = append(ids, r.id), append(sets, r.entries)
	}
	order, byValue := latestValues(ids, sets)
	if len(order) == 0 {
		if *dryRun {
			fmt.Fprintf(w, "Nothing to undo in %s yet (no recorded setting changes).\n", filepath.Base(project))
			return nil
		}
		return fmt.Errorf("no recorded setting changes in this folder to undo")
	}

	// Determine whether `target` names a tracked config file (exact path or basename).
	targetIsFile := false
	if target != "" {
		normTarget := filepath.ToSlash(strings.TrimPrefix(filepath.Clean(target), "./"))
		for _, k := range order {
			file, _, _ := strings.Cut(k, "\x00")
			normFile := filepath.ToSlash(file)
			if strings.EqualFold(normFile, normTarget) || strings.EqualFold(filepath.Base(normFile), normTarget) {
				targetIsFile = true
				break
			}
		}
	}

	type undoPlan struct {
		file     string
		path     string
		fullPath string
		curVal   string
		oldVal   string
	}
	var plans []undoPlan
	var alreadyReverted []string

	matchesTarget := func(file, path string) bool {
		if target == "" {
			return true
		}
		if targetIsFile {
			normTarget := filepath.ToSlash(strings.TrimPrefix(filepath.Clean(target), "./"))
			normFile := filepath.ToSlash(file)
			return strings.EqualFold(normFile, normTarget) || strings.EqualFold(filepath.Base(normFile), normTarget)
		}
		return strings.EqualFold(path, target) || fitsPath(target, path)
	}

	for _, k := range order {
		file, path, _ := strings.Cut(k, "\x00")
		if !matchesTarget(file, path) {
			continue
		}
		hits := byValue[k]
		if len(hits) == 0 {
			continue
		}
		last := hits[len(hits)-1]
		if last.hidden {
			if !*allConfig && !targetIsFile {
				return fmt.Errorf("cannot auto-undo %s in %s: credential values are not stored", path, file)
			}
			continue
		}
		if last.old == "" || last.new == "" {
			if !*allConfig && !targetIsFile {
				return fmt.Errorf("cannot auto-undo %s in %s: previous value was not recorded", path, file)
			}
			continue
		}
		fullPath := filepath.Join(project, file)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			if !*allConfig && !targetIsFile {
				return err
			}
			continue
		}
		// Never toggle an already-reverted setting back to the bad value.
		if vals, ok := Flat(file, raw); ok {
			if cur, exists := vals[path]; exists {
				if cur == last.old {
					alreadyReverted = append(alreadyReverted, fmt.Sprintf("%s (%s already at %s)", path, file, last.old))
					continue
				}
				if cur != last.new {
					if !*allConfig && !targetIsFile {
						return fmt.Errorf("current value of %s in %s is %q (expected recorded %q); refusing to overwrite", path, file, cur, last.new)
					}
					continue
				}
			}
		}
		plans = append(plans, undoPlan{
			file:     file,
			path:     path,
			fullPath: fullPath,
			curVal:   last.new,
			oldVal:   last.old,
		})
		if !*allConfig && !targetIsFile {
			break
		}
	}

	if len(plans) == 0 {
		if len(alreadyReverted) > 0 {
			fmt.Fprintf(w, "Already reverted — nothing to undo (%s).\n", strings.Join(alreadyReverted, ", "))
			return nil
		}
		if target != "" {
			return fmt.Errorf("no recorded setting change matching %q in this folder", target)
		}
		return fmt.Errorf("no revertible setting changes found in this folder")
	}

	// Apply changes grouped per file (checking revertSettingText first so dry-run validates cleanly).
	byFile := map[string][]undoPlan{}
	var fileOrder []string
	for _, p := range plans {
		if _, seen := byFile[p.fullPath]; !seen {
			fileOrder = append(fileOrder, p.fullPath)
		}
		byFile[p.fullPath] = append(byFile[p.fullPath], p)
	}
	for _, fp := range fileOrder {
		raw, err := os.ReadFile(fp)
		if err != nil {
			return err
		}
		content := string(raw)
		for _, p := range byFile[fp] {
			updated, ok := revertSettingText(content, p.path, p.curVal, p.oldVal)
			if !ok {
				return fmt.Errorf("could not locate current value %q for %s in %s to revert cleanly", p.curVal, p.path, p.file)
			}
			content = updated
		}
		if !*dryRun {
			if err := os.WriteFile(fp, []byte(content), 0o600); err != nil {
				return err
			}
		}
	}

	if !*dryRun {
		s := session{dir: filepath.Join(Dir(), key(project), "cli-undo"), project: project}
		now := time.Now().UTC()
		for _, p := range plans {
			_ = s.add(Entry{At: now, What: "undo", File: p.file, Text: p.path})
		}
	}

	color := card.UseColor(w)
	action := "reverted in file"
	if *dryRun {
		action = "dry-run (no file written)"
	}
	if *cardFlag {
		var lines []string
		for _, p := range plans {
			lines = append(lines, card.Branch(false)+fmt.Sprintf("%s · %s: %s %s %s", card.Bold(p.file, color), p.path, p.curVal, card.Green("→", color), card.Green(p.oldVal, color)))
		}
		lines = append(lines, card.Branch(true)+card.Dim(action+" · code & Git untouched", color))
		card.Render(w, "ConfigHub · Config-only undo", lines, "undo without git reset · recorded in ~/.confighub", color)
	} else {
		for _, p := range plans {
			fmt.Fprintf(w, "%s %s: %s → %s (%s)\n", p.file, p.path, p.curVal, p.oldVal, action)
		}
	}
	return nil
}

func revertSettingText(content, path, curVal, oldVal string) (string, bool) {
	lines := strings.Split(content, "\n")
	keyName := path
	if i := strings.LastIndexAny(path, "./"); i >= 0 {
		keyName = path[i+1:]
	}
	for i, line := range lines {
		if strings.Contains(line, keyName) && strings.Contains(line, curVal) {
			lines[i] = strings.Replace(line, curVal, oldVal, 1)
			return strings.Join(lines, "\n"), true
		}
	}
	return "", false
}
