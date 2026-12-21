// Package terminal says whether a person is at a command's terminal, to
// ask or to wait for: a terminal that answers a terminal's own request.
// /dev/null, which a script or an agent's shell gives as input, is a
// character device too, and is not one.
package terminal

import "os"

// Stdin says whether standard input is a terminal a person types at.
func Stdin() bool { return Is(os.Stdin) }
