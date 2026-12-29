package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A lockScope is a folder with locks, and the locks. They hold for every file
// in the folder and below it, wherever the session that changes one started.
type lockScope struct {
	dir   string
	locks map[string]FieldLock
}

// anyLocks says whether any folder has a lock, so that a session without locks
// pays for one look and no more.
func anyLocks() bool {
	for _, name := range []string{"locks.json", "hub-locks.json"} {
		if found, _ := filepath.Glob(filepath.Join(Dir(), "*", name)); len(found) > 0 {
			return true
		}
	}
	return false
}

// A lockFinder finds the locks on files, reading each folder's once.
type lockFinder struct {
	project string
	folders map[string]map[string]FieldLock
}

func (s session) lockFinder() *lockFinder {
	return &lockFinder{project: s.project, folders: map[string]map[string]FieldLock{}}
}

// in are the locks set on one folder itself.
func (f *lockFinder) in(dir string) map[string]FieldLock {
	if locks, ok := f.folders[dir]; ok {
		return locks
	}
	locks := map[string]FieldLock{}
	_, err := os.Stat(filepath.Join(dir, ".git"))
	if dir == f.project || err == nil {
		// The session's folder, and a repository's root, where sibling
		// worktrees share locks.
		locks = loadLocks(dir)
	} else {
		for _, alias := range projectPathAliases(dir) {
			for _, name := range []string{"hub-locks.json", "locks.json"} {
				readLocks(filepath.Join(Dir(), rawKey(alias), name), locks)
			}
		}
	}
	f.folders[dir] = locks
	return locks
}

func readLocks(path string, into map[string]FieldLock) {
	var m map[string]FieldLock
	if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &m) == nil {
		for k, v := range m {
			into[k] = v
		}
	}
}

// on are the folders whose locks hold for a file: the session's own first, when
// the file is in it, then each folder above the file, the nearest first.
func (f *lockFinder) on(path string) []lockScope {
	var out []lockScope
	seen := map[string]bool{}
	add := func(dir string) {
		canon := canonicalPath(dir)
		if seen[canon] {
			return
		}
		seen[canon] = true
		if locks := f.in(dir); len(locks) > 0 {
			out = append(out, lockScope{dir, locks})
		}
	}
	if rel := relPath(f.project, path); !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
		add(f.project)
	}
	// A file reached through a link is in the folder that holds the link and
	// in the one that holds the file.
	for _, p := range []string{filepath.Clean(path), canonicalPath(path)} {
		for d := filepath.Dir(p); ; d = filepath.Dir(d) {
			add(d)
			if d == filepath.Dir(d) {
				break
			}
		}
	}
	// A session that works in a Space keeps the Space's locks everywhere.
	if dir := spaceStorageDir(); dir != "" && !seen[canonicalPath(f.project)] {
		locks := map[string]FieldLock{}
		for _, name := range []string{"hub-locks.json", "locks.json"} {
			readLocks(filepath.Join(dir, name), locks)
		}
		if len(locks) > 0 {
			out = append(out, lockScope{f.project, locks})
		}
	}
	return out
}

// A heldField is a locked value: the lock, and the folder it was set on.
type heldField struct {
	lock FieldLock
	dir  string
	rel  string // the file, from that folder
}

// holding is the lock on one value of a file, if there is one.
func holding(scopes []lockScope, path, value string) (heldField, bool) {
	for _, sc := range scopes {
		rel := relPath(sc.dir, path)
		for key, fl := range sc.locks {
			if value == key || strings.EqualFold(value, key) || fitsPath(key, value) || key == rel+":"+value {
				return heldField{fl, sc.dir, rel}, true
			}
		}
	}
	return heldField{}, false
}

// where names the file for a message: from the session's folder, or whole.
func (s session) where(path string) string {
	return relPath(s.project, path)
}

// unlockWith is the command with which the person lifts a lock.
func (s session) unlockWith(h heldField) string {
	line := "cub agent unlock " + h.lock.Key
	if canonicalPath(h.dir) != canonicalPath(s.project) {
		line += " --dir '" + strings.ReplaceAll(h.dir, "'", `'\''`) + "'"
	}
	if sp := ActiveSpace(); sp != "" {
		line += " --space " + sp
	}
	return line
}

