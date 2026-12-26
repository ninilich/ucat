package cmd

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/diag"
	"github.com/spf13/cobra"
)

const (
	flagFilesFrom = "files-from"
	stdinSource   = "stdin"
	listStdinArg  = "-"
	cmdApplyName  = "apply"
)

// addFilesFromFlag binds --files-from to c (plan, apply). There is no short form and no ucat.yml key.
func (a *app) addFilesFromFlag(c *cobra.Command) {
	c.Flags().StringVar(&a.filesFrom, flagFilesFrom, "", "limit the run to the tables whose files are listed: a file with one path per line, relative to the project root, or - for stdin (see below)")
}

// filesFromHelp is the paragraph about --files-from in the long help of plan and apply.
const filesFromHelp = `--files-from <path|-> limits the run to the tables whose files are listed (one path per line, relative to the project
root; "-" reads the list from stdin). Use it to compare only what a pull request changed, for example
git diff --name-only --relative --diff-filter=d origin/main... > changed.txt. A change in ucat.yml, catalogs/ or
targets/ in the list compares the whole project; an empty list compares nothing and does not connect to Databricks.
It cannot be combined with --schema or --table.`

// fileList is a parsed --files-from list: source names where it came from for messages, entries are
// the non-blank lines, normalized only for the line ends (see parseFileList).
type fileList struct {
	source  string
	entries []string
}

// checkFilesFrom validates the flag and its combinations; it runs first, before -t is required, and
// does nothing without --files-from. The first problem is returned.
func (a *app) checkFilesFrom(cmd *cobra.Command) error {
	if !cmd.Flags().Changed(flagFilesFrom) {
		return nil
	}
	if a.filesFrom == "" {
		return fmt.Errorf("--files-from needs a file path, or - to read the list from stdin")
	}
	if len(a.selSchemas) > 0 || len(a.selTables) > 0 {
		return fmt.Errorf("--files-from cannot be combined with --schema or --table")
	}
	if a.filesFrom != listStdinArg {
		return nil
	}
	if cmd.Name() == cmdApplyName && !a.autoApprove {
		return fmt.Errorf("apply --files-from - needs --auto-approve: stdin carries the list, so it cannot also answer the confirmation prompt")
	}
	if a.isTTY(cmd.InOrStdin()) {
		example := "git diff --name-only --relative | ucat plan -t dev --files-from -"
		if cmd.Name() == cmdApplyName {
			example = "git diff --name-only --relative | ucat apply -t dev --files-from - --auto-approve"
		}
		return fmt.Errorf("--files-from -: stdin is a terminal; pipe the list in, for example: %s", example)
	}
	return nil
}

// readFileList reads and parses the list named by --files-from; nil without the flag. A relative path is
// relative to the working directory, like any command-line path.
func (a *app) readFileList(cmd *cobra.Command) (*fileList, error) {
	if !cmd.Flags().Changed(flagFilesFrom) {
		return nil, nil
	}
	var data []byte
	var err error
	source := stdinSource
	if a.filesFrom == listStdinArg {
		data, err = io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return nil, fmt.Errorf("failed to read the file list from stdin: %s", diag.ErrText(err))
		}
	} else {
		source = fmt.Sprintf("%q", a.filesFrom)
		data, err = os.ReadFile(a.filesFrom)
		if err != nil {
			return nil, fmt.Errorf("failed to read the file list %s: %s", source, diag.ErrText(err))
		}
	}
	entries, err := parseFileList(data, source)
	if err != nil {
		return nil, err
	}
	return &fileList{source: source, entries: entries}, nil
}

// parseFileList splits the list into its paths: a UTF-8 BOM is removed, NUL bytes (UTF-16) are an error, lines
// end with LF or CRLF, blank lines are skipped and other lines are kept as they are (spaces belong to a
// file name). A line that starts with a quote is an error: git quotes names with special characters.
func parseFileList(data []byte, source string) ([]string, error) {
	data = bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, fmt.Errorf("the file list %s is not UTF-8 text (it contains NUL bytes; UTF-16 files, for example from PowerShell redirection, are not supported): write one path per line in UTF-8", source)
	}
	var entries []string
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, `"`) {
			return nil, fmt.Errorf("the file list %s, line %d: the path starts with a quote (git quotes file names with special characters): list the names without quotes, for example with git -c core.quotePath=false", source, i+1)
		}
		entries = append(entries, line)
	}
	return entries, nil
}

