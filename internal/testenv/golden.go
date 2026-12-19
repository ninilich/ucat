package testenv

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// UpdateEnv is the environment variable that makes AssertGolden rewrite the golden files instead of
// comparing with them: UCAT_UPDATE_GOLDEN=1 go test ./cmd ./internal/config ./internal/differ
const UpdateEnv = "UCAT_UPDATE_GOLDEN"

// goldens are the absolute paths AssertGolden was called with, for the orphan check of RunMain.
var goldens sync.Map

// AssertGolden compares got with the file at path (relative paths are relative to the package directory;
// a test that changes the working directory passes an absolute path). With UCAT_UPDATE_GOLDEN=1 it
// writes the file instead.
func AssertGolden(t *testing.T, path, got string) {
	t.Helper()
	abs, err := filepath.Abs(path)
	require.NoError(t, err)
	goldens.Store(abs, true)
	if os.Getenv(UpdateEnv) == "1" {
		require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
		require.NoError(t, os.WriteFile(abs, []byte(got), 0o644))
		return
	}
	want, err := os.ReadFile(abs)
	require.NoError(t, err, "missing golden file %s; create it with %s=1 go test ./...", path, UpdateEnv)
	assert.Equal(t, string(want), got, "golden mismatch for %s (rewrite with %s=1 if the change is intended)", path, UpdateEnv)
}

// RunMain is the body of TestMain of a package with golden files in goldenDir: it calls Clear, runs the
// tests and, when every test ran and passed (no -run, -skip, -short, -list, -bench, -fuzz, -failfast: the tests did not all run), fails if a *.golden file in
// goldenDir was not used by AssertGolden (an orphan left behind by a rename or a deleted test).
func RunMain(m *testing.M, goldenDir string) int {
	Clear()
	code := m.Run()
	if code != 0 || os.Getenv(UpdateEnv) == "1" || testing.Short() || filterSet("test.run") || filterSet("test.skip") ||
		filterSet("test.list") || filterSet("test.bench") || filterSet("test.fuzz") || filterSet("test.failfast") {
		return code
	}
	files, err := filepath.Glob(filepath.Join(goldenDir, "*.golden"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "golden orphan check:", err)
		return 1
	}
	var orphans []string
	for _, f := range files {
		abs, _ := filepath.Abs(f)
		if _, ok := goldens.Load(abs); !ok {
			orphans = append(orphans, f)
		}
	}
	if len(orphans) > 0 {
		sort.Strings(orphans)
		fmt.Fprintf(os.Stderr, "FAIL: golden files no test uses (delete them): %v\n", orphans)
		return 1
	}
	return 0
}

func filterSet(name string) bool {
	f := flag.Lookup(name)
	return f != nil && f.Value.String() != "" && f.Value.String() != "false"
}
