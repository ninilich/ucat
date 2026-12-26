package config_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/diag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testdataPath returns the absolute path to a testdata subdirectory.
func testdataPath(sub string) string {
	abs, err := filepath.Abs(filepath.Join("testdata", sub))
	if err != nil {
		panic(err)
	}
	return abs
}

func TestLoadProject_ok(t *testing.T) {
	root := testdataPath("project-ok")
	proj, diags := config.LoadProject(root)
	require.False(t, diags.HasError(), diags)
	assert.Equal(t, "my-platform", proj.Project)
	assert.Equal(t, "abc123default", proj.Workspace.WarehouseID)
	// tables_dir is explicitly set; if it were absent it would default to "tables"
	assert.Equal(t, "tables", proj.TablesDir)
}

func TestLoadProject_tablesDir_defaultsToTables(t *testing.T) {
	// project-duplicate has no tables_dir field
	root := testdataPath("project-duplicate")
	proj, diags := config.LoadProject(root)
	require.False(t, diags.HasError(), diags)
	assert.Equal(t, "tables", proj.TablesDir)
}

func TestLoadProject_missing(t *testing.T) {
	_, diags := config.LoadProject("/nonexistent/path/that/does/not/exist")
	assert.True(t, diags.HasError())
}

func TestLoadProject_malformed(t *testing.T) {
	tmp := t.TempDir()
	err := os.WriteFile(filepath.Join(tmp, "ucat.yml"), []byte(":\tbad yaml: [unclosed"), 0644)
	require.NoError(t, err)
	_, diags := config.LoadProject(tmp)
	assert.True(t, diags.HasError())
}

func TestLoadCatalogs_ok(t *testing.T) {
	root := testdataPath("project-ok")
	cats, diags := config.LoadCatalogs(root)
	require.False(t, diags.HasError(), diags)
	require.Len(t, cats, 1)
	assert.Equal(t, "main", cats[0].Name)
	assert.Equal(t, "prod", cats[0].UCName)
	require.Contains(t, cats[0].Schemas, "silver")
	assert.Equal(t, "silver", cats[0].Schemas["silver"].UCName)
}

func TestLoadCatalogs_noCatalogsDir(t *testing.T) {
	// project-drop has no catalogs/ directory
	root := testdataPath("project-drop")
	cats, diags := config.LoadCatalogs(root)
	assert.False(t, diags.HasError())
	assert.Empty(t, cats)
}

// writeCatalogFiles creates catalogs/<file> under a temp root with the given contents.
func writeCatalogFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "catalogs")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
	}
	return root
}

func catalogYAML(name string) string {
	return "name: " + name + "\nuc_name: prod\nschemas:\n  silver: {}\n"
}

func errorSummaries(diags diag.Diagnostics) []string {
	var out []string
	for _, d := range diags {
		if d.Severity == diag.Error {
			out = append(out, d.Summary)
		}
	}
	return out
}

func TestLoadCatalogs_sourceFile(t *testing.T) {
	cats, diags := config.LoadCatalogs(testdataPath("project-ok"))
	require.False(t, diags.HasError(), diags)
	require.Len(t, cats, 1)
	assert.Equal(t, "catalogs/main.yml", cats[0].SourceFile)
}

func TestLoadCatalogs_duplicateName(t *testing.T) {
	root := writeCatalogFiles(t, map[string]string{
		pathAYml: catalogYAML("main"),
		pathBYml: catalogYAML("main"),
	})
	_, diags := config.LoadCatalogs(root)
	require.True(t, diags.HasError())
	errs := errorSummaries(diags)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0], `"main"`)
	assert.Contains(t, errs[0], "a.yml")
	assert.Contains(t, errs[0], "b.yml")
}

func TestLoadCatalogs_duplicateName_threeFiles(t *testing.T) {
	root := writeCatalogFiles(t, map[string]string{
		pathCYml: catalogYAML("main"),
		pathAYml: catalogYAML("main"),
		pathBYml: catalogYAML("main"),
	})
	_, diags := config.LoadCatalogs(root)
	errs := errorSummaries(diags)
	require.Len(t, errs, 2, "each extra file must be reported")
	all := strings.Join(errs, "\n")
	for _, f := range []string{pathAYml, pathBYml, pathCYml} {
		assert.Contains(t, all, f)
	}
}

