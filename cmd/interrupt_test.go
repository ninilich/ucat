package cmd

// interrupt_test.go covers Ctrl+C / SIGTERM: the context of the command is canceled (what the signal
// handler of Execute does) while a command runs.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/ninilich/ucat/internal/change"
)

// runWithContext runs the root command like Execute does, with ctx as the context of the command, and
// returns what the process would print and its exit code. stderr gets the progress of --json and the error.
func runWithContext(ctx context.Context, args ...string) (stdout, stderr string, code int) {
	var outBuf, errBuf bytes.Buffer
	root := newTestRoot()
	root.SetOut(&outBuf)
	root.SetErr(&errBuf)
	root.SetArgs(args)
	code = runContext(ctx, root, &errBuf)
	return outBuf.String(), errBuf.String(), code
}

// threeAddsSpy is a spy over a project that needs three add-column steps (a, b, c) on silver.orders.
func threeAddsSpy(t *testing.T) *spyBackend {
	t.Helper()
	tmpDir := setupPlanProject(t)
	threeAddsProject(t, tmpDir)
	b := newSpy(nil)
	b.SetFixture(jsonSilverRef, []*backend.LiveTable{liveOrders()})
	return useSpy(t, b)
}

// Ctrl+C in apply at different moments of a three-step plan: the exit code, the steps that ran, what is on
// stdout and the last line of stderr. hook is installed on the spy (cancel cancels the command context).
type interruptMoment struct {
	name          string
	canceled      bool // the context is canceled before the command starts
	hook          func(b *spyBackend, cancel context.CancelFunc)
	wantCode      int
	wantCalls     int
	stdoutHas     []string
	stdoutNot     []string
	stdoutEmpty   bool
	wantStderrEnd string // "" for a success: stderr must not mention an interrupt
}

func interruptMoments() []interruptMoment {
	return []interruptMoment{
		{name: "between steps: the running step is finished, the next one does not start",
			hook: func(b *spyBackend, cancel context.CancelFunc) {
				b.afterApply = func(n int) {
					if n == 2 {
						cancel()
					}
				}
			},
			wantCode: 130, wantCalls: 2,
			stdoutHas:     []string{"[1/3] applied in 1.5s:", "[2/3] applied in 1.5s:"},
			stdoutNot:     []string{"[3/3]", "Apply complete"},
			wantStderrEnd: "Error: interrupted after step 2/3; 1 step not applied\n"},
		{name: "between steps: many skipped",
			hook:     func(b *spyBackend, cancel context.CancelFunc) { b.afterApply = func(int) { cancel() } },
			wantCode: 130, wantCalls: 1,
			wantStderrEnd: "Error: interrupted after step 1/3; 2 steps not applied\n"},
		{name: "on the last step: everything was applied, the run is a success",
			hook: func(b *spyBackend, cancel context.CancelFunc) {
				b.afterApply = func(n int) {
					if n == 3 {
						cancel()
					}
				}
			},
			wantCode: 0, wantCalls: 3, stdoutHas: []string{"Apply complete in "}},
		{name: "before the first step: the cancel comes while the last schema is listed, the read itself succeeds",
			hook: func(b *spyBackend, cancel context.CancelFunc) {
				b.onList = func(context.Context) error {
					cancel()
					return nil
				}
			},
			wantCode: 130, wantCalls: 0, stdoutNot: []string{"applied in"},
			wantStderrEnd: "Error: interrupted before the first step; 3 steps not applied\n"},
		{name: "context already canceled: the connection is made but no request is sent", canceled: true,
			hook: func(b *spyBackend, _ context.CancelFunc) {
				b.onList = func(ctx context.Context) error { return ctx.Err() } // a real backend fails the request like this
			},
			wantCode: 130, wantCalls: 0, stdoutEmpty: true,
			wantStderrEnd: "Error: interrupted during reading the live state\n"},
	}
}

