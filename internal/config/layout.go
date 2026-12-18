package config

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Project layout: the one place that knows where ucat looks for (and writes) its files.
// Paths returned by the functions below are relative to the project root and use "/"
// on every OS (see SlashPath); callers join them to a root with filepath.FromSlash.
const (
	// ProjectFile is the manifest in the project root.
	ProjectFile = "ucat.yml"
	// CatalogsDir holds one <catalog>.yml per logical catalog.
	CatalogsDir = "catalogs"
	// TargetsDir holds one <target>.yml per deployment target.
	TargetsDir = "targets"
	// DefaultTablesDir is the tables directory when ucat.yml sets no tables_dir.
	DefaultTablesDir = "tables"

	// NewColumnEnd and NewColumnDeclared are the values of ucat.yml new_column_position.
	NewColumnEnd      = "end"
	NewColumnDeclared = "declared"
	// ReservedAll and ReservedNone are the special --tblproperties values (neither is allowed in
	// the ucat.yml list pull_tblproperties).
	ReservedAll  = "all"
	ReservedNone = "none"
	// YAMLExt is the extension of every ucat YAML file; *.yaml files are ignored.
	YAMLExt = ".yml"
)

// CatalogFile returns the project-relative path of the catalog file for a logical catalog name.
func CatalogFile(name string) string { return CatalogsDir + "/" + name + YAMLExt }

// TargetFile returns the project-relative path of the target file for a target name.
func TargetFile(name string) string { return TargetsDir + "/" + name + YAMLExt }

// TableFile returns the project-relative path of the table file for a table in a logical schema,
// under tablesDir (ProjectConfig.TablesDir, either slash spelling): <tablesDir>/<schema>/<name>.yml.
func TableFile(tablesDir, schema, name string) string {
	return path.Join(SlashPath(tablesDir), schema, name+YAMLExt)
}

// hasYAMLExt reports whether a file name ends in YAMLExt.
func hasYAMLExt(name string) bool { return strings.HasSuffix(name, YAMLExt) }

// PathClass says what a path of a file list (plan/apply --files-from) is for the project.
type PathClass int

// The classes of a path relative to the project root.
const (
	// PathOther is a path that is not a file of the project (docs, CI files, a table-like name outside tables_dir).
	PathOther PathClass = iota
	// PathGlobal is ucat.yml or anything under catalogs/ or targets/: a change there can touch every table.
	PathGlobal
	// PathInTablesDir is a path inside the tables directory.
	PathInTablesDir
)

// ClassifyPath classifies rel, a cleaned path relative to the project root with "/" (see NormalizeListPath).
// tablesDir is the tables directory in its cleaned form (CleanTablesDir). Global files come first, so with
// tables_dir "." the project files are still global.
func ClassifyPath(tablesDir, rel string) PathClass {
	if rel == ProjectFile || strings.HasPrefix(rel, CatalogsDir+"/") || strings.HasPrefix(rel, TargetsDir+"/") {
		return PathGlobal
	}
	if tablesDir == "." || strings.HasPrefix(rel, tablesDir+"/") {
		return PathInTablesDir
	}
	return PathOther
}

// CleanTablesDir returns tablesDir (either slash spelling) cleaned: "./tables" and "tables/" are "tables".
func CleanTablesDir(tablesDir string) string { return path.Clean(SlashPath(tablesDir)) }

// TablesDirInsideProject reports whether tablesDir stays inside the project: it is not absolute and has
// no ".." element (so "a/../b" is not inside either).
func TablesDirInsideProject(tablesDir string) bool {
	p := SlashPath(tablesDir)
	if isAbsolutePath(p) {
		return false
	}
	for _, elem := range strings.Split(p, "/") {
		if elem == ".." {
			return false
		}
	}
	return true
}

// IsYAMLLike reports whether name has a .yml or .yaml extension in any letter case. Trailing spaces and
// tabs are ignored here (a list line "a/b.yml " is a typo of a YAML file), but ReadsYAML still says no.
func IsYAMLLike(name string) bool {
	ext := strings.ToLower(path.Ext(strings.TrimRight(name, " \t")))
	return ext == ".yml" || ext == ".yaml"
}

// ReadsYAML reports whether ucat reads the file name as YAML: only the exact extension .yml.
func ReadsYAML(name string) bool { return hasYAMLExt(name) }

var absListPathRe = regexp.MustCompile(`^[A-Za-z]:`)

// NormalizeListPath turns a line of a file list into a cleaned path relative to the project root, with "/".
// Backslashes become slashes, an absolute path is made relative to root (symlinks of both are resolved
// when the plain comparison puts it outside), the result is path.Clean-ed. ok is false for a path that is
// the root itself or outside it.
func NormalizeListPath(root, line string) (rel string, ok bool) {
	p := SlashPath(line)
	if strings.HasPrefix(p, "/") || absListPathRe.MatchString(p) {
		r, inside := relToRoot(root, filepath.FromSlash(p))
		if !inside {
			return "", false
		}
		p = SlashPath(r)
	}
	p = path.Clean(p)
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return "", false
	}
	return p, true
}

// relToRoot returns abs relative to root and whether it is inside root; it retries with symlinks
// resolved (macOS /var against /private/var). abs may name a file that does not exist (a deleted file
// in a git diff): the symlinks are then resolved on its longest existing parent directory.
func relToRoot(root, abs string) (string, bool) {
	if r, err := filepath.Rel(root, abs); err == nil && !outside(r) {
		return r, true
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	realAbs, ok := evalExistingParent(abs)
	if !ok {
		return "", false
	}
	r, err := filepath.Rel(realRoot, realAbs)
	if err != nil || outside(r) {
		return "", false
	}
	return r, true
}

// evalExistingParent resolves the symlinks of the longest existing prefix of abs and appends the rest.
func evalExistingParent(abs string) (string, bool) {
	abs = filepath.Clean(abs)
	rest := ""
	for cur := abs; ; {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(resolved, rest), true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// outside reports whether a relative path leaves its base.
func outside(rel string) bool {
	rel = SlashPath(rel)
	return rel == ".." || strings.HasPrefix(rel, "../")
}
