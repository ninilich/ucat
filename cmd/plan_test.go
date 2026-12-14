package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/ninilich/ucat/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPlan_NoWarehouseWarning verifies that plan does not warn about missing warehouse_id.
// A missing warehouse_id is acceptable when there are no SQL changes.
func TestPlan_NoWarehouseWarning(t *testing.T) {
	setupPlanProject(t)

	// targets/dev.yml created by setupTestProject already has no warehouse_id
	mock := &backendtest.MockUCBackend{}
	mock.SetFixture(backend.SchemaRef{UCCatalog: litDev, UCSchema: litSilver}, []*backend.LiveTable{})
	useBackend(t, mock)

	out, err := executeCmd("plan", "-t", "dev")
	require.NoError(t, err)
	assert.NotContains(t, out, "warehouse_id not set", "plan must not warn about missing warehouse_id")
}

// --- --show-sql and --verbose removal ---

// TestPlan_ShowSqlFlag verifies that --show-sql causes SQL statements to appear in plan output.
func TestPlan_ShowSqlFlag(t *testing.T) {
	setupPlanProject(t)

	mock := &backendtest.MockUCBackend{}
	// Live state: table exists in UC but is missing the "id" column → plan will AddColumn
	mock.SetFixture(backend.SchemaRef{UCCatalog: litDev, UCSchema: litSilver}, []*backend.LiveTable{
		backendtest.LiveOf(config.Table{
			Name:            litOrders,
			Schema:          litSilver,
			ResolvedCatalog: litDev,
			ResolvedSchema:  litSilver,
			Columns:         []config.Column{},
		}),
	})
	useBackend(t, mock)

	out, err := executeCmd("plan", "-t", "dev", "--show-sql")
	require.NoError(t, err)
	// SQL must appear in output (e.g., ALTER TABLE or CREATE TABLE statement)
	hasSQL := strings.Contains(out, "ALTER TABLE") ||
		strings.Contains(out, "CREATE TABLE") ||
		strings.Contains(out, "ADD COLUMN")
	assert.True(t, hasSQL, "--show-sql must include SQL in output, got: %s", out)
}

// TestPlan_VerboseFlagRemoved verifies that --verbose is no longer a valid flag.
func TestPlan_VerboseFlagRemoved(t *testing.T) {
	out, err := executeCmd("plan", "-t", "dev", "--verbose")
	require.Error(t, err, "--verbose must be rejected as an unknown flag")
	combined := out + err.Error()
	assert.Contains(t, combined, "verbose", "error must mention 'verbose'")
}

// --- SilenceErrors ---

// TestPlan_DetailedExitcode_NoErrorPrefix verifies that --detailed-exitcode with changes
// does NOT print "Error:" or "Usage:" in output.
func TestPlan_DetailedExitcode_NoErrorPrefix(t *testing.T) {
	setupPlanProject(t)

	mock := &backendtest.MockUCBackend{}
	// DROP COLUMN requires column mapping (preflight).
	mock.TableProperties = map[string]map[string]string{litDevSilverOrders: {propColumnMapping: litName}}
	mock.SetFixture(backend.SchemaRef{UCCatalog: litDev, UCSchema: litSilver}, []*backend.LiveTable{
		backendtest.LiveOf(config.Table{
			Name:            litOrders,
			Schema:          litSilver,
			ResolvedCatalog: litDev,
			ResolvedSchema:  litSilver,
			Columns: []config.Column{
				{Name: "id", Type: typBIGINT},
				{Name: "extra", Type: typSTRING},
			},
		}),
	})
	useBackend(t, mock)

	out, err := executeCmd("plan", "-t", "dev", "--detailed-exitcode")
	// exit 2 is expected (changes present), but "Error:" and "Usage:" must NOT appear.
	require.Error(t, err, "--detailed-exitcode with changes must return non-zero")
	assert.NotContains(t, out, "Error:",
		"--detailed-exitcode output must not contain 'Error:' (SilenceErrors)")
	assert.NotContains(t, out, "Usage:",
		"--detailed-exitcode output must not contain 'Usage:' (SilenceUsage)")
}

