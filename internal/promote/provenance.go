package promote

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// proposalSourceMarker is a private, versioned trailer in a change order's
// Description. The hub stores Descriptions already, so this needs no server
// schema change. It is proposer-reported context, not a signed attestation.
const proposalSourceMarker = "\n\nConfigHub-Proposal-Source-v1: "

const (
	proposalTreeClean      = "clean"
	proposalTreeDirty      = "dirty"
	proposalTreeUnknown    = "unknown"
	proposalTreeNoGit      = "not-a-git-worktree"
	proposalTreeNoCommit   = "no-commit"
	proposalTreeMixedRepos = "multiple-git-worktrees"
)

var (
	proposalGitCommit = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	proposalDaytonaID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	proposalSHA256    = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

type proposalSnapshot struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type proposalSource struct {
	Commit    string            `json:"commit,omitempty"`
	TreeState string            `json:"tree_state"`
	Snapshot  *proposalSnapshot `json:"snapshot,omitempty"`
}

// parseProposalSnapshotID accepts only the snapshot identifiers the current
// examples need. It excludes paths, free text, and line breaks from the order.
func parseProposalSnapshotID(raw string) (*proposalSnapshot, error) {
	kind, value, ok := strings.Cut(raw, ":")
	if !ok || value == "" {
		return nil, fmt.Errorf("snapshot ID must be KIND:VALUE")
	}
	switch kind {
	case "daytona":
		if !proposalDaytonaID.MatchString(value) {
			return nil, fmt.Errorf("Daytona sandbox ID must be 1 to 128 letters, digits, dots, underscores or dashes")
		}
	case "tar-sha256", "image-sha256":
		if !proposalSHA256.MatchString(value) {
			return nil, fmt.Errorf("%s must be a 64-character SHA-256 digest", kind)
		}
		value = strings.ToLower(value)
	default:
		return nil, fmt.Errorf("snapshot kind %q is not supported; use daytona, tar-sha256 or image-sha256", kind)
	}
	return &proposalSnapshot{Kind: kind, Value: value}, nil
}

// proposalSourceForPaths reads Git's commit and ordinary porcelain dirty state
// for local upload paths when they all belong to one Git worktree. It does not
// claim that a dirty tree can be reproduced from HEAD; callers may add a
// separately retained snapshot identifier. Ignored files are outside Git's
// ordinary dirty-state report.
func proposalSourceForPaths(paths []string, snapshotID string) (*proposalSource, error) {
	var snapshot *proposalSnapshot
	var err error
	if snapshotID != "" {
		snapshot, err = parseProposalSnapshotID(snapshotID)
		if err != nil {
			return nil, err
		}
	}
	source := &proposalSource{TreeState: proposalTreeNoGit, Snapshot: snapshot}
	var roots []string
	nonGitInput := false
	for _, path := range paths {
		if strings.Contains(path, "://") {
			nonGitInput = true
			continue
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			nonGitInput = true
			continue
		}
		if st, err := os.Stat(abs); err == nil && !st.IsDir() {
			abs = filepath.Dir(abs)
		}
		out, err := gitRead(abs, "rev-parse", "--show-toplevel")
		if err != nil || strings.TrimSpace(out) == "" {
			nonGitInput = true
			continue
		}
		root, err := filepath.Abs(strings.TrimSpace(out))
		if err == nil && !containsString(roots, root) {
			roots = append(roots, root)
		}
	}
	switch len(roots) {
	case 0:
		return source, nil
	case 1:
		if nonGitInput {
			source.TreeState = proposalTreeMixedRepos
			return source, nil
		}
	default:
		source.TreeState = proposalTreeMixedRepos
		return source, nil
	}
	root := roots[0]
	if head, err := gitRead(root, "rev-parse", "--verify", "HEAD^{commit}"); err == nil {
		head = strings.TrimSpace(head)
		if proposalGitCommit.MatchString(head) {
			source.Commit = head
			source.TreeState = proposalTreeUnknown
		} else {
			source.TreeState = proposalTreeUnknown
		}
	} else {
		source.TreeState = proposalTreeNoCommit
	}
	if status, err := gitRead(root, "status", "--porcelain", "--untracked-files=all"); err == nil {
		if strings.TrimSpace(status) == "" {
			if source.Commit != "" {
				source.TreeState = proposalTreeClean
			}
		} else {
			source.TreeState = proposalTreeDirty
		}
	}
	return source, nil
}

// proposalSourceForUpload keeps ordinary uploads free of Git subprocesses.
// Source capture is opt-in; an explicit immutable snapshot also opts in.
func proposalSourceForUpload(paths []string, recordSource bool, snapshotID string) (*proposalSource, error) {
	if !recordSource && snapshotID == "" {
		return nil, nil
	}
	return proposalSourceForPaths(paths, snapshotID)
}

func gitRead(dir string, args ...string) (string, error) {
	all := append([]string{"-C", dir, "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false"}, args...)
	cmd := exec.Command("git", all...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, err := cmd.Output()
	return string(out), err
}

func (s proposalSource) valid() bool {
	if s.Commit != "" && !proposalGitCommit.MatchString(s.Commit) {
		return false
	}
	switch s.TreeState {
	case proposalTreeClean, proposalTreeDirty, proposalTreeUnknown, proposalTreeNoGit, proposalTreeNoCommit, proposalTreeMixedRepos:
	default:
		return false
	}
	if s.Snapshot != nil {
		parsed, err := parseProposalSnapshotID(s.Snapshot.Kind + ":" + s.Snapshot.Value)
		if err != nil || *parsed != *s.Snapshot {
			return false
		}
	}
	return true
}

func appendProposalSource(description string, source *proposalSource) string {
	if source == nil || !source.valid() {
		return description
	}
	data, err := json.Marshal(source)
	if err != nil {
		return description
	}
	return description + proposalSourceMarker + base64.RawURLEncoding.EncodeToString(data)
}

// splitProposalSource returns the original ChangeOrder description without
// its trailer and the parsed proposer assertion. A present but invalid trailer
// is surfaced to the caller rather than silently treated as missing.
func splitProposalSource(description string) (string, *proposalSource, bool, error) {
	i := strings.LastIndex(description, proposalSourceMarker)
	if i < 0 {
		return description, nil, false, nil
	}
	encoded := strings.TrimSpace(description[i+len(proposalSourceMarker):])
	if encoded == "" || len(encoded) > 1024 || strings.ContainsAny(encoded, "\r\n \t") {
		return strings.TrimSpace(description[:i]), nil, true, fmt.Errorf("malformed proposal source trailer")
	}
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return strings.TrimSpace(description[:i]), nil, true, fmt.Errorf("malformed proposal source trailer: %w", err)
	}
	var source proposalSource
	if err := json.Unmarshal(data, &source); err != nil || !source.valid() {
		if err == nil {
			err = fmt.Errorf("unsupported proposal source fields")
		}
		return strings.TrimSpace(description[:i]), nil, true, fmt.Errorf("malformed proposal source trailer: %w", err)
	}
	return strings.TrimSpace(description[:i]), &source, true, nil
}

func proposalSourceLine(source *proposalSource) string {
	if source == nil {
		return ""
	}
	var parts []string
	if source.Commit != "" {
		state := source.TreeState
		switch state {
		case proposalTreeClean:
			state = "Git reports a clean working tree (ignored files not checked)"
		case proposalTreeDirty:
			state = "working tree dirty; HEAD does not include its edits"
		default:
			state = "working-tree state unknown"
		}
		parts = append(parts, "Git commit "+source.Commit+" ("+state+")")
	} else {
		switch source.TreeState {
		case proposalTreeNoGit:
			parts = append(parts, "no Git worktree")
		case proposalTreeNoCommit:
			parts = append(parts, "Git worktree with no commit")
		case proposalTreeMixedRepos:
			parts = append(parts, "paths from multiple Git worktrees")
		default:
			parts = append(parts, "Git source unavailable")
		}
	}
	if source.Snapshot != nil {
		snapshotName := map[string]string{"daytona": "Daytona sandbox ID", "tar-sha256": "tarball SHA-256", "image-sha256": "container image SHA-256"}[source.Snapshot.Kind]
		parts = append(parts, snapshotName+" "+source.Snapshot.Value)
	} else {
		parts = append(parts, "no immutable snapshot ID supplied")
	}
	return "Proposal source: " + strings.Join(parts, "; ") + ". Reported by the proposer, not independently verified."
}
