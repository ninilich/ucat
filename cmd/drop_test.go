package cmd

import (
	"errors"
	"testing"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/ninilich/ucat/internal/change"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDrop_Success verifies that a drop command with --auto-approve calls ApplyChange
// exactly once with DropTable change type and prints a success line.
func TestDrop_Success(t *testing.T) {
	setupTestProject(t)

	mock := ordersMock()
	useBackend(t, mock)

	out, err := executeCmd("drop", "-t", "dev", "--schema", "silver", "--table", "orders", "--auto-approve")
	require.NoError(t, err)

	calls := mock.RecordedCalls()
	require.Len(t, calls, 1, "exactly one ApplyChange call expected")
	assert.Equal(t, change.DropTable, calls[0].Kind)
	assert.Contains(t, calls[0].Describe, "silver")
	assert.Contains(t, out, "dropped")
	assert.Contains(t, out, "silver")
}

// TestDrop_NoAutoApprove verifies that drop without --auto-approve returns an error
// and makes no ApplyChange calls.
func TestDrop_NoAutoApprove(t *testing.T) {
	setupTestProject(t)

	mock := &backendtest.MockUCBackend{}
	useBackend(t, mock)

	out, err := executeCmd("drop", "-t", "dev", "--schema", "silver", "--table", "orders")
	require.Error(t, err)
	combined := out + err.Error()
	assert.Contains(t, combined, "auto-approve")
	assert.Empty(t, mock.RecordedCalls(), "no ApplyChange calls expected without --auto-approve")
}

// TestDrop_NoTarget verifies that drop without -t returns an error about the missing target.
func TestDrop_NoTarget(t *testing.T) {
	out, err := executeCmd("drop", "--schema", "silver", "--table", "orders", "--auto-approve")
	require.Error(t, err)
	combined := out + err.Error()
	assert.Contains(t, combined, "drop requires -t")
}

// TestDrop_UnknownSchema verifies that an unresolvable schema name is rejected.
func TestDrop_UnknownSchema(t *testing.T) {
	setupTestProject(t)

	mock := &backendtest.MockUCBackend{}
	useBackend(t, mock)

	out, err := executeCmd("drop", "-t", "dev", "--schema", "badschema", "--table", "orders", "--auto-approve")
	require.Error(t, err)
	combined := out + err.Error()
	assert.Contains(t, combined, "unknown schema")
}

// TestDrop_ApplyError verifies that an error from ApplyChange is propagated.
func TestDrop_ApplyError(t *testing.T) {
	setupTestProject(t)

	mock := ordersMock()
	mock.SetApplyError(errors.New("table not found"))
	useBackend(t, mock)

	stdout, stderr, err := executeCmdSplit("drop", "-t", "dev", "--schema", "silver", "--table", "orders", "--auto-approve")
	require.Error(t, err, "ApplyChange error must propagate to the caller")
	assert.Equal(t, 1, codeOf(err))
	assert.EqualError(t, err, "drop `dev`.`silver`.`orders`: table not found")
	assert.Empty(t, stdout, "nothing is reported as dropped")
	assert.Equal(t, "Error: drop `dev`.`silver`.`orders`: table not found\n", stderr)
}

// --auto-approve is bound to apply and drop only.
func TestAutoApproveFlagVisibleOnApplyAndDrop(t *testing.T) {
	root := newRootCmd(newApp())
	for _, name := range []string{cmdApply, cmdDrop} {
		c, _, err := root.Find([]string{name})
		require.NoError(t, err)
		assert.NotNil(t, c.Flags().Lookup("auto-approve"), "%s must have --auto-approve", name)
	}
}

// ordersMock is a backend whose dev.silver has the managed Delta table orders.
func ordersMock() *backendtest.MockUCBackend {
	m := &backendtest.MockUCBackend{}
	m.SetFixture(jsonSilverRef, []*backend.LiveTable{liveOrders("id")})
	return m
}

// A table that does not exist is a warning, not an error: exit code 0, no "dropped" line, no DROP sent.
func TestDrop_MissingTable_WarnsAndDropsNothing(t *testing.T) {
	setupTestProject(t)
	spy := newSpy(nil)
	useSpy(t, spy)

	stdout, stderr, err := executeCmdSplit("drop", "-t", "dev", "--schema", "silver", "--table", "ghost", "--auto-approve")
	require.NoError(t, err)
	assert.Equal(t, 0, codeOf(err))
	assert.Equal(t, "warning: table \"silver.ghost\" does not exist or is not visible to you; nothing to drop\n", stderr)
	assert.Empty(t, stdout, "no success line for a table that was not dropped")
	assert.Zero(t, spy.applyCalls)
}

// A table with a similar name does not count as the table.
func TestDrop_OtherTableOfTheSchema_IsNotTheTable(t *testing.T) {
	setupTestProject(t)
	spy := newSpy(ordersMock())
	useSpy(t, spy)

	_, stderr, err := executeCmdSplit("drop", "-t", "dev", "--schema", "silver", "--table", "order", "--auto-approve")
	require.NoError(t, err)
	assert.Contains(t, stderr, "does not exist or is not visible to you; nothing to drop")
	assert.Zero(t, spy.applyCalls)
}

// Unity Catalog names are case-insensitive: --table in another case is the same table, and the
// DROP carries the name as Unity Catalog spells it.
func TestDrop_NameInOtherCase_IsTheSameTable(t *testing.T) {
	setupTestProject(t)
	spy := newSpy(ordersMock())
	useSpy(t, spy)

	stdout, stderr, err := executeCmdSplit("drop", "-t", "dev", "--schema", "silver", "--table", "Orders", "--auto-approve")
	require.NoError(t, err)
	assert.Empty(t, stderr)
	assert.Equal(t, "✓ dropped `dev`.`silver`.`orders`\n", stdout)
	assert.Equal(t, []string{"DROP TABLE IF EXISTS `dev`.`silver`.`orders`"}, spy.sqls)
}

// A view, an external table or an Iceberg table is refused: exit code 1, no DROP sent (DROP TABLE would
// delete a view).
func TestDrop_ForeignTable_RefusedWithoutDrop(t *testing.T) {
	want := map[string]string{
		"view":     `table "silver.orders" is a VIEW; ucat drops managed Delta tables only`,
		"external": `table "silver.orders" is an EXTERNAL; ucat drops managed Delta tables only`,
		"iceberg":  `table "silver.orders" is a managed ICEBERG table; ucat drops managed Delta tables only`,
	}
	for _, tt := range foreignCases {
		t.Run(tt.name, func(t *testing.T) {
			setupTestProject(t)
			spy := newSpy(foreignFixture(tt.tableType, tt.format))
			useSpy(t, spy)

			stdout, stderr, err := executeCmdSplit("drop", "-t", "dev", "--schema", "silver", "--table", "orders", "--auto-approve")
			require.Error(t, err)
			assert.Equal(t, 1, codeOf(err))
			assert.Equal(t, "Error: "+want[tt.name]+"\n", stderr)
			assert.Empty(t, stdout)
			assert.Zero(t, spy.applyCalls, "no DROP may be sent")
		})
	}
}

// The statement drop sends tolerates a table dropped in the meantime (IF EXISTS), and names the table in full.
func TestDrop_StatementHasIfExists(t *testing.T) {
	setupTestProject(t)
	spy := newSpy(ordersMock())
	useSpy(t, spy)

	_, _, err := executeCmdSplit("drop", "-t", "dev", "--schema", "silver", "--table", "orders", "--auto-approve")
	require.NoError(t, err)
	require.Equal(t, 1, spy.applyCalls)
	assert.Equal(t, []string{"DROP TABLE IF EXISTS `dev`.`silver`.`orders`"}, spy.sqls)
}

// A failing lookup is an error and nothing is dropped.
func TestDrop_ListError_NothingDropped(t *testing.T) {
	setupTestProject(t)
	spy := listFailSpy()
	useSpy(t, spy)

	_, stderr, err := executeCmdSplit("drop", "-t", "dev", "--schema", "silver", "--table", "orders", "--auto-approve")
	require.Error(t, err)
	assert.Equal(t, 1, codeOf(err))
	assert.Contains(t, stderr, "list tables boom")
	assert.Zero(t, spy.applyCalls)
}