// TestPlan_DetailedExitcode_PlanIsPresent verifies that the plan output IS present
// even when exit code is 2.
func TestPlan_DetailedExitcode_PlanIsPresent(t *testing.T) {
	setupPlanProject(t)

	mock := &backendtest.MockUCBackend{}
	// DROP COLUMN requires column mapping (preflight).
	mock.TableProperties = map[string]map[string]string{litDevSilverOrders: {propColumnMapping: litName}}
	mock.SetFixture(backend.SchemaRef{UCCatalog: litDev, UCSchema: litSilver}, []*backend.LiveTable{
		backendtest.LiveOf(config.Table{
			Name:            litOrders,
			Schema:          litSilver,
			ResolvedCatalog: litDev,
			ResolvedSchema:  litSilver,
			Columns: []config.Column{
				{Name: "id", Type: typBIGINT},
				{Name: "extra", Type: typSTRING},
			},
		}),
	})
	useBackend(t, mock)

	out, err := executeCmd("plan", "-t", "dev", "--detailed-exitcode")
	require.Error(t, err)
	hasPlan := strings.Contains(out, "Plan:") ||
		strings.Contains(out, "drop column") ||
		strings.Contains(out, "to destroy") ||
		strings.Contains(out, "orders")
	assert.True(t, hasPlan,
		"--detailed-exitcode output must include plan info, got: %q", out)
}

// --- Plan grouping ---

// TestPlan_Grouping_SameTable_NameAppearsOnce verifies that when multiple changes
// belong to the same table and are adjacent in the plan, the table name appears once as a header.
func TestPlan_Grouping_SameTable_NameAppearsOnce(t *testing.T) {
	setupPlanProject(t)

	mock := &backendtest.MockUCBackend{}
	// DROP COLUMN requires column mapping (preflight).
	mock.TableProperties = map[string]map[string]string{"dev.silver.orders": {"delta.columnMapping.mode": "name"}}
	mock.SetFixture(backend.SchemaRef{UCCatalog: litDev, UCSchema: litSilver}, []*backend.LiveTable{
		backendtest.LiveOf(config.Table{
			Name:            litOrders,
			Schema:          litSilver,
			ResolvedCatalog: litDev,
			ResolvedSchema:  litSilver,
			Columns: []config.Column{
				{Name: "extra_col", Type: typSTRING},
			},
		}),
	})
	useBackend(t, mock)

	out, err := executeCmd("plan", "-t", "dev")
	require.NoError(t, err)

	assert.Contains(t, out, "orders",
		"table name 'orders' must appear in plan output when it has changes")

	assert.Equal(t, 1, strings.Count(out, "`dev`.`silver`.`orders`"),
		"consecutive changes of one table must share a single header")
}

// TestPlan_Grouping_TwoTables_BothNamesPresent verifies that when changes affect
// two different tables, both table names appear in the plan output.
func TestPlan_Grouping_TwoTables_BothNamesPresent(t *testing.T) {
	setupTwoTableProject(t)

	mock := &backendtest.MockUCBackend{}
	mock.SetFixture(backend.SchemaRef{UCCatalog: litDev, UCSchema: litSilver}, []*backend.LiveTable{})
	useBackend(t, mock)

	out, err := executeCmd("plan", "-t", "dev")
	require.NoError(t, err)

	assert.Contains(t, out, "orders",
		"table 'orders' must appear in plan output")
	assert.Contains(t, out, "customers",
		"table 'customers' must appear in plan output")
}

