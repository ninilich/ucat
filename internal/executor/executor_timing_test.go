package executor_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/executor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// timedBackend advances the fake clock by durs[i] in the i-th ApplyChange, like a step that takes that long.
const zeroMs = "0ms"

func timedBackend(c *fakeClock, durs ...time.Duration) *hookBackend {
	return &hookBackend{hook: func(step int, _ context.Context) error {
		c.advance(durs[step-1])
		return nil
	}}
}

func TestExecute_Timing_StepLinesAndElapsed(t *testing.T) {
	clock := newFakeClock()
	durs := []time.Duration{1600 * time.Millisecond, 250 * time.Millisecond, 0, 65 * time.Second}
	var out bytes.Buffer
	res, err := executor.Execute(context.Background(), addColPlan(4), timedBackend(clock, durs...),
		executor.ExecOpts{AutoApprove: true, Now: clock.Now}, strings.NewReader(""), &out)
	require.NoError(t, err)

	lines := appliedLines(out.String())
	require.Len(t, lines, 4)
	for i, want := range []string{"1.6s", "250ms", zeroMs, "1m5s"} {
		prefix := fmt.Sprintf("  [%d/4] applied in %s: ", i+1, want)
		assert.True(t, strings.HasPrefix(lines[i], prefix), "line %d: %q, want prefix %q", i+1, lines[i], prefix)
	}
	assert.Equal(t, 1600*time.Millisecond+250*time.Millisecond+65*time.Second, res.Elapsed)
}

func TestExecute_Timing_FailedStepShowsItsDuration(t *testing.T) {
	clock := newFakeClock()
	b := &hookBackend{hook: func(step int, _ context.Context) error {
		clock.advance(2 * time.Second)
		if step == 2 {
			return errors.New("boom")
		}
		return nil
	}}
	var out bytes.Buffer
	res, err := executor.Execute(context.Background(), addColPlan(3), b,
		executor.ExecOpts{AutoApprove: true, Now: clock.Now}, strings.NewReader(""), &out)
	require.Error(t, err)

	assert.Contains(t, out.String(), "  [1/3] applied in 2s: ")
	assert.Contains(t, out.String(), "  [2/3] failed in 2s: ")
	assert.NotContains(t, out.String(), "[3/3]")
	assert.Equal(t, 4*time.Second, res.Elapsed, "the failed step counts")
}

// The wait for the confirmation is not part of the elapsed time or of the first step.
func TestExecute_Timing_PromptWaitNotCounted(t *testing.T) {
	clock := newFakeClock()
	in := readerFunc(func(p []byte) (int, error) {
		clock.advance(time.Hour) // the user thinks for an hour
		return copy(p, "yes\n"), nil
	})
	b := timedBackend(clock, time.Second)
	var out bytes.Buffer
	res, err := executor.Execute(context.Background(), []change.Change{dropTableChange()}, b,
		executor.ExecOpts{Now: clock.Now}, in, &out)
	require.NoError(t, err)

	assert.Contains(t, out.String(), "[1/1] applied in 1s: ")
	assert.Equal(t, time.Second, res.Elapsed)
}

// An interrupted apply reports the time of the steps that ran.
func TestExecute_Timing_InterruptedElapsed(t *testing.T) {
	clock := newFakeClock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := &hookBackend{hook: func(step int, _ context.Context) error {
		clock.advance(3 * time.Second)
		if step == 2 {
			cancel()
		}
		return nil
	}}
	res, err := executor.Execute(ctx, addColPlan(5), b, executor.ExecOpts{AutoApprove: true, Now: clock.Now}, strings.NewReader(""), io.Discard)
	require.ErrorIs(t, err, executor.ErrInterrupted)
	assert.Equal(t, 6*time.Second, res.Elapsed)
}

