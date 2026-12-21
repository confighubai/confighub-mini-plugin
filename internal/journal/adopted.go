package journal

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// AdoptedNote is what cub mini adopt leaves in an app's folder, and cub mini
// upload keeps: the app's name, and the values the folder's files last
// matched in the hub, by copy ("base", "staging", "live") and by the value's
// path. Upload proposes only the values that differ from these, so a clone
// taken before other people changed the base proposes what it changed and
// nothing it merely never took. A key not in the note is new to the folder.
type AdoptedNote struct {
	Name string
	Last map[string]map[string]string
}

const outsideComment = "# What the folder's files last matched in the hub, kept by arrival and by each file edit sent to the hub; only what differs from it is sent."

const noteComment = "# What the files here last matched in the hub, kept by cub repo adopt and upload; upload proposes only what differs from it. Commit this file with the app."

var adoptedName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}$`)

// OutsideNote is where a folder's note is kept when it is kept outside the
// folder: with the data of the hub arrival starts, the one named mini under
// the person's cub configuration, by the folder's path. Arrival keeps it
// there, so that a hub nobody asked for puts no file in the project, and so
// that removing the hub removes the note with it. A hook of an arrival
// session is told the person's configuration by its profile; any other
// command is the person's own. The note decides no right: it only says which
// values an upload need not propose again.
func OutsideNote(dir string) string {
	home := os.Getenv("CUB_MINI_ARRIVAL_OWNER_CONFIG")
	if home == "" {
		home = os.Getenv("CUB_CONFIG")
	}
	if home == "" {
		h, _ := os.UserHomeDir()
		home = filepath.Join(h, ".confighub")
	}
	return OutsideNoteIn(home, dir)
}

// OutsideNoteIn resolves the same private tracking file in a specific local profile.
func OutsideNoteIn(home, dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	return filepath.Join(home, "servers", "mini", "app-notes", digest([]byte(filepath.Clean(dir))), AdoptedFile)
}

// ReadAdoptedNote reads the folder's note: the one in the folder, or, where
// the folder has none, the one kept for it outside. The name is the first
// line; a folder adopted before the values were kept has a name and no values.
func ReadAdoptedNote(dir string) (AdoptedNote, bool) {
	if n, ok := readNote(filepath.Join(dir, AdoptedFile)); ok {
		return n, true
	}
	if _, err := os.Lstat(filepath.Join(dir, AdoptedFile)); err == nil {
		// The folder's own note is there and cannot be read as one: say so by
		// finding none, and never read another in its place.
		return AdoptedNote{}, false
	}
	return readNote(OutsideNote(dir))
}

// PrivateNotePath names an explicitly selected tracking file, without
// consulting the checkout or the hub's default outside-note location.
func PrivateNotePath(project, dir string) (string, error) {
	resolve := func(path string) (string, error) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(abs)
	}
	root, err := resolve(project)
	if err != nil {
		return "", err
	}
	state, err := resolve(dir)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, state)
	if err != nil || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return "", fmt.Errorf("the note directory must be outside the checkout")
	}
	info, err := os.Stat(state)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", fmt.Errorf("the note directory must already exist and be private (mode 0700)")
	}
	return filepath.Join(state, AdoptedFile), nil
}

func ReadPrivateAdoptedNote(path string) (AdoptedNote, bool) {
	return readNote(path)
}

func WritePrivateAdoptedNote(path string, n AdoptedNote) error {
	return writeNoteFile(path, n, true)
}

func readNote(path string) (AdoptedNote, bool) {
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() {
		return AdoptedNote{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return AdoptedNote{}, false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return AdoptedNote{}, false
	}
	b, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil || len(b) > 1<<20 {
		return AdoptedNote{}, false
	}
	n := AdoptedNote{Last: map[string]map[string]string{}}
	for i, line := range strings.Split(string(b), "\n") {
		line = strings.TrimRight(line, "\r")
		if i == 0 {
			n.Name = strings.TrimSpace(line)
			if !adoptedName.MatchString(n.Name) {
				return AdoptedNote{}, false
			}
			continue
		}
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		copy, rest, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		path, value, ok := strings.Cut(rest, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(value, `"`) {
			if u, err := strconv.Unquote(value); err == nil {
				value = u
			}
		}
		if n.Last[copy] == nil {
			n.Last[copy] = map[string]string{}
		}
		n.Last[copy][path] = value
	}
	return n, n.Name != ""
}

