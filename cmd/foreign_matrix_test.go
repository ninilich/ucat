package cmd

// foreign_matrix_test.go is the second look at the managed-Delta-only rule of v1.1: every command against
// every kind of live object, written from the behavior spec and not from the implementation.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const foreignRule = "ucat manages managed Delta tables only"

// UC spellings and the statement the tests of this file compare against.
const (
	ucDelta    = "DELTA"
	ucIceberg  = "ICEBERG"
	ucManaged  = "MANAGED"
	ucView     = "VIEW"
	ucExternal = "EXTERNAL"
	opDrop     = "drop_table"
	dropOrders = "DROP TABLE IF EXISTS `dev`.`silver`.`orders`"
)

// liveKind is one kind of object that can sit in UC under the name of a table of the project.
type liveKind struct {
	name        string
	tableType   string
	format      string
	missing     bool   // no object at all
	describe    string // how plan, apply and validate name a foreign object ("" = managed Delta or missing)
	pullWarning string // the warning pull prints for it ("" = none)
}

var liveKinds = []liveKind{
	{name: "managed delta", tableType: ucManaged, format: ucDelta},
	{name: "empty type and format", tableType: "", format: ""},
	{name: "managed without format", tableType: ucManaged, format: ""},
	{name: "view object", tableType: ucView, describe: "a VIEW"},
	{name: "external table", tableType: ucExternal, format: ucDelta, describe: "an EXTERNAL"},
	{name: "materialized view", tableType: "MATERIALIZED_VIEW", format: ucDelta, describe: "a MATERIALIZED_VIEW"},
	{name: "streaming table", tableType: "STREAMING_TABLE", format: ucDelta, describe: "a STREAMING_TABLE"},
	{name: "managed iceberg", tableType: ucManaged, format: ucIceberg, describe: "a managed ICEBERG table",
		pullWarning: "warning: skipped silver.orders: it is an ICEBERG table; ucat manages Delta tables only\n"},
	{name: "future type", tableType: "FOREIGN_TABLE", format: ucDelta, describe: "a FOREIGN_TABLE"},
	{name: "empty type iceberg", tableType: "", format: ucIceberg, describe: "a managed ICEBERG table",
		pullWarning: "warning: skipped silver.orders: it is an ICEBERG table; ucat manages Delta tables only\n"},
	{name: "missing", missing: true},
}

func (k liveKind) foreign() bool { return k.describe != "" }

// fixtureOf is a backend whose dev.silver holds the kind as "orders" and, next to it, foreign objects
// that no YAML names ("noise_*").
func (k liveKind) fixtureOf(withNoise bool) *spyBackend {
	var tables []*backend.LiveTable
	if !k.missing {
		tables = append(tables, backendtest.Foreign(litDev, litSilver, litOrders, k.tableType, k.format, backendtest.Col("id", "BIGINT")))
	}
	if withNoise {
		tables = append(tables,
			backendtest.Foreign(litDev, litSilver, "noise_view", ucView, ""),
			backendtest.Foreign(litDev, litSilver, "noise_ice", ucManaged, ucIceberg),
			backendtest.Foreign(litDev, litSilver, "noise_ext", ucExternal, ucDelta),
		)
	}
	m := &backendtest.MockUCBackend{}
	m.SetFixture(silverRef, tables)
	return newSpy(m)
}

func planErrorLine(describe string) string {
	return `error: table "silver.orders": exists in Unity Catalog as ` + describe + "; " + foreignRule
}

// plan, apply and validate -t against every kind of live object.
func TestForeignMatrix_PlanApplyValidate(t *testing.T) {
	commands := map[string][]string{
		cmdPlan:     {cmdPlan, "-t", litDev},
		"plan sel":  {cmdPlan, "-t", litDev, flagSchema, litSilver},
		cmdApply:    {cmdApply, "-t", litDev, flagAutoApprove},
		cmdValidate: {cmdValidate, "-t", litDev},
	}
	for _, k := range liveKinds {
		for cname, args := range commands {
			t.Run(cname+"/"+k.name, func(t *testing.T) {
				setupPlanProject(t)
				spy := useSpy(t, k.fixtureOf(true))

				stdout, stderr, err := executeCmdSplit(args...)
				if k.foreign() {
					require.Error(t, err)
					assert.Equal(t, 1, codeOf(err))
					assert.Contains(t, stderr, planErrorLine(k.describe))
					assert.Zero(t, spy.applyCalls, "no DDL may be sent")
					assert.NotContains(t, stdout, "orders", "no change may be printed on stdout")
					assert.NotContains(t, stdout, "Plan:")
				} else {
					require.NoError(t, err, "stderr: %s", stderr)
					assert.NotContains(t, stderr, foreignRule)
					assert.Empty(t, stderr, "foreign objects nobody names are ignored without a word")
				}
				// foreign objects nobody names never speak
				for _, noise := range []string{"noise_view", "noise_ice", "noise_ext"} {
					assert.NotContains(t, stdout+stderr, noise)
				}
				if k.foreign() {
					assert.Equal(t, 1, strings.Count(stderr, foreignRule), "one error per foreign table")
				}
			})
		}
	}
}