func TestLoadCatalogs_duplicateName_twoPairs(t *testing.T) {
	root := writeCatalogFiles(t, map[string]string{
		pathAYml: catalogYAML("main"),
		pathBYml: catalogYAML("main"),
		pathCYml: catalogYAML("raw"),
		"d.yml":  catalogYAML("raw"),
	})
	_, diags := config.LoadCatalogs(root)
	errs := errorSummaries(diags)
	require.Len(t, errs, 2)
	all := strings.Join(errs, "\n")
	assert.Contains(t, all, `"main"`)
	assert.Contains(t, all, `"raw"`)
}

func TestLoadCatalogs_duplicateName_deterministic(t *testing.T) {
	root := writeCatalogFiles(t, map[string]string{
		"c.yml":  catalogYAML("main"),
		pathAYml: catalogYAML("main"),
		pathBYml: catalogYAML("main"),
		"d.yml":  catalogYAML("raw"),
		"e.yml":  catalogYAML("raw"),
	})
	first, firstDiags := config.LoadCatalogs(root)
	for i := 0; i < 20; i++ {
		cats, diags := config.LoadCatalogs(root)
		assert.Equal(t, firstDiags, diags)
		assert.Equal(t, first, cats)
	}
}

func TestLoadCatalogs_nameDiffersFromFilename_notDuplicate(t *testing.T) {
	root := writeCatalogFiles(t, map[string]string{
		"a.yml": catalogYAML("alpha"),
		"b.yml": catalogYAML("beta"),
	})
	cats, diags := config.LoadCatalogs(root)
	assert.False(t, diags.HasError(), diags)
	assert.Len(t, cats, 2)
	warnings := 0
	for _, d := range diags {
		if d.Severity == diag.Warning && strings.Contains(d.Summary, "does not match filename") {
			warnings++
		}
	}
	assert.Equal(t, 2, warnings)
}

func TestLoadCatalogs_multipleDistinct(t *testing.T) {
	root := writeCatalogFiles(t, map[string]string{
		pathMainYml: catalogYAML("main"),
		"raw.yml":   catalogYAML("raw"),
	})
	cats, diags := config.LoadCatalogs(root)
	assert.Empty(t, diags)
	require.Len(t, cats, 2)
	assert.Equal(t, "catalogs/main.yml", cats[0].SourceFile)
	assert.Equal(t, "catalogs/raw.yml", cats[1].SourceFile)
}

func TestLoadCatalogs_emptyCatalogNoSchemas(t *testing.T) {
	root := writeCatalogFiles(t, map[string]string{
		"main.yml":  catalogYAML("main"),
		"empty.yml": "name: empty\nuc_name: e\n",
	})
	cats, diags := config.LoadCatalogs(root)
	assert.False(t, diags.HasError(), diags)
	require.Len(t, cats, 2)
	assert.Empty(t, cats[0].Schemas)
}

func TestLoadTarget_ok(t *testing.T) {
	root := testdataPath("project-ok")
	target, diags := config.LoadTarget(root, "dev")
	require.False(t, diags.HasError(), diags)
	assert.Equal(t, "https://dev.azuredatabricks.net", target.Workspace.Host)
	assert.Equal(t, "abc123dev", target.Workspace.WarehouseID)
	require.Contains(t, target.Catalogs, "main")
	assert.Equal(t, "dev", target.Catalogs["main"].UCName)
}

// parallelismGood are the values of apply_parallelism that load, with what they mean.
var parallelismGood = map[string]int{"1": 1, "4": 4, "0x10": 16, "1000000": 1000000}

// parallelismBad are the values that are rejected, each with its text in "(got <v>)".
var parallelismBad = map[string]string{
	"0": "0", "-2": "-2", litFraction: litFraction, litFloat4: litFloat4, "1e2": "1e2", litQuoted4: litQuoted4, "'4'": litQuoted4, "abc": `"abc"`,
	"true": "true", "false": "false", "~": litNullShown, "null": litNullShown, "": litNullShown, "[1]": "a list", "[]": "a list",
	"{a: 1}": "a mapping", "99999999999999999999": "99999999999999999999",
}

