package differ_test

import (
	"testing"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/differ"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	litDrop       = "drop"
	litOrdersFile = "tables/silver/orders.yml"
)

const msgManagedOnly = "; ucat manages managed Delta tables only. "

// foreignKinds are the objects ucat must not touch, with the text the plan error gives for them.
var foreignKinds = []struct {
	name, tableType, format, what string
}{
	{"view", "VIEW", "", "a VIEW"},
	{"external", "EXTERNAL", "DELTA", "an EXTERNAL"},
	{"materialized view", "MATERIALIZED_VIEW", "DELTA", "a MATERIALIZED_VIEW"},
	{"iceberg", "MANAGED", "ICEBERG", "a managed ICEBERG table"},
}

func TestDiffSchema_foreignTable_isPlanningError(t *testing.T) {
	for _, k := range foreignKinds {
		for _, mode := range []string{"create", "diff", litDrop} {
			t.Run(k.name+"/"+mode, func(t *testing.T) {
				desired := makeTable(litOrders, litSilver)
				desired.SourceFile = litOrdersFile
				desired.Drop = mode == litDrop
				if mode == "diff" {
					desired.Columns = []config.Column{{Name: "id", Type: typBIGINT}}
				}
				live := backendtest.Foreign(litProd, litSilver, litOrders, k.tableType, k.format)

				changes, diags := differ.DiffSchema([]config.Table{desired}, []*backend.LiveTable{live})
				assert.Empty(t, changes, "no DDL for an object ucat does not manage")
				require.True(t, diags.HasError())
				require.Len(t, diags, 1)
				assert.Equal(t, `table "silver.orders": exists in Unity Catalog as `+k.what+msgManagedOnly+"Rename or remove the table file", diags[0].Summary)
				assert.Equal(t, desired.SourceFile, diags[0].Location)
			})
		}
	}
}

func TestDiffSchema_foreignTable_renameFromSource(t *testing.T) {
	for _, k := range foreignKinds {
		t.Run(k.name, func(t *testing.T) {
			desired := makeTable(litOrdersV2, litSilver)
			desired.RenameFrom = litOrders
			live := []*backend.LiveTable{backendtest.Foreign(litProd, litSilver, litOrders, k.tableType, k.format)}

			changes, diags := differ.DiffSchema([]config.Table{desired}, live)
			assert.Empty(t, changes)
			require.True(t, diags.HasError())
			assert.Contains(t, diags[0].Summary, `table "silver.orders_v2": rename_from "orders" exists in Unity Catalog as `+k.what+msgManagedOnly+"Fix or remove rename_from")
		})
	}
}

func TestDiffSchema_foreignTable_renameTarget(t *testing.T) {
	desired := makeTable(litOrdersV2, litSilver)
	desired.RenameFrom = litOrders
	live := []*backend.LiveTable{
		backendtest.Live(litProd, litSilver, litOrders),
		backendtest.Foreign(litProd, litSilver, litOrdersV2, "VIEW", ""),
	}

	changes, diags := differ.DiffSchema([]config.Table{desired}, live)
	assert.Empty(t, changes)
	require.True(t, diags.HasError())
	last := diags[len(diags)-1] // after the "both exist" warning
	assert.Equal(t, `table "silver.orders_v2": exists in Unity Catalog as a VIEW`+msgManagedOnly+"Rename or remove the table file", last.Summary)
}

func TestDiffSchema_foreignTable_notInYAML_isIgnored(t *testing.T) {
	desired := makeTable(litOrders, litSilver)
	live := []*backend.LiveTable{
		backendtest.Foreign(litProd, litSilver, "v", "VIEW", ""),
		backendtest.Foreign(litProd, litSilver, "e", "EXTERNAL", "DELTA"),
		backendtest.Foreign(litProd, litSilver, "i", "MANAGED", "ICEBERG"),
		backendtest.Live(litProd, litSilver, litOrders),
	}

	changes, diags := differ.DiffSchema([]config.Table{desired}, live)
	assert.Empty(t, changes)
	assert.Empty(t, diags)
}

func TestDiff_managedDeltaWithExplicitTypeAndFormat_isDiffed(t *testing.T) {
	desired := makeTable(litOrders, litSilver)
	desired.Columns = []config.Column{{Name: "id", Type: typBIGINT}}
	live := backendtest.Foreign(litProd, litSilver, litOrders, "MANAGED", "DELTA")

	changes, diags := differ.Diff(desired, live)
	require.False(t, diags.HasError())
	assert.Len(t, changes, 1, "add column id")
}
