package journal

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// Undo reverts the latest recorded config setting change(s) in config files
// without running git reset or touching code files. Flags may appear before
// or after positional arguments (e.g. `cub agent undo DB_MAX_CONNS --dry-run`).
// Locked fields are never modified by undo, and broad modes (`--all-config` or
// `undo FILE`) skip settings that already match committed Git HEAD.
func Undo(args []string, w io.Writer) error {
	flags := words.NewFlags("undo")
	dir := flags.String("dir", "", "the folder (default: current directory)")
	dryRun := flags.Bool("dry-run", false, "show what would be reverted without writing the file")
	allConfig := flags.Bool("all-config", false, "revert the latest session's uncommitted recorded changes across config settings")
	allSessions := flags.Bool("all-sessions", false, "with --all-config or FILE, revert uncommitted recorded changes across all sessions")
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

	// Cache committed HEAD values per file when running broad undo (--all-config or undo FILE)
	// so we never revert good, committed settings.
	broadMode := *allConfig || targetIsFile
	root := gitRoot(project)
	headCache := map[string]map[string]string{}
	headValue := func(file, path string) (string, bool) {
		if root == "" {
			return "", false
		}
		vals, loaded := headCache[file]
		if !loaded {
			rel := relPath(root, filepath.Join(project, file))
			if !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
				if raw, err := exec.Command("git", "-C", root, "show", "HEAD:"+filepath.ToSlash(rel)).Output(); err == nil {
					if parsed, ok := Flat(file, raw); ok {
						vals = parsed
					}
				}
			}
			headCache[file] = vals
		}
		if vals == nil {
			return "", false
		}
		v, ok := vals[path]
		return v, ok
	}

	finder := (&session{project: project}).lockFinder()

	type undoPlan struct {
		file     string
		path     string
		fullPath string
		curVal   string
		oldVal   string
		session  string
	}
	var plans []undoPlan
	var alreadyReverted []string
	var skippedLocked []string
	var skippedCommitted []string
	var skippedEarlierSession []string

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
			if !broadMode {
				return fmt.Errorf("cannot auto-undo %s in %s: credential values are not stored", path, file)
			}
			continue
		}
		if last.old == "" || last.new == "" {
			if !broadMode {
				return fmt.Errorf("cannot auto-undo %s in %s: previous value was not recorded", path, file)
			}
			continue
		}
		fullPath := filepath.Join(project, file)
		// Never allow undo to overwrite a locked key!
		if scopes := finder.on(fullPath); len(scopes) > 0 {
			if h, held := holding(scopes, fullPath, path); held {
				reason := h.lock.Reason
				if reason != "" {
					reason = " (" + reason + ")"
				}
				if !broadMode {
					return fmt.Errorf("cannot undo %s in %s: key is locked%s — agents cannot unlock this; the person can unlock with: cub agent unlock %s", path, file, reason, h.lock.Key)
				}
				skippedLocked = append(skippedLocked, path)
				continue
			}
		}
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			if !broadMode {
				return err
			}
			continue
		}
		if vals, ok := Flat(file, raw); ok {
			if cur, exists := vals[path]; exists {
				if cur == last.old {
					alreadyReverted = append(alreadyReverted, fmt.Sprintf("%s (%s already at %s)", path, file, last.old))
					continue
				}
				if cur != last.new {
					if !broadMode {
						return fmt.Errorf("current value of %s in %s is %q (expected recorded %q); refusing to overwrite", path, file, cur, last.new)
					}
					continue
				}
				// In broad mode (--all-config / undo FILE) AND bare `cub agent undo`
				// (no explicit KEY named), never revert a setting whose current value
				// is already committed in HEAD.
				if broadMode || target == "" {
					if hv, ok := headValue(file, path); ok && hv == cur {
						skippedCommitted = append(skippedCommitted, path)
						continue
					}
				}
			}
		}
		plans = append(plans, undoPlan{
			file:     file,
			path:     path,
			fullPath: fullPath,
			curVal:   last.new,
			oldVal:   last.old,
			session:  last.session,
		})
		if !broadMode {
			break
		}
	}

	// In broad mode (--all-config / undo FILE), scope by default to the most
	// recent session with a revertible change so earlier sessions' good
	// uncommitted reasoned changes are preserved (override with --all-sessions).
	if broadMode && !*allSessions && len(plans) > 1 {
		latestSess := plans[0].session
		if latestSess != "" {
			var filtered []undoPlan
			for _, p := range plans {
				if p.session == latestSess {
					filtered = append(filtered, p)
				} else {
					skippedEarlierSession = append(skippedEarlierSession, p.path)
				}
			}
			if len(filtered) > 0 {
				plans = filtered
			}
		}
	}

	if len(plans) == 0 {
		if len(alreadyReverted) > 0 {
			fmt.Fprintf(w, "Already reverted — nothing to undo (%s).\n", strings.Join(alreadyReverted, ", "))
			return nil
		}
		if len(skippedLocked) > 0 && len(skippedCommitted) == 0 {
			return fmt.Errorf("nothing undone: matching setting(s) are locked (%s)", strings.Join(skippedLocked, ", "))
		}
		if len(skippedCommitted) > 0 {
			fmt.Fprintf(w, "Nothing uncommitted to undo (skipped committed setting(s): %s).\n", strings.Join(skippedCommitted, ", "))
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
		for _, fp := range fileOrder {
			if raw, err := os.ReadFile(fp); err == nil {
				rel := byFile[fp][0].file
				if vals, ok := Flat(rel, raw); ok {
					s.noteLast(rel, vals)
				}
			}
		}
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
		if len(skippedLocked) > 0 {
			lines = append(lines, card.Branch(false)+card.Yellow("skipped locked: "+strings.Join(skippedLocked, ", "), color))
		}
		if len(skippedCommitted) > 0 {
			lines = append(lines, card.Branch(false)+card.Dim("kept committed HEAD setting(s): "+strings.Join(skippedCommitted, ", "), color))
		}
		if len(skippedEarlierSession) > 0 {
			lines = append(lines, card.Branch(false)+card.Dim("kept earlier session setting(s): "+strings.Join(skippedEarlierSession, ", "), color))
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