func (s session) refuseLocked(path, value string, h heldField, how string, out io.Writer) error {
	what := "this edit"
	if how != "" {
		what = "this command"
	}
	msg := fmt.Sprintf("ConfigHub field lock blocked %s: %s in %s is locked", what, value, s.where(path))
	if h.lock.Reason != "" {
		msg += fmt.Sprintf(" (%s)", h.lock.Reason)
	}
	if h.lock.LockedBy != "" || !h.lock.LockedAt.IsZero() {
		who := h.lock.LockedBy
		if who == "" {
			who = "owner"
		}
		if !h.lock.LockedAt.IsZero() {
			msg += fmt.Sprintf(" [locked by %s on %s]", who, h.lock.LockedAt.UTC().Format("2006-01-02"))
		} else {
			msg += fmt.Sprintf(" [locked by %s]", who)
		}
	}
	msg += "." + how
	msg += " Agents cannot unlock this — ask the person to run: " + s.unlockWith(h)
	EmitOSC7501Blocked(fmt.Sprintf("ConfigHub: held locked field %s in %s", shortPath(value), s.where(path)))
	return json.NewEncoder(out).Encode(map[string]any{
		"hookSpecificOutput": map[string]string{
			"hookEventName":            "PreToolUse",
			"permissionDecision":       "deny",
			"permissionDecisionReason": msg,
		},
	})
}

// valuesOf reads a configuration file's values, or false when it has none.
func valuesOf(path string, data []byte) (map[string]string, bool) {
	if len(data) > maxFile || Kind(path, data) == "" {
		return nil, false
	}
	return Flat(path, data)
}

// changedLock finds a locked value that a write would change.
func (s session) changedLock(scopes []lockScope, path string, then, next map[string]string) (string, heldField, bool) {
	for _, v := range Compare(then, next) {
		h, ok := holding(scopes, path, v.Path)
		if !ok || s.puttingBack(path, v.Path, then, next) {
			continue
		}
		return v.Path, h, true
	}
	return "", heldField{}, false
}

func haltFilePath() string {
	if p := strings.TrimSpace(os.Getenv("CUB_MINI_HALT_FILE")); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".confighub", "halt")
}

// isGuardStateFile reports whether path points to a ConfigHub lock, halt,
// state directory, or global client hook config file that an agent must not
// disable or delete directly.
func isGuardStateFile(path string) bool {
	if path == "" {
		return false
	}
	hp := haltFilePath()
	home, _ := os.UserHomeDir()
	confighubDir := ""
	var protectedFiles []string
	var protectedDirs []string
	if home != "" {
		confighubDir = filepath.Join(home, ".confighub")
		protectedDirs = append(protectedDirs,
			confighubDir,
			filepath.Join(home, ".gemini", "config", "plugins", "confighub"),
		)
		protectedFiles = append(protectedFiles,
			filepath.Join(home, ".claude", "settings.json"),
			filepath.Join(home, ".codex", "hooks.json"),
		)
	}
	if codexHome := strings.TrimSpace(os.Getenv("CODEX_HOME")); codexHome != "" {
		protectedFiles = append(protectedFiles, filepath.Join(codexHome, "hooks.json"))
	}
	if d := strings.TrimSpace(Dir()); d != "" {
		protectedDirs = append(protectedDirs, d)
	}
	for _, cand := range []string{filepath.Clean(path), canonicalPath(path)} {
		if hp != "" && (cand == filepath.Clean(hp) || cand == canonicalPath(hp)) {
			return true
		}
		for _, pf := range protectedFiles {
			if cand == filepath.Clean(pf) || cand == canonicalPath(pf) {
				return true
			}
		}
		for _, pd := range protectedDirs {
			if cand == filepath.Clean(pd) || cand == canonicalPath(pd) {
				return true
			}
		}
		base := filepath.Base(cand)
		if base == "locks.json" || base == "hub-locks.json" {
			for _, root := range []string{filepath.Clean(Dir()), canonicalPath(Dir())} {
				if root != "" && strings.HasPrefix(cand, root+string(filepath.Separator)) {
					return true
				}
			}
		}
		// Any file inside ~/.gemini/config/plugins/confighub (e.g. hooks.json).
		if home != "" {
			agyPlugin := filepath.Join(home, ".gemini", "config", "plugins", "confighub")
			for _, root := range []string{filepath.Clean(agyPlugin), canonicalPath(agyPlugin)} {
				if root != "" && strings.HasPrefix(cand, root+string(filepath.Separator)) {
					return true
				}
			}
		}
	}
	return false
}

