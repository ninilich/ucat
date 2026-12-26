package preflight_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/differ"
	"github.com/ninilich/ucat/internal/planner"
	"github.com/ninilich/ucat/internal/preflight"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingBackend is the one fake of this package: it counts GetTableProperties calls per
// catalog.schema.table and serves the preset TableProperties of the embedded mock. With err set the read
// fails (only for table errTable, if that is set).
type countingBackend struct {
	backendtest.MockUCBackend
	err      error
	errTable string
	calls    map[string]int
}

var errBoom = errors.New("boom")

func (c *countingBackend) GetTableProperties(ctx context.Context, cat, sch, tbl string) (map[string]string, error) {
	if c.calls == nil {
		c.calls = map[string]int{}
	}
	c.calls[cat+"."+sch+"."+tbl]++
	if c.err != nil && (c.errTable == "" || c.errTable == tbl) {
		return nil, c.err
	}
	return c.MockUCBackend.GetTableProperties(ctx, cat, sch, tbl)
}

func (c *countingBackend) totalCalls() int {
	n := 0
	for _, k := range c.calls {
		n += k
	}
	return n
}

// The properties of a table are read once per Run, whatever the number of its changes; the cache key is the
// full catalog.schema.table path (one name in other schemas or catalogs is read on its own, so a mapping on
// one table never lets a table without it pass, in any order); a failed read is remembered too (one read,
// one error per change); a second Run starts with an empty cache.
func TestRun_readsTablePropertiesOncePerTable(t *testing.T) {
	drop := func(cat, sch, tbl, col string) change.Change {
		return &change.DropColumnChange{Base: change.Base{Table: change.TablePath{Catalog: cat, Schema: sch, Name: tbl}}, ColumnName: col}
	}
	mapped := map[string]map[string]string{litProdSilverOrders: {propColumnMapping: litName}}
	for _, tc := range []struct {
		name      string
		plan      []change.Change
		props     map[string]map[string]string
		err       error
		wantCalls map[string]int
		wantDiags []string // a fragment of each diagnostic, in order
	}{
		{name: "several changes of two tables", plan: []change.Change{
			drop(litProd, litSilver, litOrders, "a"), drop(litProd, litSilver, litOrders, "b"), drop(litProd, litSilver, litOrders, "c"),
			&change.RenameColumnChange{Base: change.Base{Table: testTablePath}, OldName: "x", NewName: "y"},
			drop(litProd, litSilver, litUsers, "a"), drop(litProd, litSilver, litUsers, "b"),
		}, wantCalls: map[string]int{litProdSilverOrders: 1, litProdSilverUsers: 1},
			wantDiags: []string{litOrders, litOrders, litOrders, litOrders, litUsers, litUsers}}, // every change still gets its own diagnostic
		{name: "full path is the key, mapped table first", props: mapped, plan: []change.Change{
			drop("prod", "silver", litOrders, "c"), // ok, mapping
			drop("prod", "gold", litOrders, "c"),   // same table name, other schema: must be read and fail
			drop("dev", "silver", litOrders, "c"),  // same schema+table, other catalog: must be read and fail
			drop("prod", "silver", litOrders, "c"), // second change of the first table: cached, still ok
		}, wantCalls: map[string]int{litProdSilverOrders: 1, litProdGoldOrders: 1, litDevSilverOrders: 1},
			wantDiags: []string{`"gold.orders"`, `"silver.orders"`}},
		{name: "full path is the key, table without mapping first", props: mapped, plan: []change.Change{
			drop("prod", "gold", litOrders, "c"), drop("dev", "silver", litOrders, "c"), drop("prod", "silver", litOrders, "c"),
		}, wantCalls: map[string]int{litProdSilverOrders: 1, litProdGoldOrders: 1, litDevSilverOrders: 1},
			wantDiags: []string{`"gold.orders"`, `"silver.orders"`}},
		{name: "failed read is cached", err: errBoom, plan: []change.Change{
			drop(litProd, litSilver, litOrders, "c"), drop(litProd, litSilver, litOrders, "other"),
		}, wantCalls: map[string]int{litProdSilverOrders: 1}, wantDiags: []string{"boom", "boom"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &countingBackend{err: tc.err}
			b.TableProperties = tc.props
			for run := 1; run <= 2; run++ {
				diags := preflight.Run(context.Background(), tc.plan, b, preflight.DefaultCheckers(tc.plan))
				want := map[string]int{}
				for k, n := range tc.wantCalls {
					want[k] = n * run // the second Run reads everything again
				}
				assert.Equal(t, want, b.calls, "run %d", run)
				require.Len(t, diags, len(tc.wantDiags), "run %d: %v", run, diags)
				for i, frag := range tc.wantDiags {
					assert.Contains(t, diags[i].Summary, frag)
				}
			}
		})
	}
}

