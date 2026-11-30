package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// foreignCases are live objects that ucat v1 does not manage, with the plan error each one gives.
var foreignCases = []struct {
	name, tableType, format, want string
}{
	{"view", "VIEW", "", `table "silver.orders": exists in Unity Catalog as a VIEW; ucat v1 manages managed Delta tables only`},
	{"external", "EXTERNAL", "DELTA", `table "silver.orders": exists in Unity Catalog as an EXTERNAL; ucat v1 manages managed Delta tables only`},
	{"iceberg", "MANAGED", "ICEBERG", `table "silver.orders": exists in Unity Catalog as a managed ICEBERG table; ucat v1 manages managed Delta tables only`},
}

func foreignFixture(tableType, format string) *backendtest.MockUCBackend {
	mock := &backendtest.MockUCBackend{}
	mock.SetFixture(silverRef, []*backend.LiveTable{
		backendtest.Foreign(litDev, litSilver, litOrders, tableType, format, backendtest.Col("id", "BIGINT")),
	})
	return mock
}

func TestPlan_ForeignTableNameTaken_FailsWithMessageAndNoChanges(t *testing.T) {
	for _, tt := range foreignCases {
		t.Run(tt.name, func(t *testing.T) {
			setupPlanProject(t)
			mock := foreignFixture(tt.tableType, tt.format)
			useBackend(t, mock)

			stdout, stderr, err := executeCmdSplit("plan", "-t", litDev)
			require.Error(t, err)
			assert.Equal(t, 1, codeOf(err))
			assert.Contains(t, stderr, "error: "+tt.want)
			assert.NotContains(t, stdout, "create")
			assert.NotContains(t, stdout, "Plan:")
			assert.Empty(t, mock.RecordedCalls())
		})
	}
}

func TestApply_ForeignTable_FailsBeforeAnyDDL(t *testing.T) {
	setupPlanProject(t)
	mock := foreignFixture("VIEW", "")
	useBackend(t, mock)

	_, stderr, err := executeCmdSplit("apply", "-t", litDev, "--auto-approve")
	require.Error(t, err)
	assert.Contains(t, stderr, "ucat v1 manages managed Delta tables only")
	assert.Empty(t, mock.RecordedCalls())
}

func TestValidateLive_ForeignTable_Fails(t *testing.T) {
	setupPlanProject(t)
	useBackend(t, foreignFixture("MANAGED", "ICEBERG"))

	_, stderr, err := executeCmdSplit("validate", "-t", litDev)
	require.Error(t, err)
	assert.Contains(t, stderr, "exists in Unity Catalog as a managed ICEBERG table; ucat v1 manages managed Delta tables only")
}

func TestPlan_ForeignTableNotInYAML_IsIgnored(t *testing.T) {
	setupPlanProject(t)
	mock := &backendtest.MockUCBackend{}
	mock.SetFixture(silverRef, []*backend.LiveTable{
		backendtest.Foreign(litDev, litSilver, "v", "VIEW", ""),
		backendtest.Foreign(litDev, litSilver, "i", "MANAGED", "ICEBERG"),
		backendtest.Live(litDev, litSilver, litOrders, backendtest.Col("id", "BIGINT")),
	})
	useBackend(t, mock)

	stdout, stderr, err := executeCmdSplit("plan", "-t", litDev)
	require.NoError(t, err)
	assert.Contains(t, stdout, "No changes")
	assert.Empty(t, stderr)
}

func TestPull_SkipsIcebergWithWarning_ViewsAndExternalSilently(t *testing.T) {
	tmpDir := setupTestProject(t)
	mock := &backendtest.MockUCBackend{}
	mock.SetFixture(silverRef, []*backend.LiveTable{
		backendtest.Live(litDev, litSilver, litOrders, backendtest.Col("id", "BIGINT")),
		backendtest.Foreign(litDev, litSilver, "ice", "MANAGED", "ICEBERG", backendtest.Col("id", "BIGINT")),
		backendtest.Foreign(litDev, litSilver, "v", "VIEW", ""),
		backendtest.Foreign(litDev, litSilver, "e", "EXTERNAL", "DELTA"),
		backendtest.Foreign(litDev, litSilver, "mv", "MATERIALIZED_VIEW", "DELTA"),
		backendtest.Foreign(litDev, litSilver, "st", "STREAMING_TABLE", "DELTA"),
	})
	useBackend(t, mock)

	stdout, stderr, err := executeCmdSplit("pull", "-t", litDev)
	require.NoError(t, err)
	assert.Equal(t, 0, codeOf(err))
	assert.Equal(t, "warning: skipped silver.ice: it is an ICEBERG table; ucat v1 manages Delta tables only\n", stderr)
	assert.Contains(t, stdout, "tables/silver/orders.yml")

	entries, readErr := os.ReadDir(filepath.Join(tmpDir, "tables", "silver"))
	require.NoError(t, readErr)
	require.Len(t, entries, 1)
	assert.Equal(t, "orders.yml", entries[0].Name())
}
