package hub

import "golang.org/x/sys/unix"

// cloneFile makes dst a clone of src: a file of its own that shares src's
// blocks on disk until either changes. It fails where the disk cannot clone,
// such as across volumes.
func cloneFile(src, dst string) error {
	return unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
}
