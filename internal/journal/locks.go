package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// FieldLock pins a sensitive config key so no agent edit can overwrite it
// without the person explicitly unlocking it first.
type FieldLock struct {
	Key      string    `json:"key"`
	Reason   string    `json:"reason,omitempty"`
	LockedAt time.Time `json:"locked_at"`
}

func locksPath(project string) string {
	return filepath.Join(Dir(), key(project), "locks.json")
}

func hubLocksPath(project string) string {
	return filepath.Join(Dir(), key(project), "hub-locks.json")
}

// SaveHubLocks caches field locks synced from a shared ConfigHub Hub Space
// locally so PreToolUse stays 100% offline and <7 ms on every tool call.
func SaveHubLocks(project string, locks []FieldLock) error {
	p := hubLocksPath(project)
	if len(locks) == 0 {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	m := make(map[string]FieldLock, len(locks))
	for _, fl := range locks {
		if k := strings.TrimSpace(fl.Key); k != "" {
			fl.Key = k
			m[k] = fl
		}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func locksSyncedPath(project string) string {
	return filepath.Join(Dir(), key(project), "locks-synced.json")
}

// ListLocks returns all personal field locks recorded for project, sorted by key.
func ListLocks(project string) []FieldLock {
	m := loadLocks(project)
	if len(m) == 0 {
		return nil
	}
	out := make([]FieldLock, 0, len(m))
	for _, fl := range m {
		out = append(out, fl)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// LocksSyncedDigest returns the last lock-snapshot digest copied to context for project.
func LocksSyncedDigest(project, context string) string {
	raw, err := os.ReadFile(locksSyncedPath(project))
	if err != nil {
		return ""
	}
	var m map[string]string
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	return m[context]
}

// NoteLocksSynced records the lock-snapshot digest last written to context for project.
func NoteLocksSynced(project, context, digest string) error {
	p := locksSyncedPath(project)
	m := map[string]string{}
	if raw, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(raw, &m)
	}
	m[context] = digest
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, append(raw, '\n'), 0o600)
}

func loadLocks(project string) map[string]FieldLock {
	out := map[string]FieldLock{}
	readFile := func(path string) {
		raw, err := os.ReadFile(path)
		if err != nil {
			return
		}
		var m map[string]FieldLock
		if json.Unmarshal(raw, &m) == nil {
			for k, v := range m {
				out[k] = v
			}
		}
	}
	readDir := func(d string) {
		readFile(filepath.Join(d, "locks.json"))
	}
	// Layer 1 (base): cached locks synced from Cloud Hub Space (`cub agent pull-locks` / SessionStart).
	dirs := projectJournalDirs(project)
	for i := len(dirs) - 1; i >= 0; i-- {
		readFile(filepath.Join(dirs[i], "hub-locks.json"))
	}
	// Layer 2: sibling git worktrees so locks set in one worktree apply across parallel worktrees.
	for _, wt := range siblingWorktrees(project) {
		wtDirs := worktreeJournalDirs(wt)
		for i := len(wtDirs) - 1; i >= 0; i-- {
			readDir(wtDirs[i])
		}
	}
	// Layer 3 (highest): local folder / Space locks.json.
	for i := len(dirs) - 1; i >= 0; i-- {
		readDir(dirs[i])
	}
	return out
}

// removeLockFromSiblings deletes key k from any sibling git worktree or
// underlying folder locks.json so unlocking from one worktree or Space does not
// resurrect the lock on the next read.
func removeLockFromSiblings(project, k string) {
	seen := map[string]bool{locksPath(project): true}
	removeFrom := func(d string) {
		p := filepath.Join(d, "locks.json")
		if seen[p] {
			return
		}
		seen[p] = true
		raw, err := os.ReadFile(p)
		if err != nil {
			return
		}
		var m map[string]FieldLock
		if json.Unmarshal(raw, &m) != nil {
			return
		}
		if _, ok := m[k]; !ok {
			return
		}
		delete(m, k)
		if out, err := json.MarshalIndent(m, "", "  "); err == nil {
			_ = os.WriteFile(p, append(out, '\n'), 0o600)
		}
	}
	for _, d := range projectJournalDirs(project) {
		removeFrom(d)
	}
	for _, wt := range siblingWorktrees(project) {
		for _, d := range worktreeJournalDirs(wt) {
			removeFrom(d)
		}
	}
}

func saveLocks(project string, locks map[string]FieldLock) error {
	p := locksPath(project)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(locks, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(p, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	// Clean up any legacy alias locks.json now that canonical locks.json holds
	// the merged state, so unlocked keys do not resurrect on later reads.
	canonDir := filepath.Dir(p)
	for _, d := range projectJournalDirs(project) {
		if d == canonDir {
			continue
		}
		_ = os.Remove(filepath.Join(d, "locks.json"))
	}
	return nil
}

// FieldLocks manages personal field locks for a folder: lock a key, unlock a key, or list locks.
func FieldLocks(args []string, w io.Writer) error {
	flags := words.NewAgentFlags("lock")
	dir := flags.String("dir", "", "the folder (default: current directory)")
	space := flags.String("space", "", "scope locks to a named ConfigHub Space (defaults to CONFIGHUB_SPACE if set)")
	reason := flags.String("reason", "", "why this setting is locked")
	unlock := flags.String("unlock", "", "unlock a previously locked setting key")
	list := flags.Bool("list", false, "list locked settings in this folder")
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
	restoreSpace, err := WithSpace(*space)
	if err != nil {
		return err
	}
	defer restoreSpace()
	cwd := *dir
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	project := Project(cwd)
	locks := loadLocks(project)
	color := card.UseColor(w)

	if *unlock != "" {
		k := strings.TrimSpace(*unlock)
		if _, ok := locks[k]; !ok {
			return fmt.Errorf("%s is not locked in this folder", k)
		}
		delete(locks, k)
		removeLockFromSiblings(project, k)
		if err := saveLocks(project, locks); err != nil {
			return err
		}
		if *cardFlag {
			card.Render(w, "ConfigHub · Field unlocked", []string{
				card.Branch(true) + fmt.Sprintf("%s %s unlocked (agents may edit it again)", card.Green("✓", color), card.Bold(k, color)),
			}, "cub agent lock --list to inspect remaining locks", color)
		} else {
			fmt.Fprintf(w, "Unlocked %s.\n", k)
		}
		return nil
	}

	if len(positional) > 0 && !*list {
		k := strings.TrimSpace(positional[0])
		if k == "" {
			return fmt.Errorf("name a setting key to lock, e.g. cub agent lock STRIPE_MODE --reason \"Keep test mode\"")
		}
		if eq := strings.IndexByte(k, '='); eq >= 0 {
			keyPart := strings.TrimSpace(k[:eq])
			valPart := strings.TrimSpace(k[eq+1:])
			if keyPart == "" {
				return fmt.Errorf("name a setting key to lock, not %q — try: cub agent lock DB_MAX_CONNS --reason \"...\"", k)
			}
			return fmt.Errorf("ConfigHub locks setting keys, not KEY=VALUE assignments like %q — set %s=%s in your config file first, then run: cub agent lock %s --reason \"...\"", k, keyPart, valPart, keyPart)
		}
		if looksLikeConfigFilename(k, project) {
			return fmt.Errorf("ConfigHub locks setting keys inside files, not filenames like %q — try: cub agent lock DB_MAX_CONNS --reason \"...\"", k)
		}
		if len(positional) > 1 {
			return fmt.Errorf("unexpected extra argument %q — ConfigHub locks the setting key name (not a value); set %s=%s in your config file first, then run: cub agent lock %s --reason \"...\"", positional[1], k, positional[1], k)
		}
		locks[k] = FieldLock{Key: k, Reason: strings.TrimSpace(*reason), LockedAt: time.Now().UTC()}
		if err := saveLocks(project, locks); err != nil {
			return err
		}
		spaceSuffix := ""
		title := "ConfigHub · Field lock"
		if sp := ActiveSpace(); sp != "" {
			spaceSuffix = " --space " + sp
			title = "ConfigHub · Space " + sp + " lock"
		}
		if *cardFlag {
			lines := []string{
				card.Branch(false) + fmt.Sprintf("%s %s locked (agent edits blocked)", card.Yellow("🔒", color), card.Bold(k, color)),
			}
			if r := strings.TrimSpace(*reason); r != "" {
				lines = append(lines, card.SubBranch(false, true)+card.Dim("reason: "+r, color))
			} else {
				lines = append(lines, card.SubBranch(false, true)+card.Dim("tip: add --reason \"...\" so agents know why to adapt instead of retrying", color))
			}
			lines = append(lines, card.Branch(true)+card.Dim("promote lesson: cub agent starter --save (blueprint) · cub agent push --cloud (team)", color))
			card.Render(w, title, lines, "unlock anytime: cub agent lock --unlock "+k+spaceSuffix, color)
		} else {
			fmt.Fprintf(w, "Locked %s.\n", k)
		}
		return nil
	}

	// Default: list locks.
	var keys []string
	for k := range locks {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if *cardFlag {
		var lines []string
		if len(keys) == 0 {
			lines = []string{card.Branch(true) + card.Dim("No locked settings in this folder.", color)}
		} else {
			for i, k := range keys {
				last := i == len(keys)-1
				fl := locks[k]
				line := fmt.Sprintf("%s %s", card.Yellow("🔒", color), card.Bold(fl.Key, color))
				if fl.Reason != "" {
					line += "  " + card.Dim("("+fl.Reason+")", color)
				}
				lines = append(lines, card.Branch(last)+line)
			}
		}
		card.Render(w, "ConfigHub · Personal field locks", lines, "cub agent lock KEY --reason \"...\" · cub agent lock --unlock KEY", color)
	} else {
		for _, k := range keys {
			fmt.Fprintln(w, k)
		}
	}
	return nil
}

// looksLikeConfigFilename reports whether key looks like a bare file path or
// config filename (e.g. ".env", "config/app.yaml", "wrangler.jsonc") rather
// than a setting key name ("DB_MAX_CONNS"), Kubernetes annotation/label key
// ("argocd.argoproj.io/sync-options"), or explicit file:key selector (".env:DB_URL").
func looksLikeConfigFilename(key, project string) bool {
	if strings.Contains(key, ":") {
		return false
	}
	lower := strings.ToLower(key)
	for _, ext := range []string{".env", ".yaml", ".yml", ".json", ".jsonc", ".toml", ".ini", ".properties", ".conf", ".cfg"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	if project != "" {
		if fi, err := os.Stat(filepath.Join(project, key)); err == nil && !fi.IsDir() {
			return true
		}
	}
	if strings.HasPrefix(key, ".") || strings.Contains(key, `\`) {
		return true
	}
	if strings.Contains(key, "/") {
		// Allow DNS-prefixed Kubernetes annotation/label keys like
		// "argocd.argoproj.io/sync-options" or "kustomize.toolkit.fluxcd.io/ssa".
		if strings.Count(key, "/") == 1 {
			prefix, name, _ := strings.Cut(key, "/")
			if prefix != "" && name != "" && !strings.HasPrefix(prefix, ".") && strings.Contains(prefix, ".") && !strings.Contains(name, ".") {
				return false
			}
		}
		return true
	}
	return false
}

// checkLockedFields blocks any PreToolUse file edit that modifies a locked setting key.
func (s session) checkLockedFields(e event, out io.Writer) (bool, error) {
	locks := loadLocks(s.project)
	if len(locks) == 0 {
		return false, nil
	}
	writes := s.pendingWrites(e)
	if len(writes) == 0 {
		return false, nil
	}
	for _, w := range writes {
		rel := relPath(s.project, w.path)
		if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			continue
		}
		current, err := os.ReadFile(w.path)
		if err != nil || len(current) > maxFile {
			continue
		}
		then, ok1 := Flat(rel, current)
		if !ok1 {
			continue
		}
		var next map[string]string
		if w.deleted {
			if Kind(rel, current) == "" {
				continue
			}
			next = map[string]string{}
		} else {
			if Kind(rel, w.after) == "" {
				continue
			}
			var ok2 bool
			next, ok2 = Flat(rel, w.after)
			if !ok2 {
				continue
			}
		}
		for _, v := range Compare(then, next) {
			for lockKey, fl := range locks {
				if v.Path == lockKey || strings.EqualFold(v.Path, lockKey) || fitsPath(lockKey, v.Path) || lockKey == rel+":"+v.Path {
					msg := fmt.Sprintf("ConfigHub field lock blocked this edit: %s in %s is locked", v.Path, rel)
					if fl.Reason != "" {
						msg += fmt.Sprintf(" (%s)", fl.Reason)
					}
					msg += fmt.Sprintf(". Ask the person before changing it, or they can unlock it with: cub agent lock --unlock %s", fl.Key)
					resp := map[string]any{
						"hookSpecificOutput": map[string]string{
							"hookEventName":            "PreToolUse",
							"permissionDecision":       "deny",
							"permissionDecisionReason": msg,
						},
					}
					EmitOSC7501Blocked(fmt.Sprintf("ConfigHub: held locked field %s in %s", shortPath(v.Path), rel))
					return true, json.NewEncoder(out).Encode(resp)
				}
			}
		}
	}
	return false, nil
}
