package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/executor"
	"github.com/ninilich/ucat/internal/output"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApply_ExecutionErrorPrintedOnce(t *testing.T) {
	tmpDir := setupPlanProject(t)
	threeAddsProject(t, tmpDir)
	b := newSpy(nil)
	b.failApplyOn = 2
	b.SetFixture(jsonSilverRef, []*backend.LiveTable{liveOrders()})
	useSpy(t, b)

	stdout, stderr, err := executeCmdSplit("apply", "-t", "dev", "--auto-approve")
	require.Error(t, err)
	assert.Equal(t, 1, strings.Count(stdout+stderr, "boom"),
		"execution error must be printed once; stdout=%q stderr=%q", stdout, stderr)
}

// A failed change in text mode: progress (applied and failed lines) on stdout, the error with
// the position, the change and the reason on stderr (what Execute prints), exit code 1.
func TestApply_ExecutionError_OnStderrWithChangeAndReason(t *testing.T) {
	tmpDir := setupPlanProject(t)
	threeAddsProject(t, tmpDir)
	b := newSpy(nil)
	b.failApplyOn = 2
	b.SetFixture(jsonSilverRef, []*backend.LiveTable{liveOrders()})
	useSpy(t, b)

	stdout, _, err := executeCmdSplit("apply", "-t", "dev", "--auto-approve")
	require.Error(t, err)
	var stderr bytes.Buffer
	assert.Equal(t, 1, exitCode(err, &stderr))

	assert.Contains(t, stdout, "[1/3] applied in 1.5s:")
	assert.Contains(t, stdout, "[2/3] failed in 1.5s: ")
	assert.NotContains(t, stdout, "boom", "the reason is not on stdout")
	assert.NotContains(t, stdout, "apply failed")
	assert.NotContains(t, stdout, "[3/3]")
	assert.Regexp(t, `^Error: apply failed after 1/3 changes: \S+ - add column "b" BIGINT: .*boom.*\n$`, stderr.String())
}

func TestApplyJSON_ExecutionErrorPrintedOnceOnStderr(t *testing.T) {
	tmpDir := setupPlanProject(t)
	threeAddsProject(t, tmpDir)
	b := newSpy(nil)
	b.failApplyOn = 2
	b.SetFixture(jsonSilverRef, []*backend.LiveTable{liveOrders()})
	useSpy(t, b)

	stdout, stderr, err := executeCmdSplit("apply", "-t", "dev", "--json", "--auto-approve")
	require.Error(t, err)
	assert.Equal(t, 1, codeOf(err))
	assert.Equal(t, 1, strings.Count(stderr, "boom"), "stderr=%q", stderr)
	assert.Equal(t, 1, strings.Count(stdout, "boom"), "the reason is in failures[0].error of the result JSON")

	var r applyJSON
	decodeSingleJSON(t, stdout, &r)
	require.Len(t, r.Failures, 1)
	assert.Contains(t, r.Failures[0].Error, "boom")
	assert.Equal(t, 1, r.Applied)
}

// End-to-end contract of a declined prompt: exit code 1, nothing applied, the message once per
// stream (text and --json). All answer variants are covered by the executor unit tests.
func TestApplyPromptDecline_NothingAppliedMessageOnce(t *testing.T) {
	inputs := map[string]string{"no": "no", "invisible char": "yes\u200b"}
	for _, jsonMode := range []bool{false, true} {
		for name, in := range inputs {
			t.Run(fmt.Sprintf("json=%v/%s", jsonMode, name), func(t *testing.T) {
				tmpDir := setupPlanProject(t)
				m := destructivePlanMock(t, tmpDir)
				useBackend(t, m)
				useStdin(t, in+"\n")

				args := []string{cmdApply, "-t", litDev}
				if jsonMode {
					args = append(args, "--json")
				}
				stdout, stderr, err := executeCmdSplit(args...)
				require.Error(t, err)
				assert.Equal(t, 1, codeOf(err))
				assert.Empty(t, m.RecordedCalls())
				want := fmt.Sprintf("apply cancelled by user (got %q)", in)
				if jsonMode {
					// The reason is on stderr once; the result JSON has no failed step for a declined prompt.
					assert.NotContains(t, stdout, "apply cancelled by user", "stdout=%q", stdout)
					assert.Equal(t, 1, strings.Count(stderr, "apply cancelled by user"), "stderr=%q", stderr)
				} else {
					assert.Equal(t, 1, strings.Count(stdout+stderr, "apply cancelled by user"),
						"stdout=%q stderr=%q", stdout, stderr)
				}
				assert.Contains(t, stdout+stderr, want)
			})
		}
	}
}

