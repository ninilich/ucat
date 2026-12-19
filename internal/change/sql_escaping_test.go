package change_test

// SQL escaping, structural checks: exact-expected SQL for backslash, apostrophe and reserved words is in
// sql_golden_test.go. Here:
//   - hostile catalog, schema, table and column names stay inside their backtick identifiers
//     (checked structurally: the SQL is scanned like the Databricks lexer, and the identifiers found
//     must be exactly the names that were put in, in order).

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/config"
)

// scanIdents returns the decoded backtick-quoted identifiers of sql (outside single-quoted literals, where a
// backslash escapes the next character) and the SQL with identifiers and literals removed.
func scanIdents(t *testing.T, sql string) (idents []string, rest string) {
	t.Helper()
	var restB strings.Builder
	r := []rune(sql)
	for i := 0; i < len(r); i++ {
		switch r[i] {
		case '`':
			ident, next, closed := scanQuotedIdent(r, i)
			require.True(t, closed, "unterminated identifier in %q", sql)
			idents = append(idents, ident)
			restB.WriteString("ID")
			i = next
		case '\'':
			next, closed := scanLiteral(r, i)
			require.True(t, closed, "unterminated string literal in %q", sql)
			restB.WriteString("STR")
			i = next
		default:
			restB.WriteRune(r[i])
		}
	}
	return idents, restB.String()
}

// scanQuotedIdent decodes the identifier that opens with the backtick at r[start] (a doubled backtick
// is one literal backtick). It returns the identifier, the index of the closing backtick and whether
// there was one.
func scanQuotedIdent(r []rune, start int) (ident string, end int, closed bool) {
	var cur strings.Builder
	for i := start + 1; i < len(r); i++ {
		if r[i] != '`' {
			cur.WriteRune(r[i])
			continue
		}
		if i+1 < len(r) && r[i+1] == '`' {
			cur.WriteRune('`')
			i++
			continue
		}
		return cur.String(), i, true
	}
	return cur.String(), len(r), false
}

// scanLiteral skips the single-quoted literal that opens at r[start] (a backslash escapes the next
// character). It returns the index of the closing quote and whether there was one.
func scanLiteral(r []rune, start int) (end int, closed bool) {
	for i := start + 1; i < len(r); i++ {
		switch r[i] {
		case '\\':
			i++
		case '\'':
			return i, true
		}
	}
	return len(r), false
}

func TestChangeSQL_HostileNames_StayInsideIdentifiers(t *testing.T) {
	// role -> hostile name
	nameSets := map[string]func(role string) string{
		"backtick":  func(role string) string { return role + "`x" },
		"two ticks": func(role string) string { return role + "``x`" },
		"semicolon": func(role string) string { return role + "; DROP TABLE z" },
		"comment":   func(role string) string { return role + " -- x" },
		"mixed":     func(role string) string { return "`" + role + "`;--`" },
		"reserved":  func(_ string) string { return litOrder },
	}
	for setName, nm := range nameSets {
		t.Run(setName, func(t *testing.T) {
			cat, sch, tbl, newTbl := nm("cat"), nm("sch"), nm("tbl"), nm("newtbl")
			c1, c2, c3 := nm("col1"), nm("col2"), nm("col3")
			p := change.TablePath{Catalog: cat, Schema: sch, Name: tbl}
			path := []string{cat, sch, tbl}
			with := func(extra ...string) []string { return append(append([]string{}, path...), extra...) }
			no := false
			v := "v"

			cases := []struct {
				name string
				ch   interface{ SQL() string }
				want []string
			}{
				{"CreateTable", &change.CreateTableChange{Base: change.Base{Table: p}, Def: config.Table{
					Columns:       []config.Column{{Name: c1, Type: typBIGINT, Nullable: &no, Comment: litItS}, {Name: c2, Type: typSTRING}},
					Clustering:    &config.Clustering{Columns: []string{c1, c2}},
					Partitioning:  &config.Partitioning{Columns: []string{c3}},
					TblProperties: map[string]*string{"k": &v},
				}}, with(c1, c2, c1, c2, c3)},
				{"AddColumn", &change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: c1, Type: typSTRING, Comment: "c"}}, with(c1)},
				{"AlterColumn comment", &change.AlterColumnChange{Base: change.Base{Table: p}, ColumnName: c1, Kind: change.AlterComment, NewValue: "c"}, with(c1)},
				{"AlterColumn type", &change.AlterColumnChange{Base: change.Base{Table: p}, ColumnName: c1, Kind: change.AlterType, NewValue: typBIGINT}, with(c1)},
				{"AlterColumn set not null", &change.AlterColumnChange{Base: change.Base{Table: p}, ColumnName: c1, Kind: change.AlterNullable, NewNullable: false}, with(c1)},
				{"AlterColumn drop not null", &change.AlterColumnChange{Base: change.Base{Table: p}, ColumnName: c1, Kind: change.AlterNullable, OldNullable: false, NewNullable: true}, with(c1)},
				{"DropColumn", &change.DropColumnChange{Base: change.Base{Table: p}, ColumnName: c1}, with(c1)},
				{"RenameColumn", &change.RenameColumnChange{Base: change.Base{Table: p}, OldName: c1, NewName: c2}, with(c1, c2)},
				{"RenameTable", &change.RenameTableChange{OldPath: p, NewName: newTbl}, []string{cat, sch, tbl, cat, sch, newTbl}},
				{"DropTable", &change.DropTableChange{Base: change.Base{Table: p}}, path},
				{"SetTBLProperties", &change.SetTBLPropertiesChange{Base: change.Base{Table: p}, Properties: map[string]string{"k": "v"}}, path},
				{"UnsetTBLProperties", &change.UnsetTBLPropertiesChange{Base: change.Base{Table: p}, Keys: []string{"k"}}, path},
				{"AlterClustering", &change.AlterClusteringChange{Base: change.Base{Table: p}, Clustering: &config.Clustering{Columns: []string{c1, c2}}}, with(c1, c2)},
				{"AlterClustering none", &change.AlterClusteringChange{Base: change.Base{Table: p}}, path},
				{"AlterTableComment", &change.AlterTableCommentChange{Base: change.Base{Table: p}, Comment: "c"}, path},
				{"AlterTableComment unset", &change.AlterTableCommentChange{Base: change.Base{Table: p}}, path},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					sql := tc.ch.SQL()
					idents, rest := scanIdents(t, sql)
					assert.Equal(t, tc.want, idents, "identifiers decoded from: %s", sql)
					// Nothing hostile may be left outside identifiers and literals.
					assert.NotContains(t, rest, ";", "sql: %s", sql)
					assert.NotContains(t, rest, "--", "sql: %s", sql)
					assert.NotContains(t, rest, "`", "sql: %s", sql)
					if strings.Contains(nm("x"), "`") {
						// A single unescaped backtick form of the table name must not occur anywhere.
						assert.NotContains(t, sql, fmt.Sprintf("`%s`", tbl), "unescaped identifier in: %s", sql)
					}
				})
			}
		})
	}
}

// --- Adversarial inputs - SQL escaping ---