func TestInterrupt_Apply_Moments(t *testing.T) {
	for _, tc := range interruptMoments() {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.canceled {
				cancel()
			}
			b := threeAddsSpy(t)
			tc.hook(b, cancel)

			stdout, stderr, code := runWithContext(ctx, cmdApply, "-t", litDev, flagAutoApprove)

			assert.Equal(t, tc.wantCode, code, stderr)
			assert.Equal(t, tc.wantCalls, b.applyCalls)
			assertMomentOutput(t, tc, stdout, stderr)
		})
	}
}

func assertMomentOutput(t *testing.T, tc interruptMoment, stdout, stderr string) {
	t.Helper()
	for _, s := range tc.stdoutHas {
		assert.Contains(t, stdout, s)
	}
	for _, s := range tc.stdoutNot {
		assert.NotContains(t, stdout, s)
	}
	if tc.stdoutEmpty {
		assert.Empty(t, stdout)
	}
	if tc.wantStderrEnd == "" {
		assert.NotContains(t, stderr, "interrupted")
		return
	}
	assert.True(t, strings.HasSuffix(stderr, tc.wantStderrEnd), "stderr=%q", stderr)
}

func TestInterrupt_Apply_JSON(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := threeAddsSpy(t)
	b.afterApply = func(n int) {
		if n == 1 {
			cancel()
		}
	}

	stdout, stderr, code := runWithContext(ctx, cmdApply, "-t", litDev, flagAutoApprove, flagJSON)

	assert.Equal(t, 130, code)
	var got map[string]any
	decodeSingleJSON(t, stdout, &got)
	assert.Equal(t, map[string]any{
		"schema_version": float64(1), "total": float64(3), "applied": float64(1),
		"skipped": float64(2), "aborted": "interrupted",
		"applied_steps": []any{float64(1)}, "failures": []any{},
		"scope": map[string]any{"tables": nil, "unmatched": []any{}},
	}, got)
	assert.True(t, strings.HasSuffix(stderr, "Error: interrupted after step 1/3; 2 steps not applied\n"), "stderr=%q", stderr)
}

// Ctrl+C while two steps run (four independent steps, two workers): both running steps are finished, the other
// two never start, the result says "interrupted" with no failure, code 130 and the text for several workers.
func TestInterrupt_Apply_JSON_Parallel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, mock := fourTablesProject(t, "", "")
	entered, release := make(chan struct{}, 2), make(chan struct{})
	mock.SetApplyHook(func(context.Context, change.Change) error {
		entered <- struct{}{}
		<-release
		return nil
	})
	go func() { // both steps are inside the backend: the cancel comes now, then the steps may end
		<-entered
		<-entered
		cancel()
		close(release)
	}()

	stdout, stderr, code := runWithContext(ctx, cmdApply, "-t", litDev, flagAutoApprove, flagJSON, argParallelism, "2")

	assert.Equal(t, 130, code)
	assert.Equal(t, 2, b.applyCalls, "no step starts after the cancel")
	r := assertApplyJSONInvariants(t, stdout)
	assert.Equal(t, 4, r.Total)
	assert.Equal(t, 2, r.Applied)
	assert.Equal(t, 2, r.Skipped)
	assert.Equal(t, "interrupted", r.Aborted)
	assert.Empty(t, r.Failures)
	assert.True(t, strings.HasSuffix(stderr, "Error: interrupted; 2 of 4 steps applied, 2 steps not applied\n"), "stderr=%q", stderr)
}

// signalWriter is a stderr that closes seen when a write contains want.
type signalWriter struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	want string
	seen chan struct{}
	once sync.Once
}

func (w *signalWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	if strings.Contains(string(p), w.want) {
		w.once.Do(func() { close(w.seen) })
	}
	return len(p), nil
}

