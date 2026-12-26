//go:build !windows

package term

import "os"

// consoleOrTTY reports whether f is a character device that is not the null device.
func consoleOrTTY(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(fi, null)
}
