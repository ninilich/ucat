package cmd

// selector_test.go covers the --schema / --table selectors of plan and apply.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/output"
)

const (
	selGoldOrders = "gold.orders"
	selPlatinum   = "platinum"

	selGoldEvents      = "gold.Events"
	selSilverCustomers = "silver.customers"
	selSilverOrders    = "silver.orders"
)

// tbl is a table of the project: the UC schema is "<schema>_uc" and the file is tables/<schema>/<name>.yml.
func tbl(schema, name string) config.Table {
	return config.Table{Schema: schema, Name: name, ResolvedCatalog: litDev, ResolvedSchema: schema + "_uc", SourceFile: "tables/" + schema + "/" + name + ".yml"}
}

func names(tables []config.Table) []string {
	out := make([]string, len(tables))
	for i, t := range tables {
		out[i] = t.Schema + "." + t.Name
	}
	return out
}

var selectorTables = []config.Table{
	tbl(litSilver, litOrders), tbl(litSilver, "customers"), tbl("gold", litOrders), tbl("gold", "Events"), tbl("Bronze", "raw"),
}

func TestSelector_SelectTables(t *testing.T) {
	for _, tc := range []struct {
		name string
		sel  selector
		want []string
	}{
		{"no selector picks everything", selector{}, names(selectorTables)},
		{"schema", selector{schemas: []string{litSilver}}, []string{selSilverOrders, selSilverCustomers}},
		{"schema ignores case, both sides", selector{schemas: []string{"SILVER", litBronze}}, []string{selSilverOrders, selSilverCustomers, "Bronze.raw"}},
		{"qualified table", selector{tables: []string{selGoldOrders}}, []string{selGoldOrders}},
		{"qualified table ignores case", selector{tables: []string{"GOLD.events"}}, []string{selGoldEvents}},
		{"bare name picks it in every schema", selector{tables: []string{litOrders}}, []string{selSilverOrders, selGoldOrders}},
		{"bare name ignores case", selector{tables: []string{"EVENTS"}}, []string{selGoldEvents}},
		{"repeated tables are a union, in project order", selector{tables: []string{selGoldOrders, selSilverCustomers}}, []string{selSilverCustomers, selGoldOrders}},
		{"schema and table are a union", selector{schemas: []string{litBronze}, tables: []string{selGoldOrders}}, []string{selGoldOrders, "Bronze.raw"}},
		{"overlap is not doubled", selector{schemas: []string{litSilver}, tables: []string{selSilverOrders, litOrders}}, []string{selSilverOrders, selSilverCustomers, selGoldOrders}},
		// --files-from: an empty selection is not "everything" (files is not nil), a global file is everything
		{"files: empty list picks nothing", selector{files: &fileSelection{files: map[string]bool{}}}, []string{}},
		{"files: a file nobody defines picks nothing", selector{files: &fileSelection{files: map[string]bool{"tables/silver/nope.yml": true}}}, []string{}},
		{"files: by file, in project order", selector{files: &fileSelection{files: map[string]bool{"tables/gold/orders.yml": true, pathSilverOrders: true}}}, []string{selSilverOrders, selGoldOrders}},
		{"files: the file of a table whose name has another case", selector{files: &fileSelection{files: map[string]bool{"tables/gold/Events.yml": true}}}, []string{selGoldEvents}},
		{"files: a global file picks everything", selector{files: &fileSelection{whole: true, files: map[string]bool{}}}, names(selectorTables)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.sel.selectTables(selectorTables)
			require.NoError(t, err)
			assert.Equal(t, tc.want, names(got))

			// the scope of the selection: nil Tables (null) without a selector, else the picked tables in the same order
			scope := tc.sel.scope(got)
			assert.Empty(t, scope.Unmatched)
			if (!tc.sel.active() && tc.sel.files == nil) || (tc.sel.files != nil && tc.sel.files.whole) {
				assert.Nil(t, scope.Tables, "the whole project: null, not []")
				return
			}
			require.NotNil(t, scope.Tables)
			require.Len(t, scope.Tables, len(got))
			for i, g := range got {
				assert.Equal(t, output.ScopeTable{Catalog: litDev, Schema: g.Schema + "_uc", Table: g.Name, File: "tables/" + g.Schema + "/" + g.Name + ".yml"}, scope.Tables[i])
			}
		})
	}
}

// An unmatched file is reported in the scope, with or without tables; a global file keeps the tables null.
func TestSelector_FilesScope_Unmatched(t *testing.T) {
	picked := selectorTables[:1]
	sel := selector{files: &fileSelection{files: map[string]bool{pathSilverOrders: true}, unmatched: []string{pathTypoA, pathTypoB}}}
	scope := sel.scope(picked)
	assert.Equal(t, []string{pathTypoA, pathTypoB}, scope.Unmatched)
	require.Len(t, scope.Tables, 1)

	sel.files.whole = true
	scope = sel.scope(selectorTables)
	assert.Nil(t, scope.Tables, "a global file: null")
	assert.Equal(t, []string{pathTypoA, pathTypoB}, scope.Unmatched, "unmatched survives a global file")

	nothing := selector{files: &fileSelection{files: map[string]bool{}}}.scope(nil)
	assert.NotNil(t, nothing.Tables, "nothing selected: [], not null")
	assert.Empty(t, nothing.Tables)
}

