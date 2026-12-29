package journal

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Shell commands change files too, with sed -i, a here-document or a
// generator, and no hook says which. Just before each command the hook notes
// the size and time of each configuration file Git knows in the repository,
// tracked or new; just after, it records the values that changed in each file
// that differs. For clean files Git supplies the earlier contents. For the
// rest, the hook saves masked values before the command.

type stamp struct {
	Size     int64 `json:"size"`
	Mod      int64 `json:"mod"`
	Worktree bool  `json:"worktree,omitempty"` // its baseline came from disk, not from Head
}

// maxShellFiles bounds the files looked at around each command.
const maxShellFiles = 20000

func configFiles(root *os.Root) map[string]stamp {
	out, err := exec.Command("git", "-C", root.Name(), "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return nil
	}
	// Files Git ignores too, as .env files often are; an ignored folder, such
	// as node_modules, comes back as one entry and is not looked inside.
	ignored, _ := exec.Command("git", "-C", root.Name(), "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory", "--no-empty-directory").Output()
	files := map[string]stamp{}
	for _, name := range strings.Split(string(out)+"\x00"+string(ignored), "\x00") {
		if strings.HasSuffix(name, "/") {
			continue
		}
		if name == "" || strings.HasPrefix(name, RepoDir+"/") || Kind(name, nil) == "" {
			continue
		}
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		files[name] = stamp{Size: info.Size(), Mod: info.ModTime().UnixNano()}
		if len(files) >= maxShellFiles {
			break
		}
	}
	return files
}

func (s session) shellBefore(toolID string) string {
	if toolID == "" {
		return filepath.Join(s.dir, "shell-before.json")
	}
	return filepath.Join(s.dir, "shell-before-"+hash(toolID)+".json")
}

type shellState struct {
	Head  string           `json:"head"` // Git's latest commit before the command
	Files map[string]stamp `json:"files"`
}

// beforeShell notes the configuration files as they are before a command, and
// Git's latest commit, since the command may commit what it changes.
func (s session) beforeShell(toolID string) {
	before := s.shellBefore(toolID)
	snapshot := session{dir: before + ".values"}
	_ = os.Remove(before)
	_ = os.RemoveAll(snapshot.dir)
	root, err := os.OpenRoot(gitRoot(s.project))
	if err != nil {
		return
	}
	defer root.Close()
	files := configFiles(root)
	if files == nil {
		return
	}
	// Files Git has no earlier version of, ignored or new ones, are few, and
	// so are those changed since Git's latest commit, perhaps by an earlier
	// session; their values are noted now, as they are kept between looks, to
	// compare with.
	head, _ := exec.Command("git", "-C", s.project, "rev-parse", "--verify", "HEAD").Output()
	state := shellState{Head: strings.TrimSpace(string(head)), Files: files}
	var tracked, modified map[string]bool
	if state.Head != "" {
		tracked, modified = trackedFiles(root.Name()), modifiedFiles(root.Name(), state.Head)
	}
	for path, st := range files {
		if tracked[path] && modified != nil && !modified[path] {
			continue
		}
		st.Worktree = true
		files[path] = st
		if st.Size > maxFile {
			continue
		}
		if data, err := root.ReadFile(path); err == nil && len(data) <= maxFile {
			if values, ok := Flat(path, data); ok {
				snapshot.seen(path, s.masked(values))
			}
		}
	}
	b, err := json.Marshal(state)
	if err == nil && os.MkdirAll(s.dir, 0o700) == nil && os.WriteFile(before, b, 0o600) == nil {
		return
	}
	_ = os.RemoveAll(snapshot.dir)
}

// afterShell records the values that changed in each configuration file the
// command changed or added. A line that cannot write a file, kubectl scale or
// git log, is not given a change made while it ran: another session in the
// same folder made it, and it is noticed as made outside this one.
func (s session) afterShell(agent, line, toolID string, now time.Time) error {
	if writesNoFiles(line) {
		return nil
	}
	before := s.shellBefore(toolID)
	b, err := os.ReadFile(before)
	if err != nil {
		return nil
	}
	_ = os.Remove(before)
	snapshot := session{dir: before + ".values"}
	defer os.RemoveAll(snapshot.dir)
	// Never record `cub agent undo` / `cub mini undo` itself as a new forward
	// change, or a subsequent `undo` would flip the bad value right back.
	if isCubUndoLine(line) {
		return nil
	}
	var state shellState
	if json.Unmarshal(b, &state) != nil {
		return nil
	}
	// A git command that moves the working tree changes files, but the
	// values it brings are git's, not the agent's: a stash or a checkout
	// that puts a value back is not an agent undoing an earlier change, and
	// one person read it as that.
	outside := ""
	if verb := movesTree(line); verb != "" {
		outside = "by git " + verb + ", run by the agent"
	}
	root, err := os.OpenRoot(gitRoot(s.project))
	if err != nil {
		return nil
	}
	defer root.Close()
	for path, st := range configFiles(root) {
		was, there := state.Files[path]
		if st.Size > maxFile || (there && was.Size == st.Size && was.Mod == st.Mod) {
			continue
		}
		after, err := root.ReadFile(path)
		if err != nil || len(after) > maxFile {
			continue
		}
		var seen map[string]string
		raw, known := []byte(nil), !there
		if was.Worktree {
			seen = snapshot.lastSeen(path)
		} else if there {
			raw, known = gitFileAt(root.Name(), path, state.Head)
		}
		if err := s.recordHow(filepath.Join(root.Name(), path), after, raw, known, seen, agent, outside, now); err != nil {
			return err
		}
	}
	return nil
}

