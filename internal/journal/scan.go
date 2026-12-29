package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// ScanFlipFlop records a setting in Git history that changed from A -> B and
// later reverted back to A across commits (a concrete config silent-revert or
// tug-of-war signal inside the user's own repository).
type ScanFlipFlop struct {
	File          string `json:"file"`
	Key           string `json:"key"`
	From          string `json:"from"`
	To            string `json:"to"`
	BackTo        string `json:"back_to"`
	ChangedAt     string `json:"changed_at"`
	RevertedAt    string `json:"reverted_at"`
	FirstCommit   string `json:"first_commit"`
	FirstAuthor   string `json:"first_author,omitempty"`
	FirstSubject  string `json:"first_subject,omitempty"`
	RevertHash    string `json:"revert_commit"`
	RevertAuthor  string `json:"revert_author,omitempty"`
	RevertSubject string `json:"revert_subject,omitempty"`
}

// ScanHotspot records a config key modified frequently across recent commits.
type ScanHotspot struct {
	File  string `json:"file"`
	Key   string `json:"key"`
	Edits int    `json:"edits"`
}

// ScanReport is the machine-readable output of `cub agent scan --json`.
type ScanReport struct {
	Repo           string         `json:"repo"`
	CommitsScanned int            `json:"commits_scanned"`
	Truncated      bool           `json:"truncated,omitempty"`
	ConfigFiles    []string       `json:"config_files"`
	FlipFlops      []ScanFlipFlop `json:"flip_flops"`
	Hotspots       []ScanHotspot  `json:"hotspots"`
}

// isScanConfigCandidate restricts `cub agent scan` to genuine application and
// deployment configuration files, skipping lockfiles, package/plugin metadata,
// CI workflows, build artifacts, and test fixtures so scans stay fast (<3s)
// and high-signal even on large monorepos.
func isScanConfigCandidate(rel string) bool {
	slashed := strings.ToLower(filepath.ToSlash(rel))
	base := filepath.Base(slashed)
	// Skip secrets.
	if base == ".env" || base == ".env.local" || base == ".env.production" || strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") {
		return false
	}
	// Skip lockfiles, package manifests, plugin metadata, and build/linter configs.
	switch base {
	case "package.json", "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock",
		"composer.json", "composer.lock", "cargo.lock", "poetry.lock", "pipfile.lock",
		"go.sum", "plugin.json", "marketplace.json", "catalog.json", "tsconfig.json",
		"jsconfig.json", "eslint.config.json", ".eslintrc.json", ".prettierrc.json",
		"devcontainer-feature.json", "confighub.starter.yaml", "action.yml", "action.yaml":
		return false
	}
	if strings.HasPrefix(base, "tsconfig.") || strings.HasSuffix(base, ".lock") {
		return false
	}
	for _, skipDir := range []string{
		"node_modules/", "vendor/", "dist/", "build/", ".git/", ".github/",
		".claude-plugin/", "testdata/", "fixtures/", "__fixtures__/", "examples/", "docs/",
	} {
		if strings.HasPrefix(slashed, skipDir) || strings.Contains(slashed, "/"+skipDir) {
			return false
		}
	}
	return Kind(rel, nil) != "" || isJSON(base)
}