// checkParallelismFile runs the apply_parallelism cases of ucat.yml or of a target file through load, which
// writes "<yml>" after one line of its own (so the key is on line 2) and returns the value it read.
func checkParallelismFile(t *testing.T, load func(t *testing.T, yml string) (*int, diag.Diagnostics), file string) {
	t.Helper()
	for v, want := range parallelismGood {
		got, diags := load(t, "apply_parallelism: "+v+"\n")
		require.False(t, diags.HasError(), "%q: %v", v, diags)
		require.NotNil(t, got, v)
		assert.Equal(t, want, *got, v)
	}
	for v, shown := range parallelismBad {
		_, diags := load(t, "apply_parallelism: "+v+"\n")
		require.Len(t, diags, 1, "%q: one diagnostic: %v", v, diags)
		assert.Equal(t, diag.Error, diags[0].Severity, v)
		assert.Equal(t, "apply_parallelism must be a whole number of 1 or more (got "+shown+")", diags[0].Summary, v)
		assert.Equal(t, file+":2", diags[0].Location, v)
	}
	got, diags := load(t, "x-n: &n 2\napply_parallelism: *n\n") // an alias of a whole number is a whole number
	require.False(t, diags.HasError(), diags)
	require.NotNil(t, got)
	assert.Equal(t, 2, *got)
	got, diags = load(t, "x-defaults:\n  apply_parallelism: 0\n") // only the top-level key counts
	require.False(t, diags.HasError(), diags)
	assert.Nil(t, got, "no key: not set")
	got, diags = load(t, "x-a: 1\n")
	require.False(t, diags.HasError(), diags)
	assert.Nil(t, got)
	checkParallelismMerge(t, load, file)
}

// checkParallelismMerge runs the cases of apply_parallelism given through a "<<" merge key: it is read as a
// literal key, an explicit key wins over a merged one, and a nested key is not the setting. The anchor is on
// line 2, so a merged value is located there.
func checkParallelismMerge(t *testing.T, load func(t *testing.T, yml string) (*int, diag.Diagnostics), file string) {
	t.Helper()
	anchor := func(body string) string { return "x-d: &d " + body + "\n" }
	for _, merge := range []string{"<<: *d\n", "<<: [*d]\n", "<<: [*d, *d]\n"} {
		for v, shown := range map[string]string{"0": "0", "-3": "-3", litFloat4: litFloat4, litFraction: litFraction} {
			_, diags := load(t, anchor("{apply_parallelism: "+v+"}")+merge)
			require.Len(t, diags, 1, "%q %q: one diagnostic: %v", merge, v, diags)
			assert.Equal(t, "apply_parallelism must be a whole number of 1 or more (got "+shown+")", diags[0].Summary, v)
			assert.Equal(t, file+":2", diags[0].Location, merge+v)
		}
		got, diags := load(t, anchor("{apply_parallelism: 4}")+merge)
		require.False(t, diags.HasError(), "%q: %v", merge, diags)
		require.NotNil(t, got, merge)
		assert.Equal(t, 4, *got, merge)
		got, diags = load(t, anchor("{apply_parallelism: 0}")+merge+"apply_parallelism: 3\n") // explicit valid wins
		require.False(t, diags.HasError(), "%q: %v", merge, diags)
		require.NotNil(t, got, merge)
		assert.Equal(t, 3, *got, merge)
		_, diags = load(t, anchor("{apply_parallelism: 4}")+merge+"apply_parallelism: "+litFraction+"\n") // explicit invalid: its own error
		require.Len(t, diags, 1, "%q: %v", merge, diags)
		assert.Equal(t, "apply_parallelism must be a whole number of 1 or more (got "+litFraction+")", diags[0].Summary, merge)
		assert.Equal(t, file+":4", diags[0].Location, merge)
		for _, yml := range []string{
			anchor("{x-a: 1}") + merge,                                // the anchor has no such key
			"x-d: &d\n  x-outer:\n    apply_parallelism: 0\n" + merge, // nested in the merged mapping
			"x-d: &d {apply_parallelism: 0}\nx-other:\n  <<: *d\n",    // merged under another key
		} {
			got, diags = load(t, yml)
			require.False(t, diags.HasError(), "%q: %v", yml, diags)
			assert.Nil(t, got, yml)
		}
	}
}

