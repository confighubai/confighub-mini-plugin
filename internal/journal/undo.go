package journal

import (
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"path/filepath"
	"strings"
)

// Undo reverts the latest recorded config setting change in its config file
// without running git reset or touching code files.
func Undo(args []string, w io.Writer) error {
	flags := words.NewFlags("undo")
	dir := flags.String("dir", "", "the folder (default: current directory)")
	dryRun := flags.Bool("dry-run", false, "show what would be reverted without writing the file")
	cardFlag := flags.Bool("card", true, "render output as a compact ASCII card")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	cwd := *dir
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	project := Project(cwd)
	target := ""
	if len(flags.Args()) > 0 {
		target = strings.TrimSpace(flags.Args()[0])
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

	var pickedKey string
	for _, k := range order {
		_, path, _ := strings.Cut(k, "\x00")
		if target == "" || strings.EqualFold(path, target) || fitsPath(target, path) {
			pickedKey = k
			break
		}
	}
	if pickedKey == "" {
		return fmt.Errorf("no recorded setting change matching %q in this folder", target)
	}

	file, path, _ := strings.Cut(pickedKey, "\x00")
	hits := byValue[pickedKey]
	last := hits[len(hits)-1]
	if last.hidden {
		return fmt.Errorf("cannot auto-undo %s in %s: credential values are not stored", path, file)
	}
	if last.old == "" || last.new == "" {
		return fmt.Errorf("cannot auto-undo %s in %s: previous value was not recorded", path, file)
	}

	fullPath := filepath.Join(project, file)
	raw, err := os.ReadFile(fullPath)
	if err != nil {
		return err
	}
	content := string(raw)
	updated, ok := revertSettingText(content, path, last.new, last.old)
	if !ok {
		return fmt.Errorf("could not locate current value %q for %s in %s to revert cleanly", last.new, path, file)
	}
	if !*dryRun {
		if err := os.WriteFile(fullPath, []byte(updated), 0o600); err != nil {
			return err
		}
	}

	color := card.UseColor(w)
	action := "reverted in file"
	if *dryRun {
		action = "dry-run (no file written)"
	}
	if *cardFlag {
		lines := []string{
			card.Branch(false) + fmt.Sprintf("%s · %s: %s %s %s", card.Bold(file, color), path, last.new, card.Green("→", color), card.Green(last.old, color)),
			card.Branch(true) + card.Dim(action+" · code & Git untouched", color),
		}
		card.Render(w, "ConfigHub · Config-only undo", lines, "undo without git reset · recorded in ~/.confighub", color)
	} else {
		fmt.Fprintf(w, "%s %s: %s → %s (%s)\n", file, path, last.new, last.old, action)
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
