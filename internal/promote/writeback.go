package promote

import (
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// WriteBack is "cub mini copy --write-back": each Component the Claude Code
// hook kept from this folder's files is written back into its file, as the hub
// now has it, after a later version was taken. Only the values that differ are
// changed, where they stand in the file, so the file keeps its layout and
// comments; the reasons stay in the hub. A file with changes not committed to
// Git is left alone, so that every write can be undone with Git.
func WriteBack(cub string, components []string, dry, force bool) error {
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	project := journal.Project(cwd)
	kept := journal.KeptFiles(project)
	if len(kept) == 0 {
		return fmt.Errorf("nothing from %s was kept in the hub; files are kept by the Claude Code hook with %s=1", project, journal.KeepEnv)
	}
	if len(components) == 0 {
		for name := range kept {
			components = append(components, name)
		}
		sort.Strings(components)
	}
	written := 0
	for _, name := range components {
		k, ok := kept[name]
		if !ok {
			return fmt.Errorf("%s was not kept from a file in %s", name, project)
		}
		path := filepath.Join(project, k.File)
		data, err := c.Run("unit", "data", k.Unit, "--space", name+"-"+k.Variant)
		if err != nil {
			return fmt.Errorf("%s: %w", name, hubError(err))
		}
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out, changes, rewritten, err := journal.Patch(k.File, current, data)
		if err != nil {
			return fmt.Errorf("%s: %w", k.File, err)
		}
		if len(changes) == 0 {
			fmt.Printf("%s: as %s-%s has it already\n", k.File, name, k.Variant)
			continue
		}
		fmt.Printf("%s, from %s-%s\n", k.File, name, k.Variant)
		for _, v := range changes {
			switch {
			case v.Hidden:
				fmt.Printf("  %-40s changed; it looks like a credential\n", v.Path)
			case v.Old == "":
				fmt.Printf("  %-40s new: %s\n", v.Path, v.New)
			case v.New == "":
				fmt.Printf("  %-40s taken out (was %s)\n", v.Path, v.Old)
			default:
				fmt.Printf("  %-40s %s → %s\n", v.Path, v.Old, v.New)
			}
		}
		if rewritten {
			fmt.Println("  Values are added or taken out, so the file is written out whole; its layout may change.")
		}
		if dry {
			continue
		}
		if why := uncommitted(path); why != "" && !force {
			fmt.Printf("  Not written: %s. Commit first, so that this can be undone, or use --force.\n", why)
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if err := os.WriteFile(path, out, info.Mode().Perm()); err != nil {
			return err
		}
		written++
		fmt.Println("  Written.")
	}
	switch {
	case dry:
		fmt.Println("\nNothing was written.")
	case written > 0:
		fmt.Printf("\n%s written. The reasons stay in the hub; cub mini changes and cub unit data show them.\n", words.Count(written, "file"))
	}
	return nil
}

// uncommitted says why a file should not be written over without asking: it
// has changes not committed to Git, or it is not in Git at all.
func uncommitted(path string) string {
	dir, base := filepath.Dir(path), filepath.Base(path)
	if err := exec.Command("git", "-C", dir, "ls-files", "--error-unmatch", "--", base).Run(); err != nil {
		return "the file is not in Git"
	}
	out, err := exec.Command("git", "-C", dir, "status", "--porcelain", "--", base).Output()
	if err != nil {
		return "Git could not say whether it has changes"
	}
	if strings.TrimSpace(string(out)) != "" {
		return "the file has changes not committed to Git"
	}
	return ""
}