// Ctrl+C while two steps run (four steps, two workers) and one of them fails: step a ends after the cancel and
// its line is printed, then b fails. Both "aborted" and "failures" are in the JSON, the code is 1 (not 130) and
// the text is "apply failed: ... (interrupted)". The order is fixed: b fails only after the line of a is out, so
// the scheduler has seen the cancel (it looks at it when a worker is free) before it sees the failure.
func TestInterrupt_Apply_JSON_Parallel_WithFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, mock := fourTablesProject(t, "", "")
	entered, releaseA, releaseB := make(chan struct{}, 2), make(chan struct{}), make(chan struct{})
	wait := func(c chan struct{}) error {
		select {
		case <-c:
			return nil
		case <-time.After(10 * time.Second):
			return errors.New("test hang")
		}
	}
	mock.SetApplyHook(func(_ context.Context, ch change.Change) error {
		entered <- struct{}{}
		if strings.HasSuffix(ch.ObjectName(), ".`b`") {
			if err := wait(releaseB); err != nil {
				return err
			}
			return errors.New("boom b")
		}
		return wait(releaseA)
	})
	var outBuf bytes.Buffer
	errW := &signalWriter{want: "[1/4] applied in", seen: make(chan struct{})}
	go func() {
		<-entered
		<-entered
		cancel()
		close(releaseA)
		select {
		case <-errW.seen:
		case <-time.After(10 * time.Second):
		}
		close(releaseB)
	}()
	root := newTestRoot()
	root.SetOut(&outBuf)
	root.SetErr(errW)
	root.SetArgs([]string{cmdApply, "-t", litDev, flagAutoApprove, flagJSON, argParallelism, "2"})

	code := runContext(ctx, root, errW)

	assert.Equal(t, 1, code, "a failed step wins over the interrupt")
	assert.Equal(t, 2, b.applyCalls, "no step starts after the cancel")
	r := assertApplyJSONInvariants(t, outBuf.String())
	assert.Equal(t, 4, r.Total)
	assert.Equal(t, 1, r.Applied)
	assert.Equal(t, 2, r.Skipped)
	assert.Equal(t, "interrupted", r.Aborted)
	assert.Equal(t, []int{1}, r.AppliedSteps)
	require.Len(t, r.Failures, 1)
	assert.Equal(t, 2, r.Failures[0].Step)
	assert.Equal(t, "b", r.Failures[0].Table)
	assert.Contains(t, r.Failures[0].Error, "boom b")
	errW.mu.Lock()
	stderr := errW.buf.String()
	errW.mu.Unlock()
	assert.Contains(t, stderr, "apply failed: 1 of 4 changes applied, 1 failed, 2 not started (interrupted)\n")
	assert.Contains(t, stderr, "boom b")
}

// The JSON result of an interrupt before the first step: the same shape, everything skipped.
func TestInterrupt_Apply_JSON_BeforeFirstStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := threeAddsSpy(t)
	b.onList = func(context.Context) error {
		cancel()
		return nil
	}

	stdout, _, code := runWithContext(ctx, cmdApply, "-t", litDev, flagAutoApprove, flagJSON)

	assert.Equal(t, 130, code)
	res := assertApplyJSONInvariants(t, stdout)
	assert.Equal(t, 3, res.Total)
	assert.Zero(t, res.Applied)
	assert.Empty(t, res.Failures)
	assert.Contains(t, stdout, `"applied_steps":[],"failures":[],"scope":`)
	assert.Equal(t, 3, res.Skipped)
	assert.Equal(t, "interrupted", res.Aborted)
	assert.Equal(t, scopeAllJSON, scopeOf(t, stdout))
}

// Reading the live state is cut by the cancel: no panic, the same error and the same code for plan.
func TestInterrupt_ReadStage_PlanAndApply(t *testing.T) {
	for _, cmdName := range []string{cmdPlan, cmdApply} {
		t.Run(cmdName, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			b := threeAddsSpy(t)
			b.onList = func(ctx context.Context) error {
				cancel()
				return fmt.Errorf("get schema: %w", ctx.Err()) // what the SDK does with a canceled request
			}

			stdout, stderr, code := runWithContext(ctx, cmdName, "-t", litDev)

			assert.Equal(t, 130, code)
			assert.Empty(t, stdout)
			assert.Zero(t, b.applyCalls)
			assert.Equal(t, "Error: interrupted during reading the live state\n", stderr[strings.LastIndex(stderr, "Error:"):])
		})
	}
}