// apply_parallelism of a target file: the same values and errors as in ucat.yml, located in targets/dev.yml.
func TestLoadTarget_ApplyParallelism(t *testing.T) {
	checkParallelismFile(t, func(t *testing.T, yml string) (*int, diag.Diagnostics) {
		root := t.TempDir()
		writeFile(t, root, "targets/dev.yml", "workspace: {}\n"+yml)
		cfg, diags := config.LoadTarget(root, "dev")
		return cfg.ApplyParallelism, diags
	}, "targets/dev.yml")
	// the key is not mixed up with the project's: a target without it does not read the one of ucat.yml
	root := t.TempDir()
	writeFile(t, root, "ucat.yml", "project: p\napply_parallelism: 3\n")
	writeFile(t, root, "targets/dev.yml", "workspace: {}\n")
	cfg, diags := config.LoadTarget(root, "dev")
	require.False(t, diags.HasError(), diags)
	assert.Nil(t, cfg.ApplyParallelism)
}

func TestLoadTarget_missing(t *testing.T) {
	root := testdataPath("project-ok")
	_, diags := config.LoadTarget(root, "nonexistent")
	assert.True(t, diags.HasError())
}

func TestLoadTables_recursive(t *testing.T) {
	root := testdataPath("project-ok")
	proj, diags := config.LoadProject(root)
	require.False(t, diags.HasError())

	tables, diags := config.LoadTables(root, proj)
	require.False(t, diags.HasError(), diags)
	assert.Len(t, tables, 3) // orders, customers, sessions
	for _, tb := range tables {
		assert.Empty(t, tb.NewColumnPosition)
	}

	// new_column_position of ucat.yml reaches every table
	proj.NewColumnPosition = config.NewColumnDeclared
	tables, diags = config.LoadTables(root, proj)
	require.False(t, diags.HasError(), diags)
	for _, tb := range tables {
		assert.Equal(t, config.NewColumnDeclared, tb.NewColumnPosition, tb.Name)
	}
}

func TestLoadTables_duplicate(t *testing.T) {
	root := testdataPath("project-duplicate")
	proj, diags := config.LoadProject(root)
	require.False(t, diags.HasError())

	_, diags = config.LoadTables(root, proj)
	assert.True(t, diags.HasError(), "expected error for duplicate table name")
}

func TestLoadTables_dropTrue(t *testing.T) {
	root := testdataPath("project-drop")
	proj, diags := config.LoadProject(root)
	require.False(t, diags.HasError())

	tables, diags := config.LoadTables(root, proj)
	require.False(t, diags.HasError(), diags)
	require.Len(t, tables, 1)
	assert.True(t, tables[0].Drop)
	assert.Equal(t, "legacy_table", tables[0].Name)
}

func TestLoadTables_sourceFile(t *testing.T) {
	root := testdataPath("project-ok")
	proj, diags := config.LoadProject(root)
	require.False(t, diags.HasError())

	tables, diags := config.LoadTables(root, proj)
	require.False(t, diags.HasError(), diags)
	for _, tbl := range tables {
		assert.NotEmpty(t, tbl.SourceFile, "Table %q should have SourceFile set", tbl.Name)
	}
}

func TestFindProjectRoot_found(t *testing.T) {
	root := testdataPath("project-ok")
	// Call from a subdir
	subdir := filepath.Join(root, "tables", "silver")
	found, err := config.FindProjectRoot(subdir)
	require.NoError(t, err)
	assert.Equal(t, root, found)
}

func TestFindProjectRoot_notFound(t *testing.T) {
	tmp := t.TempDir()
	_, err := config.FindProjectRoot(tmp)
	assert.Error(t, err)
}

// --- strict YAML decoding ---

// writeFile writes content to root/rel, creating parent dirs.
func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0644))
}

// errDiags returns only Error-severity diagnostics.
func errDiags(d diag.Diagnostics) diag.Diagnostics {
	var out diag.Diagnostics
	for _, x := range d {
		if x.Severity == diag.Error {
			out = append(out, x)
		}
	}
	return out
}

// loadTablesFrom writes one table file and loads it via LoadTables.
func loadTablesFrom(t *testing.T, content string) ([]config.Table, diag.Diagnostics) {
	t.Helper()
	root := t.TempDir()
	writeFile(t, root, "tables/silver/orders.yml", content)
	return config.LoadTables(root, config.ProjectConfig{TablesDir: litTables})
}