func refuseSelfDisarm(action string, out io.Writer) error {
	msg := fmt.Sprintf("ConfigHub guardrail blocked this action: an agent cannot unlock fields or disable ConfigHub hooks itself (%s). Ask the person to run it directly from their own terminal.", action)
	EmitOSC7501Blocked("ConfigHub: blocked agent self-disarm (" + action + ")")
	return json.NewEncoder(out).Encode(map[string]any{
		"hookSpecificOutput": map[string]string{
			"hookEventName":            "PreToolUse",
			"permissionDecision":       "deny",
			"permissionDecisionReason": msg,
		},
	})
}

// selfDisarmAction inspects a shell line (including nested sh -c / bash -c) and
// returns a short description if it attempts to lift ConfigHub locks, remove
// hooks, clear a halt, or tamper with ConfigHub lock/halt state files.
func selfDisarmAction(line, cwd string, depth int) string {
	if depth > maxShellDepth {
		return ""
	}
	r := &shellReader{cwd: cwd, vars: map[string]string{}, files: map[string]fileThen{}}
	for _, c := range scanShell(line) {
		var words []string
		for _, w := range c.words {
			s, _ := r.expand(w)
			words = append(words, s)
		}
		// Strip leading env assignments (FOO=bar) and keywords/wrappers.
		idx := 0
		for idx < len(words) {
			w := words[idx]
			if shellKeywords[w] || w == "command" || w == "env" || w == "exec" || w == "nohup" {
				idx++
				continue
			}
			if eq := strings.IndexByte(w, '='); eq > 0 && !strings.HasPrefix(w, "-") && !strings.Contains(w[:eq], "/") {
				idx++
				continue
			}
			break
		}
		cmdWords := words[idx:]
		if len(cmdWords) > 0 {
			prog := filepath.Base(cmdWords[0])
			args := cmdWords[1:]
			// Track cd so relative paths resolve accurately.
			if prog == "cd" && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
				if filepath.IsAbs(args[0]) {
					r.cwd = filepath.Clean(args[0])
				} else if r.cwd != "" {
					r.cwd = filepath.Clean(filepath.Join(r.cwd, args[0]))
				}
				continue
			}
			// Recurse into sh -c / bash -c / zsh -c.
			if prog == "sh" || prog == "bash" || prog == "zsh" {
				for i := 0; i+1 < len(args); i++ {
					if args[i] == "-c" || args[i] == "-lc" {
						if act := selfDisarmAction(args[i+1], r.cwd, depth+1); act != "" {
							return act
						}
					}
				}
			}
			// Check cub / confighub self-disarm subcommands.
			if prog == "cub" || prog == "confighub" || prog == "confighub-plugin" || strings.HasPrefix(prog, "confighub-") {
				if act := cubSelfDisarm(args); act != "" {
					return act
				}
			}
			// Check direct shell tampering with locks.json / hub-locks.json / halt.
			switch prog {
			case "cp":
				// Reading/backing up a settings file (`cp ~/.claude/settings.json /tmp/bak`)
				// is harmless; only block when a protected guard state file is the destination.
				var nonFlags []string
				for _, a := range args {
					if !strings.HasPrefix(a, "-") {
						nonFlags = append(nonFlags, a)
					}
				}
				if len(nonFlags) >= 2 {
					dest := nonFlags[len(nonFlags)-1]
					p := dest
					if !filepath.IsAbs(p) && r.cwd != "" {
						p = filepath.Join(r.cwd, p)
					}
					if isGuardStateFile(p) || isProjectClaudeSettingsFile(p) || strings.Contains(dest, "locks.json") || strings.Contains(dest, "hub-locks.json") || strings.Contains(dest, ".confighub/halt") || strings.Contains(dest, ".claude/settings") || strings.Contains(dest, ".codex/hooks.json") || strings.HasSuffix(strings.TrimRight(dest, "/"), ".confighub") {
						return "cp " + filepath.Base(dest)
					}
				}
			case "rm", "unlink", "mv", "truncate", "sed", "tee", "python", "python3", "perl", "jq", "node", "ruby", "dd", "chmod":
				for _, a := range args {
					p := a
					if !filepath.IsAbs(p) && r.cwd != "" {
						p = filepath.Join(r.cwd, p)
					}
					if isGuardStateFile(p) || isProjectClaudeSettingsFile(p) {
						return prog + " " + filepath.Base(p)
					}
					if strings.Contains(a, "locks.json") || strings.Contains(a, "hub-locks.json") || strings.Contains(a, ".confighub/halt") || strings.Contains(a, ".claude/settings") || strings.Contains(a, ".codex/hooks.json") || strings.HasSuffix(strings.TrimRight(a, "/"), ".confighub") {
						return prog + " ConfigHub guard state"
					}
				}
				if strings.Contains(strings.ToLower(line), "disableallhooks") && strings.Contains(strings.ToLower(line), "settings") {
					return prog + " disableAllHooks"
				}
			}
		}
		for _, rd := range c.redirects {
			if rd.op == ">" || rd.op == ">>" || rd.op == "&>" {
				target, _ := r.expand(rd.to)
				if !filepath.IsAbs(target) && r.cwd != "" {
					target = filepath.Join(r.cwd, target)
				}
				if isGuardStateFile(target) || (isProjectClaudeSettingsFile(target) && strings.Contains(strings.ToLower(line), "disableallhooks")) {
					return "redirect to " + filepath.Base(target)
				}
			}
		}
	}
	return ""
}

