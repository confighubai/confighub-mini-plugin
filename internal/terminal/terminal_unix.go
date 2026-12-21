//go:build darwin || linux

package terminal

import (
	"os"

	"golang.org/x/sys/unix"
)

// Is says whether f is a terminal a person types at: one that
// answers a terminal's own request, which /dev/null, a character device too,
// does not.
func Is(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), getTermios)
	return err == nil
}