// requireOneUnsupported asserts exactly one error "field <name> is not supported" located at a path ending with locSuffix.
func requireOneUnsupported(t *testing.T, d diag.Diagnostics, field, locSuffix string) {
	t.Helper()
	errs := errDiags(d)
	require.Len(t, errs, 1, errs)
	assert.Equal(t, fmt.Sprintf("field %q is not supported; if the file was written for a newer ucat, upgrade ucat", field), errs[0].Summary)
	assert.True(t, strings.HasSuffix(errs[0].Location, locSuffix), "location %q should end with %q", errs[0].Location, locSuffix)
}

func TestStrict_unknownField_allLoaders(t *testing.T) {
	cases := map[string]struct {
		field string
		loc   string
		load  func(t *testing.T) diag.Diagnostics
	}{
		litProject: {"bar", locYml2, func(t *testing.T) diag.Diagnostics {
			root := t.TempDir()
			writeFile(t, root, "ucat.yml", "project: p\nbar: 1\n")
			_, d := config.LoadProject(root)
			return d
		}},
		litCatalog: {"foo", "main.yml:3", func(t *testing.T) diag.Diagnostics {
			root := t.TempDir()
			writeFile(t, root, "catalogs/main.yml", "name: main\nuc_name: dev\nfoo: 1\n")
			_, d := config.LoadCatalogs(root)
			return d
		}},
		litTarget: {"baz", "dev.yml:3", func(t *testing.T) diag.Diagnostics {
			root := t.TempDir()
			writeFile(t, root, "targets/dev.yml", "workspace:\n  host: x\nbaz: 1\n")
			_, d := config.LoadTarget(root, "dev")
			return d
		}},
		litTable: {"tblpropertis", "orders.yml:3", func(t *testing.T) diag.Diagnostics {
			_, d := loadTablesFrom(t, "name: orders\nschema: silver\ntblpropertis:\n  a: b\n")
			return d
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			requireOneUnsupported(t, tc.load(t), tc.field, tc.loc)
		})
	}
}

func TestStrict_unknownNestedField(t *testing.T) {
	t.Run("project workspace", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, "ucat.yml", "project: p\nworkspace:\n  hots: x\n")
		_, d := config.LoadProject(root)
		requireOneUnsupported(t, d, "hots", locYml3)
	})
	t.Run("catalog schema", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, "catalogs/main.yml", "name: main\nuc_name: dev\nschemas:\n  silver:\n    ucname: x\n")
		_, d := config.LoadCatalogs(root)
		requireOneUnsupported(t, d, "ucname", "main.yml:5")
	})
	t.Run("target catalog", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, "targets/dev.yml", "catalogs:\n  main:\n    uc_name: dev\n    extra: 1\n")
		_, d := config.LoadTarget(root, "dev")
		requireOneUnsupported(t, d, "extra", "dev.yml:4")
	})
	t.Run("table column", func(t *testing.T) {
		_, d := loadTablesFrom(t, "name: orders\nschema: silver\ncolumns:\n  - name: id\n    type: BIGINT\n  - name: a\n    type: INT\n    foo: 1\n")
		requireOneUnsupported(t, d, "foo", "orders.yml:8")
	})
	t.Run("table clustering", func(t *testing.T) {
		_, d := loadTablesFrom(t, "name: orders\nschema: silver\nclustering:\n  columns: [id]\n  foo: 1\n")
		requireOneUnsupported(t, d, "foo", "orders.yml:5")
	})
}

// TestLoadTables_tagsRejected is a regression for removing Table.Tags: tags used to be silently ignored.
func TestLoadTables_tagsRejected(t *testing.T) {
	_, d := loadTablesFrom(t, "name: orders\nschema: silver\ntags:\n  team: data\n")
	requireOneUnsupported(t, d, "tags", "orders.yml:3")
}