// failTables makes the apply of the changes of the named tables (the last part of the table name) fail.
func failTables(names ...string) func(change.Change) bool {
	return func(ch change.Change) bool {
		for _, n := range names {
			if strings.HasSuffix(ch.ObjectName(), "`"+n+"`") {
				return true
			}
		}
		return false
	}
}

// Several workers, two failed steps: the error is printed once on stderr as the counters and a line for each
// failed step ascending by step number (with its reason), each failed step has its "failed in" line on stdout, and
// the error gives every reason to errors.As / errors.Is.
func TestApply_Parallel_ExecutionErrors_OneLinePerFailedStep(t *testing.T) {
	b, _ := fourTablesProject(t, "", "")
	b.failApplyFor = failTables("b", "d")

	stdout, _, err := executeCmdSplit("apply", "-t", litDev, flagAutoApprove, argParallelism, "4")
	require.Error(t, err)
	var stderr bytes.Buffer
	assert.Equal(t, 1, exitCode(err, &stderr))

	assert.Equal(t, 4, b.applyCalls, "four workers: every step started before the first outcome")
	assert.Equal(t, 2, strings.Count(stdout, "] failed in "))
	assert.Equal(t, 2, strings.Count(stdout, "] applied in "))
	assert.NotContains(t, stdout, "boom", "the reasons are in the error, not in the step lines")
	assert.Regexp(t, `^Error: apply failed: 2 of 4 changes applied, 2 failed\n`+
		`  \[(\d)/4\] `+"`dev`.`silver`.`[bd]`"+` - add column "id" BIGINT: .*boom.*\n`+
		`  \[(\d)/4\] `+"`dev`.`silver`.`[bd]`"+` - add column "id" BIGINT: .*boom.*\n$`, stderr.String())
	assert.Equal(t, 1, strings.Count(stderr.String(), "apply failed"), "printed once")
	steps := regexp.MustCompile(`\n  \[(\d)/4\] `).FindAllStringSubmatch(stderr.String(), -1)
	require.Len(t, steps, 2)
	assert.Less(t, steps[0][1], steps[1][1], "ascending by step")

	var multi interface{ Unwrap() []error }
	require.ErrorAs(t, err, &multi)
	assert.Len(t, multi.Unwrap(), 2)
	var applyErr *executor.ApplyError
	require.ErrorAs(t, err, &applyErr)
}

// The wording of the error: one step at a time it is the old text; with several workers the counters,
// "not started" only when some step did not start, " (interrupted)" when the run was interrupted as well, a
// line for each failed step; an error that is not a failed step stays "apply failed: <err>".
func TestApplyFailure_Wording(t *testing.T) {
	step := func(col string) change.Change {
		return &change.AddColumnChange{Base: change.Base{Table: change.TablePath{Catalog: litDev, Schema: litSilver, Name: col}}, Column: config.Column{Name: "x", Type: typINT}}
	}
	c3, c5 := step("c"), step("e")
	boom3, boom5 := errors.New("boom c"), errors.New("boom e")
	res := executor.Result{
		Total: 6, Applied: 3, Skipped: 1, AppliedSteps: []int{1, 2, 4},
		Failures: []executor.Failure{{Step: 3, Change: c3, Err: boom3}, {Step: 5, Change: c5, Err: boom5}},
	}
	first := &executor.ApplyError{Change: c3, Err: boom3}

	// one at a time: the old text
	assert.EqualError(t, applyFailure(first, executor.Result{Total: 6, Applied: 2, Failures: res.Failures[:1]}, false),
		"apply failed after 2/6 changes: `dev`.`silver`.`c` - add column \"x\" INT: boom c")
	// the same result read with several workers (a run of one failure in a parallel run keeps the counters)
	want := "apply failed: 3 of 6 changes applied, 2 failed, 1 not started\n" +
		"  [3/6] `dev`.`silver`.`c` - add column \"x\" INT: boom c\n" +
		"  [5/6] `dev`.`silver`.`e` - add column \"x\" INT: boom e"
	err := applyFailure(first, res, true)
	assert.EqualError(t, err, want)
	require.ErrorIs(t, err, boom3)
	require.ErrorIs(t, err, boom5)

	res.Skipped = 0
	res.Total = 5
	assert.EqualError(t, applyFailure(first, res, true), "apply failed: 3 of 5 changes applied, 2 failed\n"+
		"  [3/5] `dev`.`silver`.`c` - add column \"x\" INT: boom c\n"+
		"  [5/5] `dev`.`silver`.`e` - add column \"x\" INT: boom e", "no not started part")
	res.Aborted = executor.AbortInterrupted
	assert.Contains(t, applyFailure(first, res, true).Error(), "2 failed (interrupted)\n")

	assert.EqualError(t, applyFailure(errors.New("apply cancelled by user"), res, true), "apply failed: apply cancelled by user")
	assert.EqualError(t, applyFailure(errors.New("apply cancelled by user"), res, false), "apply failed: apply cancelled by user")
}