// treeMovers are the git verbs that change the working tree from what git
// holds, rather than writing what the agent wrote.
var treeMovers = map[string]bool{"checkout": true, "switch": true, "restore": true, "reset": true, "revert": true, "merge": true,
	"rebase": true, "pull": true, "cherry-pick": true, "apply": true, "am": true, "stash": true}

// movesTree is the git verb in a shell line that moves the working tree, or
// "" when none does. git stash create and git stash list move nothing.
func movesTree(line string) string {
	for _, part := range commandsOf(withoutHeredocs(line)) {
		words := unwrap(shellWords(strings.TrimSpace(part)))
		if len(words) == 0 || filepath.Base(words[0]) != "git" {
			continue
		}
		var rest []string
		for i := 1; i < len(words); i++ {
			switch w := words[i]; {
			case w == "-C" || w == "-c":
				i++ // the option's own argument: a folder, or key=value
			case !strings.HasPrefix(w, "-"):
				rest = append(rest, w)
			}
		}
		if len(rest) == 0 || !treeMovers[rest[0]] {
			continue
		}
		if rest[0] == "stash" && len(rest) > 1 && (rest[1] == "create" || rest[1] == "list" || rest[1] == "show") {
			continue
		}
		return rest[0]
	}
	return ""
}

// Read the revision captured before the command, even if the command committed.
func gitFileAt(root, path, head string) ([]byte, bool) {
	if head == "" {
		return nil, false
	}
	raw, err := exec.Command("git", "-C", root, "show", head+":"+filepath.ToSlash(path)).Output()
	return raw, err == nil
}

// trackedFiles are the files Git has in its index, by path.
func trackedFiles(root string) map[string]bool {
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached").Output()
	if err != nil {
		return nil
	}
	files := map[string]bool{}
	for _, name := range strings.Split(string(out), "\x00") {
		if name != "" {
			files[name] = true
		}
	}
	return files
}

// modifiedFiles are the tracked files changed since Git's latest commit, by path.
func modifiedFiles(root, head string) map[string]bool {
	out, err := exec.Command("git", "-C", root, "diff", "-z", "--name-only", "--no-renames", head).Output()
	if err != nil {
		return nil
	}
	files := map[string]bool{}
	for _, name := range strings.Split(string(out), "\x00") {
		if name != "" {
			files[name] = true
		}
	}
	return files
}

// readOnly are the commands that write no file of the repository's by
// themselves: they read, or they change a cluster. What they print is not a
// file unless the line sends it to one.
var readOnly = map[string]bool{"kubectl": true, "helm": true, "cat": true, "ls": true, "grep": true, "head": true, "tail": true,
	"wc": true, "echo": true, "printf": true, "pwd": true, "which": true, "jq": true, "diff": true, "test": true, "[": true, "true": true}

// readOnlyGit are git's verbs that write no file of the working tree.
var readOnlyGit = map[string]bool{"status": true, "log": true, "diff": true, "show": true, "branch": true, "rev-parse": true,
	"ls-files": true, "remote": true, "worktree": false, "fetch": true, "blame": true}

// writesNoFiles says whether every command of a shell line is one that writes
// no file, and nothing in it sends output to a file.
func writesNoFiles(line string) bool {
	if strings.TrimSpace(line) == "" || strings.ContainsAny(withoutHeredocs(line), ">`$(") || strings.Contains(line, "tee ") {
		return false
	}
	for _, part := range commandsOf(withoutHeredocs(line)) {
		words := unwrap(shellWords(strings.TrimSpace(part)))
		if len(words) == 0 {
			continue
		}
		name := filepath.Base(words[0])
		switch {
		case name == "git":
			verb := ""
			for _, w := range words[1:] {
				if !strings.HasPrefix(w, "-") {
					verb = w
					break
				}
			}
			if !readOnlyGit[verb] {
				return false
			}
		case name == "helm":
			// helm pull, helm template --output-dir and helm create write files.
			for _, w := range words[1:] {
				if w == "pull" || w == "create" || w == "package" || strings.HasPrefix(w, "--output-dir") || strings.HasPrefix(w, "--untar") {
					return false
				}
			}
		case name == "kubectl":
			// kubectl cp and kubectl edit with a local file write files.
			for _, w := range words[1:] {
				if w == "cp" {
					return false
				}
			}
		case !readOnly[name]:
			return false
		}
	}
	return true
}

func isCubUndoLine(line string) bool {
	for _, sc := range scanShell(line) {
		var words []string
		for _, w := range sc.words {
			var sb strings.Builder
			for _, p := range w {
				sb.WriteString(p.text)
			}
			words = append(words, sb.String())
		}
		i := 0
		for i < len(words) && (shellKeywords[words[i]] || words[i] == "command" || words[i] == "env" || (strings.Contains(words[i], "=") && !strings.HasPrefix(words[i], "-"))) {
			i++
		}
		if i+2 >= len(words) {
			continue
		}
		prog := filepath.Base(words[i])
		if (prog == "cub" || prog == "confighub" || prog == "confighub-plugin" || strings.HasPrefix(prog, "confighub-")) &&
			(words[i+1] == "agent" || words[i+1] == "mini") && words[i+2] == "undo" {
			return true
		}
	}
	return false
}