// fileSelection is the tables picked by a file list. whole means a global file is in the list and the whole
// project is compared; otherwise files holds the YAML files of the picked tables. unmatched are the YAML
// files inside tables_dir that define no table.
type fileSelection struct {
	whole     bool
	files     map[string]bool
	unmatched []string
}

// newFileSelection classifies the entries (see config.ClassifyPath) against the project tables. tablesDir
// is cleaned (config.CleanTablesDir). It returns the selection and its warnings, in the order: a global
// file, files without a table (list order), the hint about paths that are not project paths.
func newFileSelection(root, tablesDir string, entries []string, tables []config.Table) (*fileSelection, diag.Diagnostics) {
	sel := &fileSelection{files: map[string]bool{}}
	var diags diag.Diagnostics
	byFile := map[string]bool{}
	for _, t := range tables {
		byFile[t.SourceFile] = true
	}
	seen := map[string]bool{}
	recognized := 0
	var candidates []string
	for _, line := range entries {
		rel, ok := config.NormalizeListPath(root, line)
		if !ok || seen[rel] {
			continue
		}
		seen[rel] = true
		switch config.ClassifyPath(tablesDir, rel) {
		case config.PathGlobal:
			recognized++
			if !sel.whole {
				sel.whole = true
				diags.Append(warn(rel + " is in the file list: comparing the whole project"))
			}
		case config.PathInTablesDir:
			recognized++
			if config.IsYAMLLike(rel) {
				candidates = append(candidates, rel)
			}
		case config.PathOther:
			// A line with whitespace before the path ("  tables/s/t.yml") is a typo of a table file just
			// like one with whitespace after it: the same warning and scope.unmatched, never a selection.
			if trimmed := strings.TrimLeft(rel, " \t"); trimmed != rel &&
				config.ClassifyPath(tablesDir, trimmed) == config.PathInTablesDir && config.IsYAMLLike(trimmed) {
				recognized++
				candidates = append(candidates, rel)
			}
		}
	}
	diags = append(diags, sel.addCandidates(candidates, byFile)...)
	if len(entries) > 0 && recognized == 0 {
		diags.Append(warn(fmt.Sprintf("none of the %d paths in the file list is a file of the project: paths must be relative to the project root (when the project is in a subdirectory of the repository, use git diff --relative)", len(entries))))
	}
	return sel, diags
}

// addCandidates sorts the YAML files of tables_dir into the selected tables and the unmatched files.
func (f *fileSelection) addCandidates(candidates []string, byFile map[string]bool) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, rel := range candidates {
		if byFile[rel] {
			f.files[rel] = true
			continue
		}
		f.unmatched = append(f.unmatched, rel)
		text := rel + " is in the file list but defines no table"
		if !config.ReadsYAML(rel) || strings.TrimLeft(rel, " \t") != rel {
			text += " (only *.yml files are read)"
		}
		diags.Append(warn(text))
	}
	return diags
}

// warn is a warning without a location.
func warn(summary string) diag.Diagnostic {
	return diag.Diagnostic{Severity: diag.Warning, Summary: summary}
}

// pick returns the tables of the selection in project order: all of them when a global file is listed.
func (f *fileSelection) pick(tables []config.Table) []config.Table {
	if f.whole {
		return tables
	}
	var picked []config.Table
	for _, t := range tables {
		if f.files[t.SourceFile] {
			picked = append(picked, t)
		}
	}
	return picked
}

// summary is the stderr line about the selection: picked of all tables of the project.
func (f *fileSelection) summary(picked, all int) string {
	switch {
	case f.whole:
		return fmt.Sprintf("--files-from: comparing all %d tables", all)
	case picked == 0:
		return "--files-from: no tables selected; nothing is compared"
	default:
		return fmt.Sprintf("--files-from: comparing %d of %d tables", picked, all)
	}
}

// nothing reports that the selection compares no table, so nothing has to be read from UC.
func (f *fileSelection) nothing(picked int) bool { return !f.whole && picked == 0 }
