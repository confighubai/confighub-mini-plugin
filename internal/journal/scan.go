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

	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// ScanFlipFlop records a setting in Git history that changed from A -> B and
// later reverted back to A across commits (a concrete config silent-revert or
// tug-of-war signal inside the user's own repository).
type ScanFlipFlop struct {
	File        string `json:"file"`
	Key         string `json:"key"`
	From        string `json:"from"`
	To          string `json:"to"`
	BackTo      string `json:"back_to"`
	ChangedAt   string `json:"changed_at"`
	RevertedAt  string `json:"reverted_at"`
	FirstCommit string `json:"first_commit"`
	RevertHash  string `json:"revert_commit"`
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
	ConfigFiles    []string       `json:"config_files"`
	FlipFlops      []ScanFlipFlop `json:"flip_flops"`
	Hotspots       []ScanHotspot  `json:"hotspots"`
}

// Scan implements `cub agent scan [--dir DIR] [--limit N] [--json]`:
// a strictly read-only, offline scan of a repository's Git history that finds
// real config flip-flops (A -> B -> A) and high-churn settings without reading
// secrets or modifying any files.
func Scan(args []string, w io.Writer) error {
	flags := words.NewAgentFlags("scan")
	dir := flags.String("dir", "", "repository folder (default: current directory)")
	limit := flags.Int("limit", 100, "maximum number of recent Git commits to inspect")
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
		maxCommits = 100
	}
	if maxCommits > 500 {
		maxCommits = 500
	}

	git := func(gargs ...string) ([]byte, error) {
		return exec.Command("git", append([]string{"-C", root}, gargs...)...).Output()
	}

	// Collect tracked config files in HEAD (never reads untracked .env secrets).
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
		base := strings.ToLower(filepath.Base(rel))
		if base == ".env" || base == ".env.local" || base == ".env.production" || strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") {
			continue
		}
		if Kind(rel, nil) != "" || isJSON(strings.ToLower(rel)) {
			cfgFiles = append(cfgFiles, rel)
		}
	}
	sort.Strings(cfgFiles)

	rep := ScanReport{
		Repo:        filepath.Base(root),
		ConfigFiles: cfgFiles,
		FlipFlops:   []ScanFlipFlop{},
		Hotspots:    []ScanHotspot{},
	}

	type commitInfo struct {
		hash string
		date string
	}
	seenCommits := map[string]bool{}
	type transition struct {
		val  string
		hash string
		date string
	}

	for _, rel := range cfgFiles {
		logOut, lerr := git("log", "-n", fmt.Sprint(maxCommits), "--reverse", "--format=%h%x1f%as", "--", rel)
		if lerr != nil || len(bytesTrim(logOut)) == 0 {
			continue
		}
		var commits []commitInfo
		for _, line := range strings.Split(strings.TrimSpace(string(logOut)), "\n") {
			h, d, ok := strings.Cut(line, "\x1f")
			if !ok || h == "" {
				continue
			}
			commits = append(commits, commitInfo{hash: h, date: d})
			seenCommits[h] = true
		}
		if len(commits) < 2 {
			continue
		}
		historyByKey := map[string][]transition{}
		for _, c := range commits {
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
					historyByKey[k] = append(tr, transition{val: v, hash: c.hash, date: c.date})
				}
			}
		}
		for k, tr := range historyByKey {
			edits := len(tr) - 1
			if edits >= 3 {
				rep.Hotspots = append(rep.Hotspots, ScanHotspot{File: rel, Key: k, Edits: edits})
			}
			// Detect A -> B -> A flip-flops.
			for i := 0; i+2 < len(tr); i++ {
				if tr[i].val == tr[i+2].val && tr[i].val != tr[i+1].val {
					rep.FlipFlops = append(rep.FlipFlops, ScanFlipFlop{
						File:        rel,
						Key:         k,
						From:        tr[i].val,
						To:          tr[i+1].val,
						BackTo:      tr[i+2].val,
						ChangedAt:   tr[i+1].date,
						RevertedAt:  tr[i+2].date,
						FirstCommit: tr[i+1].hash,
						RevertHash:  tr[i+2].hash,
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
	lines := []string{
		card.Branch(false) + fmt.Sprintf("scanned      %s %d config file(s) across %d config commit(s) (read-only · secrets skipped)", card.Green("✓", color), len(rep.ConfigFiles), rep.CommitsScanned),
	}
	if len(rep.FlipFlops) == 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("flip-flops   %s 0 A→B→A config reverts found in recent Git history", card.Dim("·", color)))
	} else {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("flip-flops   %s %d A→B→A config revert(s) found:", card.Yellow("!", color), len(rep.FlipFlops)))
		shown := len(rep.FlipFlops)
		if shown > 5 {
			shown = 5
		}
		for i := 0; i < shown; i++ {
			ff := rep.FlipFlops[i]
			isLast := i == shown-1 && len(rep.FlipFlops) <= 5
			lines = append(lines, card.SubBranch(false, isLast)+fmt.Sprintf("%s · %s: %s → %s → %s (%s %s → %s %s)", ff.File, ff.Key, ff.From, ff.To, ff.BackTo, ff.FirstCommit, ff.ChangedAt, ff.RevertHash, ff.RevertedAt))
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
	nextHint := "cub agent checks log (watch-only) · cub agent lock <KEY> --reason \"...\""
	if len(rep.FlipFlops) > 0 {
		nextHint = fmt.Sprintf("cub agent lock %s --reason \"...\" && cub agent starter --save", rep.FlipFlops[0].Key)
	} else if len(rep.Hotspots) > 0 {
		nextHint = fmt.Sprintf("cub agent lock %s --reason \"...\" && cub agent starter --save", rep.Hotspots[0].Key)
	}
	lines = append(lines, card.Branch(true)+fmt.Sprintf("next         %s %s", card.Dim("·", color), nextHint))
	card.Render(w, "ConfigHub · Git Config History Scan · "+rep.Repo, lines, "read-only scan · zero files modified · zero secrets read", color)
	return nil
}

func bytesTrim(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}
