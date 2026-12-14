package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/diag"
)

const dropInterruptedMsg = "interrupted before the drop; nothing was dropped"

func (a *app) newDropCmd() *cobra.Command {
	dropCmd := &cobra.Command{
		Use:   "drop",
		Short: "Drop a table directly in Unity Catalog",
		Long: `Drop one managed table in the target without looking for its YAML file, for pipelines that
detect deleted manifests with git diff. --schema is the logical schema name; the table must be a
managed Delta table: a table that does not exist is a warning (exit code 0, nothing is dropped); a
view or an external table is refused (exit code 1). A managed Iceberg table is not told from Delta by
Unity Catalog, so it is dropped. Requires -t <target> and
--auto-approve.

Ctrl+C or SIGTERM: before the DROP statement is sent (the lookup of the table included) the command
stops with exit code 130 and nothing is dropped; once it is sent it is awaited to its end (like a step
of apply) and reported as usual. A second signal ends the process at once; then the outcome is
unknown: check with "ucat plan" or "ucat pull".`,
		Example: `  ucat drop -t dev --schema silver --table orders --auto-approve`,
		RunE:    a.runDrop,
	}
	a.addTargetFlag(dropCmd)
	a.addAutoApproveFlag(dropCmd)
	dropCmd.Flags().StringVar(&a.dropSchema, "schema", "", "logical schema name (required)")
	dropCmd.Flags().StringVar(&a.dropTable, "table", "", "table name (required)")
	_ = dropCmd.MarkFlagRequired("schema")
	_ = dropCmd.MarkFlagRequired("table")
	return dropCmd
}

func (a *app) runDrop(cmd *cobra.Command, _ []string) error {
	if !a.autoApprove {
		return fmt.Errorf("drop requires --auto-approve")
	}
	if err := a.requireTarget(cmd); err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	ctx := cmd.Context()

	cfg, err := a.loadConfig(cmd, skipTables)
	if err != nil {
		return err
	}
	resolved := cfg.resolved

	if err = validateLocal(cmd, resolved); err != nil {
		return err
	}

	foundRS, found := resolved.SchemaByLogical(a.dropSchema)
	if !found {
		return fmt.Errorf("unknown schema %q: not defined in any catalog config", a.dropSchema)
	}

	if err = a.requireWarehouse("drop", resolved); err != nil {
		return err
	}

	drop := &change.DropTableChange{
		Base: change.Base{Table: change.TablePath{
			Catalog: foundRS.UCCatalog,
			Schema:  foundRS.UCSchema,
			Name:    a.dropTable,
		}},
	}

	if ctx.Err() != nil { // nothing was sent yet
		return &interruptedError{msg: dropInterruptedMsg}
	}
	b, err := a.connect(resolved)
	if err != nil {
		return err
	}
	if ctx.Err() != nil { // a signal during connect: the client construction is not cancellable
		return &interruptedError{msg: dropInterruptedMsg}
	}

	proceed, err := checkDroppable(cmd, b, drop)
	if err != nil || !proceed {
		return err
	}

	// Like a step of apply, the DROP is not cut by Ctrl+C: it is awaited to its end and reported.
	if err := b.ApplyChange(context.WithoutCancel(ctx), drop); err != nil {
		return fmt.Errorf("drop %s: %w", drop.Table.FullName(), err)
	}

	_, _ = fmt.Fprintf(out, "✓ dropped %s\n", drop.Table.FullName())
	return nil
}

// checkDroppable looks the table up before the DROP is sent and reports whether it is to be dropped: a
// table that does not exist is a warning and not dropped, a table ucat does not manage is an error.
func checkDroppable(cmd *cobra.Command, b backend.UCBackend, drop *change.DropTableChange) (bool, error) {
	ctx := cmd.Context()
	ref := backend.SchemaRef{UCCatalog: drop.Table.Catalog, UCSchema: drop.Table.Schema}
	live, err := findLive(ctx, b, ref, drop.Table.Name)
	if ctx.Err() != nil { // a signal during the lookup: nothing was sent yet
		return false, &interruptedError{msg: dropInterruptedMsg}
	}
	if err != nil {
		return false, fmt.Errorf("drop %s: list tables: %w", drop.Table.FullName(), err)
	}
	if live == nil {
		printDiags(cmd.ErrOrStderr(), diag.Diagnostics{{
			Severity: diag.Warning,
			Summary:  fmt.Sprintf("%s does not exist or is not visible to you; nothing to drop", drop.Table.Subject()),
		}})
		return false, nil
	}
	if !live.IsManagedDelta() {
		return false, fmt.Errorf("%s is %s; ucat drops managed Delta tables only", drop.Table.Subject(), live.Description())
	}
	drop.Table.Name = live.Name // the name as Unity Catalog spells it, whatever case was typed
	return true, nil
}

// findLive returns the table of the schema called name (Unity Catalog names are case-insensitive), or nil if there is none.
func findLive(ctx context.Context, b backend.UCBackend, ref backend.SchemaRef, name string) (*backend.LiveTable, error) {
	tables, err := b.ListTables(ctx, ref)
	if err != nil {
		return nil, err
	}
	for _, t := range tables {
		if config.SameName(t.Name, name) {
			return t, nil
		}
	}
	return nil, nil
}