// apply on a managed Delta or a missing table does its work; on a foreign object it does nothing at all.
func TestForeignMatrix_ApplyEffects(t *testing.T) {
	for _, k := range liveKinds {
		t.Run(k.name, func(t *testing.T) {
			setupPlanProject(t)
			spy := useSpy(t, k.fixtureOf(false))
			stdout, _, err := executeCmdSplit(cmdApply, "-t", litDev, flagAutoApprove)
			switch {
			case k.foreign():
				require.Error(t, err)
				assert.Empty(t, spy.sqls)
				assert.Empty(t, stdout)
			case k.missing:
				require.NoError(t, err)
				require.Len(t, spy.sqls, 1)
				assert.Contains(t, spy.sqls[0], "CREATE TABLE")
			default:
				require.NoError(t, err)
				assert.Empty(t, spy.sqls, "a managed Delta table with the same columns is up to date")
			}
		})
	}
}

// pull against every kind of live object: the file is written for managed Delta only, the warning is
// printed for Iceberg only, the exit code is 0.
func TestForeignMatrix_Pull(t *testing.T) {
	for _, k := range liveKinds {
		for _, extra := range [][]string{{}, {flagCatalog, litMain}, {flagCatalog, litMain, flagSchema, litSilver}} {
			t.Run(k.name+"/"+strings.Join(extra, " "), func(t *testing.T) {
				dir := setupTestProject(t)
				useSpy(t, k.fixtureOf(true))

				stdout, stderr, err := executeCmdSplit(append([]string{"pull", "-t", litDev}, extra...)...)
				require.NoError(t, err)
				assert.Equal(t, 0, codeOf(err))
				_, statErr := os.Stat(filepath.Join(dir, "tables", "silver", "orders.yml"))
				wantFile := !k.foreign() && !k.missing
				assert.Equal(t, wantFile, statErr == nil, "orders.yml written")
				assert.Equal(t, wantFile, strings.Contains(stdout, "orders.yml"))
				assert.Equal(t, k.pullWarning+noiseWarning(), stderr)
				// nothing but orders.yml may appear (no file for any foreign object)
				entries, _ := os.ReadDir(filepath.Join(dir, "tables", "silver"))
				for _, e := range entries {
					assert.Equal(t, "orders.yml", e.Name())
				}
			})
		}
	}
}

// noiseWarning is what pull says about the foreign objects of the fixture that nobody asked about: only the
// Iceberg one is mentioned.
func noiseWarning() string {
	return "warning: skipped silver.noise_ice: it is an ICEBERG table; ucat manages Delta tables only\n"
}

// drop against every kind of live object.
func TestForeignMatrix_Drop(t *testing.T) {
	for _, k := range liveKinds {
		t.Run(k.name, func(t *testing.T) {
			setupTestProject(t)
			spy := useSpy(t, k.fixtureOf(true))

			stdout, stderr, err := executeCmdSplit("drop", "-t", litDev, flagSchema, litSilver, flagTable, litOrders, flagAutoApprove)
			switch {
			case k.foreign():
				require.Error(t, err)
				assert.Equal(t, 1, codeOf(err))
				assert.Equal(t, `Error: table "silver.orders" is `+k.describe+"; ucat drops managed Delta tables only\n", stderr)
				assert.Empty(t, stdout)
				assert.Zero(t, spy.applyCalls, "no DROP may be sent")
			case k.missing:
				require.NoError(t, err)
				assert.Equal(t, "warning: table \"silver.orders\" does not exist or is not visible to you; nothing to drop\n", stderr)
				assert.Empty(t, stdout)
				assert.Zero(t, spy.applyCalls)
			default:
				require.NoError(t, err)
				assert.Empty(t, stderr)
				assert.Contains(t, stdout, "dropped")
				assert.Equal(t, []string{dropOrders}, spy.sqls)
			}
		})
	}
}