func TestSelector_Unknown(t *testing.T) {
	for _, tc := range []struct {
		name string
		sel  selector
		bad  string
	}{
		{"schema", selector{schemas: []string{selPlatinum}}, `--schema "platinum"`},
		{"table", selector{tables: []string{"silver.nope"}}, `--table "silver.nope"`},
		{"bare table", selector{tables: []string{litNope}}, `--table "nope"`},
		{"table in the wrong schema", selector{tables: []string{"bronze.orders"}}, `--table "bronze.orders"`},
		{"comma is not a separator", selector{schemas: []string{"silver,gold"}}, `--schema "silver,gold"`},
		{"empty schema", selector{schemas: []string{""}}, `--schema ""`},
		{"blank schema", selector{schemas: []string{"  "}}, `--schema "  "`},
		{"empty table", selector{tables: []string{""}}, `--table ""`},
		{"lone dot", selector{tables: []string{"."}}, `--table "."`},
		{"three parts", selector{tables: []string{"silver.orders.x"}}, `--table "silver.orders.x"`},
		{"one good one bad is still an error", selector{schemas: []string{litSilver, selPlatinum}}, `--schema "platinum"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.sel.selectTables(selectorTables)
			require.Error(t, err)
			assert.Nil(t, got)
			assert.Contains(t, err.Error(), tc.bad)
			assert.Contains(t, err.Error(), "available schemas: Bronze, gold, silver")
			assert.Contains(t, err.Error(), "available tables: Bronze.raw, gold.Events, gold.orders, silver.customers, silver.orders")
		})
	}
	// every bad selector is named, not only the first
	_, err := selector{schemas: []string{"a"}, tables: []string{"b"}}.selectTables(selectorTables)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `--schema "a"`)
	assert.Contains(t, err.Error(), `--table "b"`)

	_, err = selector{schemas: []string{litSilver}}.selectTables(nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the project has no tables")
}

// selectorProject: silver has orders and customers, gold has orders and events; every table is missing in
// UC (a create table each) unless a test sets live tables.
func selectorProject(t *testing.T, extra map[string]string) string {
	t.Helper()
	files := map[string]string{
		pathSilverOrders:              tableYAMLOf(litOrders, litSilver),
		"tables/silver/customers.yml": tableYAMLOf("customers", litSilver),
		"tables/gold/orders.yml":      tableYAMLOf(litOrders, litGold),
		pathGoldEvents:                tableYAMLOf("events", litGold),
	}
	for k, v := range extra {
		files[k] = v
	}
	return newProject(t, projectOpts{
		Catalog: "name: main\nuc_name: dev\nschemas:\n  silver:\n    uc_name: silver\n  gold:\n    uc_name: gold\n",
		Files:   files,
	})
}

func TestSelector_Plan_OnlySelectedTablesAreRead(t *testing.T) {
	selectorProject(t, nil)
	b := useSpy(t, newSpy(nil))

	stdout, stderr, err := executeCmdSplit(cmdPlan, "-t", litDev, flagSchema, "SILVER")
	require.NoError(t, err, stderr)

	assert.Equal(t, []backend.SchemaRef{jsonSilverRef}, b.listed, "gold must not be read at all")
	assert.Contains(t, stdout, "`dev`.`silver`.`orders`")
	assert.Contains(t, stdout, "`dev`.`silver`.`customers`")
	assert.NotContains(t, stdout, "`gold`")
	assert.Contains(t, stdout, "Plan: 2 to add, 0 to change, 0 to destroy.")
}

func TestSelector_Plan_JSONSummaryIsOfTheSelection(t *testing.T) {
	selectorProject(t, nil)
	useSpy(t, newSpy(nil))

	stdout, _, err := executeCmdSplit(cmdPlan, "-t", litDev, flagTable, selGoldOrders, flagTable, selSilverCustomers, flagJSON)
	require.NoError(t, err)

	var plan planJSON
	decodeSingleJSON(t, stdout, &plan)
	assert.Equal(t, 2, plan.Summary.Add)
	assert.Zero(t, plan.Summary.Change)
	assert.Zero(t, plan.Summary.Destroy)
	assert.Len(t, plan.Changes, 2)

	// scope: the two tables in the order of the project (gold before silver), whatever the order of the flags
	const want = `{"tables":[` +
		`{"catalog":"dev","schema":"gold","table":"orders","file":"tables/gold/orders.yml"},` +
		`{"catalog":"dev","schema":"silver","table":"customers","file":"tables/silver/customers.yml"}],"unmatched":[]}`
	assert.Equal(t, want, scopeOf(t, stdout))
	reversed, _, err := executeCmdSplit(cmdPlan, "-t", litDev, flagTable, selSilverCustomers, flagTable, selGoldOrders, flagJSON)
	require.NoError(t, err)
	assert.Equal(t, want, scopeOf(t, reversed), "the order of the flags does not change the scope")

	// apply with the same selection reports the same scope block, byte for byte
	applied, _, err := executeCmdSplit(cmdApply, "-t", litDev, flagAutoApprove, flagTable, selSilverCustomers, flagTable, selGoldOrders, flagJSON)
	require.NoError(t, err)
	assert.Equal(t, want, scopeOf(t, applied))

	// the whole project (no selector) is null; --schema picks its tables, in the case of the project
	all, _, err := executeCmdSplit(cmdPlan, "-t", litDev, flagJSON)
	require.NoError(t, err)
	assert.Equal(t, scopeAllJSON, scopeOf(t, all))
	bySchema, _, err := executeCmdSplit(cmdPlan, "-t", litDev, flagSchema, "SILVER", flagJSON)
	require.NoError(t, err)
	assert.Equal(t, `{"tables":[`+
		`{"catalog":"dev","schema":"silver","table":"customers","file":"tables/silver/customers.yml"},`+
		`{"catalog":"dev","schema":"silver","table":"orders","file":"tables/silver/orders.yml"}],"unmatched":[]}`, scopeOf(t, bySchema))

	// a bare table name picks it in every schema, once each; a union with --schema has no duplicates
	bare, _, err := executeCmdSplit(cmdPlan, "-t", litDev, flagTable, litOrders, flagSchema, litSilver, flagJSON)
	require.NoError(t, err)
	assert.Equal(t, 3, strings.Count(scopeOf(t, bare), `"table"`), "gold.orders, silver.customers, silver.orders")

	// UC names: a schema with another uc_name is named so in scope, as in changes; the file does not follow uc_name
	require.NoError(t, os.WriteFile(pathCatalogMain, []byte("name: main\nuc_name: dev\nschemas:\n  silver:\n    uc_name: silver_uc\n  gold:\n    uc_name: gold\n"), 0o644))
	renamed, _, err := executeCmdSplit(cmdPlan, "-t", litDev, flagTable, selSilverCustomers, flagJSON)
	require.NoError(t, err)
	assert.Equal(t, `{"tables":[{"catalog":"dev","schema":"silver_uc","table":"customers","file":"tables/silver/customers.yml"}],"unmatched":[]}`, scopeOf(t, renamed))
	assert.Contains(t, renamed, `"schema":"silver_uc","table":"customers","path":"dev.silver_uc.customers"`, "the same names as in changes")
}

func TestSelector_Plan_DetailedExitcodeIgnoresOtherTables(t *testing.T) {
	selectorProject(t, nil)
	b := newSpy(nil)
	// silver.orders is up to date; every other table is missing in UC and would be created
	b.SetFixture(jsonSilverRef, []*backend.LiveTable{liveOrders("id")})
	useSpy(t, b)

	stdout, _, err := executeCmdSplit(cmdPlan, "-t", litDev, flagTable, selSilverOrders, flagDetailedExitcode)
	require.NoError(t, err)
	assert.Equal(t, 0, codeOf(err))
	assert.Contains(t, stdout, "No changes")

	_, _, err = executeCmdSplit(cmdPlan, "-t", litDev, flagTable, selGoldOrders, flagDetailedExitcode)
	assert.Equal(t, 2, codeOf(err))
}

func TestSelector_Apply_OnlySelectedTablesAreApplied(t *testing.T) {
	selectorProject(t, nil)
	b := useSpy(t, newSpy(nil))

	stdout, stderr, err := executeCmdSplit(cmdApply, "-t", litDev, flagAutoApprove, flagTable, litOrders)
	require.NoError(t, err, stderr)

	require.Len(t, b.sqls, 2, "orders in silver and in gold, nothing else")
	assert.Contains(t, b.sqls[0], "`dev`.`gold`.`orders`") // plan order: schemas are sorted, gold first
	assert.Contains(t, b.sqls[1], "`dev`.`silver`.`orders`")
	assert.Contains(t, stdout, "[2/2] applied in ")
	assert.ElementsMatch(t, []backend.SchemaRef{jsonSilverRef, goldRef}, b.listed)
}

func TestSelector_Apply_JSONTotalsAreOfTheSelection(t *testing.T) {
	selectorProject(t, nil)
	useSpy(t, newSpy(nil))

	stdout, _, err := executeCmdSplit(cmdApply, "-t", litDev, flagAutoApprove, flagJSON, flagTable, "gold.events")
	require.NoError(t, err)

	var res applyJSON
	decodeSingleJSON(t, stdout, &res)
	assert.Equal(t, 1, res.Total)
	assert.Equal(t, 1, res.Applied)
	assert.Zero(t, res.Skipped)
	assert.Empty(t, res.Aborted)
	assert.Equal(t, `{"tables":[{"catalog":"dev","schema":"gold","table":"events","file":"tables/gold/events.yml"}],"unmatched":[]}`, scopeOf(t, stdout))
}

// A table with drop: true is a table of the YAML like any other: it is selected by name, and
// its drop is planned only when it is selected. A destructive change outside of the selection neither
// asks for confirmation nor runs.
func TestSelector_DropTrueTables(t *testing.T) {
	setup := func(t *testing.T) *spyBackend {
		selectorProject(t, map[string]string{
			"tables/silver/legacy.yml": "name: legacy\nschema: silver\ndrop: true\n",
			"tables/gold/old.yml":      "name: old\nschema: gold\ndrop: true\n",
		})
		b := newSpy(nil)
		b.SetFixture(jsonSilverRef, []*backend.LiveTable{
			liveOrders("id"), backendtest.Live("dev", litSilver, "customers", backendtest.Col("id", "BIGINT")),
			backendtest.Live("dev", litSilver, "legacy", backendtest.Col("id", "BIGINT")),
		})
		b.SetFixture(goldRef, []*backend.LiveTable{
			backendtest.Live("dev", "gold", litOrders, backendtest.Col("id", "BIGINT")),
			backendtest.Live("dev", "gold", "events", backendtest.Col("id", "BIGINT")),
			backendtest.Live("dev", "gold", "old", backendtest.Col("id", "BIGINT")),
		})
		return useSpy(t, b)
	}

	t.Run("the schema of the drop is selected", func(t *testing.T) {
		b := setup(t)
		_, stderr, err := executeCmdSplit(cmdApply, "-t", litDev, flagAutoApprove, flagSchema, litSilver)
		require.NoError(t, err, stderr)
		assert.Equal(t, []string{"DROP TABLE IF EXISTS `dev`.`silver`.`legacy`"}, b.sqls)
	})
	t.Run("the table itself is selected", func(t *testing.T) {
		b := setup(t)
		_, _, err := executeCmdSplit(cmdApply, "-t", litDev, flagAutoApprove, flagTable, "gold.old")
		require.NoError(t, err)
		assert.Equal(t, []string{"DROP TABLE IF EXISTS `dev`.`gold`.`old`"}, b.sqls)
	})
	t.Run("a drop: true table is in the scope, with or without a live counterpart", func(t *testing.T) {
		setup(t)
		stdout, _, err := executeCmdSplit(cmdPlan, "-t", litDev, flagTable, "gold.old", flagTable, "silver.legacy", flagJSON)
		require.NoError(t, err)
		assert.Equal(t, `{"tables":[{"catalog":"dev","schema":"gold","table":"old","file":"tables/gold/old.yml"},`+
			`{"catalog":"dev","schema":"silver","table":"legacy","file":"tables/silver/legacy.yml"}],"unmatched":[]}`, scopeOf(t, stdout))

		// already dropped in UC: no change, the table stays in the scope
		b := newSpy(nil)
		b.SetFixture(goldRef, []*backend.LiveTable{})
		useSpy(t, b)
		stdout, _, err = executeCmdSplit(cmdPlan, "-t", litDev, flagTable, "gold.old", flagJSON)
		require.NoError(t, err)
		assert.Contains(t, stdout, `"changes":[]`)
		assert.Equal(t, `{"tables":[{"catalog":"dev","schema":"gold","table":"old","file":"tables/gold/old.yml"}],"unmatched":[]}`, scopeOf(t, stdout))
	})
	t.Run("another table of the schema is selected: no drop, no prompt", func(t *testing.T) {
		b := setup(t)
		useStdin(t, "") // a prompt would fail with "no input"
		stdout, stderr, err := executeCmdSplit(cmdApply, "-t", litDev, flagTable, selSilverOrders)
		require.NoError(t, err, stderr)
		assert.Empty(t, b.sqls)
		assert.Contains(t, stdout, "No changes")
		assert.NotContains(t, stdout+stderr, "Type 'yes'")

		// --json: no changes, and the selected table is still in the scope
		jsonOut, _, err := executeCmdSplit(cmdApply, "-t", litDev, flagTable, selSilverOrders, flagJSON)
		require.NoError(t, err)
		assert.Contains(t, jsonOut, `"total":0,`)
		assert.Equal(t, `{"tables":[{"catalog":"dev","schema":"silver","table":"orders","file":"tables/silver/orders.yml"}],"unmatched":[]}`, scopeOf(t, jsonOut))
	})
	t.Run("plan with the other schema shows no destroy", func(t *testing.T) {
		setup(t)
		stdout, _, err := executeCmdSplit(cmdPlan, "-t", litDev, flagSchema, litGold, flagJSON)
		require.NoError(t, err)
		var plan planJSON
		decodeSingleJSON(t, stdout, &plan)
		assert.Equal(t, 1, plan.Summary.Destroy, "gold.old only")
	})
}

// rename_from: the table is named by its name in the YAML; the old name selects nothing.
func TestSelector_RenameFromUsesNewName(t *testing.T) {
	selectorProject(t, map[string]string{
		pathSilverOrders: "name: orders_v2\nschema: silver\nrename_from: orders\ncolumns:\n  - name: id\n    type: BIGINT\n",
	})
	b := newSpy(nil)
	b.SetFixture(jsonSilverRef, []*backend.LiveTable{liveOrders("id")})
	useSpy(t, b)

	stdout, stderr, err := executeCmdSplit(cmdPlan, "-t", litDev, flagTable, "silver.orders_v2")
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "rename table")

	jsonOut, _, err := executeCmdSplit(cmdPlan, "-t", litDev, flagTable, "silver.orders_v2", flagJSON)
	require.NoError(t, err)
	assert.Equal(t, `{"tables":[{"catalog":"dev","schema":"silver","table":"orders_v2","file":"tables/silver/orders.yml"}],"unmatched":[]}`,
		scopeOf(t, jsonOut), "the new name, the file of the table")

	_, _, err = executeCmdSplit(cmdPlan, "-t", litDev, flagTable, selSilverOrders)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `--table "silver.orders"`)
}

// An unknown selector fails before UC is touched (not even a connection), code 1, with the list of
// what is available.
func TestSelector_Unknown_FailsBeforeBackend(t *testing.T) {
	for _, cmdName := range []string{cmdPlan, cmdApply} {
		for _, args := range [][]string{{flagSchema, selPlatinum}, {flagTable, "silver.nope"}, {flagTable, ""}, {flagSchema, "silver,gold"}} {
			t.Run(cmdName+" "+args[0]+" "+args[1], func(t *testing.T) {
				selectorProject(t, nil)
				b := useSpy(t, newSpy(nil).forbid(t))

				cmdLine := []string{cmdName, "-t", litDev}
				if cmdName == cmdApply {
					cmdLine = append(cmdLine, flagAutoApprove)
				}
				stdout, stderr, err := executeCmdSplit(append(cmdLine, args...)...)
				require.Error(t, err)
				assert.Equal(t, 1, codeOf(err))
				assert.Empty(t, stdout)
				assert.Contains(t, err.Error(), "unknown selector: --"+args[0][2:]+" "+quoted(args[1]))
				assert.Contains(t, err.Error(), "available schemas: gold, silver")
				assert.Contains(t, err.Error(), "available tables: gold.events, gold.orders, silver.customers, silver.orders")
				assert.NotContains(t, stderr, "Plan:")
				b.assertUntouched(t)
			})
		}
	}
}

// The selectors narrow the diff, not the validation: a broken table outside the selection still fails.
func TestSelector_ValidatesWholeProject(t *testing.T) {
	selectorProject(t, map[string]string{
		pathGoldEvents: "name: events\nschema: gold\ncolumns:\n  - name: id\n    type: BIGINT\n  - name: id\n    type: STRING\n",
	})
	b := useSpy(t, newSpy(nil).forbid(t))

	_, _, err := executeCmdSplit(cmdPlan, "-t", litDev, flagSchema, litSilver)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "local validation failed")
	b.assertUntouched(t)
}

func TestSelector_FlagsAreRepeatableAndNotShared(t *testing.T) {
	// the values of one call must not leak into the next one (a fresh command tree per call)
	selectorProject(t, nil)
	b := useSpy(t, newSpy(nil))
	_, _, err := executeCmdSplit(cmdPlan, "-t", litDev, flagSchema, litSilver)
	require.NoError(t, err)
	_, _, err = executeCmdSplit(cmdPlan, "-t", litDev)
	require.NoError(t, err)
	assert.Len(t, b.listed, 3, "silver once, then silver and gold: the second call has no selector")
}

func quoted(s string) string { return `"` + s + `"` }

// --- --files-from ---

const (
	ffHint = "warning: none of the %d paths in the file list is a file of the project: paths must be relative to the project root " +
		"(when the project is in a subdirectory of the repository, use git diff --relative)"
	ffNoTables     = "--files-from: no tables selected; nothing is compared"
	ffAllTables    = "--files-from: comparing all 4 tables"
	ffWholeWarning = "warning: %s is in the file list: comparing the whole project"
	ffNoTableWarn  = "warning: %s is in the file list but defines no table"
	ffOnlyYML      = " (only *.yml files are read)"
	pathSilverTypo = "tables/silver/typo.yml"
	listFile       = "list.txt"
	pathGoldEvents = "tables/gold/events.yml"
	pathTypoA      = "tables/x/a.yaml"
	pathTypoB      = "tables/x/b.yml"
	tblSilverOrd   = "silver/orders"
	ffOneOfFour    = "--files-from: comparing 1 of 4 tables"
	ffCombined     = "--files-from cannot be combined with --schema or --table"
	nulBytes       = "a\x00b"
	scopeNone      = `{"tables":[],"unmatched":[]}`
)

// listScope is the scope block of a --files-from run: tables as "schema/name" (nil = null, the whole project).
func listScope(tables []string, unmatched ...string) string {
	tj := "null"
	if tables != nil {
		items := make([]string, 0, len(tables))
		for _, tb := range tables {
			sn := strings.SplitN(tb, "/", 2)
			items = append(items, `{"catalog":"dev","schema":"`+sn[0]+`","table":"`+sn[1]+`","file":"tables/`+tb+`.yml"}`)
		}
		tj = "[" + strings.Join(items, ",") + "]"
	}
	um := make([]string, 0, len(unmatched))
	for _, u := range unmatched {
		um = append(um, quoted(strings.ReplaceAll(u, "\t", `\t`)))
	}
	return `{"tables":` + tj + `,"unmatched":[` + strings.Join(um, ",") + `]}`
}

// runFilesFrom writes list as list.txt in the project root (the working directory) and runs args with --files-from list.txt.
func runFilesFrom(t *testing.T, list string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	require.NoError(t, os.WriteFile(listFile, []byte(list), 0o644))
	return executeCmdSplit(append(args, argFilesFrom, listFile)...)
}

// warningLines are the lines of stderr that start with "warning:".
func warningLines(stderr string) []string {
	var out []string
	for _, l := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(l, "warning:") {
			out = append(out, l)
		}
	}
	return out
}

// The classification of a list, end to end: which tables are compared, the warnings, the summary line on
// stderr, the scope in plan --json and in apply --json (the same block), and which schemas UC was asked for.
func TestFilesFrom_Selection(t *testing.T) {
	silverOnly := []backend.SchemaRef{jsonSilverRef}
	cases := []struct {
		name     string
		list     string // {root} is the absolute path of the project
		summary  string
		warns    []string
		tables   []string // "schema/name", nil = the whole project (null)
		unmatch  []string
		listed   []backend.SchemaRef // nil: UC must not be touched at all
		changes  int                 // creates planned (one per compared table)
		anyOrder bool
	}{
		{name: "one table file", list: pathSilverOrders + "\n", summary: ffOneOfFour,
			tables: []string{tblSilverOrd}, listed: silverOnly, changes: 1},
		{name: "project order, not list order", list: "tables/silver/customers.yml\ntables/gold/orders.yml\n", summary: "--files-from: comparing 2 of 4 tables",
			tables: []string{"gold/orders", "silver/customers"}, listed: []backend.SchemaRef{goldRef, jsonSilverRef}, changes: 2, anyOrder: true},
		{name: "BOM, CRLF, backslashes, ./, //, duplicates, blank lines",
			list:    "\xEF\xBB\xBF.\\tables\\silver\\orders.yml\r\n./tables//silver/orders.yml\r\n\r\n  \r\n\t\r\ntables/silver/orders.yml\n" + pathSilverOrders,
			summary: ffOneOfFour, tables: []string{tblSilverOrd}, listed: silverOnly, changes: 1},
		{name: "absolute path inside the project", list: "{root}/" + pathSilverOrders + "\n", summary: ffOneOfFour,
			tables: []string{tblSilverOrd}, listed: silverOnly, changes: 1},
		{name: "a table and a file outside the project: no hint", list: "docs/a.md\n" + pathSilverOrders + "\n", summary: ffOneOfFour,
			tables: []string{tblSilverOrd}, listed: silverOnly, changes: 1},
		{name: "README and non-YAML in tables_dir are ignored silently, and they are project paths (no hint)",
			list: "tables/README.md\ntables/silver/notes.txt\ntables/silver/orders.yml.bak\n", summary: ffNoTables, tables: []string{}},

		{name: "ucat.yml: the whole project", list: "ucat.yml\n", summary: ffAllTables, warns: []string{fmt.Sprintf(ffWholeWarning, "ucat.yml")},
			listed: []backend.SchemaRef{goldRef, jsonSilverRef}, changes: 4, anyOrder: true},
		{name: "catalogs, targets at any depth and extension: one warning, for the first global file",
			list:    "tables/silver/orders.yml\ncatalogs/sub/x.txt\nucat.yml\ntargets/README.md\n",
			summary: ffAllTables, warns: []string{fmt.Sprintf(ffWholeWarning, "catalogs/sub/x.txt")}, listed: []backend.SchemaRef{goldRef, jsonSilverRef}, changes: 4, anyOrder: true},
		{name: "a target of another environment is global too", list: "targets/prod.yml\n", summary: ffAllTables,
			warns: []string{fmt.Sprintf(ffWholeWarning, "targets/prod.yml")}, listed: []backend.SchemaRef{goldRef, jsonSilverRef}, changes: 4, anyOrder: true},
		{name: "global file and a file without a table: tables null, unmatched filled", list: "ucat.yml\n" + pathSilverTypo + "\n", summary: ffAllTables,
			warns:   []string{fmt.Sprintf(ffWholeWarning, "ucat.yml"), fmt.Sprintf(ffNoTableWarn, pathSilverTypo)},
			unmatch: []string{pathSilverTypo}, listed: []backend.SchemaRef{goldRef, jsonSilverRef}, changes: 4, anyOrder: true},

		{name: "a YAML file without a table", list: pathSilverTypo + "\n", summary: ffNoTables,
			warns: []string{fmt.Sprintf(ffNoTableWarn, pathSilverTypo)}, tables: []string{}, unmatch: []string{pathSilverTypo}},
		{name: "a typo next to a table: the table is compared, the typo is reported",
			list: pathSilverTypo + "\n" + pathSilverOrders + "\n", summary: ffOneOfFour,
			warns: []string{fmt.Sprintf(ffNoTableWarn, pathSilverTypo)}, tables: []string{tblSilverOrd}, unmatch: []string{pathSilverTypo}, listed: silverOnly, changes: 1},
		{name: ".yaml and .YML get the extension hint, one warning per path, in list order",
			list:    "tables/silver/a.yaml\ntables/gold/typo.yml\ntables/gold/B.YML\ntables/silver/a.yaml\n./tables/gold/typo.yml\n",
			summary: ffNoTables,
			warns: []string{fmt.Sprintf(ffNoTableWarn, "tables/silver/a.yaml") + ffOnlyYML, fmt.Sprintf(ffNoTableWarn, "tables/gold/typo.yml"),
				fmt.Sprintf(ffNoTableWarn, "tables/gold/B.YML") + ffOnlyYML},
			tables: []string{}, unmatch: []string{"tables/silver/a.yaml", "tables/gold/typo.yml", "tables/gold/B.YML"}},
		{name: "trailing space after an existing table file: not that table, extension hint", list: pathSilverOrders + " \n", summary: ffNoTables,
			warns: []string{fmt.Sprintf(ffNoTableWarn, pathSilverOrders+" ") + ffOnlyYML}, tables: []string{}, unmatch: []string{pathSilverOrders + " "}},
		{name: "trailing tab after a missing file, next to a table", list: "tables/silver/new.yml\t\n" + pathSilverOrders + "\n", summary: ffOneOfFour,
			warns: []string{fmt.Sprintf(ffNoTableWarn, "tables/silver/new.yml\t") + ffOnlyYML}, tables: []string{tblSilverOrd}, unmatch: []string{"tables/silver/new.yml\t"}, listed: silverOnly, changes: 1},
		// Mutation caught: dropping the PathOther branch in newFileSelection (the line would only count in the
		// "none of the paths" hint, no warning, not in scope.unmatched), or the line being trimmed and selected.
		{name: "leading space before an existing table file, alone: warning, unmatched, never selected, no hint", list: " " + pathSilverOrders + "\n", summary: ffNoTables,
			warns: []string{fmt.Sprintf(ffNoTableWarn, " "+pathSilverOrders) + ffOnlyYML}, tables: []string{}, unmatch: []string{" " + pathSilverOrders}},
		{name: "leading tab before a missing file, next to a table", list: "\ttables/silver/new.yml\n" + pathSilverOrders + "\n", summary: ffOneOfFour,
			warns: []string{fmt.Sprintf(ffNoTableWarn, "\ttables/silver/new.yml") + ffOnlyYML}, tables: []string{tblSilverOrd}, unmatch: []string{"\ttables/silver/new.yml"}, listed: silverOnly, changes: 1},
		{name: "the file of an existing table in another letter case is not that table", list: "tables/silver/Orders.yml\n", summary: ffNoTables,
			warns: []string{fmt.Sprintf(ffNoTableWarn, "tables/silver/Orders.yml")}, tables: []string{}, unmatch: []string{"tables/silver/Orders.yml"}},

		{name: "nothing is a project file", list: "docs/a.md\n../x.yml\n/etc/passwd\n", summary: ffNoTables,
			warns: []string{fmt.Sprintf(ffHint, 3)}, tables: []string{}},
		{name: "a path from the repository root", list: "proj/" + pathSilverOrders + "\n", summary: ffNoTables,
			warns: []string{fmt.Sprintf(ffHint, 1)}, tables: []string{}},
		{name: "a name that only starts like tables_dir", list: "tablesx/silver/orders.yml\n", summary: ffNoTables,
			warns: []string{fmt.Sprintf(ffHint, 1)}, tables: []string{}},
		{name: "ucat.yaml is not the project file", list: "ucat.yaml\n", summary: ffNoTables,
			warns: []string{fmt.Sprintf(ffHint, 1)}, tables: []string{}},
		{name: "N counts the non-blank lines of the list", list: "docs/a.md\n\ndocs/a.md\n\n docs/b.md\n", summary: ffNoTables,
			warns: []string{fmt.Sprintf(ffHint, 3)}, tables: []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := selectorProject(t, nil)
			list := strings.ReplaceAll(tc.list, "{root}", filepath.ToSlash(dir))
			wantScope := listScope(tc.tables, tc.unmatch...)

			b := useSpy(t, newSpy(nil))
			stdout, stderr, err := runFilesFrom(t, list, cmdPlan, "-t", litDev, flagJSON)
			require.NoError(t, err, stderr)
			assert.Equal(t, 0, codeOf(err))
			assert.Equal(t, wantScope, scopeOf(t, stdout), "plan scope")
			assert.Equal(t, tc.changes, strings.Count(stdout, `"op":"create_table"`), "a create per compared table: %s", stdout)
			assert.Equal(t, 1, strings.Count(stderr, "--files-from: "), "one summary line: %s", stderr)
			assert.Contains(t, strings.Split(stderr, "\n"), tc.summary, "the summary line is a plain line, not a warning")
			assert.NotContains(t, stderr, "warning: --files-from")
			assert.Equal(t, tc.warns, warningLines(stderr), "the warnings, in order")
			assertListed(t, b, tc.listed, tc.anyOrder)

			// apply gets the same scope, warnings and summary
			b = useSpy(t, newSpy(nil))
			stdout, stderr, err = runFilesFrom(t, list, cmdApply, "-t", litDev, flagAutoApprove, flagJSON)
			require.NoError(t, err, stderr)
			assert.Equal(t, wantScope, scopeOf(t, stdout), "apply scope is the plan scope")
			assert.Contains(t, strings.Split(stderr, "\n"), tc.summary)
			assert.Equal(t, tc.warns, warningLines(stderr))
			assertListed(t, b, tc.listed, tc.anyOrder)
			assert.Len(t, b.sqls, tc.changes, "only the compared tables are applied")
			if tc.listed == nil {
				b.assertUntouched(t) // no connection at all, not even a factory call
			}
		})
	}
}

func assertListed(t *testing.T, b *spyBackend, want []backend.SchemaRef, anyOrder bool) {
	t.Helper()
	if want == nil {
		assert.Empty(t, b.listed)
		return
	}
	if anyOrder {
		assert.ElementsMatch(t, want, b.listed)
		return
	}
	assert.Equal(t, want, b.listed)
}

// The text of a run with a list: only the listed tables are planned and applied, and the other
// tables are not read from UC (their schema is not listed).
func TestFilesFrom_OnlyListedTablesAreComparedAndApplied(t *testing.T) {
	selectorProject(t, nil)
	b := useSpy(t, newSpy(nil))
	stdout, stderr, err := runFilesFrom(t, pathSilverOrders+"\n", cmdPlan, "-t", litDev)
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "`dev`.`silver`.`orders`")
	assert.NotContains(t, stdout, "customers")
	assert.NotContains(t, stdout, "`gold`")
	assert.Contains(t, stdout, "Plan: 1 to add, 0 to change, 0 to destroy.")
	assert.Equal(t, ffOneOfFour+"\n", stderr)
	assert.Equal(t, []backend.SchemaRef{jsonSilverRef}, b.listed)

	b = useSpy(t, newSpy(nil))
	stdout, stderr, err = runFilesFrom(t, pathSilverOrders+"\n", cmdApply, "-t", litDev, flagAutoApprove)
	require.NoError(t, err, stderr)
	require.Len(t, b.sqls, 1)
	assert.Contains(t, b.sqls[0], "`dev`.`silver`.`orders`")
	assert.Contains(t, stdout, "[1/1] applied in ")

	// without the flag: no summary line, the whole project
	b = useSpy(t, newSpy(nil))
	_, stderr, err = executeCmdSplit(cmdPlan, "-t", litDev)
	require.NoError(t, err)
	assert.NotContains(t, stderr, "--files-from")
	assert.Len(t, b.listed, 2)
}

// A global file makes the plan the same as without the flag (apart from the warning and the summary).
func TestFilesFrom_GlobalFileIsTheFullPlan(t *testing.T) {
	selectorProject(t, nil)
	useSpy(t, newSpy(nil))
	full, _, err := executeCmdSplit(cmdPlan, "-t", litDev, flagJSON)
	require.NoError(t, err)
	useSpy(t, newSpy(nil))
	listed, _, err := runFilesFrom(t, "ucat.yml\n", cmdPlan, "-t", litDev, flagJSON)
	require.NoError(t, err)
	assert.Equal(t, full, listed)
}

// drop: true tables and tables with rename_from are picked by their own file (the new name), like --table.
func TestFilesFrom_DropAndRename(t *testing.T) {
	selectorProject(t, map[string]string{
		"tables/silver/legacy.yml": "name: legacy\nschema: silver\ndrop: true\n",
		pathSilverOrders:           "name: orders_v2\nschema: silver\nrename_from: orders\ncolumns:\n  - name: id\n    type: BIGINT\n",
	})
	setup := func(t *testing.T) *spyBackend {
		b := newSpy(nil)
		b.SetFixture(jsonSilverRef, []*backend.LiveTable{
			liveOrders("id"), backendtest.Live("dev", litSilver, "customers", backendtest.Col("id", "BIGINT")),
			backendtest.Live("dev", litSilver, "legacy", backendtest.Col("id", "BIGINT")),
		})
		return useSpy(t, b)
	}

	b := setup(t)
	_, stderr, err := runFilesFrom(t, "tables/silver/legacy.yml\n", cmdApply, "-t", litDev, flagAutoApprove)
	require.NoError(t, err, stderr)
	assert.Equal(t, []string{"DROP TABLE IF EXISTS `dev`.`silver`.`legacy`"}, b.sqls, "only the drop; the rename is not in the list")

	setup(t)
	stdout, stderr, err := runFilesFrom(t, pathSilverOrders+"\n", cmdPlan, "-t", litDev, flagJSON)
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, `"op":"rename_table"`)
	assert.NotContains(t, stdout, "drop_table")
	assert.Equal(t, `{"tables":[{"catalog":"dev","schema":"silver","table":"orders_v2","file":"tables/silver/orders.yml"}],"unmatched":[]}`, scopeOf(t, stdout), "the new name, the file of the table")
}

// An empty list compares nothing and never reaches UC: the backend factory is not even called (a call
// would be a connection). The project is still loaded and validated, exit code 0 in every mode.
func TestFilesFrom_EmptyList_NoUCCalls(t *testing.T) {
	const noChanges = "No changes. Infrastructure is up-to-date."
	for _, list := range []string{"", "\n\n", " \t \r\n\r\n", "\xEF\xBB\xBF", "\xEF\xBB\xBF\r\n"} {
		for _, args := range [][]string{
			{cmdPlan, "-t", litDev},
			{cmdPlan, "-t", litDev, flagDetailedExitcode},
			{cmdPlan, "-t", litDev, flagJSON, flagDetailedExitcode},
			{cmdApply, "-t", litDev}, // no --auto-approve: nothing to confirm
			{cmdApply, "-t", litDev, flagAutoApprove},
		} {
			t.Run(fmt.Sprintf("%q %v", list, args), func(t *testing.T) {
				selectorProject(t, nil)
				b := useSpy(t, newSpy(nil).forbid(t))
				useStdin(t, "") // a prompt would fail with "no input"
				stdout, stderr, err := runFilesFrom(t, list, args...)
				require.NoError(t, err, stderr)
				assert.Equal(t, 0, codeOf(err), "also with --detailed-exitcode: nothing is compared, so nothing differs")
				b.assertUntouched(t) // the proof: no factory call, no ListTables, no ApplyChange, no CheckWarehouse
				assert.Equal(t, ffNoTables+"\n", stderr, "the summary line and nothing else: no warnings")
				if args[len(args)-1] == flagJSON || args[len(args)-2] == flagJSON {
					assert.Equal(t, scopeNone, scopeOf(t, stdout), "[] not null: the selection is empty, not the whole project")
					assert.Contains(t, stdout, `"changes":[]`)
				} else {
					assert.Contains(t, stdout, noChanges)
				}
			})
		}
	}
	// apply --json: one document, totals zero, the scope block of an empty selection
	selectorProject(t, nil)
	b := useSpy(t, newSpy(nil).forbid(t))
	stdout, _, err := runFilesFrom(t, "", cmdApply, "-t", litDev, flagAutoApprove, flagJSON)
	require.NoError(t, err)
	assert.Equal(t, `{"schema_version":1,"total":0,"applied":0,"skipped":0,"applied_steps":[],"failures":[],"scope":{"tables":[],"unmatched":[]}}`+"\n", stdout)
	b.assertUntouched(t)
	// stdin: the same, and the empty stdin is read to its end
	in := strings.NewReader("")
	useStdinReader(t, in)
	stdout, _, err = executeCmdSplit(cmdPlan, "-t", litDev, argFilesFrom, "-", flagJSON)
	require.NoError(t, err)
	assert.Equal(t, scopeNone, scopeOf(t, stdout))
	b.assertUntouched(t)
}

// The whole project is validated even when the list selects nothing (and when it selects something).
func TestFilesFrom_ValidatesWholeProject(t *testing.T) {
	for _, bad := range map[string]string{
		"duplicate column": "name: events\nschema: gold\ncolumns:\n  - name: id\n    type: BIGINT\n  - name: id\n    type: STRING\n",
		"broken yaml":      brokenYAML,
	} {
		for _, list := range []string{"", pathSilverOrders + "\n", "ucat.yml\n"} {
			t.Run(fmt.Sprintf("%.10q list %q", bad, list), func(t *testing.T) {
				selectorProject(t, map[string]string{pathGoldEvents: bad})
				b := useSpy(t, newSpy(nil).forbid(t))
				stdout, stderr, err := runFilesFrom(t, list, cmdPlan, "-t", litDev, flagJSON)
				require.Error(t, err, stderr)
				assert.Equal(t, 1, codeOf(err))
				assert.Empty(t, stdout)
				b.assertUntouched(t)
			})
		}
	}
}

// The combinations and the input are checked before -t is required (these commands have no -t) and before
// anything touches UC; exit code 1, nothing on stdout (no JSON).
func TestFilesFrom_Errors(t *testing.T) {
	const quoteErr = "the path starts with a quote (git quotes file names with special characters)"
	nulErr := "is not UTF-8 text (it contains NUL bytes"
	cases := []struct {
		name  string
		list  string // content of list.txt; empty and noFile: not written
		tty   bool
		stdin string
		args  []string
		want  string
	}{
		{name: "plan with --schema", args: []string{cmdPlan, argFilesFrom, listFile, flagSchema, litSilver}, want: ffCombined},
		{name: "plan with --table", args: []string{cmdPlan, argFilesFrom, listFile, flagTable, selSilverOrders}, want: ffCombined},
		{name: "apply with --table", args: []string{cmdApply, flagAutoApprove, argFilesFrom, listFile, flagTable, selSilverOrders}, want: ffCombined},
		{name: "the combination wins over a missing file", args: []string{cmdPlan, argFilesFrom, "nofile.txt", flagSchema, litSilver, "-t", litDev}, want: "--files-from cannot be combined"},
		{name: "empty path", args: []string{cmdPlan, argFilesFrom, ""}, want: "--files-from needs a file path, or - to read the list from stdin"},
		{name: "empty path with -t", args: []string{cmdApply, "-t", litDev, argFilesFrom, ""}, want: "--files-from needs a file path"},
		{name: "apply from stdin needs --auto-approve", stdin: pathSilverOrders + "\n", args: []string{cmdApply, argFilesFrom, "-"}, want: "apply --files-from - needs --auto-approve"},
		{name: "apply from stdin needs --auto-approve, with -t and a plan without destructive changes", stdin: pathSilverOrders + "\n", args: []string{cmdApply, "-t", litDev, argFilesFrom, "-"}, want: "apply --files-from - needs --auto-approve"},
		{name: "plan from a terminal", tty: true, args: []string{cmdPlan, argFilesFrom, "-"}, want: "--files-from -: stdin is a terminal; pipe the list in, for example: git diff --name-only --relative | ucat plan -t dev --files-from -"},
		{name: "apply from a terminal", tty: true, args: []string{cmdApply, flagAutoApprove, argFilesFrom, "-"}, want: "--files-from -: stdin is a terminal; pipe the list in, for example: git diff --name-only --relative | ucat apply -t dev --files-from - --auto-approve"},
		{name: "a missing file", args: []string{cmdPlan, "-t", litDev, argFilesFrom, "nofile.txt"}, want: `failed to read the file list "nofile.txt"`},
		{name: "a directory instead of a file", args: []string{cmdPlan, "-t", litDev, argFilesFrom, litTables}, want: `failed to read the file list "` + litTables + `"`},
		{name: "quoted line", list: "\"tables/silver/ü.yml\"\n", args: []string{cmdPlan, "-t", litDev, flagJSON}, want: `the file list "list.txt", line 1: ` + quoteErr},
		{name: "quoted line, second line, after a blank one", list: pathSilverOrders + "\n\n\"x\"\n", args: []string{cmdApply, "-t", litDev, flagAutoApprove}, want: `line 3: ` + quoteErr},
		{name: "quoted line from stdin", stdin: "\"x\"\n", args: []string{cmdPlan, "-t", litDev, argFilesFrom, "-"}, want: `the file list stdin, line 1: ` + quoteErr},
		{name: "UTF-16 with BOM", list: "\xff\xfet\x00a\x00b\x00l\x00e\x00s\x00\n\x00", args: []string{cmdPlan, "-t", litDev}, want: nulErr},
		{name: "NUL in the middle", list: nulBytes, args: []string{cmdApply, "-t", litDev, flagAutoApprove}, want: "the file list \"list.txt\" " + nulErr},
		{name: "NUL from stdin", stdin: nulBytes, args: []string{cmdPlan, "-t", litDev, argFilesFrom, "-"}, want: "the file list stdin " + nulErr},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			selectorProject(t, nil)
			b := useSpy(t, newSpy(nil).forbid(t))
			useTTY(t, tc.tty)
			useStdin(t, tc.stdin)
			if tc.list != "" {
				require.NoError(t, os.WriteFile(listFile, []byte(tc.list), 0o644))
			} else {
				require.NoError(t, os.WriteFile(listFile, nil, 0o644))
			}
			args := tc.args
			if tc.list != "" && !strings.Contains(strings.Join(args, " "), argFilesFrom) {
				args = append(append([]string{}, args...), argFilesFrom, listFile)
			}
			stdout, stderr, err := executeCmdSplit(args...)
			require.Error(t, err)
			assert.Equal(t, 1, codeOf(err))
			assert.Contains(t, err.Error(), tc.want)
			assert.Empty(t, stdout, "no JSON, no plan on stdout")
			assert.NotContains(t, stderr, "-t is required", "checked before requireTarget")
			assert.NotContains(t, stderr, "--files-from: comparing")
			b.assertUntouched(t)
		})
	}

	// a stdin that cannot be read
	selectorProject(t, nil)
	b := useSpy(t, newSpy(nil).forbid(t))
	useStdinReader(t, iotest.ErrReader(errors.New("pipe broke")))
	_, _, err := executeCmdSplit(cmdPlan, "-t", litDev, argFilesFrom, "-")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read the file list from stdin: ")
	assert.Contains(t, err.Error(), "pipe broke")
	b.assertUntouched(t)
}

// "-" is accepted when stdin is not a terminal (the test double says so) and the same input is refused on
// a terminal. The list is read to its end.
func TestFilesFrom_Stdin(t *testing.T) {
	selectorProject(t, nil)
	b := useSpy(t, newSpy(nil))
	in := strings.NewReader("tables/gold/events.yml\r\ntables/silver/orders.yml\r\n")
	useStdinReader(t, in)
	stdout, stderr, err := executeCmdSplit(cmdPlan, "-t", litDev, argFilesFrom, "-", flagJSON)
	require.NoError(t, err, stderr)
	assert.Equal(t, listScope([]string{"gold/events", tblSilverOrd}), scopeOf(t, stdout))
	assert.Zero(t, in.Len(), "the whole list is consumed")
	assert.Len(t, b.listed, 2)

	b = useSpy(t, newSpy(nil))
	useStdin(t, "tables/gold/events.yml\n")
	_, stderr, err = executeCmdSplit(cmdApply, "-t", litDev, argFilesFrom, "-", flagAutoApprove)
	require.NoError(t, err, stderr)
	require.Len(t, b.sqls, 1)
	assert.Contains(t, b.sqls[0], "`dev`.`gold`.`events`")
}