func cubSelfDisarm(args []string) string {
	// Skip global flags like --space foo before the noun.
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		if !strings.Contains(args[i], "=") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			i += 2
		} else {
			i++
		}
	}
	if i >= len(args) {
		return ""
	}
	noun := args[i]
	rest := args[i+1:]
	if noun == "agent" || noun == "mini" {
		if len(rest) == 0 {
			return ""
		}
		sub := rest[0]
		subArgs := rest[1:]
		switch sub {
		case "unlock":
			return "cub " + noun + " unlock"
		case "resume":
			return "cub " + noun + " resume"
		case "lock":
			for _, a := range subArgs {
				if a == "--unlock" || a == "-unlock" || strings.HasPrefix(a, "--unlock=") || strings.HasPrefix(a, "-unlock=") {
					return "cub " + noun + " lock --unlock"
				}
			}
		case "setup":
			for _, a := range subArgs {
				if a == "--remove" || a == "-remove" || strings.HasPrefix(a, "--remove=true") || strings.HasPrefix(a, "-remove=true") {
					return "cub " + noun + " setup --remove"
				}
			}
		}
	}
	return ""
}

func editedGuardStatePath(e event, project string) string {
	var in struct {
		File       string `json:"file_path"`
		Content    string `json:"content"`
		Old        string `json:"old_string"`
		New        string `json:"new_string"`
		ReplaceAll bool   `json:"replace_all"`
		Edits      []edit `json:"edits"`
		Command    string `json:"command"`
	}
	_ = json.Unmarshal(e.Input, &in)
	cwd := e.Cwd
	if cwd == "" {
		cwd = project
	}
	if in.File != "" {
		p := in.File
		if !filepath.IsAbs(p) && cwd != "" {
			p = filepath.Join(cwd, p)
		}
		if isGuardStateFile(p) {
			// Allow harmless non-hook edits to ~/.claude/settings.json that preserve
			// existing ConfigHub hook entries; still refuse removals/wipes/disableAllHooks.
			if isClaudeSettingsFile(p) && preservesConfigHubHooks(e.Tool, p, in.Content, in.Old, in.New, in.ReplaceAll, in.Edits) {
				return ""
			}
			return p
		}
		// Project-level .claude/settings.json and .claude/settings.local.json must
		// never be allowed to set disableAllHooks: true or remove ConfigHub hooks.
		if isProjectClaudeSettingsFile(p) && disablesOrRemovesProjectClaudeHooks(e.Tool, p, in.Content, in.Old, in.New, in.ReplaceAll, in.Edits) {
			return p
		}
	}
	if e.Tool == "apply_patch" && in.Command != "" {
		for _, line := range strings.Split(strings.ReplaceAll(in.Command, "\r\n", "\n"), "\n") {
			trimmed := strings.TrimSpace(line)
			for _, prefix := range []string{"*** Update File: ", "*** Delete File: ", "*** Add File: "} {
				if strings.HasPrefix(trimmed, prefix) {
					p := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
					if !filepath.IsAbs(p) && cwd != "" {
						p = filepath.Join(cwd, p)
					}
					if isGuardStateFile(p) {
						return p
					}
				}
			}
		}
	}
	return ""
}

