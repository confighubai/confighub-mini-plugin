package journal

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// fromWorktree marks a session read from a sibling git worktree of the same repo.
const fromWorktree = ", in worktree "

// siblingWorktrees returns the root directories of any other git worktrees
// sharing the same repository common dir as project (excluding project itself).
// Uses direct .git / gitdir inspection with zero git subprocess overhead so
// single-checkout repos and non-git folders pay only a single os.Stat.
func siblingWorktrees(project string) []string {
	if project == "" {
		return nil
	}
	absProj, err := filepath.Abs(project)
	if err != nil {
		return nil
	}
	if real, err := filepath.EvalSymlinks(absProj); err == nil {
		absProj = real
	}
	dotGit := filepath.Join(absProj, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return nil
	}
	var commonDir string
	if info.IsDir() {
		commonDir = dotGit
	} else {
		raw, err := os.ReadFile(dotGit)
		if err != nil {
			return nil
		}
		line := strings.TrimSpace(string(raw))
		const prefix = "gitdir:"
		if !strings.HasPrefix(line, prefix) {
			return nil
		}
		gitDir := strings.TrimSpace(strings.TrimPrefix(line, prefix))
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Clean(filepath.Join(absProj, gitDir))
		}
		if real, err := filepath.EvalSymlinks(gitDir); err == nil {
			gitDir = real
		}
		if cd, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
			rel := strings.TrimSpace(string(cd))
			if filepath.IsAbs(rel) {
				commonDir = filepath.Clean(rel)
			} else {
				commonDir = filepath.Clean(filepath.Join(gitDir, rel))
			}
		} else {
			// Fallback: <commonDir>/worktrees/<name>
			commonDir = filepath.Dir(filepath.Dir(gitDir))
		}
	}
	if real, err := filepath.EvalSymlinks(commonDir); err == nil {
		commonDir = real
	}
	wtDir := filepath.Join(commonDir, "worktrees")
	entries, err := os.ReadDir(wtDir)
	if err != nil || len(entries) == 0 {
		return nil
	}
	seen := map[string]bool{absProj: true}
	var out []string
	addRoot := func(root string) {
		if root == "" {
			return
		}
		clean := filepath.Clean(root)
		if real, err := filepath.EvalSymlinks(clean); err == nil {
			clean = real
		}
		if seen[clean] {
			return
		}
		if st, err := os.Stat(clean); err == nil && st.IsDir() {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	// Main worktree lives right above commonDir when commonDir ends in /.git.
	if filepath.Base(commonDir) == ".git" {
		addRoot(filepath.Dir(commonDir))
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		gd, err := os.ReadFile(filepath.Join(wtDir, e.Name(), "gitdir"))
		if err != nil {
			continue
		}
		p := strings.TrimSpace(string(gd))
		if !filepath.IsAbs(p) {
			p = filepath.Clean(filepath.Join(wtDir, e.Name(), p))
		}
		addRoot(filepath.Dir(p))
	}
	sort.Strings(out)
	return out
}

// worktreeJournalDirs returns existing journal folders under Dir() matching
// worktree path wt (accounting for symlink aliases such as /var vs /private/var
// on macOS where git writes resolved paths while callers may pass symlinked paths).
func worktreeJournalDirs(wt string) []string {
	return projectJournalDirs(wt)
}
