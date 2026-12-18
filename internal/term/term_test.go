package term_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ninilich/ucat/internal/term"
)

// IsInteractive is what --files-from - uses to refuse a terminal; CI often runs a command with
// /dev/null as stdin, which must not count as a person typing. A real terminal cannot be opened in a test.
func TestIsInteractive_NotATerminal(t *testing.T) {
	file := filepath.Join(t.TempDir(), "list.txt")
	require.NoError(t, os.WriteFile(file, []byte("a\n"), 0o600))
	regular, err := os.Open(file)
	require.NoError(t, err)
	t.Cleanup(func() { _ = regular.Close() })
	pr, pw, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pr.Close(); _ = pw.Close() })

	assert.False(t, term.IsInteractive(regular), "a regular file")
	assert.False(t, term.IsInteractive(pr), "a pipe")
	assert.False(t, term.IsInteractive(strings.NewReader("x")), "not a file at all")
	assert.False(t, term.IsInteractive(nil), "nil reader")
	assert.False(t, term.IsInteractive((*os.File)(nil)), "nil file")

	null, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { _ = null.Close() })
	assert.False(t, term.IsInteractive(null), "the null device")
	if runtime.GOOS != "windows" {
		// IsTerminal is not changed: it still takes /dev/null for a terminal, which is why IsInteractive exists
		assert.True(t, term.IsTerminal(null), "IsTerminal counts a character device, /dev/null included")
	}

	assert.False(t, term.IsTerminal(regular))
	assert.False(t, term.IsTerminal(pr))
	assert.False(t, term.IsTerminal(nil))
}

// IsInteractiveWith gives the answer of check, but only for a non-nil *os.File: any other reader is never
// interactive and check is not even called.
func TestIsInteractiveWith(t *testing.T) {
	f, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	calls := 0
	answer := func(want bool) func(*os.File) bool {
		return func(got *os.File) bool {
			calls++
			assert.Same(t, f, got, "check gets the stdin file")
			return want
		}
	}
	assert.True(t, term.IsInteractiveWith(f, answer(true)))
	assert.Equal(t, 1, calls)
	assert.False(t, term.IsInteractiveWith(f, answer(false)))
	assert.Equal(t, 2, calls)

	never := func(*os.File) bool { t.Error("check must not be called"); return true }
	assert.False(t, term.IsInteractiveWith(strings.NewReader("x"), never), "not a file")
	assert.False(t, term.IsInteractiveWith(nil, never), "nil reader")
	assert.False(t, term.IsInteractiveWith((*os.File)(nil), never), "nil file")
}
