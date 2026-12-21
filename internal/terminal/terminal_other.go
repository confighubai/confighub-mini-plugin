//go:build !darwin && !linux

package terminal

import "os"

func Is(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
