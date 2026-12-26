package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ninilich/ucat/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The layout is a contract with existing projects: these literals must not change.
func TestLayoutConstants(t *testing.T) {
	assert.Equal(t, "ucat.yml", config.ProjectFile)
	assert.Equal(t, "catalogs", config.CatalogsDir)
	assert.Equal(t, "targets", config.TargetsDir)
	assert.Equal(t, "tables", config.DefaultTablesDir)
	assert.Equal(t, ".yml", config.YAMLExt)
}

func TestLayoutFiles(t *testing.T) {
	assert.Equal(t, "catalogs/main.yml", config.CatalogFile("main"))
	assert.Equal(t, "targets/dev.yml", config.TargetFile("dev"))
	assert.Equal(t, "targets/<name>.yml", config.TargetFile("<name>"))
	assert.Equal(t, "catalogs/.yml", config.CatalogFile(""), "no validation here: callers validate names")
}

func TestTableFile(t *testing.T) {
	cases := map[string]struct{ dir, schema, name, want string }{
		"default":         {"tables", litSilver2, litOrders, "tables/silver/orders.yml"},
		"nested dir":      {"defs/tables", litSilver2, litOrders, "defs/tables/silver/orders.yml"},
		"backslash dir":   {`defs\tables`, litSilver2, litOrders, "defs/tables/silver/orders.yml"},
		"trailing slash":  {"tables/", litSilver2, litOrders, "tables/silver/orders.yml"},
		"dot dir":         {".", litSilver2, "orders", "silver/orders.yml"},
		"parent dir":      {"../x", litSilver2, "orders", "../x/silver/orders.yml"},
		"unicode":         {"таблицы", "серебро", "заказы", "таблицы/серебро/заказы.yml"},
		"windows trailer": {`tables\`, "s", "t", "tables/s/t.yml"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.want, config.TableFile(c.dir, c.schema, c.name))
		})
	}
}

const (
	pathGlobalCatalog = "catalogs/a.yml"
	pathDefsTables    = "defs/tables"
	pathTablesSlash   = "tables/"
	pathParentX       = "../x"
	pathDotTables     = "./tables"
	pathTableFile     = "tables/s/t.yml"
	pathOrdersFile    = "tables/silver/orders.yml"
)

// A global file is decided first, whatever the tables directory is; inside tables_dir every path is
// "in the tables dir" (the caller decides by extension); a name that only starts like tables_dir is not inside.
func TestClassifyPath(t *testing.T) {
	cases := []struct {
		name, tablesDir, rel string
		want                 config.PathClass
	}{
		{"project file", litTables, pathProjectFile, config.PathGlobal},
		{"catalog file", litTables, pathGlobalCatalog, config.PathGlobal},
		{"catalogs any extension and depth", litTables, "catalogs/sub/x.txt", config.PathGlobal},
		{"target file", litTables, "targets/prod.yml", config.PathGlobal},
		{"target README", litTables, "targets/README.md", config.PathGlobal},
		{"target without extension", litTables, "targets/anything", config.PathGlobal},
		{"table file", litTables, pathTableFile, config.PathInTablesDir},
		{"table README", litTables, "tables/s/README.md", config.PathInTablesDir},
		{"upper-case extension", litTables, "tables/a.YML", config.PathInTablesDir},
		{"yaml", litTables, "tables/s/t.yaml", config.PathInTablesDir},
		{"prefix is not a directory", litTables, "tablesx/s.yml", config.PathOther},
		{"docs", litTables, "docs/a.md", config.PathOther},
		{"ucat.yaml is not the project file", litTables, "ucat.yaml", config.PathOther},
		{"UCAT.yml is not the project file", litTables, "UCAT.yml", config.PathOther},
		{"catalogs without slash", litTables, "catalogsx/a.yml", config.PathOther},
		{"the directory itself", litTables, litTables, config.PathOther},
		{"nested tables dir", pathDefsTables, "defs/tables/s/t.yml", config.PathInTablesDir},
		{"nested tables dir, outside", pathDefsTables, pathTableFile, config.PathOther},
		{"dot: any file is inside", ".", "s/t.yml", config.PathInTablesDir},
		{"dot: README is inside", ".", "README.md", config.PathInTablesDir},
		{"dot: project file is still global", ".", pathProjectFile, config.PathGlobal},
		{"dot: catalogs are still global", ".", pathGlobalCatalog, config.PathGlobal},
		{"dot: targets are still global", ".", pathTargetDev, config.PathGlobal},
		{"tables dir named catalogs: global wins", "catalogs", "catalogs/s/t.yml", config.PathGlobal},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, config.ClassifyPath(c.tablesDir, c.rel))
		})
	}
}

func TestCleanTablesDirAndInsideProject(t *testing.T) {
	for in, want := range map[string]string{
		litTables: litTables, pathDotTables: litTables, pathTablesSlash: litTables, `tables\`: litTables, `defs\tables`: pathDefsTables,
		".": ".", "./": ".", "a//b": pathAB,
	} {
		assert.Equal(t, want, config.CleanTablesDir(in), in)
	}
	for in, want := range map[string]bool{
		litTables: true, pathDotTables: true, pathTablesSlash: true, pathAB: true, `a\b`: true, ".": true, "a..b/c": true, "..x": true,
		"..": false, pathParentX: false, `..\x`: false, "a/../b": false, "a/..": false, "./../x": false,
		"/abs/tables": false, `\abs`: false, `C:\abs`: false, "c:/abs": false,
	} {
		assert.Equal(t, want, config.TablesDirInsideProject(in), in)
	}
}

func TestYAMLExtensions(t *testing.T) {
	for name, want := range map[string]struct{ like, reads bool }{
		pathAYml: {true, true}, "a.yaml": {true, false}, "a.YML": {true, false}, "a.Yaml": {true, false}, "a.YAML": {true, false},
		"a.yml.bak": {false, false}, "a.txt": {false, false}, "README.md": {false, false}, "yml": {false, false}, ".yml": {true, true},
		"a.yml ": {true, false}, "a.yml\t": {true, false}, "a.YAML ": {true, false}, "a.yml \t": {true, false}, "a.txt ": {false, false}, "a.yml x": {false, false},
	} {
		assert.Equal(t, want.like, config.IsYAMLLike(name), "IsYAMLLike %s", name)
		assert.Equal(t, want.reads, config.ReadsYAML(name), "ReadsYAML %s", name)
	}
}

func TestNormalizeListPath(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name, line, want string
		ok               bool
	}{
		{"clean", pathOrdersFile, pathOrdersFile, true},
		{"dot slash", "./" + pathOrdersFile, pathOrdersFile, true},
		{"double slash", "./tables//silver/orders.yml", pathOrdersFile, true},
		{"backslashes", `tables\silver\orders.yml`, pathOrdersFile, true},
		{"dot backslash", `.\tables\silver\orders.yml`, pathOrdersFile, true},
		{"dot dot inside", "tables/x/../silver/orders.yml", pathOrdersFile, true},
		{"trailing slash", pathTablesSlash, litTables, true},
		{"spaces belong to the name", "tables/my table.yml", "tables/my table.yml", true},
		{"unicode", "tables/серебро/заказы.yml", "tables/серебро/заказы.yml", true},
		{"the root", ".", "", false},
		{"dot slash only", "./", "", false},
		{"parent", "..", "", false},
		{"parent file", "../x.yml", "", false},
		{"escapes through the middle", "tables/../../x.yml", "", false},
		{"backslash parent", `..\x.yml`, "", false},
		{"absolute outside", "/etc/passwd", "", false},
		{"unc-like", `\\server\share\x.yml`, "", false},
		// Mutation caught: NormalizeListPath without the shared drive-letter check (a "C:/..." line would be a
		// relative path inside the project).
		{"windows drive, backslashes", `C:\Users\x\tables\silver\orders.yml`, "", false},
		{"windows drive, slashes", "c:/proj/tables/silver/orders.yml", "", false},
		{"windows drive-relative", "C:tables/silver/orders.yml", "", false},
		{"absolute root itself", root, "", false},
		{"absolute inside", filepath.Join(root, litTables, "silver", "orders.yml"), pathOrdersFile, true},
		{"absolute inside, unclean", filepath.Join(root, litTables) + "/./silver//orders.yml", pathOrdersFile, true},
		{"absolute sibling with the same prefix", root + "-other/tables/a.yml", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := config.NormalizeListPath(root, c.line)
			assert.Equal(t, c.ok, ok)
			assert.Equal(t, c.want, got)
		})
	}

	// A root that does not exist cannot be resolved through symlinks: an absolute path that the plain
	// comparison puts outside stays outside (no panic, no guess). A path inside it is still found by the plain comparison.
	t.Run("root does not exist", func(t *testing.T) {
		gone := filepath.Join(root, "no-such-root")
		got, ok := config.NormalizeListPath(gone, filepath.Join(root, "elsewhere", "orders.yml"))
		assert.False(t, ok)
		assert.Empty(t, got)
		got, ok = config.NormalizeListPath(gone, filepath.Join(gone, pathOrdersFile))
		assert.True(t, ok)
		assert.Equal(t, pathOrdersFile, got)
	})
}

// The root and the listed path may spell the same directory differently (macOS /var and /private/var):
// a symlink is resolved when the plain comparison puts the path outside.
func TestNormalizeListPath_Symlinks(t *testing.T) {
	realDir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	require.NoError(t, os.MkdirAll(filepath.Join(realDir, litTables, "silver"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(realDir, pathOrdersFile), nil, 0o644))

	got, ok := config.NormalizeListPath(link, filepath.Join(realDir, pathOrdersFile))
	assert.True(t, ok, "root is a link, the path is realDir")
	assert.Equal(t, pathOrdersFile, got)
	got, ok = config.NormalizeListPath(realDir, filepath.Join(link, pathOrdersFile))
	assert.True(t, ok, "root is realDir, the path goes through the link")
	assert.Equal(t, pathOrdersFile, got)

	// an absolute path that is not under the root, even through links, is outside
	_, ok = config.NormalizeListPath(realDir, filepath.Join(t.TempDir(), "missing.yml"))
	assert.False(t, ok)
}

// A path to a file that does not exist (a deleted file in a git diff) still gets its relative form when the
// root is reached through a symlink, under the real path or under the link; a missing path outside stays out.
func TestNormalizeListPath_MissingThroughSymlink(t *testing.T) {
	realDir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	require.NoError(t, os.MkdirAll(filepath.Join(realDir, litTables), 0o755))
	const missing = "tables/gone/deep/x.yml"
	for _, tc := range []struct{ name, root, abs, want string }{
		{"root link, real path, missing file", link, filepath.Join(realDir, litTables, "gone.yml"), "tables/gone.yml"},
		{"root link, real path, missing nested dir", link, filepath.Join(realDir, filepath.FromSlash(missing)), missing},
		{"root real, link path, missing file", realDir, filepath.Join(link, litTables, "gone.yml"), "tables/gone.yml"},
		{"root real, link path, missing nested dir", realDir, filepath.Join(link, filepath.FromSlash(missing)), missing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := config.NormalizeListPath(tc.root, tc.abs)
			assert.True(t, ok)
			assert.Equal(t, tc.want, got)
		})
	}
	outside := t.TempDir()
	for _, root := range []string{realDir, link} {
		_, ok := config.NormalizeListPath(root, filepath.Join(outside, "a", "b", "gone.yml"))
		assert.False(t, ok, "missing nested path outside the root")
		_, ok = config.NormalizeListPath(root, filepath.Join(realDir, "..", filepath.Base(outside), "gone.yml"))
		assert.False(t, ok, "missing path that leaves the root through ..")
	}
}