// WriteAdoptedNote writes the note where the folder's note is: in the folder,
// or outside it for a folder whose note is kept outside. Values are sorted so
// that two writes of the same state are the same file. A value that would not
// survive a line of its own is quoted the way Go does.
func WriteAdoptedNote(dir string, n AdoptedNote) error {
	return writeNote(dir, n, false)
}

// WriteAdoptedNoteOutside starts a folder's note outside the folder. A folder
// that carries a note of its own keeps it there: the note is the team's, and
// committed with the app.
func WriteAdoptedNoteOutside(dir string, n AdoptedNote) error {
	return writeNote(dir, n, true)
}

func writeNote(dir string, n AdoptedNote, outside bool) error {
	target := filepath.Join(dir, AdoptedFile)
	if _, err := os.Lstat(target); err != nil {
		kept := OutsideNote(dir)
		// A note that cannot be looked at, as from inside an agent's sandbox,
		// is taken to be there: the folder is never given one in its place.
		if _, err := os.Lstat(kept); outside || err == nil || !os.IsNotExist(err) {
			if err := os.MkdirAll(filepath.Dir(kept), 0700); err != nil {
				return err
			}
			target = kept
		}
	}
	return writeNoteFile(target, n, target != filepath.Join(dir, AdoptedFile))
}

func writeNoteFile(target string, n AdoptedNote, private bool) error {
	if !adoptedName.MatchString(n.Name) {
		return fmt.Errorf("tracking note requires a valid app name")
	}
	var b strings.Builder
	b.WriteString(n.Name + "\n")
	if len(n.Last) > 0 {
		if private {
			b.WriteString(outsideComment + "\n")
		} else {
			b.WriteString(noteComment + "\n")
		}
	}
	var copies []string
	for c := range n.Last {
		copies = append(copies, c)
	}
	sort.Strings(copies)
	for _, c := range copies {
		var paths []string
		for p := range n.Last[c] {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			v := n.Last[c][p]
			if strings.ContainsAny(v, "\n\r") || strings.HasPrefix(v, `"`) || strings.TrimSpace(v) != v {
				v = strconv.Quote(v)
			}
			b.WriteString(c + " " + p + "=" + v + "\n")
		}
	}
	f, err := os.CreateTemp(filepath.Dir(target), ".confighub-app-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(b.String()); err != nil {
		_ = f.Close()
		return err
	}
	mode := os.FileMode(0644)
	if private {
		mode = 0600
	}
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// Rename replaces a symlink itself rather than following its target.
	return os.Rename(f.Name(), target)
}

// AdoptedName is the app's name a folder's note gives, or "".
func AdoptedName(dir string) string {
	n, _ := ReadAdoptedNote(dir)
	return n.Name
}

// RememberPrivateNote keeps, outside the folder, where an app's note kept in
// a private directory of the person's choosing is, so that the folder is
// still known to be the app's: require-approval --dir names the folder, and
// it has no note of its own. Agents adopted with --note-dir to leave the
// folder's files unchanged, and require-approval then refused the folder.
func RememberPrivateNote(dir, notePath string) error {
	kept := privatePointer(dir)
	if err := os.MkdirAll(filepath.Dir(kept), 0o700); err != nil {
		return err
	}
	return os.WriteFile(kept, []byte(notePath+"\n"), 0o600)
}

// PrivateNoteName is the app's name in the private note remembered for the
// folder, or "".
func PrivateNoteName(dir string) string {
	b, err := os.ReadFile(privatePointer(dir))
	if err != nil {
		return ""
	}
	path := strings.TrimSpace(string(b))
	if !filepath.IsAbs(path) || filepath.Base(path) != AdoptedFile {
		return ""
	}
	n, _ := readNote(path)
	return n.Name
}

func privatePointer(dir string) string {
	return filepath.Join(filepath.Dir(OutsideNote(dir)), "private-note")
}