func TestStrict_twoUnknownFields_orderedByLine(t *testing.T) {
	t.Run("table", func(t *testing.T) {
		_, d := loadTablesFrom(t, "name: orders\nzeta: 1\nschema: silver\nalpha: 2\n")
		errs := errDiags(d)
		require.Len(t, errs, 2, errs)
		assert.Equal(t, `field "zeta" is not supported; if the file was written for a newer ucat, upgrade ucat`, errs[0].Summary)
		assert.True(t, strings.HasSuffix(errs[0].Location, "orders.yml:2"), errs[0].Location)
		assert.Equal(t, `field "alpha" is not supported; if the file was written for a newer ucat, upgrade ucat`, errs[1].Summary)
		assert.True(t, strings.HasSuffix(errs[1].Location, "orders.yml:4"), errs[1].Location)
	})
	t.Run("project", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, "ucat.yml", "zeta: 1\nproject: p\nalpha: 2\n")
		_, d := config.LoadProject(root)
		errs := errDiags(d)
		require.Len(t, errs, 2, errs)
		assert.Equal(t, `field "zeta" is not supported; if the file was written for a newer ucat, upgrade ucat`, errs[0].Summary)
		assert.Equal(t, `field "alpha" is not supported; if the file was written for a newer ucat, upgrade ucat`, errs[1].Summary)
		assert.True(t, strings.HasSuffix(errs[0].Location, "ucat.yml:1"), errs[0].Location)
		assert.True(t, strings.HasSuffix(errs[1].Location, locYml3), errs[1].Location)
	})
}

func TestStrict_emptyAndCommentOnlyFiles(t *testing.T) {
	for name, content := range map[string]string{litEmpty: "", "comments": "# nothing here\n# at all\n"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, root, "targets/dev.yml", content)
			_, d := config.LoadTarget(root, "dev")
			assert.Empty(t, d)

			writeFile(t, root, "catalogs/main.yml", content)
			_, d = config.LoadCatalogs(root)
			assert.False(t, d.HasError(), d)

			_, d = loadTablesFrom(t, content)
			assert.False(t, d.HasError(), d)
		})
	}
}

func TestStrict_typeMismatch_hasLine(t *testing.T) {
	_, d := loadTablesFrom(t, "name: orders\nschema: silver\ncolumns: notalist\n")
	errs := errDiags(d)
	require.Len(t, errs, 1, errs)
	assert.True(t, strings.HasSuffix(errs[0].Location, "orders.yml:3"), errs[0].Location)
	assert.NotContains(t, errs[0].Summary, "is not supported")
}

func TestStrict_duplicateKey(t *testing.T) {
	_, d := loadTablesFrom(t, "name: orders\nname: other\nschema: silver\n")
	errs := errDiags(d)
	require.NotEmpty(t, errs)
	assert.True(t, strings.HasSuffix(errs[0].Location, "orders.yml:2"), errs[0].Location)
}

func TestStrict_validFixturesNoDiags(t *testing.T) {
	for _, name := range []string{"project-ok", "project-drop"} {
		t.Run(name, func(t *testing.T) {
			root := testdataPath(name)
			proj, d := config.LoadProject(root)
			assert.Empty(t, d)
			_, d = config.LoadCatalogs(root)
			assert.False(t, d.HasError(), d)
			_, d = config.LoadTables(root, proj)
			assert.Empty(t, d)
		})
	}
	_, d := config.LoadTarget(testdataPath("project-ok"), "dev")
	assert.Empty(t, d)
}

func TestStrict_syntaxErrorStillParseFailure(t *testing.T) {
	_, d := loadTablesFrom(t, "name: [unclosed\n")
	errs := errDiags(d)
	require.NotEmpty(t, errs)
	assert.Contains(t, errs[0].Summary, "failed to parse")
}

// a YAML syntax error is located as <file>:<line> with the reason alone in the summary;
// without a line from the parser the file name stays in the summary.
func TestStrict_syntaxError_allLoaders(t *testing.T) {
	bad := "# c\nname: x\nschema: s\ncolumns: x: y\n"
	cases := map[string]struct {
		loc  string
		load func(t *testing.T, content string) diag.Diagnostics
	}{
		"project": {locYml4, func(t *testing.T, c string) diag.Diagnostics {
			root := t.TempDir()
			writeFile(t, root, "ucat.yml", c)
			_, d := config.LoadProject(root)
			return d
		}},
		"catalog": {"catalogs/main.yml:4", func(t *testing.T, c string) diag.Diagnostics {
			root := t.TempDir()
			writeFile(t, root, "catalogs/main.yml", c)
			_, d := config.LoadCatalogs(root)
			return d
		}},
		"target": {"targets/dev.yml:4", func(t *testing.T, c string) diag.Diagnostics {
			root := t.TempDir()
			writeFile(t, root, "targets/dev.yml", c)
			_, d := config.LoadTarget(root, "dev")
			return d
		}},
		"table": {"tables/silver/orders.yml:4", func(t *testing.T, c string) diag.Diagnostics {
			_, d := loadTablesFrom(t, c)
			return d
		}},
	}
	for name, tc := range cases {
		for _, content := range []string{bad, strings.ReplaceAll(bad, "\n", "\r\n")} {
			t.Run(name, func(t *testing.T) {
				errs := errDiags(tc.load(t, content))
				require.Len(t, errs, 1, errs)
				assert.Equal(t, "failed to parse: mapping values are not allowed in this context", errs[0].Summary)
				assert.Equal(t, tc.loc, errs[0].Location)
			})
		}
	}
}

