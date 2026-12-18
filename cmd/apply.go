package cmd

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/executor"
	"github.com/ninilich/ucat/internal/output"
	"github.com/ninilich/ucat/internal/planner"
	"github.com/spf13/cobra"
)

// flagParallelism is the name of the --parallelism flag of apply.
const flagParallelism = "parallelism"

func (a *app) newApplyCmd() *cobra.Command {
	applyCmd := &cobra.Command{
		Use:   "apply",
		Short: "Apply changes to Unity Catalog",
		Long: `Plan the changes for the target and execute them as SQL on the target's warehouse, one at a time by default;
the first failed change stops the run (exit code 1). A plan with destructive changes (drop table,
drop column) asks for "yes" first; --auto-approve skips the question. Needs -t <target>.
Every step line shows how long the step took: "[3/12] applied in 1.6s: ...".
--json prints the result on stdout (schema_version 1: total, applied, skipped, "aborted" when
the run stopped before its end: declined, input_error or interrupted; interrupted can come with failures when
several steps run at once (parallelism above 1 and more than one step), applied_steps: the numbers of the
applied steps, failures: the failed changes (always arrays), and scope: the tables the selection (--schema, --table or --files-from) picked,
null for the whole project); the plan, the progress and the prompt go to stderr.

--parallelism N (or apply_parallelism in ucat.yml or the target file; the flag wins, then the target, then
ucat.yml; default 1) runs up to N changes at the same time. The changes of one table keep their order and no
drop starts before every change that is not a drop is done. Step lines are printed when a step finishes, so they may not
follow the plan. After the first failed change no new change starts; the running ones are finished and every
failed change is reported. Needs ucat 1.3.0 or newer.

--schema <name> and --table <schema.table | table> limit the run to some tables: only their changes are
planned and applied, the other tables are not looked at in UC. Names are the logical names of the YAML,
without regard to case. Both flags may be repeated and combine as a union; a table with drop: true is
selected like any other, a live table that is not in the YAML is never touched. A name that matches nothing
fails before UC is read and lists the available schemas and tables.

--files-from <path|-> limits the run to the tables whose files are listed (one path per line, relative to the project
root; "-" reads the list from stdin). Use it to compare only what a pull request changed, for example
git diff --name-only --relative --diff-filter=d origin/main... > changed.txt. A change in ucat.yml, catalogs/ or
targets/ in the list compares the whole project; an empty list compares nothing and does not connect to Databricks.
It cannot be combined with --schema or --table; "apply --files-from -" needs --auto-approve.

Ctrl+C or SIGTERM: the steps that are running are finished (a statement is not cut in the middle; with
several at once all of them, each can take up to 30 minutes), no new step starts, the line "interrupted after
step i/N; k steps not applied" ("interrupted; i of N steps applied, k steps not applied" when several steps can run at once)
is printed and the exit code is 130 (1 if a step failed). A second signal ends the process at once and, with
several at once, can leave up to N statements running on the warehouse: check with ucat plan. Exit code 130 is also used when plan, apply's checks, validate -t or drop are interrupted.`,
		Example: `  ucat apply -t dev
  ucat apply -t prod --auto-approve
  ucat apply -t prod --schema silver --table gold.customers
  ucat apply -t dev --files-from changed.txt
  git diff --name-only --relative --diff-filter=d origin/main... | ucat apply -t dev --files-from - --auto-approve
  ucat apply -t prod --auto-approve --parallelism 4
  ucat apply -t prod --auto-approve --json`,
		RunE: a.runApply,
	}
	a.addTargetFlag(applyCmd)
	a.addAutoApproveFlag(applyCmd)
	a.addPlanOutputFlags(applyCmd)
	a.addSelectorFlags(applyCmd)
	a.addFilesFromFlag(applyCmd)
	applyCmd.Flags().IntVar(&a.parallelism, flagParallelism, 0, "run up to N changes at the same time (default: apply_parallelism of the target, else of ucat.yml, else 1)")
	return applyCmd
}

// checkParallelism validates --parallelism; it runs first, before the project is read. The flag is
// checked even when the plan is empty or the value is redundant. A value that is not a whole number is
// refused by the flag parser itself.
func (a *app) checkParallelism(cmd *cobra.Command) error {
	if cmd.Flags().Changed(flagParallelism) && a.parallelism < 1 {
		return fmt.Errorf("--%s must be a whole number of 1 or more (got %d)", flagParallelism, a.parallelism)
	}
	return nil
}

// effectiveParallelism is the number of changes apply may run at the same time: the flag when it is
// given, else the resolved value of the target, ucat.yml or the default 1.
func (a *app) effectiveParallelism(cmd *cobra.Command, resolved config.ResolvedConfig) int {
	if cmd.Flags().Changed(flagParallelism) {
		return a.parallelism
	}
	return resolved.ApplyParallelism
}