// --- selectors ---

// A foreign object in the selected schema fails, in an unselected one it does not matter; a selected table
// is judged by its own object only.
func TestForeignSelectors(t *testing.T) {
	files := map[string]string{
		pathSilverOrders:           tableYAMLOf("orders", "silver"),
		"tables/silver/events.yml": tableYAMLOf(litEvents, "silver"),
		"tables/gold/sales.yml":    tableYAMLOf("sales", litGold),
	}
	catalog := "name: main\nuc_name: dev\nschemas:\n  silver:\n    uc_name: silver\n  gold:\n    uc_name: gold\n"
	goldRef := backend.SchemaRef{UCCatalog: litDev, UCSchema: litGold}
	mk := func() *spyBackend {
		m := &backendtest.MockUCBackend{}
		m.SetFixture(silverRef, []*backend.LiveTable{
			backendtest.Foreign(litDev, litSilver, litOrders, ucView, ""),
			backendtest.Live(litDev, litSilver, litEvents, backendtest.Col("id", "BIGINT")),
		})
		m.SetFixture(goldRef, []*backend.LiveTable{backendtest.Live(litDev, litGold, "sales", backendtest.Col("id", "BIGINT"))})
		return newSpy(m)
	}
	cases := []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{litAll, nil, true},
		{"schema silver", []string{flagSchema, litSilver}, true},
		{"schema SILVER", []string{flagSchema, "SILVER"}, true},
		{"table silver.orders", []string{flagTable, "silver.orders"}, true},
		{"bare table orders", []string{flagTable, litOrders}, true},
		{"table silver.events", []string{flagTable, "silver.events"}, false},
		{"schema gold", []string{flagSchema, litGold}, false},
		{"table events and schema gold", []string{flagTable, litEvents, flagSchema, litGold}, false},
		{"schema gold and table orders", []string{flagSchema, litGold, flagTable, litOrders}, true},
	}
	for _, tt := range cases {
		for _, cmd := range []string{cmdPlan, cmdApply} {
			t.Run(cmd+"/"+tt.name, func(t *testing.T) {
				newProject(t, projectOpts{Catalog: catalog, Files: files})
				spy := useSpy(t, mk())
				args := append([]string{cmd, "-t", litDev}, tt.args...)
				if cmd == cmdApply {
					args = append(args, flagAutoApprove)
				}
				stdout, stderr, err := executeCmdSplit(args...)
				if tt.wantErr {
					require.Error(t, err)
					assert.Contains(t, stderr, planErrorLine("a VIEW"))
					assert.Zero(t, spy.applyCalls)
					assert.NotContains(t, stdout, litEvents)
				} else {
					require.NoError(t, err, stderr)
					assert.NotContains(t, stderr, foreignRule)
				}
			})
		}
	}
}

// --- rename_from ---

func renameProject(t *testing.T) {
	t.Helper()
	body := "name: orders_new\nschema: silver\nrename_from: orders\ncolumns:\n  - name: id\n    type: BIGINT\n"
	newProject(t, projectOpts{Files: map[string]string{"tables/silver/orders_new.yml": body}})
}

// runRename runs cmd on the rename project against the live objects and checks the outcome.
func runRename(t *testing.T, cmd string, live []*backend.LiveTable, wantErr, wantSQL string) {
	t.Helper()
	renameProject(t)
	m := &backendtest.MockUCBackend{}
	m.SetFixture(silverRef, live)
	spy := useSpy(t, newSpy(m))
	args := []string{cmd, "-t", litDev}
	if cmd == cmdApply {
		args = append(args, flagAutoApprove)
	}
	stdout, stderr, err := executeCmdSplit(args...)
	if wantErr != "" {
		require.Error(t, err)
		assert.Equal(t, 1, codeOf(err))
		assert.Contains(t, stderr, wantErr)
		assert.Zero(t, spy.applyCalls)
		assert.NotContains(t, stdout, "rename")
		return
	}
	require.NoError(t, err, stderr)
	if cmd != cmdApply {
		return
	}
	if wantSQL == "" {
		assert.Empty(t, spy.sqls)
		return
	}
	require.NotEmpty(t, spy.sqls)
	assert.Contains(t, spy.sqls[0], wantSQL)
}

