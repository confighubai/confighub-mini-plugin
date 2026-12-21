package hub

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// appFolder is the folder of the app an agent works on, where
// require-approval --agent writes the agent's Claude Code settings, or why no
// folder is known. An app's folder is one the hub holds: cub mini adopt, and
// cub mini upload to a Component behind an approval, leave a note there,
// .confighub-app, naming the app. A folder without that note, or with one
// naming another app, is never written: the settings put a sandbox on every
// session started there, and a run from an unrelated project once put an
// agent's sandbox on every session in that project.
type appFolder struct {
	dir  string   // the app's folder, or ""
	why  string   // why no folder is known, for the printed steps
	near []string // folders below where it ran whose note names the app
}

// agentComponent is the Component and the variant require-approval names.
func agentComponent(args []string) (string, string) {
	component, variant := "", ""
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--variant" && i+1 < len(args):
			variant = args[i+1]
			i++
		case strings.HasPrefix(a, "--variant="):
			variant = strings.TrimPrefix(a, "--variant=")
		case a == "--from" && i+1 < len(args):
			i++
		case strings.HasPrefix(a, "-"):
		case component == "":
			component = a
		}
	}
	return component, variant
}

// findAppFolder is the app's folder for require-approval --agent: the folder
// --dir names, which must be the app's, or else the folder it runs in, or one
// above it, whose note names the app, or else the one folder a few levels
// below whose note names it. A --dir that is not the app's folder is an
// error, returned before anything is changed. Run anywhere else, or above two
// or more of the app's folders, no folder is known, and those folders are
// named, so that the command can say which to name.
func findAppFolder(args []string, dir string) (appFolder, error) {
	component, _ := agentComponent(args)
	home, _ := os.UserHomeDir()
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return appFolder{}, err
		}
		if st, err := os.Stat(abs); err != nil || !st.IsDir() {
			return appFolder{}, fmt.Errorf("--dir %s is not a folder on this machine. Nothing was changed", dir)
		}
		switch name := appNameOf(abs); {
		case abs == home:
			return appFolder{}, fmt.Errorf("--dir %s is your home folder; the agent's settings go only into an app's own folder. Nothing was changed", dir)
		case name == "":
			return appFolder{}, fmt.Errorf("--dir %s is not an app the hub holds: it has no %s naming %s. cub repo adopt leaves that note in the app's folder, and so does cub repo upload once %s waits for an approval. Nothing was changed", dir, journal.AdoptedFile, component, component)
		case name != component:
			return appFolder{}, fmt.Errorf("--dir %s is the folder of the app %s, not %s: its %s says so. Nothing was changed", dir, name, component, journal.AdoptedFile)
		}
		return appFolder{dir: abs}, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return appFolder{why: "the folder this runs in cannot be read"}, nil
	}
	for d := cwd; d != home && d != filepath.Dir(d); d = filepath.Dir(d) {
		switch name := appNameOf(d); {
		case name == component:
			return appFolder{dir: d}, nil
		case name != "":
			return appFolder{why: fmt.Sprintf("%s is the folder of the app %s, not %s", d, name, component)}, nil
		}
	}
	near := appFoldersBelow(cwd, component)
	// Run from the folder above the app's, where adopt is run, the one
	// folder below whose note names the app is the app's: its settings go
	// there. Agents ran it from there after adopt, and the next session in
	// the app's folder then had neither cub nor the agent's key.
	if len(near) == 1 {
		return appFolder{dir: near[0]}, nil
	}
	return appFolder{
		why:  fmt.Sprintf("%s is not the folder of %s, as it has no %s naming it", cwd, component, journal.AdoptedFile),
		near: near,
	}, nil
}

// appNameOf is the app a folder is the folder of: the name its note gives,
// or the one in a note adopt kept for it in a private directory.
func appNameOf(dir string) string {
	if name := journal.AdoptedName(dir); name != "" {
		return name
	}
	return journal.PrivateNoteName(dir)
}

// appFoldersBelow finds the folders up to three levels below dir whose note
// names the app, looking in a few thousand folders at most, and none hidden.
func appFoldersBelow(dir, component string) []string {
	var found []string
	seen := 0
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if seen++; seen > 3000 {
			return filepath.SkipAll
		}
		if p == dir {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "vendor" {
			return filepath.SkipDir
		}
		if appNameOf(p) == component {
			found = append(found, p)
		}
		if strings.Count(rel, string(filepath.Separator)) >= 2 {
			return filepath.SkipDir
		}
		return nil
	})
	return found
}

// noFolder says that no folder's settings were changed, why, and how to name
// the app's folder: the same command again, with --dir.
func (f appFolder) noFolder(command string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "No folder's Claude Code settings were changed: %s.\n", f.why)
	switch len(f.near) {
	case 0:
		fmt.Fprintf(&b, "To have every Claude Code session started in the app's folder run as the agent, name that folder:\n  %s --dir DIR\n", command)
	case 1:
		fmt.Fprintf(&b, "The app's folder is %s. To have every Claude Code session started there run as the agent:\n  %s --dir %s\n", f.near[0], command, shellWord(f.near[0]))
	default:
		fmt.Fprintf(&b, "The app's folders below here are %s. To have every Claude Code session started in one of them run as the agent:\n  %s --dir DIR\n", strings.Join(f.near, ", "), command)
	}
	return b.String() + "\n"
}

// agentCommand is the require-approval command as it was given, to give again
// with --dir: run again, it changes nothing it set up already.
func agentCommand(args []string, agent string) string {
	words := []string{"cub", "mini", "require-approval"}
	for _, a := range args {
		words = append(words, shellWord(a))
	}
	return strings.Join(append(words, "--agent", shellWord(agent)), " ")
}

// shellWord quotes a word for a shell where it needs it.
func shellWord(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`!*?[](){}<>|&;#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
