// Package term holds the terminal check shared by the commands that prompt the user.
package term

import (
	"io"
	"os"
)

// IsTerminal reports whether in is a terminal (a character device): there the Enter of the user
// ends the prompt line, from a pipe or a file it does not.
func IsTerminal(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// IsInteractive reports whether in is a terminal a person types into: a character device that is not the
// null device. CI often gives a command /dev/null as stdin, which IsTerminal also accepts.
func IsInteractive(in io.Reader) bool {
	if !IsTerminal(in) {
		return false
	}
	f := in.(*os.File) // IsTerminal is true only for *os.File
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(fi, null)
}