// Without a clock the executor uses the real one: the line has a duration of the same shape.
func TestExecute_Timing_NilClockUsesRealTime(t *testing.T) {
	var out bytes.Buffer
	_, err := executor.Execute(context.Background(), addColPlan(1), &hookBackend{}, executor.ExecOpts{AutoApprove: true}, strings.NewReader(""), &out)
	require.NoError(t, err)
	assert.Regexp(t, regexp.MustCompile(`^  \[1/1\] applied in (\d+ms|\d+(\.\d)?s): `), out.String())
}

func TestFormatDuration(t *testing.T) {
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{-time.Second, zeroMs}, // a clock that went back
		{0, zeroMs},
		{400 * time.Microsecond, zeroMs},
		{time.Millisecond, "1ms"},
		{999 * time.Millisecond, "999ms"},
		{999600 * time.Microsecond, "1s"}, // rounds up to a second
		{time.Second, "1s"},
		{1049 * time.Millisecond, "1s"},
		{1050 * time.Millisecond, "1.1s"},
		{1600 * time.Millisecond, "1.6s"},
		{59*time.Second + 960*time.Millisecond, "1m0s"},
		{62300 * time.Millisecond, "1m2.3s"},
		{time.Hour, "1h0m0s"},
	} {
		assert.Equal(t, tc.want, executor.FormatDuration(tc.d), "%v", tc.d)
	}
}

// clockRun applies plan with a counting fake clock (every step takes 1s); hook sees the 1-based step before
// the backend records it. in is the answer to the prompt, "" means auto-approve.
func clockRun(ctx context.Context, plan []change.Change, in string, hook func(step int) error) (res executor.Result, calls int, b *hookBackend) {
	clock := newFakeClock()
	now := func() time.Time { calls++; return clock.Now() }
	b = &hookBackend{hook: func(step int, _ context.Context) error {
		clock.advance(time.Second)
		if hook == nil {
			return nil
		}
		return hook(step)
	}}
	res, _ = executor.Execute(ctx, plan, b, executor.ExecOpts{AutoApprove: in == "", Now: now}, strings.NewReader(in), io.Discard)
	return res, calls, b
}

// The clock is read exactly as before the graph: begin, two reads per started step, one at the end. The
// barrier reads nothing, so plans with and without a barrier follow the same formula. Every step takes 1s.
func TestExecute_Timing_ClockCallsPerOutcome(t *testing.T) {
	for name, plan := range graphPlans() {
		total := len(plan)
		t.Run(name+"/success", func(t *testing.T) {
			res, calls, _ := clockRun(context.Background(), plan, "", nil)
			assert.Equal(t, 2*total+2, calls)
			assert.Equal(t, time.Duration(total)*time.Second, res.Elapsed)
			assert.Equal(t, total, res.Applied)
		})
		for k := 1; k <= total; k++ {
			t.Run(fmt.Sprintf("%s/fail at %d", name, k), func(t *testing.T) { checkClockFail(t, plan, k) })
		}
		for k := 1; k < total; k++ {
			t.Run(fmt.Sprintf("%s/interrupted after %d", name, k), func(t *testing.T) { checkClockInterrupt(t, plan, k) })
		}
		t.Run(name+"/canceled before the start", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			res, calls, b := clockRun(ctx, plan, "", nil)
			assert.Zero(t, calls)
			assert.Empty(t, b.RecordedCalls())
			assert.Equal(t, total, res.Skipped)
		})
		if hasDestructiveStep(plan) {
			t.Run(name+"/declined", func(t *testing.T) {
				res, calls, b := clockRun(context.Background(), plan, "no\n", nil)
				assert.Zero(t, calls, "no clock read before the prompt is answered")
				assert.Empty(t, b.RecordedCalls())
				assert.Equal(t, executor.AbortDeclined, res.Aborted)
			})
		}
	}
}