func TestForeignRenameFrom(t *testing.T) {
	delta := func(name string) *backend.LiveTable {
		return backendtest.Live(litDev, litSilver, name, backendtest.Col("id", "BIGINT"))
	}
	view := func(name string) *backend.LiveTable { return backendtest.Foreign(litDev, litSilver, name, ucView, "") }
	ice := func(name string) *backend.LiveTable {
		return backendtest.Foreign(litDev, litSilver, name, ucManaged, ucIceberg, backendtest.Col("id", "BIGINT"))
	}
	cases := []struct {
		name    string
		live    []*backend.LiveTable
		wantErr string // substring of stderr; "" = success
		wantSQL string // substring of the first SQL of apply, "" = none expected
	}{
		{"old is a view", []*backend.LiveTable{view("orders")},
			`table "silver.orders_new": rename_from "orders" exists in Unity Catalog as a VIEW; ` + foreignRule, ""},
		{"old is iceberg", []*backend.LiveTable{ice("orders")},
			`rename_from "orders" exists in Unity Catalog as a managed ICEBERG table`, ""},
		{"new is a view, old is delta", []*backend.LiveTable{delta("orders"), view("orders_new")},
			`table "silver.orders_new": exists in Unity Catalog as a VIEW; ` + foreignRule, ""},
		{"new is a view, old missing", []*backend.LiveTable{view("orders_new")},
			`table "silver.orders_new": exists in Unity Catalog as a VIEW; ` + foreignRule, ""},
		{"old is delta, new missing: a rename", []*backend.LiveTable{delta("orders")}, "", "RENAME TO"},
		{"old is delta, new is delta: ignored with a warning", []*backend.LiveTable{delta("orders"), delta("orders_new")}, "", ""},
		{"old is a view, new is delta: the new table wins", []*backend.LiveTable{view("orders"), delta("orders_new")}, "", ""},
	}
	for _, tt := range cases {
		for _, cmd := range []string{cmdPlan, cmdApply, cmdValidate} {
			t.Run(cmd+"/"+tt.name, func(t *testing.T) {
				runRename(t, cmd, tt.live, tt.wantErr, tt.wantSQL)
			})
		}
	}
}

// --- drop: true ---

func TestForeignDropTrue(t *testing.T) {
	for _, k := range liveKinds {
		t.Run(k.name, func(t *testing.T) {
			newProject(t, projectOpts{Files: map[string]string{pathSilverOrders: "name: orders\nschema: silver\ndrop: true\n"}})
			spy := useSpy(t, k.fixtureOf(true))
			stdout, stderr, err := executeCmdSplit(cmdApply, "-t", litDev, flagAutoApprove)
			switch {
			case k.foreign():
				require.Error(t, err)
				assert.Contains(t, stderr, planErrorLine(k.describe))
				assert.Empty(t, spy.sqls, "no DROP for a foreign object")
				assert.Empty(t, stdout)
			case k.missing:
				require.NoError(t, err, stderr)
				assert.Empty(t, spy.sqls)
			default:
				require.NoError(t, err, stderr)
				assert.Equal(t, []string{dropOrders}, spy.sqls)
			}
		})
	}
}

// --- drop edge cases ---

// --table in another case is the same object (Unity Catalog names are case-insensitive): a foreign
// object is refused, a managed Delta table is dropped under the name Unity Catalog spells.
func TestDrop_NameInOtherCase_IsTheSameObject(t *testing.T) {
	for _, tableType := range []string{ucView, ucManaged} {
		t.Run(tableType, func(t *testing.T) {
			setupTestProject(t)
			format := ""
			if tableType == ucManaged {
				format = ucDelta
			}
			m := &backendtest.MockUCBackend{}
			m.SetFixture(silverRef, []*backend.LiveTable{backendtest.Foreign(litDev, litSilver, litOrders, tableType, format)})
			spy := useSpy(t, newSpy(m))
			stdout, stderr, err := executeCmdSplit("drop", "-t", litDev, flagSchema, litSilver, flagTable, "ORDERS", flagAutoApprove)
			if tableType == ucView {
				require.Error(t, err)
				assert.Contains(t, stderr, `is a VIEW; ucat drops managed Delta tables only`)
				assert.Empty(t, stdout)
				assert.Zero(t, spy.applyCalls)
				return
			}
			require.NoError(t, err)
			assert.Empty(t, stderr)
			assert.Contains(t, stdout, "dropped")
			assert.Equal(t, []string{dropOrders}, spy.sqls)
		})
	}
}

// An empty ListTables result (nil slice) is a missing table, not a crash.
func TestDrop_EmptyListTables(t *testing.T) {
	setupTestProject(t)
	spy := useSpy(t, newSpy(nil))
	_, stderr, err := executeCmdSplit("drop", "-t", litDev, flagSchema, litSilver, flagTable, litOrders, flagAutoApprove)
	require.NoError(t, err)
	assert.Contains(t, stderr, "nothing to drop")
	assert.Zero(t, spy.applyCalls)
}