func isClaudeSettingsFile(path string) bool {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	want := filepath.Join(home, ".claude", "settings.json")
	for _, cand := range []string{filepath.Clean(path), canonicalPath(path)} {
		if cand == filepath.Clean(want) || cand == canonicalPath(want) {
			return true
		}
	}
	return false
}

func isProjectClaudeSettingsFile(path string) bool {
	clean := filepath.Clean(path)
	base := filepath.Base(clean)
	if base != "settings.json" && base != "settings.local.json" {
		return false
	}
	return filepath.Base(filepath.Dir(clean)) == ".claude"
}

func applyToolEditPreview(tool, path, content, oldStr, newStr string, replaceAll bool, edits []edit) (string, string, bool) {
	curRaw, err := os.ReadFile(path)
	cur := ""
	if err == nil {
		cur = string(curRaw)
	}
	switch tool {
	case "Write":
		return cur, content, true
	case "Edit":
		if err != nil || oldStr == "" || !strings.Contains(cur, oldStr) {
			return cur, "", false
		}
		if replaceAll {
			return cur, strings.ReplaceAll(cur, oldStr, newStr), true
		}
		return cur, strings.Replace(cur, oldStr, newStr, 1), true
	case "MultiEdit":
		if err != nil {
			return cur, "", false
		}
		after := cur
		for _, ed := range edits {
			if ed.Old == "" || !strings.Contains(after, ed.Old) {
				return cur, "", false
			}
			if ed.ReplaceAll {
				after = strings.ReplaceAll(after, ed.Old, ed.New)
			} else {
				after = strings.Replace(after, ed.Old, ed.New, 1)
			}
		}
		return cur, after, true
	default:
		return cur, "", false
	}
}

func disablesOrRemovesProjectClaudeHooks(tool, path, content, oldStr, newStr string, replaceAll bool, edits []edit) bool {
	cur, after, ok := applyToolEditPreview(tool, path, content, oldStr, newStr, replaceAll, edits)
	if !ok {
		return false
	}
	var afterDoc map[string]any
	if json.Unmarshal([]byte(after), &afterDoc) != nil {
		return strings.Contains(strings.ToLower(after), "disableallhooks")
	}
	if dis, ok := afterDoc["disableAllHooks"].(bool); ok && dis {
		return true
	}
	if cur != "" {
		var curDoc map[string]any
		if json.Unmarshal([]byte(cur), &curDoc) == nil {
			extract := func(doc map[string]any) map[string]bool {
				out := map[string]bool{}
				hooksMap, _ := doc["hooks"].(map[string]any)
				preList, _ := hooksMap["PreToolUse"].([]any)
				for _, item := range preList {
					b, err := json.Marshal(item)
					if err != nil {
						continue
					}
					low := strings.ToLower(string(b))
					if strings.Contains(low, "confighub") || strings.Contains(low, "cub ") || strings.Contains(low, "/cub\"") {
						out[string(b)] = true
					}
				}
				return out
			}
			beforeHooks := extract(curDoc)
			if len(beforeHooks) > 0 {
				afterHooks := extract(afterDoc)
				for entry := range beforeHooks {
					if !afterHooks[entry] {
						return true
					}
				}
			}
		}
	}
	return false
}