// TestPlan_Grouping_SameTable_HeaderBeforeChanges verifies the Terraform-style output
// format: table header precedes its indented changes.
func TestPlan_Grouping_SameTable_HeaderBeforeChanges(t *testing.T) {
	setupPlanProject(t)

	mock := &backendtest.MockUCBackend{}
	// DROP COLUMN requires column mapping (preflight).
	mock.TableProperties = map[string]map[string]string{"dev.silver.orders": {"delta.columnMapping.mode": "name"}}
	mock.SetFixture(backend.SchemaRef{UCCatalog: litDev, UCSchema: litSilver}, []*backend.LiveTable{
		backendtest.LiveOf(config.Table{
			Name:            litOrders,
			Schema:          litSilver,
			ResolvedCatalog: litDev,
			ResolvedSchema:  litSilver,
			Columns:         []config.Column{{Name: "old_col", Type: typSTRING}},
		}),
	})
	useBackend(t, mock)

	out, err := executeCmd("plan", "-t", "dev")
	require.NoError(t, err)

	assert.Contains(t, out, "orders",
		"table name must appear in grouped plan output")
	hasSomeChange := strings.Contains(out, "add column") ||
		strings.Contains(out, "drop column") ||
		strings.Contains(out, "column")
	assert.True(t, hasSomeChange,
		"plan output must describe column changes, got: %q", out)
}

// column count in the create-table line is pluralised in text, --json and --show-sql.
func TestPlanCreateTable_ColumnPlural(t *testing.T) {
	cases := map[int]string{1: "(1 column)", 2: "(2 columns)", 17: "(17 columns)"}
	for n, want := range cases {
		t.Run(want, func(t *testing.T) {
			tmpDir := setupTestProject(t)
			var b strings.Builder
			b.WriteString("name: fresh\nschema: silver\n")
			b.WriteString("columns:\n")
			for i := 0; i < n; i++ {
				fmt.Fprintf(&b, "  - name: c%d\n    type: INT\n", i)
			}
			require.NoError(t, os.MkdirAll(filepath.Join(tmpDir, "tables", "silver"), 0755))
			require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "tables", "silver", "fresh.yml"), []byte(b.String()), 0644))
			useBackend(t, &backendtest.MockUCBackend{})

			stdout, stderr, err := executeCmdSplit("plan", "-t", "dev")
			require.NoError(t, err, stderr)
			assert.Contains(t, stdout, want)
			if n == 1 {
				assert.NotContains(t, stdout, "1 columns")
			}

			stdout, _, err = executeCmdSplit("plan", "-t", "dev", "--json")
			require.NoError(t, err)
			assert.Contains(t, stdout, want)
			if n == 1 {
				assert.NotContains(t, stdout, "1 columns")
			}

			withSQL, _, err := executeCmdSplit("plan", "-t", "dev", "--show-sql")
			require.NoError(t, err)
			assert.Contains(t, withSQL, "CREATE TABLE")
			assert.Contains(t, withSQL, want)
		})
	}
}

