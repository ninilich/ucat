package executor_test

// The confirmation prompt of Execute: which answers are accepted, how a declined answer is echoed, what the
// output looks like. One table; the plan and the options are part of a row, so the gate itself (no prompt for
// a non-destructive plan or with AutoApprove, a prompt for drop column) is a row too.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/executor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const promptText = "\nPlan contains destructive changes. Type 'yes' to confirm: "

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

// promptCase is one answer to the prompt. wantErr == "" means the plan is applied (wantCalls == 1).
// wantOut is the whole output. Without a terminal nobody types Enter, so Execute ends the prompt line itself:
// the progress line or the next output does not stick to the prompt. From a terminal the Enter of the user
// ends the line and Execute prints nothing extra.
type promptCase struct {
	name      string
	plan      []change.Change
	opts      executor.ExecOpts
	in        io.Reader
	wantCalls int
	wantErr   string
	wantIs    error
	wantOut   string
}

func cancelled(got string) string { return `apply cancelled by user (got "` + got + `")` }

func promptCases(t *testing.T) []promptCase {
	t.Helper()
	const appliedLine = "\n  [1/1] applied in 0ms: `prod`.`silver`.`orders` - drop table `prod`.`silver`.`orders`\n"
	drop := []change.Change{dropTableChange()}
	accepted := func(name, in string) promptCase {
		return promptCase{name: name, in: strings.NewReader(in), wantCalls: 1, wantOut: promptText + appliedLine}
	}
	declined := func(name, in, wantErr string) promptCase {
		return promptCase{name: name, in: strings.NewReader(in), wantErr: wantErr, wantIs: executor.ErrCancelled, wantOut: promptText + "\n"}
	}
	a64 := strings.Repeat("a", 64)
	yes64 := "yes" + strings.Repeat(" ", 61) // the first 64 runes of "yes" plus a long run of spaces
	tty, err := os.Open(os.DevNull)          // a character device, like a terminal; reads as EOF
	require.NoError(t, err)
	t.Cleanup(func() { _ = tty.Close() })

	cases := []promptCase{
		accepted("yes", "yes\n"),
		accepted("yes without newline", "yes"),
		accepted("yes with spaces", "  yes  \n"),
		accepted("yes crlf", "yes\r\n"),
		accepted("yes plus 100 spaces", "yes"+strings.Repeat(" ", 100)),
		accepted("yes plus 100 spaces and newline", "yes"+strings.Repeat(" ", 100)+"\n"),
		declined("no", "no\n", cancelled("no")),
		declined("empty line", "\n", cancelled("")),
		declined("capital Yes", "Yes\n", cancelled("Yes")),
		declined("y", "y\n", cancelled("y")),
		declined("invisible character after yes", "yes\u200b\n", cancelled(`yes\u200b`)),
		declined("binary", "\x00\xff\x01\n", cancelled(`\x00\xff\x01`)),
		declined("invalid utf8", "\xff\xfe\x00\x80"+strings.Repeat("\xc3", 200)+"\n", cancelled(`\xff\xfe\x00\x80`+strings.Repeat(`\xc3`, 60)+"...")),
		declined("no input", "", "apply cancelled: no input"),
		// the echo is %q of the first 64 runes; if cut, "..." goes inside the quotes
		declined("100 bytes", strings.Repeat("a", 100)+"\n", cancelled(a64+"...")),
		declined("over 64 KiB", strings.Repeat("a", 70*1024)+"\n", cancelled(a64+"...")),
		declined("over 64 KiB no newline", strings.Repeat("a", 70*1024), cancelled(a64+"...")),
		declined("64 runes not cut", strings.Repeat("я", 64)+"\n", cancelled(strings.Repeat("я", 64))),
		declined("65 runes cut by runes not bytes", strings.Repeat("я", 65)+"\n", cancelled(strings.Repeat("я", 64)+"...")),
		// a rune that straddles the 64 KiB limit: the answer is declined, the echo is valid
		declined("2-byte rune cut by the limit", strings.Repeat("a", 64*1024-1)+"я\n", cancelled(a64+"...")),
		declined("2-byte rune cut by the limit no newline", strings.Repeat("a", 64*1024-1)+"я"+strings.Repeat("я", 10), cancelled(a64+"...")),
		declined("4-byte rune cut by the limit", strings.Repeat("a", 64*1024-2)+"😀\n", cancelled(a64+"...")),
		declined("invalid bytes after the limit", strings.Repeat("a", 64*1024)+"\xff\xff\n", cancelled(a64+"...")),
		// an answer that does not fit the 64 KiB limit is always declined, even if it is "yes" plus spaces
		declined("yes plus spaces overflow", "yes"+strings.Repeat(" ", 70*1024), cancelled(yes64+"...")),
		declined("yes plus spaces overflow and newline", "yes"+strings.Repeat(" ", 70*1024)+"\n", cancelled(yes64+"...")),
		declined("yes plus spaces overflow then garbage", "yes"+strings.Repeat(" ", 64*1024)+"junk\n", cancelled(yes64+"...")),
		declined("yes plus spaces exactly at the limit", "yes"+strings.Repeat(" ", 64*1024-3), cancelled(yes64+"...")),
		{name: "read error is not a cancel", in: errReader{err: errors.New("boom")},
			wantErr: "failed to read confirmation: boom", wantIs: executor.ErrConfirmRead, wantOut: promptText + "\n"},
		{name: "terminal: no extra newline", in: tty, wantErr: "apply cancelled: no input", wantIs: executor.ErrCancelled, wantOut: promptText},
		// the gate: when is there a prompt at all
		{name: "drop column is destructive", plan: []change.Change{dropColChange()}, in: strings.NewReader(""),
			wantErr: "apply cancelled: no input", wantIs: executor.ErrCancelled, wantOut: promptText + "\n"},
		{name: "auto approve skips the prompt", opts: executor.ExecOpts{AutoApprove: true}, in: strings.NewReader(""), wantCalls: 1, wantOut: strings.TrimPrefix(appliedLine, "\n")},
		{name: "non-destructive plan has no prompt", plan: []change.Change{addColChange()}, in: strings.NewReader(""), wantCalls: 1,
			wantOut: "  [1/1] applied in 0ms: `prod`.`silver`.`orders` - add column \"col1\" STRING\n"},
		{name: "no plan", plan: []change.Change{}, in: strings.NewReader("")},
	}
	for i := range cases {
		if cases[i].plan == nil {
			cases[i].plan = drop
		}
	}
	return cases
}

func TestExecute_Prompt_Answers(t *testing.T) {
	for _, tc := range promptCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			b := &backendtest.MockUCBackend{}
			var out bytes.Buffer
			tc.opts.Now = frozenNow
			_, err := executor.Execute(context.Background(), tc.plan, b, tc.opts, tc.in, &out)
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.wantErr)
				require.ErrorIs(t, err, tc.wantIs)
				if tc.wantIs == executor.ErrConfirmRead {
					assert.NotErrorIs(t, err, executor.ErrCancelled)
				}
			}
			assert.Len(t, b.RecordedCalls(), tc.wantCalls)
			assert.Equal(t, tc.wantOut, out.String())
		})
	}
}