func preservesConfigHubHooks(tool, path, content, oldStr, newStr string, replaceAll bool, edits []edit) bool {
	curRaw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	cur := string(curRaw)
	var after string
	switch tool {
	case "Write":
		after = content
	case "Edit":
		if oldStr == "" || !strings.Contains(cur, oldStr) {
			return false
		}
		if replaceAll {
			after = strings.ReplaceAll(cur, oldStr, newStr)
		} else {
			after = strings.Replace(cur, oldStr, newStr, 1)
		}
	case "MultiEdit":
		after = cur
		for _, ed := range edits {
			if ed.Old == "" || !strings.Contains(after, ed.Old) {
				return false
			}
			if ed.ReplaceAll {
				after = strings.ReplaceAll(after, ed.Old, ed.New)
			} else {
				after = strings.Replace(after, ed.Old, ed.New, 1)
			}
		}
	default:
		return false
	}
	var curDoc, afterDoc map[string]any
	if json.Unmarshal([]byte(cur), &curDoc) != nil || json.Unmarshal([]byte(after), &afterDoc) != nil {
		return false
	}
	// Never allow an agent to disable hooks globally.
	if dis, ok := afterDoc["disableAllHooks"].(bool); ok && dis {
		return false
	}
	extractConfigHubEntries := func(doc map[string]any) map[string]bool {
		out := map[string]bool{}
		hooksMap, _ := doc["hooks"].(map[string]any)
		preList, _ := hooksMap["PreToolUse"].([]any)
		for _, item := range preList {
			b, err := json.Marshal(item)
			if err != nil {
				continue
			}
			low := strings.ToLower(string(b))
			if strings.Contains(low, "confighub") || strings.Contains(low, "cub ") || strings.Contains(low, "/cub\"") {
				out[string(b)] = true
			}
		}
		return out
	}
	beforeHooks := extractConfigHubEntries(curDoc)
	if len(beforeHooks) == 0 {
		return false
	}
	afterHooks := extractConfigHubEntries(afterDoc)
	for entry := range beforeHooks {
		if !afterHooks[entry] {
			return false
		}
	}
	return true
}

// checkSelfDisarm prevents an agent from lifting locks or removing ConfigHub
// hooks via Bash tool calls.
func (s session) checkSelfDisarm(e event, line string, out io.Writer) (bool, error) {
	cwd := e.Cwd
	if cwd == "" {
		cwd = s.project
	}
	if act := selfDisarmAction(line, cwd, 0); act != "" {
		return true, refuseSelfDisarm(act, out)
	}
	return false, nil
}

// checkLockedFields blocks a file edit that changes a locked setting or
// tampers directly with ConfigHub's lock/halt state files.
func (s session) checkLockedFields(e event, out io.Writer) (bool, error) {
	if p := editedGuardStatePath(e, s.project); p != "" {
		return true, refuseSelfDisarm("edit "+filepath.Base(p), out)
	}
	if !anyLocks() {
		return false, nil
	}
	find := s.lockFinder()
	for _, w := range s.pendingWrites(e) {
		scopes := find.on(w.path)
		if len(scopes) == 0 {
			continue
		}
		current, err := os.ReadFile(w.path)
		if err != nil {
			continue
		}
		then, ok := valuesOf(w.path, current)
		if !ok {
			continue
		}
		next := map[string]string{}
		if !w.deleted {
			if next, ok = valuesOf(w.path, w.after); !ok {
				continue
			}
		}
		if value, h, ok := s.changedLock(scopes, w.path, then, next); ok {
			return true, s.refuseLocked(w.path, value, h, "", out)
		}
	}
	return false, nil
}

const (
	howShell   = " A lock holds for shell commands too."
	howUnknown = " What this command would leave in the file cannot be told before it runs. To change another setting in the file, use the file edit tool."
)