// A read error that is not a cancel stays an error with code 1 (the cancel handling must not hide it).
func TestInterrupt_ReadStage_OtherErrorIsNotInterrupt(t *testing.T) {
	b := threeAddsSpy(t)
	b.onList = func(context.Context) error { return errors.New("boom") }

	_, stderr, code := runWithContext(context.Background(), cmdPlan, "-t", litDev)

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "boom")
	assert.NotContains(t, stderr, "interrupted")
}

// An interrupt before the confirmation: the prompt is not shown, nothing is applied, code 130 (an interrupt
// while the prompt waits for the answer is covered in internal/executor).
func TestInterrupt_Apply_BeforePrompt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	tmpDir := setupPlanProject(t)
	b := useSpy(t, newSpy(destructivePlanMock(t, tmpDir)))
	cancel() // the cancel is already there when the plan is ready: the prompt is not shown

	stdout, stderr, code := runWithContext(ctx, cmdApply, "-t", litDev)

	assert.Equal(t, 130, code)
	assert.Zero(t, b.applyCalls)
	assert.NotContains(t, stdout+stderr, "Type 'yes'")
}

func TestExitCode_Interrupt(t *testing.T) {
	var out bytes.Buffer
	assert.Equal(t, 130, exitCode(&interruptedError{msg: "interrupted after step 1/2; 1 step not applied"}, &out))
	assert.Equal(t, "Error: interrupted after step 1/2; 1 step not applied\n", out.String())

	// any wrapped cancel, from a command without its own message (pull, drop, validate)
	out.Reset()
	assert.Equal(t, 130, exitCode(fmt.Errorf("list tables in a.b: %w", context.Canceled), &out))
	assert.Equal(t, "Error: interrupted\n", out.String())

	// 130 is its own code: not the error code 1, not the "changes present" code 2
	assert.NotEqual(t, 1, exitInterrupted)
	assert.NotEqual(t, 2, exitInterrupted)

	out.Reset()
	assert.Equal(t, 1, exitCode(errors.New("boom"), &out))
	assert.Equal(t, 2, exitCode(&exitCodeError{code: 2}, &out))
}

func TestInterruptedText(t *testing.T) {
	for _, tc := range []struct {
		applied, total int
		parallel       bool
		want           string
	}{
		{0, 1, false, "interrupted before the first step; 1 step not applied"},
		{0, 12, false, "interrupted before the first step; 12 steps not applied"},
		{3, 12, false, "interrupted after step 3/12; 9 steps not applied"},
		{11, 12, false, "interrupted after step 11/12; 1 step not applied"},
		{0, 12, true, "interrupted before the first step; 12 steps not applied"},
		{3, 12, true, "interrupted; 3 of 12 steps applied, 9 steps not applied"},
		{11, 12, true, "interrupted; 11 of 12 steps applied, 1 step not applied"},
	} {
		res := executorResult(tc.applied, tc.total)
		assert.Equal(t, tc.want, interruptedText(res, tc.parallel))
	}
}

// runContext hands the context to the command: a command sees the cancel of the context it was run with.
func TestRunContext_PassesContextToCommand(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var seen error
	root := newTestRoot()
	root.AddCommand(probeCmd(func(c context.Context) { seen = c.Err() }))
	root.SetArgs([]string{cmdProbe})
	code := runContext(ctx, root, &bytes.Buffer{})

	assert.Equal(t, 0, code)
	assert.ErrorIs(t, seen, context.Canceled)
}

// Without a signal handler (run) the context is never canceled.
func TestRun_ContextNotCanceled(t *testing.T) {
	seen := errors.New("not run")
	root := newTestRoot()
	root.AddCommand(probeCmd(func(c context.Context) { seen = c.Err() }))
	root.SetArgs([]string{cmdProbe})

	assert.Equal(t, 0, run(root, &bytes.Buffer{}))
	assert.NoError(t, seen)
}