// A schema with many tables: only the named one counts, the others are never mentioned.
func TestDrop_AmongManyForeignTables(t *testing.T) {
	setupTestProject(t)
	var tables []*backend.LiveTable
	for i := 0; i < 200; i++ {
		tables = append(tables, backendtest.Foreign(litDev, litSilver, "v"+string(rune('a'+i%26))+strings.Repeat("x", i/26), ucView, ""))
	}
	tables = append(tables, backendtest.Live(litDev, litSilver, litOrders, backendtest.Col("id", "BIGINT")))
	m := &backendtest.MockUCBackend{}
	m.SetFixture(silverRef, tables)
	spy := useSpy(t, newSpy(m))
	_, stderr, err := executeCmdSplit("drop", "-t", litDev, flagSchema, litSilver, flagTable, litOrders, flagAutoApprove)
	require.NoError(t, err)
	assert.Empty(t, stderr)
	assert.Equal(t, []string{dropOrders}, spy.sqls)
}

// --- pull edge cases ---

// pull --force over a file whose live object is now a view or an Iceberg table must not touch the file
// (the file still defines the table; plan will say what is wrong).
func TestPull_ForceOverFileWhoseLiveObjectIsForeign(t *testing.T) {
	for _, k := range liveKinds {
		if !k.foreign() {
			continue
		}
		t.Run(k.name, func(t *testing.T) {
			dir := setupPlanProject(t)
			before, err := os.ReadFile(filepath.Join(dir, "tables", "silver", "orders.yml"))
			require.NoError(t, err)
			useSpy(t, k.fixtureOf(false))

			stdout, _, err := executeCmdSplit("pull", "-t", litDev, "--force")
			require.NoError(t, err)
			assert.NotContains(t, stdout, "updated")
			after, err := os.ReadFile(filepath.Join(dir, "tables", "silver", "orders.yml"))
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after))
		})
	}
}

// A pull whose only live objects are foreign writes nothing and reports success.
func TestPull_OnlyForeignObjects(t *testing.T) {
	dir := setupTestProject(t)
	m := &backendtest.MockUCBackend{}
	m.SetFixture(silverRef, []*backend.LiveTable{
		backendtest.Foreign(litDev, litSilver, "v", ucView, ""),
		backendtest.Foreign(litDev, litSilver, "mv", "MATERIALIZED_VIEW", ucDelta),
	})
	useSpy(t, newSpy(m))
	stdout, stderr, err := executeCmdSplit("pull", "-t", litDev)
	require.NoError(t, err)
	assert.Empty(t, stderr)
	_ = stdout
	entries, _ := os.ReadDir(filepath.Join(dir, "tables"))
	for _, e := range entries {
		sub, _ := os.ReadDir(filepath.Join(dir, "tables", e.Name()))
		assert.Empty(t, sub)
	}
}

// The pull warning is printed once per Iceberg table, in name order, before any later error does not matter
// for exit codes: a ListTables error is still an error.
func TestPull_ListError_StillFails(t *testing.T) {
	setupTestProject(t)
	useSpy(t, listFailSpy())
	_, stderr, err := executeCmdSplit("pull", "-t", litDev)
	require.Error(t, err)
	assert.Equal(t, 1, codeOf(err))
	assert.Contains(t, stderr, "list tables boom")
}

// --- JSON ---