func TestStrict_syntaxError_noLine(t *testing.T) {
	_, d := loadTablesFrom(t, "a: b: c\n")
	errs := errDiags(d)
	require.Len(t, errs, 1, errs)
	assert.Equal(t, "failed to parse tables/silver/orders.yml: yaml: mapping values are not allowed in this context", errs[0].Summary)
	assert.Equal(t, "tables/silver/orders.yml", errs[0].Location)
}

// a load error shows the path relative to the project root, not an absolute one.
func TestLoadTables_DecodeErrorLocationIsRelative(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "tables", "s")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "t.yml"), []byte("name: t\nfoo: 1\n"), 0o644))

	_, diags := config.LoadTables(root, config.ProjectConfig{TablesDir: litTables})
	require.True(t, diags.HasError())
	assert.Equal(t, "tables/s/t.yml:2", diags[0].Location)
	assert.NotContains(t, diags[0].Location, root)
}

func TestLoadCatalogs_unreadableDir(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod does not deny access on Windows or as root")
	}
	root := writeCatalogFiles(t, map[string]string{"main.yml": "name: main\nuc_name: prod\n"})
	dir := filepath.Join(root, "catalogs")
	require.NoError(t, os.Chmod(dir, 0o000))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	cats, diags := config.LoadCatalogs(root)
	assert.Empty(t, cats)
	require.True(t, diags.HasError())
	assert.Contains(t, diags[0].Summary, "failed to read catalogs/")
	assert.Contains(t, diags[0].Summary, "permission denied")
	assert.NotContains(t, diags[0].Summary, root)
	assert.Equal(t, "catalogs", diags[0].Location)
}

func TestLoadCatalogs_missingDirNoError(t *testing.T) {
	cats, diags := config.LoadCatalogs(t.TempDir())
	assert.Empty(t, diags)
	assert.Empty(t, cats)
}

func TestLoadCatalogs_sortedAndSkipsDirs(t *testing.T) {
	root := writeCatalogFiles(t, map[string]string{
		"b.yml": "name: b\nuc_name: b\n",
		"a.yml": "name: a\nuc_name: a\n",
		"c.yml": "name: c\nuc_name: c\n",
	})
	require.NoError(t, os.Mkdir(filepath.Join(root, "catalogs", "x.yml"), 0o755))

	cats, diags := config.LoadCatalogs(root)
	require.False(t, diags.HasError(), diags)
	var names []string
	for _, c := range cats {
		names = append(names, c.Name)
	}
	assert.Equal(t, []string{"a", "b", "c"}, names)
}