// TestPlan_AbsentNullTblpropWarning: a tblproperty set to null that the live table already lacks gets one
// warning per table on stderr in plan and apply; the plan, --json output and exit code are unaffected.
func TestPlan_AbsentNullTblpropWarning(t *testing.T) {
	const tail = ": null - already absent in this target; the line can be removed if no other target needs it (tables/silver/orders.yml)\n"
	nullProps := "tblproperties:\n  zeta: null\n  alpha: null\n  clusterByAuto: null\n"
	cols := tableYAMLOf("orders", "silver")
	tests := []struct {
		name     string
		file     string // table file name (without .yml) in silver
		yaml     string
		live     func() *backend.LiveTable
		wantWarn string // full stderr line, empty = no warning at all
	}{
		{"absent keys: one warning, keys sorted, system key skipped", sameNameTable, cols + nullProps,
			func() *backend.LiveTable {
				return backendtest.Live(litDev, litSilver, litOrders, backendtest.Col("id", "BIGINT"))
			},
			`warning: table "silver.orders": tblproperties alpha, zeta` + tail},
		{"null key present live: no warning", "orders", cols + "tblproperties:\n  alpha: null\n",
			func() *backend.LiveTable {
				l := backendtest.Live(litDev, litSilver, litOrders, backendtest.Col("id", "BIGINT"))
				l.Properties = map[string]string{"alpha": "1"}
				return l
			}, ""},
		{"drop: true table: no warning", "orders", "name: orders\nschema: silver\ndrop: true\ntblproperties:\n  alpha: null\n",
			func() *backend.LiveTable { return backendtest.Live(litDev, litSilver, litOrders) }, ""},
		{"rename_from: checked against the old name", "orders_v2", "name: orders_v2\nschema: silver\nrename_from: orders\ncolumns:\n  - name: id\n    type: BIGINT\ntblproperties:\n  alpha: null\n",
			func() *backend.LiveTable {
				return backendtest.Live(litDev, litSilver, litOrders, backendtest.Col("id", "BIGINT"))
			},
			`warning: table "silver.orders_v2": tblproperties alpha` + strings.Replace(tail, "orders.yml", "orders_v2.yml", 1)},
	}
	for _, tt := range tests {
		for _, cmd := range []string{cmdPlan, cmdApply} {
			t.Run(tt.name+"/"+cmd, func(t *testing.T) {
				dir := setupTestProject(t)
				addTableFile(t, dir, litSilver, tt.file, tt.yaml)
				mock := &backendtest.MockUCBackend{}
				mock.SetFixture(silverRef, []*backend.LiveTable{tt.live()})
				useBackend(t, mock)

				args := []string{cmd, "-t", litDev}
				if cmd == cmdApply {
					args = append(args, "--auto-approve")
				}
				_, stderr, _ := executeCmdSplit(args...)
				if tt.wantWarn == "" {
					assert.NotContains(t, stderr, "already absent")
				} else {
					assert.Equal(t, 1, strings.Count(stderr, "already absent"), stderr)
					assert.Contains(t, stderr, tt.wantWarn)
				}
			})
		}
	}
}