// Scan implements `cub agent scan [--dir DIR] [--limit N] [--json]`:
// a strictly read-only, offline, time-bounded scan of a repository's Git
// history that finds real app-config flip-flops (A -> B -> A) and high-churn
// settings without reading secrets or modifying any files.
func Scan(args []string, w io.Writer) error {
	flags := words.NewAgentFlags("scan")
	dir := flags.String("dir", "", "repository folder (default: current directory)")
	limit := flags.Int("limit", 60, "maximum number of recent Git commits to inspect per config file")
	asJSON := flags.Bool("json", false, "emit machine-readable JSON")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	cwd := *dir
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}
	root := gitRoot(cwd)
	if root == "" {
		return fmt.Errorf("%s is not in a Git repository (cub agent scan reads Git history strictly read-only)", cwd)
	}
	maxCommits := *limit
	if maxCommits <= 0 {
		maxCommits = 60
	}
	if maxCommits > 200 {
		maxCommits = 200
	}

	git := func(gargs ...string) ([]byte, error) {
		return exec.Command("git", append([]string{"-C", root}, gargs...)...).Output()
	}

	lsOut, err := git("ls-files")
	if err != nil {
		return fmt.Errorf("git ls-files: %w", err)
	}
	var cfgFiles []string
	for _, rel := range strings.Split(strings.TrimSpace(string(lsOut)), "\n") {
		rel = strings.TrimSpace(rel)
		if rel == "" {
			continue
		}
		if isScanConfigCandidate(rel) {
			cfgFiles = append(cfgFiles, rel)
		}
	}
	sort.Strings(cfgFiles)
	const maxFiles = 30
	truncated := false
	if len(cfgFiles) > maxFiles {
		cfgFiles = cfgFiles[:maxFiles]
		truncated = true
	}

	rep := ScanReport{
		Repo:        filepath.Base(root),
		ConfigFiles: cfgFiles,
		Truncated:   truncated,
		FlipFlops:   []ScanFlipFlop{},
		Hotspots:    []ScanHotspot{},
	}

	type commitInfo struct {
		hash    string
		date    string
		author  string
		subject string
	}
	seenCommits := map[string]bool{}
	type transition struct {
		val     string
		hash    string
		date    string
		author  string
		subject string
	}
	deadline := time.Now().Add(3 * time.Second)

	for _, rel := range cfgFiles {
		if time.Now().After(deadline) {
			rep.Truncated = true
			break
		}
		logOut, lerr := git("log", "-n", fmt.Sprint(maxCommits), "--reverse", "--format=%h%x1f%as%x1f%an%x1f%s", "--", rel)
		if lerr != nil || len(bytesTrim(logOut)) == 0 {
			continue
		}
		var commits []commitInfo
		for _, line := range strings.Split(strings.TrimSpace(string(logOut)), "\n") {
			parts := strings.SplitN(line, "\x1f", 4)
			if len(parts) < 4 || parts[0] == "" {
				continue
			}
			commits = append(commits, commitInfo{hash: parts[0], date: parts[1], author: parts[2], subject: parts[3]})
			seenCommits[parts[0]] = true
		}
		if len(commits) < 2 {
			continue
		}
		historyByKey := map[string][]transition{}
		for _, c := range commits {
			if time.Now().After(deadline) {
				rep.Truncated = true
				break
			}
			raw, serr := git("show", c.hash+":"+rel)
			if serr != nil || len(raw) > maxFile {
				continue
			}
			vals, ok := Flat(rel, raw)
			if !ok {
				continue
			}
			for k, v := range vals {
				if Credential(k, v) {
					continue
				}
				tr := historyByKey[k]
				if len(tr) == 0 || tr[len(tr)-1].val != v {
					historyByKey[k] = append(tr, transition{val: v, hash: c.hash, date: c.date, author: c.author, subject: c.subject})
				}
			}
		}
		for k, tr := range historyByKey {
			edits := len(tr) - 1
			if edits >= 3 {
				rep.Hotspots = append(rep.Hotspots, ScanHotspot{File: rel, Key: k, Edits: edits})
			}
			for i := 0; i+2 < len(tr); i++ {
				if tr[i].val == tr[i+2].val && tr[i].val != tr[i+1].val {
					rep.FlipFlops = append(rep.FlipFlops, ScanFlipFlop{
						File:          rel,
						Key:           k,
						From:          tr[i].val,
						To:            tr[i+1].val,
						BackTo:        tr[i+2].val,
						ChangedAt:     tr[i+1].date,
						RevertedAt:    tr[i+2].date,
						FirstCommit:   tr[i+1].hash,
						FirstAuthor:   tr[i+1].author,
						FirstSubject:  clipLine(tr[i+1].subject, 60),
						RevertHash:    tr[i+2].hash,
						RevertAuthor:  tr[i+2].author,
						RevertSubject: clipLine(tr[i+2].subject, 60),
					})
					break
				}
			}
		}
	}
	rep.CommitsScanned = len(seenCommits)
	sort.Slice(rep.Hotspots, func(i, j int) bool {
		if rep.Hotspots[i].Edits != rep.Hotspots[j].Edits {
			return rep.Hotspots[i].Edits > rep.Hotspots[j].Edits
		}
		return rep.Hotspots[i].Key < rep.Hotspots[j].Key
	})

	if *asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}

	color := card.UseColor(w)
	scanNote := fmt.Sprintf("%d app config file(s) across %d commit(s) (read-only · secrets & build files skipped)", len(rep.ConfigFiles), rep.CommitsScanned)
	if rep.Truncated {
		scanNote += " · capped at 3s"
	}
	lines := []string{
		card.Branch(false) + fmt.Sprintf("scanned      %s %s", card.Green("✓", color), scanNote),
	}
	if len(rep.FlipFlops) == 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("flip-flops   %s 0 A→B→A app-config reverts found in recent Git history", card.Dim("·", color)))
	} else {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("flip-flops   %s %d A→B→A config revert(s) found:", card.Yellow("!", color), len(rep.FlipFlops)))
		shown := len(rep.FlipFlops)
		if shown > 5 {
			shown = 5
		}
		for i := 0; i < shown; i++ {
			ff := rep.FlipFlops[i]
			isLast := i == shown-1 && len(rep.FlipFlops) <= 5
			detail := fmt.Sprintf("%s · %s: %s → %s → %s (%s by %s: %q; back %s by %s: %q)",
				ff.File, ff.Key, ff.From, ff.To, ff.BackTo,
				ff.FirstCommit, ff.FirstAuthor, ff.FirstSubject,
				ff.RevertHash, ff.RevertAuthor, ff.RevertSubject)
			lines = append(lines, card.SubBranch(false, isLast)+detail)
		}
	}
	if len(rep.Hotspots) > 0 {
		shown := len(rep.Hotspots)
		if shown > 4 {
			shown = 4
		}
		parts := make([]string, 0, shown)
		for i := 0; i < shown; i++ {
			parts = append(parts, fmt.Sprintf("%s (%dx)", rep.Hotspots[i].Key, rep.Hotspots[i].Edits))
		}
		lines = append(lines, card.Branch(false)+fmt.Sprintf("hotspots     %s %s", card.Yellow("·", color), strings.Join(parts, ", ")))
	}
	nextHint := "cub agent lock <KEY> --reason \"...\" && cub agent starter --save"
	if len(rep.FlipFlops) > 0 {
		ff := rep.FlipFlops[0]
		nextHint = fmt.Sprintf("confirm %s (%s vs %s), then: cub agent lock %s --reason \"...\"", ff.Key, ff.To, ff.BackTo, ff.Key)
	}
	lines = append(lines, card.Branch(true)+fmt.Sprintf("next         %s %s", card.Dim("·", color), nextHint))
	card.Render(w, "ConfigHub · Git Config History Scan · "+rep.Repo, lines, "read-only scan · zero files modified · zero secrets read", color)
	return nil
}

func bytesTrim(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}
