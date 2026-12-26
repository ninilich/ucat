package executor_test

// executor_output_test.go covers: apply output has "[i/N] applied: <table> - <Describe()>".

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/executor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func addColOn(p change.TablePath, col string) change.Change {
	return &change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: col, Type: typSTRING}}
}

func appliedLine(i, n int, ch change.Change) string {
	return fmt.Sprintf("  [%d/%d] applied in 0ms: %s - %s", i, n, ch.ObjectName(), ch.Describe())
}

func appliedLines(out string) []string {
	var res []string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "applied in ") {
			res = append(res, l)
		}
	}
	return res
}

// The ApplyError keeps the cause of the backend: errors.Is finds it through Unwrap.
func TestExecute_ApplyError_UnwrapsToBackendError(t *testing.T) {
	cause := errors.New("warehouse unavailable")
	b := &backendtest.MockUCBackend{}
	b.SetApplyError(cause)
	_, err := executor.Execute(context.Background(), []change.Change{addColChange()}, b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), &bytes.Buffer{})
	require.ErrorIs(t, err, cause)
	var applyErr *executor.ApplyError
	require.ErrorAs(t, err, &applyErr)
	assert.Equal(t, cause, errors.Unwrap(applyErr))
}

// With more than one worker one intro line says that the lines come in the order of completion; its number
// is the real number of workers, min(Parallelism, steps). With one worker (Parallelism 0 or 1, or a plan of
// one step) there is no such line. After the confirmation prompt, never before it; a declined prompt prints
// none.
func TestExecute_Output_ParallelIntroLine(t *testing.T) {
	const introPrefix = "Running up to "
	intro := func(w int) string {
		return fmt.Sprintf("%s%d steps at a time; each line is printed when its step finishes, so the order can differ from the plan.", introPrefix, w)
	}
	for name, tc := range map[string]struct {
		steps, parallelism, workers int
	}{
		"parallelism 0":           {3, 0, 1},
		"parallelism 1":           {3, 1, 1},
		"parallelism 2":           {4, 2, 2},
		"more than steps":         {3, 8, 3},
		"one step, parallelism 8": {1, 8, 1},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			_, err := executor.Execute(context.Background(), indepPlan(tc.steps), &backendtest.MockUCBackend{},
				executor.ExecOpts{AutoApprove: true, Now: frozenNow, Parallelism: tc.parallelism}, strings.NewReader(""), &out)
			require.NoError(t, err)
			text := out.String()
			if tc.workers == 1 {
				assert.NotContains(t, text, introPrefix)
				assert.Equal(t, tc.steps, strings.Count(text, "applied in 0ms"))
				return
			}
			assert.Equal(t, 1, strings.Count(text, introPrefix), "exactly one intro line")
			assert.True(t, strings.HasPrefix(text, intro(tc.workers)+"\n"), "the intro comes first: %q", text)
		})
	}

	plan := []change.Change{addColOn(tablePathFixture(), "x"), addColOn(otherTable(), "y"), dropColOn(otherTable())}
	t.Run("after the prompt", func(t *testing.T) {
		var out bytes.Buffer
		_, err := executor.Execute(context.Background(), plan, &backendtest.MockUCBackend{},
			executor.ExecOpts{Now: frozenNow, Parallelism: 2}, strings.NewReader(answerYes), &out)
		require.NoError(t, err)
		text := out.String()
		prompt, first, line := strings.Index(text, "Type 'yes' to confirm"), strings.Index(text, introPrefix), strings.Index(text, "  [")
		assert.True(t, prompt >= 0 && prompt < first && first < line, "prompt, intro, step lines: %q", text)
	})
	t.Run("declined prompt", func(t *testing.T) {
		var out bytes.Buffer
		_, err := executor.Execute(context.Background(), plan, &backendtest.MockUCBackend{},
			executor.ExecOpts{Now: frozenNow, Parallelism: 2}, strings.NewReader("no\n"), &out)
		require.Error(t, err)
		assert.NotContains(t, out.String(), introPrefix)
	})
}