// plan --json and apply --json on a normal change set next to foreign objects nobody names: valid JSON with
// object and object_type on every change, and the order of a DROP TABLE IF EXISTS step in the plan.
func TestJSON_NormalChangesNextToForeignObjects(t *testing.T) {
	dir := setupPlanProject(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tables", "silver", "legacy.yml"),
		[]byte("name: legacy\nschema: silver\ndrop: true\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tables", "silver", "fresh.yml"),
		[]byte(tableYAMLOf("fresh", "silver")), 0o644))
	mk := func() *spyBackend {
		m := &backendtest.MockUCBackend{}
		m.SetFixture(silverRef, []*backend.LiveTable{
			backendtest.Live(litDev, litSilver, litOrders, backendtest.Col("id", "BIGINT"), backendtest.Col("extra", "INT")),
			backendtest.Live(litDev, litSilver, "legacy", backendtest.Col("id", "BIGINT")),
			backendtest.Foreign(litDev, litSilver, "some_view", ucView, ""),
			backendtest.Foreign(litDev, litSilver, "some_ice", ucManaged, ucIceberg),
		})
		m.TableProperties = map[string]map[string]string{litDevSilverOrders: {propColumnMapping: litName}}
		return newSpy(m)
	}
	useSpy(t, mk())
	stdout, stderr, err := executeCmdSplit(cmdPlan, "-t", litDev, "--json")
	require.NoError(t, err, stderr)
	assert.Empty(t, stderr)
	var raw map[string]any
	decodeSingleJSON(t, stdout, &raw)
	changes, ok := raw["changes"].([]any)
	require.True(t, ok)
	require.Len(t, changes, 3)
	ops := map[string]bool{}
	for _, c := range changes {
		m := c.(map[string]any)
		for _, key := range []string{"op", "object", "object_type", "step", litCatalog, litSchema, litTable, "path", "description", "sql", "destructive"} {
			assert.Contains(t, m, key)
		}
		assert.Equal(t, "table", m["object"])
		assert.Equal(t, "managed", m["object_type"])
		ops[m["op"].(string)] = true
	}
	assert.True(t, ops[opDrop] && ops["create_table"], "ops: %v", ops)
	for _, c := range changes {
		m := c.(map[string]any)
		if m["op"] == opDrop {
			assert.Equal(t, "DROP TABLE IF EXISTS `dev`.`silver`.`legacy`", m["sql"])
			assert.Equal(t, true, m["destructive"])
		}
	}
	assert.NotContains(t, stdout, "some_view")
	assert.NotContains(t, stdout, "some_ice")

	// apply --json: the drop is executed with IF EXISTS, JSON of the result stays valid.
	spy := useSpy(t, mk())
	stdout, _, err = executeCmdSplit(cmdApply, "-t", litDev, flagAutoApprove, "--json")
	require.NoError(t, err)
	var res map[string]any
	decodeSingleJSON(t, stdout, &res)
	assert.EqualValues(t, 3, res["total"])
	assert.EqualValues(t, 3, res["applied"])
	var dropIdx = -1
	for i, s := range spy.sqls {
		if strings.HasPrefix(s, "DROP TABLE") {
			assert.Equal(t, "DROP TABLE IF EXISTS `dev`.`silver`.`legacy`", s)
			dropIdx = i
		}
	}
	assert.GreaterOrEqual(t, dropIdx, 0, "sqls: %v", spy.sqls)
}

// A planning error under --json prints nothing on stdout (no half JSON) and no DDL is sent.
func TestJSON_ForeignError_NoStdout(t *testing.T) {
	for _, cmd := range []string{cmdPlan, cmdApply} {
		t.Run(cmd, func(t *testing.T) {
			setupPlanProject(t)
			spy := useSpy(t, liveKinds[3].fixtureOf(false))
			args := []string{cmd, "-t", litDev, "--json"}
			if cmd == cmdApply {
				args = append(args, flagAutoApprove)
			}
			stdout, stderr, err := executeCmdSplit(args...)
			require.Error(t, err)
			assert.Equal(t, 1, codeOf(err))
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, foreignRule)
			assert.Zero(t, spy.applyCalls)
		})
	}
}

// A partially failing apply: the failing step stops the run, later steps (the DROP IF EXISTS included) are skipped.
func TestApply_PartialFailure_SkipsLaterDrop(t *testing.T) {
	dir := setupPlanProject(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tables", "silver", "legacy.yml"),
		[]byte("name: legacy\nschema: silver\ndrop: true\n"), 0o644))
	m := &backendtest.MockUCBackend{}
	m.SetFixture(silverRef, []*backend.LiveTable{
		backendtest.Live(litDev, litSilver, litOrders, backendtest.Col("id", "BIGINT"), backendtest.Col("extra", "INT")),
		backendtest.Live(litDev, litSilver, "legacy", backendtest.Col("id", "BIGINT")),
		backendtest.Foreign(litDev, litSilver, "v", ucView, ""),
	})
	m.TableProperties = map[string]map[string]string{litDevSilverOrders: {propColumnMapping: litName}}
	spy := newSpy(m)
	spy.failApplyOn = 1
	useSpy(t, spy)
	_, stderr, err := executeCmdSplit(cmdApply, "-t", litDev, flagAutoApprove)
	require.Error(t, err)
	assert.Equal(t, 1, codeOf(err))
	assert.Contains(t, stderr, "boom")
	assert.Equal(t, 1, spy.applyCalls, "the run stops at the first failed step")
}