func (a *app) runApply(cmd *cobra.Command, _ []string) error {
	if err := a.checkParallelism(cmd); err != nil {
		return err
	}
	if err := a.checkFilesFrom(cmd); err != nil {
		return err
	}
	ctx := cmd.Context()

	result, err := a.runPipeline(ctx, cmd)
	if err != nil {
		return err
	}

	w := cmd.OutOrStdout()
	if a.jsonOutput {
		// stdout carries only the result JSON; the plan stays visible on stderr
		// as context for the confirmation prompt.
		w = cmd.ErrOrStderr()
	}

	if len(result.plan) == 0 {
		return a.applyNothing(cmd, w, result.scope)
	}

	// Every change is executed as SQL: fail before the prompt and before anything is applied.
	if err = a.requireWarehouse("apply", result.resolved); err != nil {
		return err
	}

	output.PrintPlan(w, result.plan, a.showSQL)

	parallelism := a.effectiveParallelism(cmd, result.resolved)
	opts := executor.ExecOpts{AutoApprove: a.autoApprove, Now: a.now, Parallelism: parallelism}
	res, err := executor.ExecuteGraph(ctx, planner.BuildGraph(result.plan), result.backend, opts, cmd.InOrStdin(), w)
	return a.reportApply(cmd, w, res, err, result.scope, executor.Workers(parallelism, len(result.plan)) > 1)
}

// applyNothing reports an empty plan: the result JSON on stdout, or the "no changes" line on w.
func (a *app) applyNothing(cmd *cobra.Command, w io.Writer, scope output.Scope) error {
	if a.jsonOutput {
		return output.PrintApplyJSON(cmd.OutOrStdout(), executor.Result{}, scope)
	}
	output.NoChanges(w)
	return nil
}

// reportApply turns the result of executor.ExecuteGraph into the command result: the JSON on stdout
// (--json), the exit code and the closing line. parallel says that more than one step could run at a
// time, which changes the wording of the errors.
func (a *app) reportApply(cmd *cobra.Command, w io.Writer, res executor.Result, err error, scope output.Scope, parallel bool) error {
	if a.jsonOutput {
		if jerr := output.PrintApplyJSON(cmd.OutOrStdout(), res, scope); jerr != nil && err == nil {
			return jerr
		}
	}
	if errors.Is(err, executor.ErrInterrupted) {
		return &interruptedError{msg: interruptedText(res, parallel)}
	}
	if err != nil {
		return applyFailure(err, res, parallel)
	}

	if !a.jsonOutput {
		_, _ = fmt.Fprintf(w, "\nApply complete in %s.\n", executor.FormatDuration(res.Elapsed))
	}
	return nil
}

// interruptedText says where an interrupted apply stopped. One step at a time: "interrupted after step
// 3/12; 9 steps not applied". Several at a time the steps are not a prefix of the plan: "interrupted; 3 of
// 12 steps applied, 9 steps not applied". "interrupted before the first step; 12 steps not applied" when
// nothing ran.
func interruptedText(res executor.Result, parallel bool) string {
	steps := fmt.Sprintf("%d steps", res.Skipped)
	if res.Skipped == 1 {
		steps = "1 step"
	}
	switch {
	case res.Applied == 0:
		return fmt.Sprintf("interrupted before the first step; %s not applied", steps)
	case parallel:
		return fmt.Sprintf("interrupted; %d of %d steps applied, %s not applied", res.Applied, res.Total, steps)
	}
	return fmt.Sprintf("interrupted after step %d/%d; %s not applied", res.Applied, res.Total, steps)
}

// applyFailedError is the error of an apply that ran several steps at a time and had failures: its text
// is the summary and one line per failed step; Unwrap gives the *executor.ApplyError of each.
type applyFailedError struct {
	msg  string
	errs []error
}

func (e *applyFailedError) Error() string   { return e.msg }
func (e *applyFailedError) Unwrap() []error { return e.errs }

// applyFailure is the error of a failed apply, printed once by run on stderr. One step at a time a failed
// change names itself, its table and the reason. Several at a time it gives the counters and one line
// per failed step (see parallelFailure). A declined prompt and a failed read of it are wrapped as
// "apply failed: ...".
func applyFailure(err error, res executor.Result, parallel bool) error {
	var applyErr *executor.ApplyError
	if !errors.As(err, &applyErr) {
		return fmt.Errorf("apply failed: %w", err)
	}
	if parallel && len(res.Failures) > 0 {
		return parallelFailure(res)
	}
	return fmt.Errorf("apply failed after %d/%d changes: %s - %s: %w", res.Applied, res.Total, applyErr.Change.TableName(), applyErr.Change.Describe(), applyErr.Err)
}

// parallelFailure words the failure of an apply with several workers: "apply failed: A of T changes
// applied, F failed[, S not started][ (interrupted)]" and a line "[step/T] table - change: reason" per
// failed step, ascending by step.
func parallelFailure(res executor.Result) error {
	var b strings.Builder
	fmt.Fprintf(&b, "apply failed: %d of %d changes applied, %d failed", res.Applied, res.Total, len(res.Failures))
	if res.Skipped > 0 {
		fmt.Fprintf(&b, ", %d not started", res.Skipped)
	}
	if res.Aborted == executor.AbortInterrupted {
		b.WriteString(" (interrupted)")
	}
	errs := make([]error, 0, len(res.Failures))
	for _, f := range res.Failures {
		fmt.Fprintf(&b, "\n  [%d/%d] %s - %s: %v", f.Step, res.Total, f.Change.TableName(), f.Change.Describe(), f.Err)
		errs = append(errs, &executor.ApplyError{Change: f.Change, Err: f.Err})
	}
	return &applyFailedError{msg: b.String(), errs: errs}
}