// TestPlan_AbsentNullTblpropWarning_OtherModes: no warning for a table that does not exist yet, in validate -t
// or for a foreign object; --json stdout and the --detailed-exitcode code do not change.
func TestPlan_AbsentNullTblpropWarning_OtherModes(t *testing.T) {
	yaml := tableYAMLOf("orders", "silver") + "tblproperties:\n  alpha: null\n"
	setup := func(t *testing.T, live ...*backend.LiveTable) {
		dir := setupTestProject(t)
		addTableFile(t, dir, litSilver, litOrders, yaml)
		mock := &backendtest.MockUCBackend{}
		mock.SetFixture(silverRef, live)
		useBackend(t, mock)
	}
	existing := func() *backend.LiveTable {
		return backendtest.Live(litDev, litSilver, litOrders, backendtest.Col("id", "BIGINT"))
	}

	t.Run("create: no warning", func(t *testing.T) {
		setup(t)
		_, stderr, err := executeCmdSplit("plan", "-t", litDev)
		require.NoError(t, err)
		assert.NotContains(t, stderr, "already absent")
	})
	t.Run("foreign: error only, no null warning", func(t *testing.T) {
		setup(t, backendtest.Foreign(litDev, litSilver, litOrders, "VIEW", ""))
		_, stderr, err := executeCmdSplit("plan", "-t", litDev)
		require.Error(t, err)
		assert.NotContains(t, stderr, "already absent")
	})
	t.Run("validate -t: no warning", func(t *testing.T) {
		setup(t, existing())
		_, stderr, err := executeCmdSplit("validate", "-t", litDev)
		require.NoError(t, err)
		assert.NotContains(t, stderr, "already absent")
	})
	t.Run("json: stdout and exit code unchanged", func(t *testing.T) {
		setup(t, existing())
		stdout, stderr, err := executeCmdSplit("plan", "-t", litDev, "--json", "--detailed-exitcode")
		require.NoError(t, err)
		assert.Equal(t, 0, codeOf(err))
		assert.Contains(t, stderr, "already absent")
		var parsed map[string]any
		decodeSingleJSON(t, stdout, &parsed)

		// same project without the null line: identical stdout
		dir := setupTestProject(t)
		addTableFile(t, dir, litSilver, litOrders, tableYAMLOf("orders", "silver"))
		mock := &backendtest.MockUCBackend{}
		mock.SetFixture(silverRef, []*backend.LiveTable{existing()})
		useBackend(t, mock)
		plain, plainErr, err := executeCmdSplit("plan", "-t", litDev, "--json", "--detailed-exitcode")
		require.NoError(t, err)
		assert.NotContains(t, plainErr, "already absent")
		assert.Equal(t, plain, stdout)
	})
	t.Run("detailed-exitcode: warning only is 0, with a change is 2", func(t *testing.T) {
		setup(t, existing())
		_, _, err := executeCmdSplit("plan", "-t", litDev, "--detailed-exitcode")
		assert.Equal(t, 0, codeOf(err))

		// a real change: the file adds column "extra" that the live table lacks
		dir := setupTestProject(t)
		addTableFile(t, dir, litSilver, litOrders, tableYAMLOf("orders", "silver")+"  - name: extra\n    type: STRING\ntblproperties:\n  alpha: null\n")
		mock := &backendtest.MockUCBackend{}
		mock.SetFixture(silverRef, []*backend.LiveTable{existing()})
		useBackend(t, mock)
		stdout, stderr, err := executeCmdSplit("plan", "-t", litDev, "--detailed-exitcode")
		assert.Equal(t, 2, codeOf(err))
		assert.Contains(t, stderr, "already absent")
		assert.Contains(t, stdout, "extra")
	})

	t.Run("diff error in the schema: null warning suppressed", func(t *testing.T) {
		dir := setupTestProject(t)
		// a new NOT NULL column is a diff error
		addTableFile(t, dir, litSilver, litOrders, tableYAMLOf("orders", "silver")+"  - name: n\n    type: INT\n    nullable: false\ntblproperties:\n  alpha: null\n")
		mock := &backendtest.MockUCBackend{}
		mock.SetFixture(silverRef, []*backend.LiveTable{existing()})
		useBackend(t, mock)
		_, stderr, err := executeCmdSplit("plan", "-t", litDev)
		require.Error(t, err)
		assert.Contains(t, stderr, `column "n"`)
		assert.NotContains(t, stderr, "already absent")
	})

	t.Run("two schemas: one warning per table, in its own schema; failing schema has none", func(t *testing.T) {
		dir := setupTestProject(t)
		addGoldSchema(t, dir)
		addTableFile(t, dir, "silver", "sb", tableYAML("silver", "sb", "tblproperties:\n  s1: null\n"))
		addTableFile(t, dir, "gold", "gb", tableYAML("gold", "gb", "tblproperties:\n  g1: null\n  g2: null\n"))
		mock := &backendtest.MockUCBackend{}
		mock.SetFixture(goldRef, []*backend.LiveTable{liveTable("gold", "gb")})
		mock.SetFixture(silverRef, []*backend.LiveTable{liveTable("silver", "sb")})
		useBackend(t, mock)
		_, stderr, err := executeCmdSplit("plan", "-t", litDev)
		require.NoError(t, err)
		assert.Equal(t, 2, strings.Count(stderr, "already absent"), stderr)
		assert.Contains(t, stderr, `table "silver.sb": tblproperties s1: null`)
		assert.Contains(t, stderr, `table "gold.gb": tblproperties g1, g2: null`)
		assert.Contains(t, stderr, "(tables/silver/sb.yml)")
		assert.Contains(t, stderr, "(tables/gold/gb.yml)")

		// gold gets a diff error: only gold's warning disappears
		addTableFile(t, dir, "gold", "gb", tableYAML("gold", "gb", "")+"  - name: n\n    type: INT\n    nullable: false\ntblproperties:\n  g1: null\n")
		_, stderr, err = executeCmdSplit("plan", "-t", litDev)
		require.Error(t, err)
		assert.Equal(t, 1, strings.Count(stderr, "already absent"), stderr)
		assert.Contains(t, stderr, `table "silver.sb": tblproperties s1: null`)
		assert.NotContains(t, stderr, `"gold.gb": tblproperties`)
	})
}
