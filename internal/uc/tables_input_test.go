package uc

import (
	"testing"

	"github.com/databricks/databricks-sdk-go/service/catalog"
	"github.com/stretchr/testify/assert"
)

// mapTableInfo sorts a copy of the columns: the SDK response is left as it was, so partition
// columns with equal indexes keep the response order, not the column position order (see
// TestPartitionColumns and TestListTables_Partitioning).
func TestMapTableInfo_DoesNotReorderTheResponse(t *testing.T) {
	cols := []catalog.ColumnInfo{
		{Name: "b", TypeText: typINT, Position: 1},
		{Name: "a", TypeText: typINT, Position: 0},
	}
	got := mapTableInfo(catalog.TableInfo{Name: "t", Columns: cols})
	assert.Equal(t, "b", cols[0].Name, "the input slice is not sorted in place")
	assert.Equal(t, "a", got.Columns[0].Name)
	assert.Equal(t, []string{"b", "a"}, partitionColumns([]catalog.ColumnInfo{partCol("b", 1), partCol("a", 1)}),
		"equal partition indexes keep the response order, not the position order")
}

func TestMapTableInfo_TableTypeAndFormat(t *testing.T) {
	tests := []struct {
		name         string
		ti           catalog.TableInfo
		wantType     string
		wantFormat   string
		managedDelta bool
	}{
		{"managed delta", catalog.TableInfo{TableType: catalog.TableTypeManaged, DataSourceFormat: catalog.DataSourceFormatDelta}, "MANAGED", "DELTA", true},
		{"managed iceberg", catalog.TableInfo{TableType: catalog.TableTypeManaged, DataSourceFormat: catalog.DataSourceFormatIceberg}, "MANAGED", "ICEBERG", false},
		{"view", catalog.TableInfo{TableType: catalog.TableTypeView}, "VIEW", "", false},
		{"external", catalog.TableInfo{TableType: catalog.TableTypeExternal, DataSourceFormat: catalog.DataSourceFormatDelta}, "EXTERNAL", "DELTA", false},
		{"no type, no format", catalog.TableInfo{}, "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.ti.Name = "t"
			got := mapTableInfo(tt.ti)
			assert.Equal(t, tt.wantType, got.TableType)
			assert.Equal(t, tt.wantFormat, got.Format)
			assert.Equal(t, tt.managedDelta, got.IsManagedDelta())
		})
	}
}
