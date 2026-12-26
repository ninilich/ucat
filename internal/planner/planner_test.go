package planner_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/planner"
)

var testPath = change.TablePath{Catalog: litCat, Schema: litSch, Name: "tbl"}

func makeChanges() []change.Change {
	return []change.Change{
		&change.DropColumnChange{Base: change.Base{Table: testPath}, ColumnName: "x"},
		&change.AddColumnChange{Base: change.Base{Table: testPath}, Column: config.Column{Name: "y", Type: typSTRING}},
		&change.CreateTableChange{Base: change.Base{Table: testPath}, Def: config.Table{Name: "tbl"}},
		&change.DropTableChange{Base: change.Base{Table: testPath}},
		&change.AlterColumnChange{Base: change.Base{Table: testPath}, ColumnName: "z", Kind: change.AlterType, OldValue: typINT, NewValue: typBIGINT},
	}
}

func TestPlan_orderCreatesBeforeAltersBeforeDrops(t *testing.T) {
	changes := makeChanges()

	result := planner.Plan(changes)

	require.Len(t, result, 5)

	// CreateTable must be first
	assert.Equal(t, change.CreateTable, result[0].Type(), "CreateTable should be first")

	// AddColumn and AlterColumn should come before DropTable and DropColumn
	types := make([]change.Kind, len(result))
	for i, c := range result {
		types[i] = c.Type()
	}

	createIdx := indexOf(types, change.CreateTable)
	addIdx := indexOf(types, change.AddColumn)
	alterIdx := indexOf(types, change.AlterColumn)
	dropTblIdx := indexOf(types, change.DropTable)
	dropColIdx := indexOf(types, change.DropColumn)

	assert.Less(t, createIdx, addIdx, "CreateTable before AddColumn")
	assert.Less(t, createIdx, alterIdx, "CreateTable before AlterColumn")
	assert.Less(t, addIdx, dropTblIdx, "AddColumn before DropTable")
	assert.Less(t, alterIdx, dropTblIdx, "AlterColumn before DropTable")
	assert.Less(t, dropTblIdx, dropColIdx, "DropTable before DropColumn")
}

func TestPlan_noChanges(t *testing.T) {
	result := planner.Plan(nil)

	assert.Empty(t, result)
}

func indexOf(types []change.Kind, ct change.Kind) int {
	for i, t := range types {
		if t == ct {
			return i
		}
	}
	return -1
}
