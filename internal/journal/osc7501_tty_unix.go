//go:build unix

package journal

import (
	"os"
	"syscall"
)

func writeOSC7501TTY(seq string) {
	f, err := os.OpenFile("/dev/tty", os.O_WRONLY|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(seq)
}
