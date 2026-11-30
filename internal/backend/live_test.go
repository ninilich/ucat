package backend_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/ninilich/ucat/internal/backend"
)

func TestLiveTable_HasClustering(t *testing.T) {
	assert.False(t, (&backend.LiveTable{}).HasClustering())
	assert.True(t, (&backend.LiveTable{ClusterAuto: true}).HasClustering())
	assert.True(t, (&backend.LiveTable{Clustering: []string{"a"}}).HasClustering())
}

func TestLiveTable_NestedClusteringField(t *testing.T) {
	assert.Equal(t, "", (&backend.LiveTable{}).NestedClusteringField())
	assert.Equal(t, "", (&backend.LiveTable{Clustering: []string{"a", "b"}}).NestedClusteringField())
	assert.Equal(t, "b.c", (&backend.LiveTable{Clustering: []string{"a", "b.c", "d.e"}}).NestedClusteringField(), "the first one")
}

const (
	typeManaged = "MANAGED"
	fmtDelta    = "DELTA"
	fmtIceberg  = "ICEBERG"
)

func TestLiveTable_IsManagedDelta(t *testing.T) {
	tests := []struct {
		name              string
		tableType, format string
		managedDelta      bool
		kind              string
	}{
		{"unset", "", "", true, ""},
		{"managed delta", typeManaged, fmtDelta, true, fmtDelta},
		{"managed, format unset", typeManaged, "", true, ""},
		{"type unset, delta", "", fmtDelta, true, fmtDelta},
		{"managed iceberg", typeManaged, fmtIceberg, false, fmtIceberg},
		{"type unset, iceberg", "", fmtIceberg, false, fmtIceberg},
		{"view", "VIEW", "", false, "VIEW"},
		{"external delta", "EXTERNAL", fmtDelta, false, "EXTERNAL"},
		{"materialized view", "MATERIALIZED_VIEW", fmtDelta, false, "MATERIALIZED_VIEW"},
		{"streaming table", "STREAMING_TABLE", fmtDelta, false, "STREAMING_TABLE"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lt := &backend.LiveTable{TableType: tt.tableType, Format: tt.format}
			assert.Equal(t, tt.managedDelta, lt.IsManagedDelta())
			assert.Equal(t, tt.kind, lt.Kind())
		})
	}
}