// The text of an interrupt or a failure follows the workers that could run at once, not the flag: apply_parallelism
// in ucat.yml gives the several-at-a-time wording, --parallelism 1 takes it away, and --parallelism 4 on a plan of
// one step does not give it (one worker).
func TestApply_WorkersDecideTheWording(t *testing.T) {
	const ymlPar = "project: testproj\ntables_dir: tables\napply_parallelism: 2\n"
	t.Run("interrupt, apply_parallelism 2 from ucat.yml", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		b, mock := fourTablesProject(t, ymlPar, "")
		entered, release := make(chan struct{}, 2), make(chan struct{})
		mock.SetApplyHook(func(context.Context, change.Change) error {
			entered <- struct{}{}
			<-release
			return nil
		})
		go func() {
			<-entered
			<-entered
			cancel()
			close(release)
		}()
		_, stderr, code := runWithContext(ctx, cmdApply, "-t", litDev, flagAutoApprove)
		assert.Equal(t, 130, code)
		assert.Equal(t, 2, b.applyCalls)
		assert.True(t, strings.HasSuffix(stderr, "Error: interrupted; 2 of 4 steps applied, 2 steps not applied\n"), "stderr=%q", stderr)
	})
	t.Run("interrupt, --parallelism 1 beats apply_parallelism 2", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		b, _ := fourTablesProject(t, ymlPar, "")
		b.afterApply = func(n int) {
			if n == 2 {
				cancel()
			}
		}
		_, stderr, code := runWithContext(ctx, cmdApply, "-t", litDev, flagAutoApprove, argParallelism, "1")
		assert.Equal(t, 130, code)
		assert.True(t, strings.HasSuffix(stderr, "Error: interrupted after step 2/4; 2 steps not applied\n"), "stderr=%q", stderr)
	})
	failA := func(mock *backendtest.MockUCBackend) {
		mock.SetApplyHook(func(_ context.Context, ch change.Change) error {
			if strings.HasSuffix(ch.ObjectName(), ".`a`") {
				return errors.New("boom a")
			}
			return nil
		})
	}
	t.Run("failure, apply_parallelism 2 gives the counters", func(t *testing.T) {
		_, mock := fourTablesProject(t, ymlPar, "")
		failA(mock)
		_, stderr, err := executeCmdSplit(cmdApply, "-t", litDev, flagAutoApprove)
		require.Error(t, err)
		assert.Regexp(t, `apply failed: \d of 4 changes applied, 1 failed(, \d not started)?\n  \[1/4\] `, stderr)
		assert.NotContains(t, stderr, "apply failed after")
	})
	t.Run("failure, one step and --parallelism 4: one worker, the one-line text", func(t *testing.T) {
		newProject(t, projectOpts{Files: map[string]string{"tables/silver/a.yml": tableYAMLOf("a", litSilver)}})
		mock := &backendtest.MockUCBackend{}
		mock.SetFixture(jsonSilverRef, []*backend.LiveTable{backendtest.Live(litDev, litSilver, "a")})
		useSpy(t, newSpy(mock))
		failA(mock)
		_, stderr, err := executeCmdSplit(cmdApply, "-t", litDev, flagAutoApprove, argParallelism, "4")
		require.Error(t, err)
		assert.Contains(t, stderr, "apply failed after 0/1 changes: ")
		assert.Contains(t, stderr, "boom a")
		assert.NotContains(t, stderr, "changes applied, 1 failed")
		assert.NotContains(t, stderr, "Running up to")
	})
}

// --- Ctrl+C in validate -t and drop ---

// validate -t: the failures of canceled requests are not printed as findings, the run is interrupted.
func TestInterrupt_ValidateLive(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := threeAddsSpy(t)
	b.onList = func(ctx context.Context) error {
		cancel()
		return fmt.Errorf("failed in rate limiter: %w", ctx.Err())
	}

	stdout, stderr, code := runWithContext(ctx, cmdValidate, "-t", litDev)

	assert.Equal(t, 130, code)
	assert.NotContains(t, stdout, "\u2717")
	assert.NotContains(t, stdout+stderr, "rate limiter")
	assert.NotContains(t, stdout+stderr, "context canceled")
	assert.True(t, strings.HasSuffix(stderr, "Error: interrupted during live checks\n"), "stderr=%q", stderr)
}