// Path parts are not glued together: ("a","bc") and ("ab","c") are different tables.
func TestRun_cacheKeyPartsDoNotCollide(t *testing.T) {
	drop := func(cat, sch string) change.Change {
		return &change.DropColumnChange{Base: change.Base{Table: change.TablePath{Catalog: cat, Schema: sch, Name: "t"}}, ColumnName: "c"}
	}
	b := &countingBackend{}
	b.TableProperties = map[string]map[string]string{"a.bc.t": {propColumnMapping: litName}}
	plan := []change.Change{drop("a", "bc"), drop("ab", "c")}
	diags := preflight.Run(context.Background(), plan, b, preflight.DefaultCheckers(plan))
	assert.Equal(t, map[string]int{"a.bc.t": 1, "ab.c.t": 1}, b.calls)
	assert.Len(t, diags, 1, "only the table without mapping is an error")
}

// The cache lives for one Run only: properties changed between two Runs are seen by the second.
func TestRun_cacheDoesNotOutliveRun(t *testing.T) {
	plan := []change.Change{dropChange()}
	b := &countingBackend{}
	first := preflight.Run(context.Background(), plan, b, preflight.DefaultCheckers(plan))
	require.Len(t, first, 1)

	b.TableProperties = map[string]map[string]string{litProdSilverOrders: {propColumnMapping: litName}}
	assert.Empty(t, preflight.Run(context.Background(), plan, b, preflight.DefaultCheckers(plan)), "mapping appeared: a stale cache would still report the error")

	b.TableProperties = nil
	assert.Len(t, preflight.Run(context.Background(), plan, b, preflight.DefaultCheckers(plan)), 1, "mapping gone: a stale cache would let the drop pass")
}

// A read error of one table is cached for that table only.
func TestRun_cachedErrorDoesNotLeakToOtherTables(t *testing.T) {
	b := &countingBackend{err: assert.AnError, errTable: litOrders}
	other := change.TablePath{Catalog: litProd, Schema: litSilver, Name: litUsers}
	b.TableProperties = map[string]map[string]string{litProdSilverUsers: {propColumnMapping: litName}}
	plan := []change.Change{dropChange(), &change.DropColumnChange{Base: change.Base{Table: other}, ColumnName: "x"}}
	diags := preflight.Run(context.Background(), plan, b, preflight.DefaultCheckers(plan))
	require.Len(t, diags, 1)
	assert.Contains(t, diags[0].Summary, "failed to get table properties")
	assert.Contains(t, diags[0].Summary, `"silver.orders"`)
}

// pipeline: real DiffSchema -> planner.Plan -> preflight.Run, rename + drop column in ONE table.
func TestPipeline_RenameAndDropColumnSameTable(t *testing.T) {
	id := config.Column{Name: "id", Type: typBIGINT}
	mk := func(name string) (config.Table, config.Table) {
		base := config.Table{Name: name, Schema: litSilver, ResolvedCatalog: litProd, ResolvedSchema: litSilver}
		d, l := base, base
		l.Columns = []config.Column{id, {Name: "n", Type: typSTRING}, {Name: "legacy", Type: typSTRING}}
		d.Columns = []config.Column{id, {Name: litName, Type: typSTRING, RenameFrom: "n"}}
		return d, l
	}
	run := func(t *testing.T, tables []string, props map[string]map[string]string) ([]string, *countingBackend) {
		var ds []config.Table
		var ls []*backend.LiveTable
		for _, n := range tables {
			d, l := mk(n)
			ds = append(ds, d)
			ls = append(ls, backendtest.LiveOf(l))
		}
		changes, diags := differ.DiffSchema(ds, ls)
		require.False(t, diags.HasError(), "diags: %v", diags)
		plan := planner.Plan(changes)
		b := &countingBackend{}
		b.TableProperties = props
		var got []string
		for _, d := range preflight.Run(context.Background(), plan, b, preflight.DefaultCheckers(plan)) {
			got = append(got, d.Summary)
		}
		return got, b
	}
	const tail = ` requires delta.columnMapping.mode: name in tblproperties (this upgrades the table protocol)`

	t.Run("no mode: one error per column, one GET", func(t *testing.T) {
		got, b := run(t, []string{litOrders}, nil)
		assert.Equal(t, []string{
			`table "silver.orders": column rename "n"` + tail,
			`table "silver.orders": column drop "legacy"` + tail,
		}, got)
		assert.Equal(t, map[string]int{litProdSilverOrders: 1}, b.calls)
	})
	t.Run("mode=name in live: no errors", func(t *testing.T) {
		got, b := run(t, []string{litOrders}, map[string]map[string]string{litProdSilverOrders: {propColumnMapping: litName}})
		assert.Empty(t, got)
		assert.Equal(t, 1, b.calls["prod.silver.orders"])
	})
	t.Run("two tables are checked independently", func(t *testing.T) {
		got, b := run(t, []string{litOrders, "users"}, map[string]map[string]string{"prod.silver.users": {propColumnMapping: litName}})
		assert.Equal(t, []string{
			`table "silver.orders": column rename "n"` + tail,
			`table "silver.orders": column drop "legacy"` + tail,
		}, got)
		assert.Equal(t, map[string]int{"prod.silver.orders": 1, "prod.silver.users": 1}, b.calls)

		got, _ = run(t, []string{litOrders, "users"}, map[string]map[string]string{"prod.silver.orders": {propColumnMapping: litName}})
		assert.Equal(t, []string{
			`table "silver.users": column rename "n"` + tail,
			`table "silver.users": column drop "legacy"` + tail,
		}, got)
	})
}
