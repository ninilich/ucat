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

// IsInteractive reports whether in is a terminal a person types into. CI often gives a command
// /dev/null (or NUL on Windows) as stdin, which IsTerminal may also accept. The check is platform
// specific, see consoleOrTTY.
func IsInteractive(in io.Reader) bool { return IsInteractiveWith(in, consoleOrTTY) }

// IsInteractiveWith is IsInteractive with the platform check replaced by check, which gets the stdin
// file (never nil); a reader that is not an *os.File is never interactive.
func IsInteractiveWith(in io.Reader, check func(*os.File) bool) bool {
	f, ok := in.(*os.File)
	if !ok || f == nil {
		return false
	}
	return check(f)
}
