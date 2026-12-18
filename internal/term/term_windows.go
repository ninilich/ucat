//go:build windows

package term

import (
	"os"

	"golang.org/x/sys/windows"
)

// consoleOrTTY reports whether f is a console. os.Stat cannot tell a console from NUL on Windows (both
// are character devices with no file identity), but GetConsoleMode fails for NUL, pipes and files.
func consoleOrTTY(f *os.File) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}