func TestLoadProject_Fields(t *testing.T) {
	for _, v := range []string{"/a", `\a`, litCX, pathCX, "c:x", `\\srv\share`} {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "ucat.yml"), []byte("project: p\ntables_dir: '"+v+"'\n"), 0644))
		_, diags := config.LoadProject(root)
		require.True(t, diags.HasError(), v)
		assert.Equal(t, `tables_dir must be relative to the project root (got "`+v+`")`, diags[0].Summary)
		assert.Equal(t, locYml2, diags[0].Location)
	}
	for _, v := range []string{"tables", "./tables", pathAB, `tables\prod`, `..\tables`, ""} {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "ucat.yml"), []byte("project: p\ntables_dir: '"+v+"'\n"), 0644))
		_, diags := config.LoadProject(root)
		assert.False(t, diags.HasError(), v)
	}
	// new_column_position (same ucat.yml checks): two values, empty is allowed, anything else is an error.
	for _, v := range []string{"end", "declared", ""} {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "ucat.yml"), []byte("project: p\nnew_column_position: '"+v+"'\n"), 0644))
		cfg, diags := config.LoadProject(root)
		assert.False(t, diags.HasError(), v)
		assert.Equal(t, v, cfg.NewColumnPosition)
	}
	for _, v := range []string{"yaml", "Declared", "after"} {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "ucat.yml"), []byte("project: p\nnew_column_position: "+v+"\n"), 0644))
		_, diags := config.LoadProject(root)
		require.True(t, diags.HasError(), v)
		assert.Equal(t, `new_column_position must be "end" or "declared" (got "`+v+`")`, diags[0].Summary)
		assert.Equal(t, locYml2, diags[0].Location)
	}

	// apply_parallelism: a whole number of 1 or more is read as written; everything else is one error
	checkParallelismFile(t, func(t *testing.T, yml string) (*int, diag.Diagnostics) {
		root := t.TempDir()
		writeFile(t, root, "ucat.yml", "project: p\n"+yml)
		cfg, diags := config.LoadProject(root)
		return cfg.ApplyParallelism, diags
	}, "ucat.yml")

	// pull_tblproperties: valid lists and the absent key
	for yml, want := range map[string][]string{
		"project: p\npull_tblproperties: [a, b.*]\n":     {"a", "b.*"},
		"project: p\npull_tblproperties: []\n":           nil,
		"project: p\n":                                   nil,
		"project: p\npull_tblproperties:\n  - delta.*\n": {"delta.*"},
	} {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "ucat.yml"), []byte(yml), 0644))
		cfg, diags := config.LoadProject(root)
		assert.False(t, diags.HasError(), yml)
		assert.ElementsMatch(t, want, cfg.PullTblProperties, yml)
	}
	// invalid lists: exact summary and the line of the offending entry (the key line for flow style)
	const pre = "pull_tblproperties: "
	allMsg := pre + `"all" is only allowed as the --tblproperties flag, not in the list; list the keys or masks instead`
	for _, tc := range []struct{ yml, summary, loc string }{
		{"project: p\npull_tblproperties:\n  - a\n  - \"\"\n", pre + "entry 2 is empty", locYml4},
		{"project: p\npull_tblproperties:\n  - a\n  -\n", pre + "entry 2 is empty", locYml4},
		{"project: p\npull_tblproperties:\n  - a\n  - \"  \"\n", pre + "entry 2 is empty", locYml4},
		{"project: p\npull_tblproperties: [a, \"\"]\n", pre + "entry 2 is empty", locYml2},
		{"project: p\npull_tblproperties: [a,\n  \"\"]\n", pre + "entry 2 is empty", locYml3},
		{"project: p\npull_tblproperties:\n  - a\n  - \"a \"\n", pre + `entry 2 "a " has surrounding spaces`, locYml4},
		{"project: p\npull_tblproperties:\n  - \" a\"\n", pre + `entry 1 " a" has surrounding spaces`, locYml3},
		{"project: p\npull_tblproperties:\n  - \"a,b\"\n", pre + `"a,b" contains a comma; write each key as its own entry`, locYml3},
		{"project: p\npull_tblproperties:\n  - \"*\"\n", pre + "a lone * is not allowed; list the keys or prefix masks you want", locYml3},
		{"project: p\npull_tblproperties:\n  - a*b\n", pre + `* is only allowed at the end of a mask, got "a*b"`, locYml3},
		{"project: p\npull_tblproperties:\n  - all\n", allMsg, locYml3},
		{"project: p\npull_tblproperties:\n  - x\n  - all\n", allMsg, locYml4},
		{"project: p\npull_tblproperties: [all, x]\n", allMsg, locYml2},
		{"project: p\npull_tblproperties:\n  - none\n", pre + `"none" is not a mask; remove the key to write no properties`, locYml3},
		{"project: p\npull_tblproperties:\n  - a\n  - b\n  - a\n", pre + `duplicate mask "a" (entries 1 and 3)`, "ucat.yml:5"},
	} {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "ucat.yml"), []byte(tc.yml), 0644))
		_, diags := config.LoadProject(root)
		require.True(t, diags.HasError(), tc.yml)
		assert.Equal(t, tc.summary, diags[0].Summary, tc.yml)
		assert.Equal(t, tc.loc, diags[0].Location, tc.yml)
	}
	// a scalar instead of a list is a type error of the strict loader
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "ucat.yml"), []byte("project: p\npull_tblproperties: owner\n"), 0644))
	_, diags := config.LoadProject(root)
	require.True(t, diags.HasError())
	assert.Contains(t, diags[0].Location, locYml2)
}
