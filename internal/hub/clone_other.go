//go:build !darwin

package hub

import "errors"

// cloneFile is macOS's; elsewhere a hard link serves, since a program finds
// the libraries beside it by the path it was started from.
func cloneFile(src, dst string) error { return errors.New("not cloned") }