func checkClockFail(t *testing.T, plan []change.Change, k int) {
	t.Helper()
	res, calls, b := clockRun(context.Background(), plan, "", func(step int) error {
		if step == k {
			return errors.New("boom")
		}
		return nil
	})
	assert.Equal(t, 2*k+2, calls)
	assert.Equal(t, time.Duration(k)*time.Second, res.Elapsed, "the failed step counts")
	assert.Len(t, b.RecordedCalls(), k-1, "steps after the failed one do not start")
	assert.Equal(t, k-1, res.Applied)
	assert.Equal(t, len(plan)-k, res.Skipped)
	require.Len(t, res.Failures, 1)
	assert.Equal(t, k, res.Failures[0].Step)
}

func checkClockInterrupt(t *testing.T, plan []change.Change, k int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, calls, _ := clockRun(ctx, plan, "", func(step int) error {
		if step == k {
			cancel()
		}
		return nil
	})
	assert.Equal(t, 2*k+2, calls)
	assert.Equal(t, time.Duration(k)*time.Second, res.Elapsed)
	assert.Equal(t, executor.AbortInterrupted, res.Aborted)
	assert.Equal(t, k, res.Applied)
	assert.Equal(t, len(plan)-k, res.Skipped)
	assert.Empty(t, res.Failures)
}

func hasDestructiveStep(plan []change.Change) bool {
	for _, ch := range plan {
		if ch.IsDestructive() {
			return true
		}
	}
	return false
}

// With several workers the clock is read as often as with one: begin, two reads per started step, one at
// the end; nothing before a declined prompt or a cancel before the start.
func TestExecute_Timing_ParallelClockCalls(t *testing.T) {
	run := func(t *testing.T, plan []change.Change, in string, ctx context.Context, setup func(*gate)) (*syncCountingClock, *gate) {
		t.Helper()
		clock := &syncCountingClock{}
		g := newGate(t, plan)
		g.openAll()
		if setup != nil {
			setup(g)
		}
		_, _ = executor.Execute(ctx, plan, g.b, executor.ExecOpts{AutoApprove: in == "", Now: clock.Now, Parallelism: 3}, strings.NewReader(in), io.Discard)
		return clock, g
	}
	t.Run("success", func(t *testing.T) {
		clock, _ := run(t, indepPlan(4), "", context.Background(), nil)
		assert.EqualValues(t, 2*4+2, clock.calls.Load())
	})
	t.Run("success with a barrier", func(t *testing.T) {
		clock, _ := run(t, barrierPlan(), "", context.Background(), nil)
		assert.EqualValues(t, 2*5+2, clock.calls.Load(), "the barrier reads no clock")
	})
	t.Run("failure of the only running step", func(t *testing.T) {
		// 3 workers, 3 independent steps all started at once: S = 3 whatever fails
		plan := indepPlan(3)
		clock, _ := run(t, plan, "", context.Background(), func(g *gate) { g.failing(plan[1], errors.New("boom")) })
		assert.EqualValues(t, 2*3+2, clock.calls.Load())
	})
	t.Run("failure before the next step of the table starts", func(t *testing.T) {
		plan := []change.Change{addColOn(tablePathFixture(), "x"), addColOn(tablePathFixture(), "y")} // a chain: S = 1
		clock, g := run(t, plan, "", context.Background(), func(g *gate) { g.failing(plan[0], errors.New("boom")) })
		assert.EqualValues(t, 2*1+2, clock.calls.Load())
		assert.Len(t, g.b.RecordedCalls(), 1)
	})
	t.Run("canceled before the start", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		clock, g := run(t, indepPlan(3), "", ctx, nil)
		assert.Zero(t, clock.calls.Load())
		assert.Empty(t, g.b.RecordedCalls())
	})
	t.Run("declined", func(t *testing.T) {
		clock, g := run(t, barrierPlan(), "no\n", context.Background(), nil)
		assert.Zero(t, clock.calls.Load())
		assert.Empty(t, g.b.RecordedCalls())
	})
}