// Interrupted and failed together (a step that was running failed when the cancel was seen): with --json both
// "aborted" and "failures" are in the result and the exit code is 1, not 130; the text says so.
func TestReportApply_InterruptedWithFailure(t *testing.T) {
	c := &change.AddColumnChange{Base: change.Base{Table: change.TablePath{Catalog: litDev, Schema: litSilver, Name: "b"}}, Column: config.Column{Name: "x", Type: typINT}}
	boom := errors.New("boom b")
	res := executor.Result{
		Total: 5, Applied: 2, Skipped: 2, AppliedSteps: []int{1, 3}, Aborted: executor.AbortInterrupted,
		Failures: []executor.Failure{{Step: 2, Change: c, Err: boom}},
	}
	a := newApp()
	a.jsonOutput = true
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)

	err := a.reportApply(cmd, io.Discard, res, &executor.ApplyError{Change: c, Err: boom}, output.Scope{}, true)

	var stderr bytes.Buffer
	assert.Equal(t, 1, exitCode(err, &stderr))
	assert.NotErrorIs(t, err, context.Canceled)
	assert.Equal(t, "Error: apply failed: 2 of 5 changes applied, 1 failed, 2 not started (interrupted)\n"+
		"  [2/5] `dev`.`silver`.`b` - add column \"x\" INT: boom b\n", stderr.String())
	r := assertApplyJSONInvariants(t, out.String())
	assert.Equal(t, "interrupted", r.Aborted)
	assert.Equal(t, []int{1, 3}, r.AppliedSteps)
	require.Len(t, r.Failures, 1)
	assert.Equal(t, 2, r.Failures[0].Step)
	assert.Equal(t, 2, r.Skipped)

	// interrupted without a failure: code 130 and the form for several workers
	res.Failures, res.Applied, res.AppliedSteps, res.Skipped = nil, 3, []int{1, 2, 3}, 2
	out.Reset()
	err = a.reportApply(cmd, io.Discard, res, executor.ErrInterrupted, output.Scope{}, true)
	stderr.Reset()
	assert.Equal(t, 130, exitCode(err, &stderr))
	assert.Equal(t, "Error: interrupted; 3 of 5 steps applied, 2 steps not applied\n", stderr.String())
}

// A panic in the backend of one of several workers ends the command like any panic of a command: code 1 and
// "internal error" with the step (not the Go runtime's code 2, which means "changes present").
func TestApply_Parallel_WorkerPanic_Code1(t *testing.T) {
	_, mock := fourTablesProject(t, "", "")
	mock.SetApplyHook(func(_ context.Context, ch change.Change) error {
		if failTables("c")(ch) {
			panic("kaboom")
		}
		return nil
	})

	_, stderr, code := runWithContext(context.Background(), cmdApply, "-t", litDev, flagAutoApprove, argParallelism, "3")

	assert.Equal(t, 1, code)
	assert.Regexp(t, `Error: internal error: executor: step \d panicked: kaboom\n`, stderr)
	// Mutation caught: the worker's stack lost (a bare re-panic string) in the command's output.
	assert.Contains(t, stderr, "stack of the worker:", "the stack follows the message")
	assert.Contains(t, stderr, "runtime/debug.Stack", "it is a real goroutine stack")
	assert.Contains(t, stderr, "executor.(*runner).execRecover", "the stack of the worker goroutine")
}