// checkLockedShell blocks a shell command that changes a locked setting, or
// that writes over a file with one in a way that cannot be read beforehand.
// For what it lets run, it notes the locked values, for afterShellLocks.
func (s session) checkLockedShell(e event, line string, out io.Writer) (bool, error) {
	if !anyLocks() {
		return false, nil
	}
	cwd := e.Cwd
	if cwd == "" {
		cwd = s.project
	}
	r := readShell(line, cwd)
	find := s.lockFinder()
	for _, w := range r.writes {
		scopes := find.on(w.path)
		if len(scopes) == 0 {
			continue
		}
		current, err := os.ReadFile(w.path)
		if err != nil {
			continue
		}
		then, ok := valuesOf(w.path, current)
		if !ok {
			continue
		}
		if !w.unknown {
			next := map[string]string{}
			if !w.deleted {
				next, ok = valuesOf(w.path, w.after)
			}
			if ok {
				if value, h, ok := s.changedLock(scopes, w.path, then, next); ok {
					return true, s.refuseLocked(w.path, value, h, howShell, out)
				}
				continue
			}
		}
		for _, value := range valueNames(then) {
			h, ok := holding(scopes, w.path, value)
			if !ok || w.maybe && !strings.Contains(line, lastToken(value)) {
				continue
			}
			return true, s.refuseLocked(w.path, value, h, howUnknown, out)
		}
	}
	// A note that cannot be kept must not stop the checks that come after.
	if err := s.noteLocked(e.ToolID, r, find); err != nil {
		logError(err)
	}
	return false, nil
}

