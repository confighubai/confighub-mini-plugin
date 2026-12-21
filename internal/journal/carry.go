package journal

import (
	"io/fs"
	"os"
	"path/filepath"
)

// CarryRecord copies what the record in the cub configuration from holds for
// project into the configuration to, leaving anything to already holds as it
// is. Once a folder is connected to a hub, its sessions record into the
// agent's own configuration, and their sandbox keeps them from reading the
// person's: without this, /confighub:why in the folder's next session would
// show none of the changes made before the folder was connected. The mark that
// Claude Code's earlier sessions were read goes too, so they are not read in
// a second time.
func CarryRecord(from, to, project string) error {
	src := filepath.Join(from, "agent-changes", key(project))
	dst := filepath.Join(to, "agent-changes", key(project))
	if _, err := os.Stat(src); os.IsNotExist(err) {
		return nil
	}
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return copyIfAbsent(path, target)
	})
	if err != nil {
		return err
	}
	mark := "backfilled-" + key(project)
	if _, err := os.Stat(filepath.Join(from, "agent-changes", mark)); err == nil {
		return copyIfAbsent(filepath.Join(from, "agent-changes", mark), filepath.Join(to, "agent-changes", mark))
	}
	return nil
}

func copyIfAbsent(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return nil
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	return os.WriteFile(to, b, 0o600)
}