// Without a cancel the same failure is a finding: "\u2717" and code 1 (the check above is not a blanket silence).
func TestInterrupt_ValidateLive_OtherFailureIsReported(t *testing.T) {
	b := threeAddsSpy(t)
	b.onList = func(context.Context) error { return fmt.Errorf("failed in rate limiter") }

	stdout, _, code := runWithContext(context.Background(), cmdValidate, "-t", litDev)

	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, "\u2717")
}

func dropArgsOf() []string {
	return []string{cmdDrop, "-t", litDev, flagSchema, litSilver, flagTable, litOrders, flagAutoApprove}
}

// drop: a signal before the statement is sent drops nothing.
func TestInterrupt_Drop_BeforeStatement(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	setupTestProject(t)
	b := useSpy(t, newSpy(nil))

	stdout, stderr, code := runWithContext(ctx, dropArgsOf()...)

	assert.Equal(t, 130, code)
	assert.Zero(t, b.applyCalls)
	assert.NotContains(t, stdout, "dropped")
	assert.True(t, strings.HasSuffix(stderr, "Error: interrupted before the drop; nothing was dropped\n"), "stderr=%q", stderr)
}

// drop: a signal during connect (client construction is not cancellable) drops nothing either.
func TestInterrupt_Drop_DuringConnect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setupTestProject(t)
	m := &backendtest.MockUCBackend{}
	useBackendFactory(t, func(_, _ string) (backend.UCBackend, error) {
		cancel() // Ctrl+C arrives while the client is being built
		return m, nil
	})

	stdout, stderr, code := runWithContext(ctx, dropArgsOf()...)

	assert.Equal(t, 130, code)
	assert.Empty(t, m.RecordedCalls())
	assert.NotContains(t, stdout, "dropped")
	assert.True(t, strings.HasSuffix(stderr, "Error: interrupted before the drop; nothing was dropped\n"), "stderr=%q", stderr)
}

// drop: a signal during the lookup of the table drops nothing either.
func TestInterrupt_Drop_DuringLookup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setupTestProject(t)
	b := newSpy(ordersMock())
	b.onList = func(ctx context.Context) error {
		cancel() // Ctrl+C arrives while the tables are listed
		return fmt.Errorf("listing: %w", ctx.Err())
	}
	useSpy(t, b)

	stdout, stderr, code := runWithContext(ctx, dropArgsOf()...)

	assert.Equal(t, 130, code)
	assert.Zero(t, b.applyCalls)
	assert.NotContains(t, stdout, "dropped")
	assert.True(t, strings.HasSuffix(stderr, "Error: interrupted before the drop; nothing was dropped\n"), "stderr=%q", stderr)
}

// drop: a signal while the statement runs does not cut it (the context of the statement is not canceled)
// and the drop is reported as done.
func TestInterrupt_Drop_StatementIsAwaited(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setupTestProject(t)
	b := newSpy(ordersMock())
	seen := context.DeadlineExceeded
	b.onApply = func(stmtCtx context.Context) {
		cancel() // Ctrl+C arrives while the DROP runs
		seen = stmtCtx.Err()
	}
	useSpy(t, b)

	stdout, stderr, code := runWithContext(ctx, dropArgsOf()...)

	assert.Equal(t, 0, code, stderr)
	assert.NoError(t, seen, "the statement must not see the cancel")
	assert.Equal(t, 1, b.applyCalls)
	assert.Contains(t, stdout, "dropped")
}

// The diagnostics of a checker whose request was canceled are an effect of the cancel: none of them is printed.
func TestInterrupt_PreflightStage_NoDiagnosticsOfCanceledChecks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setupPlanProject(t)
	m := &backendtest.MockUCBackend{}
	live := liveOrders("id", "extra_col")
	live.Catalog = "" // not in the live state of preflight: its properties are requested from the backend
	m.SetFixture(jsonSilverRef, []*backend.LiveTable{live})
	useBackendFactory(t, func(_, _ string) (backend.UCBackend, error) {
		return &cancelPropsBackend{MockUCBackend: m, cancel: cancel}, nil
	})

	stdout, stderr, code := runWithContext(ctx, cmdPlan, "-t", litDev)

	assert.Equal(t, 130, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: interrupted during preflight checks\n", stderr)
}

var _ backend.UCBackend = (*spyBackend)(nil)
