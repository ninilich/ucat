package change_test

// The Describe() and SQL() contracts of the Change types:
//   - RenameTableChange.SQL() uses the full qualified destination path;
//   - Describe() wraps column names in double quotes.
// SQL escaping is in sql_escaping_test.go.

import (
	"testing"

	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/config"
	"github.com/stretchr/testify/assert"
)

// --- RenameTableChange.SQL() ---

// The whole statement: ALTER TABLE <old full path> RENAME TO <catalog.schema.new> - the destination keeps the
// catalog and schema of the old table (a bare "RENAME TO new" would fail or move the table), every part is quoted.
func TestRenameTableChange_SQL_Exact(t *testing.T) {
	for name, tc := range map[string]struct {
		old  change.TablePath
		to   string
		want string
	}{
		"short names":      {change.TablePath{Catalog: litCat, Schema: litSch, Name: "old"}, "new", "ALTER TABLE `cat`.`sch`.`old` RENAME TO `cat`.`sch`.`new`"},
		"realistic names":  {change.TablePath{Catalog: litProd, Schema: litSilver, Name: "orders_old"}, "orders_v2", "ALTER TABLE `prod`.`silver`.`orders_old` RENAME TO `prod`.`silver`.`orders_v2`"},
		"one-letter names": {change.TablePath{Catalog: "a", Schema: "b", Name: "c"}, "d", "ALTER TABLE `a`.`b`.`c` RENAME TO `a`.`b`.`d`"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, (&change.RenameTableChange{OldPath: tc.old, NewName: tc.to}).SQL())
		})
	}
}

// --- Describe() column name quoting ---

// TestAddColumnChange_Describe_ColumnNameInQuotes verifies that the column name appears
// in double quotes in the Describe() output.
func TestAddColumnChange_Describe_ColumnNameInQuotes(t *testing.T) {
	ch := &change.AddColumnChange{
		Base:   change.Base{Table: change.TablePath{Catalog: litProd, Schema: litSilver, Name: litOrders}},
		Column: config.Column{Name: "my_col", Type: typSTRING},
	}
	desc := ch.Describe()
	assert.Contains(t, desc, `"my_col"`,
		"AddColumnChange.Describe() must wrap column name in double quotes; got: %q", desc)

	// the position, when there is one, follows the type
	ch.After = "prev"
	assert.Equal(t, `add column "my_col" STRING after "prev"`, ch.Describe())
	ch.First = true
	assert.Equal(t, `add column "my_col" STRING first`, ch.Describe())
}

// TestDropColumnChange_Describe_ColumnNameInQuotes verifies the same for DropColumnChange.
func TestDropColumnChange_Describe_ColumnNameInQuotes(t *testing.T) {
	ch := &change.DropColumnChange{
		Base:       change.Base{Table: change.TablePath{Catalog: litProd, Schema: litSilver, Name: litOrders}},
		ColumnName: "stale_col",
	}
	desc := ch.Describe()
	assert.Contains(t, desc, `"stale_col"`,
		"DropColumnChange.Describe() must wrap column name in double quotes; got: %q", desc)
}

// TestRenameColumnChange_Describe_BothNamesInQuotes verifies that both the old and new
// column names appear in double quotes in the Describe() output.
func TestRenameColumnChange_Describe_BothNamesInQuotes(t *testing.T) {
	ch := &change.RenameColumnChange{
		Base:    change.Base{Table: change.TablePath{Catalog: litProd, Schema: litSilver, Name: litOrders}},
		OldName: "user_name",
		NewName: "full_name",
	}
	desc := ch.Describe()
	assert.Contains(t, desc, `"user_name"`,
		"RenameColumnChange.Describe() must wrap old name in double quotes; got: %q", desc)
	assert.Contains(t, desc, `"full_name"`,
		"RenameColumnChange.Describe() must wrap new name in double quotes; got: %q", desc)
}

// --- compile-time checks ---

var _ interface{} = (*change.RenameTableChange)(nil)

// column count in CreateTableChange.Describe() is pluralised.
func TestCreateTableChange_Describe_ColumnPlural(t *testing.T) {
	path := change.TablePath{Catalog: litProd, Schema: litSilver, Name: "t"}
	for n, want := range map[int]string{0: "(0 columns)", 1: "(1 column)", 2: "(2 columns)", 17: "(17 columns)"} {
		t.Run(want, func(t *testing.T) {
			cols := make([]config.Column, n)
			for i := range cols {
				cols[i] = config.Column{Name: "c", Type: typINT}
			}
			c := &change.CreateTableChange{Base: change.Base{Table: path}, Def: config.Table{Columns: cols}}
			assert.Equal(t, "create table `prod`.`silver`.`t` "+want, c.Describe())
		})
	}
}

// AlterClusteringChange: table name and the three plan texts (columns, auto, none).
func TestAlterClusteringChange_TableNameAndDescribe(t *testing.T) {
	tbl := change.TablePath{Catalog: litProd, Schema: litSilver, Name: litOrders}
	cases := []struct {
		name string
		c    *config.Clustering
		want string
	}{
		{"columns", &config.Clustering{Columns: []string{"a", "b"}}, "set clustering by (a, b)"},
		{"auto", &config.Clustering{Auto: true}, "set clustering auto"},
		{"none", nil, "drop clustering"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ch := &change.AlterClusteringChange{Base: change.Base{Table: tbl}, Clustering: tc.c}
			assert.Equal(t, "`prod`.`silver`.`orders`", ch.ObjectName())
			assert.Equal(t, tc.want, ch.Describe())
			assert.False(t, ch.IsDestructive())
		})
	}
}

// AlterNullable carries typed flags: OldValue/NewValue are not used for it.
func TestAlterColumnChange_nullable(t *testing.T) {
	p := change.TablePath{Catalog: "c", Schema: "s", Name: "t"}
	set := &change.AlterColumnChange{Base: change.Base{Table: p}, ColumnName: "a", Kind: change.AlterNullable, OldNullable: true, NewNullable: false}
	assert.Equal(t, `alter column "a" nullable true → false`, set.Describe())
	assert.Equal(t, "ALTER TABLE `c`.`s`.`t` ALTER COLUMN `a` SET NOT NULL", set.SQL())
	drop := &change.AlterColumnChange{Base: change.Base{Table: p}, ColumnName: "a", Kind: change.AlterNullable, OldNullable: false, NewNullable: true}
	assert.Equal(t, `alter column "a" nullable false → true`, drop.Describe())
	assert.Equal(t, "ALTER TABLE `c`.`s`.`t` ALTER COLUMN `a` DROP NOT NULL", drop.SQL())
}