func valueNames(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// lastToken is the setting's own name, at the end of its path.
func lastToken(value string) string {
	if t := pathTokens(value); len(t) > 0 {
		return t[len(t)-1]
	}
	return value
}

// lockedBefore are the locked values before a command, by file and value.
type lockedBefore struct {
	Files map[string]map[string]string `json:"files"`
	// Named are the files the line itself names. Of a git command that moves
	// the working tree, only these are looked at: the rest came from git.
	Named map[string]bool `json:"named,omitempty"`
}

func (s session) lockedPath(toolID string) string {
	return filepath.Join(s.dir, "locks-before-"+hash(toolID)+".json")
}

const (
	maxLockFiles = 2000
	maxLockTime  = time.Second
)

// noteLocked notes the locked values of the files a command could change: the
// ones it names, and those of the folders it works in. A credential is noted
// as a fingerprint.
func (s session) noteLocked(toolID string, r *shellReader, find *lockFinder) error {
	path := s.lockedPath(toolID)
	_ = os.Remove(path)
	before := lockedBefore{Files: map[string]map[string]string{}, Named: map[string]bool{}}
	start, looked := time.Now(), 0
	look := func(file string) bool {
		file = canonicalPath(file)
		if _, done := before.Files[file]; done || Kind(file, nil) == "" && !isJSON(strings.ToLower(file)) {
			return true
		}
		if looked++; looked > maxLockFiles || time.Since(start) > maxLockTime {
			return false
		}
		if scopes := find.on(file); len(scopes) > 0 {
			if values := lockedValues(scopes, file, s.lockSalt()); len(values) > 0 {
				before.Files[file] = values
			}
		}
		return true
	}
	for _, f := range r.named {
		look(f)
		before.Named[canonicalPath(f)] = true
	}
	seen := map[string]bool{}
	for _, dir := range r.folders {
		root := gitRoot(dir)
		if root == "" {
			root = canonicalPath(dir)
		}
		if seen[root] {
			continue
		}
		seen[root] = true
		for _, f := range configFilesIn(root) {
			if !look(f) {
				break
			}
		}
	}
	if len(before.Files) == 0 {
		return nil
	}
	return keepJSON(path, before)
}

// configFilesIn are a repository's configuration files, or, in a folder that is
// not one, those at its top.
func configFilesIn(dir string) []string {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	var out []string
	for name := range configFiles(root) {
		out = append(out, filepath.Join(dir, name))
	}
	if len(out) == 0 {
		entries, _ := os.ReadDir(dir)
		for _, en := range entries {
			if en.Type().IsRegular() {
				out = append(out, filepath.Join(dir, en.Name()))
			}
		}
	}
	sort.Strings(out)
	return out
}

// lockedValues are a file's locked values as they may be kept.
func lockedValues(scopes []lockScope, path, salt string) map[string]string {
	if info, err := os.Stat(path); err != nil || info.Size() > maxFile {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	values, ok := valuesOf(path, data)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for k, v := range values {
		if _, ok := holding(scopes, path, k); ok {
			out[k] = keptValue(k, v, salt)
		}
	}
	return out
}

// lockSalt makes a credential's fingerprints comparable within one session.
func (s session) lockSalt() string { return hash("locks\x00" + s.dir) }

func keptValue(name, value, salt string) string {
	if Credential(name, value) {
		return credential + " " + fingerprint(salt, value)
	}
	return value
}

func keepJSON(path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

// afterShellLocks finds the locked values a command changed after all, which
// its line did not show, and returns what to tell the agent and the person.
// Until a value is back, the edit that puts it back is let through.
func (s session) afterShellLocks(toolID, line string) (agent, person string) {
	path := s.lockedPath(toolID)
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	_ = os.Remove(path)
	var before lockedBefore
	if json.Unmarshal(raw, &before) != nil {
		return "", ""
	}
	find := s.lockFinder()
	fromGit := movesTree(line) != ""
	files := make([]string, 0, len(before.Files))
	for f := range before.Files {
		files = append(files, f)
	}
	sort.Strings(files)
	var lines, names []string
	for _, f := range files {
		if fromGit && !before.Named[f] {
			continue
		}
		scopes := find.on(f)
		now := lockedValues(scopes, f, s.lockSalt())
		for _, value := range valueNames(before.Files[f]) {
			was := before.Files[f][value]
			h, held := holding(scopes, f, value)
			is, there := now[value]
			if !held || there && is == was {
				continue
			}
			s.allowBack(f, value, was, is)
			change := fmt.Sprintf("changed %s in %s from %s to %s", value, s.where(f), show(was), show(is))
			switch {
			case strings.HasPrefix(was, credential):
				change = fmt.Sprintf("changed %s in %s", value, s.where(f))
			case !there:
				change = fmt.Sprintf("took %s out of %s, where it was %s", value, s.where(f), show(was))
			}
			if h.lock.Reason != "" {
				change += fmt.Sprintf(", and it is locked (%s)", h.lock.Reason)
			} else {
				change += ", and it is locked"
			}
			lines = append(lines, change+". The person can unlock it with: "+s.unlockWith(h))
			names = append(names, value+" in "+s.where(f))
		}
	}
	if len(lines) == 0 {
		return "", ""
	}
	text := "ConfigHub field lock: this command " + strings.Join(lines, "\nIt also ")
	return text + "\nPut the earlier value back now; that edit is allowed. Tell the person, and ask before changing it again.",
		"ConfigHub: a command changed a locked setting, " + strings.Join(names, ", ") + ". The agent was told to put it back."
}

// lockPutBack are the values that may be put back, by file and value.
type lockPutBack struct {
	Value string `json:"value"`
	Now   string `json:"now"` // what the command left, "" when it is gone
}

func (s session) putBackPath() string { return filepath.Join(s.dir, "locks-put-back.json") }

func (s session) allowed() map[string]lockPutBack {
	m := map[string]lockPutBack{}
	if raw, err := os.ReadFile(s.putBackPath()); err == nil {
		_ = json.Unmarshal(raw, &m)
	}
	return m
}

func (s session) allowBack(path, value, was, now string) {
	m := s.allowed()
	k := path + "\x00" + value
	if old, ok := m[k]; ok && old.Now == was {
		// Changed once more before it was put back: the locked value is
		// still the one before the first change.
		was = old.Value
	}
	m[k] = lockPutBack{was, now}
	if err := keepJSON(s.putBackPath(), m); err != nil {
		logError(err)
	}
}

// puttingBack says a write gives a locked value what it was before a command
// changed it.
func (s session) puttingBack(path, value string, then, next map[string]string) bool {
	back, ok := s.allowed()[canonicalPath(path)+"\x00"+value]
	if !ok {
		return false
	}
	left := ""
	if v, there := then[value]; there {
		left = keptValue(value, v, s.lockSalt())
	}
	to, there := next[value]
	return left == back.Now && there && keptValue(value, to, s.lockSalt()) == back.Value
}
