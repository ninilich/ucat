package change_test

// The one place for exact-match SQL text of every Change type: create/alter variants, escaping of
// backslash and apostrophe in string literals, reserved words as column names, purity of SQL() (two calls give
// the same text). Structural checks of hostile identifiers are in sql_escaping_test.go.

import (
	"testing"

	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/config"
	"github.com/stretchr/testify/assert"
)

func TestChangeSQL_ExactCreateAndAlterVariants(t *testing.T) {
	p := change.TablePath{Catalog: litCat, Schema: litSch, Name: "tbl"}
	no := false
	yes := true
	v1, v2 := "1", litItS
	vx := `v\x`
	cases := []struct {
		name string
		ch   change.Change
		want string
	}{
		{"create minimal", &change.CreateTableChange{Base: change.Base{Table: p}, Def: config.Table{
			Columns: []config.Column{{Name: "id", Type: typBIGINT}}}},
			"CREATE TABLE `cat`.`sch`.`tbl` (\n  `id` BIGINT\n)"},
		{"create full", &change.CreateTableChange{Base: change.Base{Table: p}, Def: config.Table{
			Comment: "it's a table",
			Columns: []config.Column{
				{Name: "id", Type: typBIGINT, Nullable: &no, Comment: "pk"},
				{Name: litOrder, Type: typSTRING, Nullable: &yes},
				{Name: "d", Type: "DATE", Comment: litItS},
			},
			Clustering:    &config.Clustering{Columns: []string{"id", "order"}},
			Partitioning:  &config.Partitioning{Columns: []string{"d"}},
			TblProperties: map[string]*string{"b": &v2, "a": &v1, "skipped": nil},
		}},
			"CREATE TABLE `cat`.`sch`.`tbl` (\n  `id` BIGINT NOT NULL COMMENT 'pk',\n  `order` STRING,\n  `d` DATE COMMENT 'it\\'s'\n)" +
				"\nCOMMENT 'it\\'s a table'\nCLUSTER BY (`id`, `order`)\nPARTITIONED BY (`d`)\nTBLPROPERTIES ('a'='1', 'b'='it\\'s')"},
		{"create auto clustering", &change.CreateTableChange{Base: change.Base{Table: p}, Def: config.Table{
			Columns:    []config.Column{{Name: "id", Type: typINT}},
			Clustering: &config.Clustering{Auto: true}}},
			"CREATE TABLE `cat`.`sch`.`tbl` (\n  `id` INT\n)\nCLUSTER BY AUTO"},
		{"create only nil props", &change.CreateTableChange{Base: change.Base{Table: p}, Def: config.Table{
			Columns:       []config.Column{{Name: "id", Type: typINT}},
			TblProperties: map[string]*string{"x": nil}}},
			"CREATE TABLE `cat`.`sch`.`tbl` (\n  `id` INT\n)"},
		{"alter clustering columns", &change.AlterClusteringChange{Base: change.Base{Table: p}, Clustering: &config.Clustering{Columns: []string{"a", "b"}}},
			"ALTER TABLE `cat`.`sch`.`tbl` CLUSTER BY (`a`, `b`)"},
		{"alter clustering auto", &change.AlterClusteringChange{Base: change.Base{Table: p}, Clustering: &config.Clustering{Auto: true}},
			"ALTER TABLE `cat`.`sch`.`tbl` CLUSTER BY AUTO"},
		{"alter clustering none", &change.AlterClusteringChange{Base: change.Base{Table: p}},
			"ALTER TABLE `cat`.`sch`.`tbl` CLUSTER BY NONE"},
		{"add column with comment", &change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: "c", Type: typINT, Comment: litItS}},
			"ALTER TABLE `cat`.`sch`.`tbl` ADD COLUMN `c` INT COMMENT 'it\\'s'"},
		{"add column after", &change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: "c", Type: typINT, Comment: "x"}, After: "b"},
			"ALTER TABLE `cat`.`sch`.`tbl` ADD COLUMN `c` INT COMMENT 'x' AFTER `b`"},
		{"add column first", &change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: "c", Type: "INT"}, First: true},
			"ALTER TABLE `cat`.`sch`.`tbl` ADD COLUMN `c` INT FIRST"},
		{"set tblproperties", &change.SetTBLPropertiesChange{Base: change.Base{Table: p}, Properties: map[string]string{"b": litItS, "a": "1"}},
			"ALTER TABLE `cat`.`sch`.`tbl` SET TBLPROPERTIES ('a'='1', 'b'='it\\'s')"},
		{"unset tblproperties", &change.UnsetTBLPropertiesChange{Base: change.Base{Table: p}, Keys: []string{"b", "a"}},
			"ALTER TABLE `cat`.`sch`.`tbl` UNSET TBLPROPERTIES ('a', 'b')"},
		// escaping: backslash and apostrophe in every string literal (comments, tblproperties keys and values)
		{"add column comment backslash and apostrophe", &change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: "a", Type: typSTRING, Comment: `a\nb it's x\`}},
			"ALTER TABLE `cat`.`sch`.`tbl` ADD COLUMN `a` STRING COMMENT 'a\\\\nb it\\'s x\\\\'"},
		{"add column comment apostrophe", &change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: "col", Type: typSTRING, Comment: "O'Neil's data"}},
			"ALTER TABLE `cat`.`sch`.`tbl` ADD COLUMN `col` STRING COMMENT 'O\\'Neil\\'s data'"},
		{"add column reserved word name", &change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: litOrder, Type: typBIGINT}},
			"ALTER TABLE `cat`.`sch`.`tbl` ADD COLUMN `order` BIGINT"},
		{"add column nullable nil is never NOT NULL", &change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: "a", Type: typINT, Comment: "x"}},
			addColAXSQL},
		{"add column nullable true is never NOT NULL", &change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: "a", Type: typINT, Comment: "x", Nullable: &yes}},
			addColAXSQL},
		{"add column nullable false is never NOT NULL", &change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: "a", Type: typINT, Comment: "x", Nullable: &no}},
			addColAXSQL},
		{"alter column comment backslash", &change.AlterColumnChange{Base: change.Base{Table: p}, ColumnName: "a", Kind: change.AlterComment, NewValue: `a\nb x\`},
			"ALTER TABLE `cat`.`sch`.`tbl` ALTER COLUMN `a` COMMENT 'a\\\\nb x\\\\'"},
		{"alter column comment apostrophe", &change.AlterColumnChange{Base: change.Base{Table: p}, ColumnName: "name", Kind: change.AlterComment, OldValue: litOld, NewValue: "it's a test"},
			"ALTER TABLE `cat`.`sch`.`tbl` ALTER COLUMN `name` COMMENT 'it\\'s a test'"},
		{"alter column type", &change.AlterColumnChange{Base: change.Base{Table: p}, ColumnName: "c", Kind: change.AlterType, NewValue: typBIGINT},
			"ALTER TABLE `cat`.`sch`.`tbl` ALTER COLUMN `c` TYPE BIGINT"},
		{"drop column", &change.DropColumnChange{Base: change.Base{Table: p}, ColumnName: "c"},
			"ALTER TABLE `cat`.`sch`.`tbl` DROP COLUMN `c`"},
		{"rename column", &change.RenameColumnChange{Base: change.Base{Table: p}, OldName: "a", NewName: "b"},
			"ALTER TABLE `cat`.`sch`.`tbl` RENAME COLUMN `a` TO `b`"},
		{"drop table", &change.DropTableChange{Base: change.Base{Table: p}},
			"DROP TABLE IF EXISTS `cat`.`sch`.`tbl`"},
		{"alter table comment", &change.AlterTableCommentChange{Base: change.Base{Table: p}, Comment: "hi"},
			"COMMENT ON TABLE `cat`.`sch`.`tbl` IS 'hi'"},
		{"alter table comment unset", &change.AlterTableCommentChange{Base: change.Base{Table: p}},
			"COMMENT ON TABLE `cat`.`sch`.`tbl` IS NULL"},
		{"alter table comment backslash and apostrophe", &change.AlterTableCommentChange{Base: change.Base{Table: p}, Comment: `it's \'x`},
			"COMMENT ON TABLE `cat`.`sch`.`tbl` IS 'it\\'s \\\\\\'x'"},
		{"set tblproperties backslash and apostrophe", &change.SetTBLPropertiesChange{Base: change.Base{Table: p}, Properties: map[string]string{`k\1`: `a\b'c`}},
			"ALTER TABLE `cat`.`sch`.`tbl` SET TBLPROPERTIES ('k\\\\1'='a\\\\b\\'c')"},
		{"set tblproperties apostrophe in key", &change.SetTBLPropertiesChange{Base: change.Base{Table: p}, Properties: map[string]string{"key'with'apostrophe": "value"}},
			"ALTER TABLE `cat`.`sch`.`tbl` SET TBLPROPERTIES ('key\\'with\\'apostrophe'='value')"},
		{"set tblproperties apostrophe in value", &change.SetTBLPropertiesChange{Base: change.Base{Table: p}, Properties: map[string]string{"myKey": "O'Brien's value"}},
			"ALTER TABLE `cat`.`sch`.`tbl` SET TBLPROPERTIES ('myKey'='O\\'Brien\\'s value')"},
		{"unset tblproperties backslash and apostrophe", &change.UnsetTBLPropertiesChange{Base: change.Base{Table: p}, Keys: []string{`k\1'`}},
			"ALTER TABLE `cat`.`sch`.`tbl` UNSET TBLPROPERTIES ('k\\\\1\\'')"},
		{"create table backslash in comments and tblproperties", &change.CreateTableChange{Base: change.Base{Table: p}, Def: config.Table{
			Comment:       `path C:\tmp`,
			Columns:       []config.Column{{Name: "a", Type: typSTRING, Comment: `col\n'`}},
			TblProperties: map[string]*string{`k\1`: &vx},
		}},
			"CREATE TABLE `cat`.`sch`.`tbl` (\n  `a` STRING COMMENT 'col\\\\n\\''\n)\nCOMMENT 'path C:\\\\tmp'\nTBLPROPERTIES ('k\\\\1'='v\\\\x')"},
		{"create table reserved word column names", &change.CreateTableChange{Base: change.Base{Table: p}, Def: config.Table{
			Columns: []config.Column{{Name: "date", Type: "DATE"}, {Name: "table", Type: typSTRING}}}},
			"CREATE TABLE `cat`.`sch`.`tbl` (\n  `date` DATE,\n  `table` STRING\n)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.ch.SQL())
			assert.Equal(t, tc.want, tc.ch.SQL(), "SQL() must be pure: the second call differs")
		})
	}
}

// Empty blocks and nil values add no clause to CREATE TABLE (no "CLUSTER BY ()", no
// "PARTITIONED BY ()", no "TBLPROPERTIES ()"), and CLUSTER BY AUTO has its own form.
func TestCreateTableSQL_emptyClausesAreOmitted(t *testing.T) {
	p := change.TablePath{Catalog: "c", Schema: "s", Name: "t"}
	base := "CREATE TABLE `c`.`s`.`t` (\n  `id` BIGINT\n)"
	cols := []config.Column{{Name: "id", Type: typBIGINT}}
	create := func(d config.Table) string {
		d.Columns = cols
		return (&change.CreateTableChange{Base: change.Base{Table: p}, Def: d}).SQL()
	}
	assert.Equal(t, base, create(config.Table{Clustering: &config.Clustering{}}))
	assert.Equal(t, base, create(config.Table{Clustering: &config.Clustering{Columns: []string{}}}))
	assert.Equal(t, base, create(config.Table{Partitioning: &config.Partitioning{}}))
	assert.Equal(t, base, create(config.Table{TblProperties: map[string]*string{"gone": nil}}))
	assert.Equal(t, base+"\nCLUSTER BY AUTO", create(config.Table{Clustering: &config.Clustering{Auto: true}}))
}
