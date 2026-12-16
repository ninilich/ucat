package cmd

// json_output_test.go covers plan/apply --json and plan exit codes.

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scopeAllJSON is the scope block of a run without --schema/--table: the whole project.
const scopeAllJSON = `{"tables":null,"unmatched":[]}`

// scopeOf returns the raw text of the scope block of a one-line plan/apply JSON, and checks that scope is
// the last field (the document ends with the block and the closing brace). Raw text, because a decoder
// reads null and [] alike.
func scopeOf(t *testing.T, stdout string) string {
	t.Helper()
	const key = `,"scope":`
	i := strings.LastIndex(stdout, key)
	require.GreaterOrEqual(t, i, 0, "no scope in %q", stdout)
	require.True(t, strings.HasSuffix(stdout, "}\n"), "stdout=%q", stdout)
	return strings.TrimSuffix(stdout[i+len(key):], "}\n")
}

var jsonSilverRef = backend.SchemaRef{UCCatalog: litDev, UCSchema: litSilver}

type planJSON struct {
	Summary struct {
		Add     int `json:"add"`
		Change  int `json:"change"`
		Destroy int `json:"destroy"`
	} `json:"summary"`
	Changes []struct {
		Op          string `json:"op"`
		Destructive bool   `json:"destructive"`
	} `json:"changes"`
}

// applyFailureJSON is one element of "failures" of apply --json (the shape the old "failed" had).
type applyFailureJSON struct {
	Op          string `json:"op"`
	Step        int    `json:"step"`
	Catalog     string `json:"catalog"`
	Schema      string `json:"schema"`
	Table       string `json:"table"`
	Column      string `json:"column"`
	Path        string `json:"path"`
	Description string `json:"description"`
	Error       string `json:"error"`
}

type applyJSON struct {
	SchemaVersion int                `json:"schema_version"`
	Total         int                `json:"total"`
	Applied       int                `json:"applied"`
	Skipped       int                `json:"skipped"`
	Aborted       string             `json:"aborted"`
	AppliedSteps  []int              `json:"applied_steps"`
	Failures      []applyFailureJSON `json:"failures"`
}

// wantApplyJSON is the decoded apply --json of a run without failures that applied steps 1..applied:
// both arrays are empty or full, never nil (null in the text).
func wantApplyJSON(total, applied, skipped int, aborted string) applyJSON {
	steps := []int{}
	for i := 1; i <= applied; i++ {
		steps = append(steps, i)
	}
	return applyJSON{SchemaVersion: 1, Total: total, Applied: applied, Skipped: skipped, Aborted: aborted, AppliedSteps: steps, Failures: []applyFailureJSON{}}
}

// assertApplyJSONInvariants checks what holds for every apply --json: applied_steps and failures are
// arrays in the text (never null), they stand before scope in the fixed order, applied == len(applied_steps)
// and skipped = total - applied - len(failures). It returns the decoded result.
func assertApplyJSONInvariants(t *testing.T, stdout string) applyJSON {
	t.Helper()
	var r applyJSON
	decodeSingleJSON(t, stdout, &r)
	assert.NotContains(t, stdout, `"applied_steps":null`)
	assert.NotContains(t, stdout, `"failures":null`)
	assert.NotContains(t, stdout, `"failed"`, "the field failed is replaced by failures")
	iSteps, iFail, iScope := strings.Index(stdout, `,"applied_steps":[`), strings.Index(stdout, `,"failures":[`), strings.LastIndex(stdout, `,"scope":`)
	assert.True(t, 0 < iSteps && iSteps < iFail && iFail < iScope, "order applied_steps, failures, scope: %q", stdout)
	assert.True(t, strings.HasPrefix(stdout, `{"schema_version":1,"total":`), "%q", stdout)
	assert.NotNil(t, r.AppliedSteps)
	assert.NotNil(t, r.Failures)
	assert.Equal(t, r.Applied, len(r.AppliedSteps))
	assert.Equal(t, r.Total-r.Applied-len(r.Failures), r.Skipped)
	for i, step := range r.AppliedSteps {
		if i > 0 {
			assert.Greater(t, step, r.AppliedSteps[i-1], "applied_steps ascend")
		}
	}
	return r
}

// --- plan --json on an empty plan ---

func TestPlanJSON_EmptyPlan_ValidJSON(t *testing.T) {
	setupPlanProject(t)
	useBackend(t, upToDateMock())

	stdout, _, err := executeCmdSplit("plan", "-t", "dev", "--json")
	require.NoError(t, err)

	var p planJSON
	decodeSingleJSON(t, stdout, &p)
	assert.Contains(t, stdout, `"changes":[]`, "changes must be an empty array, not null")
	assert.Contains(t, stdout, `"changes":[],"scope":{"tables":null,"unmatched":[]}}`+"\n", "no selector: scope.tables is null, not []")
	assert.Equal(t, scopeAllJSON, scopeOf(t, stdout))
	assert.Equal(t, 0, p.Summary.Add+p.Summary.Change+p.Summary.Destroy)
	assert.NotContains(t, stdout, "No changes")

	// an empty --files-from list: the same empty plan, but the scope is [] (nothing selected), not null (everything)
	stdout, _, err = runFilesFrom(t, "\n", cmdPlan, "-t", litDev, flagJSON)
	require.NoError(t, err)
	decodeSingleJSON(t, stdout, &p)
	assert.Contains(t, stdout, `"changes":[],"scope":{"tables":[],"unmatched":[]}}`+"\n")
	assert.NotContains(t, stdout, `"tables":null`)
}

// --- plan exit codes through the real execution path (text and --json) ---

func TestPlan_ExitCodes(t *testing.T) {
	changes := func() backend.UCBackend {
		m := &backendtest.MockUCBackend{}
		m.SetFixture(jsonSilverRef, []*backend.LiveTable{liveOrders()})
		return m
	}
	upToDate := func() backend.UCBackend { return upToDateMock() }
	listErr := func() backend.UCBackend { return listFailSpy() }
	cases := []struct {
		name string
		b    func() backend.UCBackend
		args []string
		want int
	}{
		{"text, no changes", upToDate, []string{cmdPlan, "-t", litDev}, 0},
		{"text, no changes, detailed", upToDate, []string{cmdPlan, "-t", litDev, flagDetailedExitcode}, 0},
		{"text, changes, no flag", changes, []string{cmdPlan, "-t", litDev}, 0},
		{"text, changes, detailed", changes, []string{cmdPlan, "-t", litDev, flagDetailedExitcode}, 2},
		{"no changes", upToDate, []string{cmdPlan, "-t", litDev, flagJSON}, 0},
		{"no changes, detailed", upToDate, []string{cmdPlan, "-t", litDev, flagJSON, flagDetailedExitcode}, 0},
		{"changes, no flag", changes, []string{cmdPlan, "-t", litDev, flagJSON}, 0},
		{"changes, detailed", changes, []string{cmdPlan, "-t", litDev, flagJSON, flagDetailedExitcode}, 2},
		{"backend error", listErr, []string{cmdPlan, "-t", litDev, flagJSON}, 1},
		{"backend error, detailed", listErr, []string{cmdPlan, "-t", litDev, flagJSON, flagDetailedExitcode}, 1},
		{"unknown target, detailed", changes, []string{cmdPlan, "-t", litNope, flagJSON, "--detailed-exitcode"}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupPlanProject(t)
			useBackend(t, tc.b())

			stdout, _, err := executeCmdSplit(tc.args...)
			assert.Equal(t, tc.want, codeOf(err))
			if tc.want == 1 {
				assert.Empty(t, stdout, "errors before output must leave stdout empty")
			}
		})
	}
}

// --- CI gate: count destructive changes in plan --json ---

func TestPlanJSON_CIGate_DestructiveCount(t *testing.T) {
	tmpDir := setupPlanProject(t)
	useBackend(t, destructivePlanMock(t, tmpDir))

	stdout, stderr, err := executeCmdSplit("plan", "-t", "dev", "--json")
	require.NoError(t, err)

	var p planJSON
	decodeSingleJSON(t, stdout, &p)
	destructive := 0
	ops := map[string]bool{}
	for _, c := range p.Changes {
		ops[c.Op] = true
		if c.Destructive {
			destructive++
		}
	}
	assert.Equal(t, 2, destructive)
	assert.Equal(t, 2, p.Summary.Destroy)
	assert.True(t, ops["drop_table"] && ops["drop_column"], "ops: %v", ops)
	assert.NotContains(t, stderr, "{", "stderr must not contain the JSON document")

	t.Run("jq", func(t *testing.T) {
		jq, lookErr := exec.LookPath("jq")
		if lookErr != nil {
			t.Skip("jq not installed")
		}
		c := exec.Command(jq, `[.changes[] | select(.destructive)] | length`)
		c.Stdin = strings.NewReader(stdout)
		var out bytes.Buffer
		c.Stdout = &out
		require.NoError(t, c.Run())
		assert.Equal(t, "2", strings.TrimSpace(out.String()))
	})
}

// --- apply --json ---

// threeAddsProject rewrites orders.yml to 3 columns; live orders has none -> 3 changes.
func threeAddsProject(t *testing.T, tmpDir string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "tables", "silver", "orders.yml"),
		[]byte("name: orders\nschema: silver\ncolumns:\n  - name: a\n    type: BIGINT\n  - name: b\n    type: BIGINT\n  - name: c\n    type: BIGINT\n"), 0644))
}

func TestApplyJSON_Success_StdoutOnlyJSON(t *testing.T) {
	tmpDir := setupPlanProject(t)
	threeAddsProject(t, tmpDir)
	m := &backendtest.MockUCBackend{}
	m.SetFixture(jsonSilverRef, []*backend.LiveTable{liveOrders()})
	useBackend(t, m)

	stdout, stderr, err := executeCmdSplit("apply", "-t", "dev", "--json", "--auto-approve")
	require.NoError(t, err)

	r := assertApplyJSONInvariants(t, stdout)
	assert.Equal(t, wantApplyJSON(3, 3, 0, ""), r)
	assert.Equal(t, `{"schema_version":1,"total":3,"applied":3,"skipped":0,"applied_steps":[1,2,3],"failures":[],"scope":{"tables":null,"unmatched":[]}}`+"\n", stdout)
	assert.NotContains(t, stdout, "Apply complete")
	assert.NotContains(t, stdout, "[1/3]")
	assert.Contains(t, stderr, "[1/3] applied")
	assert.Contains(t, stderr, "[3/3] applied")
}

func TestApplyJSON_FailureOnSecond(t *testing.T) {
	tmpDir := setupPlanProject(t)
	threeAddsProject(t, tmpDir)
	b := newSpy(nil)
	b.failApplyOn = 2
	b.SetFixture(jsonSilverRef, []*backend.LiveTable{liveOrders()})
	useSpy(t, b)

	stdout, stderr, err := executeCmdSplit("apply", "-t", "dev", "--json", "--auto-approve")
	require.Error(t, err)
	assert.Equal(t, 1, codeOf(err))

	var r applyJSON
	decodeSingleJSON(t, stdout, &r)
	assert.Equal(t, 3, r.Total)
	assert.Equal(t, 1, r.Applied)
	assert.Equal(t, 1, r.Skipped)
	assert.Equal(t, []int{1}, r.AppliedSteps)
	require.Len(t, r.Failures, 1)
	f := r.Failures[0]
	assert.Equal(t, 2, f.Step)
	assert.Equal(t, "add_column", f.Op)
	assert.Equal(t, "b", f.Column)
	assert.Equal(t, "dev.silver.orders", f.Path)
	assert.Equal(t, []string{litDev, litSilver, sameNameTable}, []string{f.Catalog, f.Schema, f.Table})
	assert.NotEmpty(t, f.Description)
	assert.Contains(t, f.Error, "boom")
	assertApplyJSONInvariants(t, stdout)
	assert.Contains(t, stdout, `"applied_steps":[1],"failures":[{"op":"add_column"`)
	assert.Contains(t, stderr, "[1/3] applied")
	assert.Contains(t, stderr, "apply failed after 1/3")
	assert.NotContains(t, stdout, "[1/3]")
	assert.Equal(t, scopeAllJSON, scopeOf(t, stdout), "scope after a failed step; skipped is before it")
	assert.Contains(t, stdout, `"skipped":1,"applied_steps":[1],"failures":[`)
}

// Four workers, two failed steps: failures lists both, ascending by step, applied_steps ascend, the counters add
// up, scope is last, the code is 1 and stderr has the counters with a line per failed step. (One worker keeps
// the old text, see TestApplyJSON_FailureOnSecond.)
func TestApplyJSON_Parallel_TwoFailures(t *testing.T) {
	b, _ := fourTablesProject(t, "", "")
	b.failApplyFor = failTables("b", "d")

	stdout, stderr, err := executeCmdSplit("apply", "-t", "dev", "--json", "--auto-approve", argParallelism, "4")
	require.Error(t, err)
	assert.Equal(t, 1, codeOf(err))

	r := assertApplyJSONInvariants(t, stdout)
	assert.Equal(t, 4, r.Total)
	assert.Equal(t, 2, r.Applied)
	assert.Zero(t, r.Skipped)
	assert.Empty(t, r.Aborted)
	require.Len(t, r.Failures, 2, "every failed step, not only the first")
	assert.Less(t, r.Failures[0].Step, r.Failures[1].Step)
	assert.ElementsMatch(t, []string{"b", "d"}, []string{r.Failures[0].Table, r.Failures[1].Table})
	for _, f := range r.Failures {
		assert.Contains(t, f.Error, "boom")
		assert.Equal(t, "add_column", f.Op)
	}
	assert.ElementsMatch(t, []int{1, 2, 3, 4}, append(append([]int{}, r.AppliedSteps...), r.Failures[0].Step, r.Failures[1].Step))
	assert.Equal(t, scopeAllJSON, scopeOf(t, stdout))
	assert.Contains(t, stderr, "apply failed: 2 of 4 changes applied, 2 failed\n")
	assert.Equal(t, 2, strings.Count(stderr, "] failed in "), "the progress goes to stderr with --json")
	assert.NotContains(t, stdout, "apply failed")
}

func TestApplyJSON_DeclinedPrompt(t *testing.T) {
	tmpDir := setupPlanProject(t)
	m := destructivePlanMock(t, tmpDir)
	useBackend(t, m)
	useStdin(t, "no\n")

	stdout, stderr, err := executeCmdSplit("apply", "-t", "dev", "--json")
	require.Error(t, err)

	r := assertApplyJSONInvariants(t, stdout)
	assert.Equal(t, wantApplyJSON(2, 0, 2, "declined"), r, "declined: nothing applied, no failed step, everything skipped")
	assert.Contains(t, stdout, `"skipped":2,"aborted":"declined","applied_steps":[],"failures":[],"scope":{"tables":null,"unmatched":[]}}`+"\n")
	assert.Contains(t, stderr, "apply cancelled", "the reason is on stderr, once")
	assert.Contains(t, stderr, "destructive", "prompt must go to stderr")
	assert.NotContains(t, stdout, "destructive changes")
	assert.Empty(t, m.RecordedCalls(), "nothing may be applied after decline")
}

func TestApplyJSON_EmptyPlan(t *testing.T) {
	setupPlanProject(t)
	useBackend(t, upToDateMock())

	stdout, _, err := executeCmdSplit("apply", "-t", "dev", "--json", "--auto-approve")
	require.NoError(t, err)
	assert.Equal(t, `{"schema_version":1,"total":0,"applied":0,"skipped":0,"applied_steps":[],"failures":[],"scope":{"tables":null,"unmatched":[]}}`+"\n", stdout)

	// a selected table without changes is still in the scope
	stdout, _, err = executeCmdSplit("apply", "-t", "dev", "--json", "--auto-approve", flagTable, litOrders)
	require.NoError(t, err)
	assert.Equal(t, `{"schema_version":1,"total":0,"applied":0,"skipped":0,"applied_steps":[],"failures":[],`+
		`"scope":{"tables":[{"catalog":"dev","schema":"silver","table":"orders","file":"tables/silver/orders.yml"}],"unmatched":[]}}`+"\n", stdout)

	// an empty --files-from list: nothing is compared, the scope is [] and not null; a listed table is in the scope
	stdout, _, err = runFilesFrom(t, "", "apply", "-t", "dev", "--json", "--auto-approve")
	require.NoError(t, err)
	assert.Equal(t, `{"schema_version":1,"total":0,"applied":0,"skipped":0,"applied_steps":[],"failures":[],"scope":{"tables":[],"unmatched":[]}}`+"\n", stdout)
	stdout, _, err = runFilesFrom(t, "tables/silver/orders.yml\ntables/silver/typo.yml\n", "apply", "-t", "dev", "--json", "--auto-approve")
	require.NoError(t, err)
	assert.Equal(t, `{"schema_version":1,"total":0,"applied":0,"skipped":0,"applied_steps":[],"failures":[],`+
		`"scope":{"tables":[{"catalog":"dev","schema":"silver","table":"orders","file":"tables/silver/orders.yml"}],"unmatched":["tables/silver/typo.yml"]}}`+"\n", stdout)
}

// --- errors before executor: stdout stays empty, exit 1 ---

func TestJSON_ErrorsBeforeExecutor_StdoutEmpty(t *testing.T) {
	for _, args := range [][]string{
		{cmdPlan, "-t", "nope", flagJSON}, {cmdApply, "-t", "nope", flagJSON, flagAutoApprove},
		{cmdPlan, "-t", litDev, flagJSON, flagTable, litNope}, {cmdApply, "-t", litDev, flagJSON, flagAutoApprove, flagSchema, litNope},
	} {
		t.Run(args[0], func(t *testing.T) {
			setupPlanProject(t)
			useBackend(t, upToDateMock())

			stdout, stderr, err := executeCmdSplit(args...)
			require.Error(t, err)
			assert.Equal(t, 1, codeOf(err))
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, "nope")
		})
	}
}

// --- lifecycle ---

func TestJSON_Lifecycle_CreatePlanApplyPlan(t *testing.T) {
	setupPlanProject(t)
	m := &backendtest.MockUCBackend{}
	m.SetFixture(jsonSilverRef, []*backend.LiveTable{})
	useBackend(t, m)

	stdout, _, err := executeCmdSplit("plan", "-t", "dev", "--json")
	require.NoError(t, err)
	var p planJSON
	decodeSingleJSON(t, stdout, &p)
	require.Len(t, p.Changes, 1)
	assert.Equal(t, "create_table", p.Changes[0].Op)
	assert.Equal(t, 1, p.Summary.Add)

	stdout, _, err = executeCmdSplit("apply", "-t", "dev", "--json", "--auto-approve")
	require.NoError(t, err)
	r := assertApplyJSONInvariants(t, stdout)
	assert.Equal(t, wantApplyJSON(1, 1, 0, ""), r)

	// World after apply.
	m.SetFixture(jsonSilverRef, []*backend.LiveTable{liveOrders("id")})
	stdout, _, err = executeCmdSplit("plan", "-t", "dev", "--json", "--detailed-exitcode")
	assert.Equal(t, 0, codeOf(err))
	p = planJSON{}
	decodeSingleJSON(t, stdout, &p)
	assert.Empty(t, p.Changes)
	assert.Contains(t, stdout, `"changes":[]`)
}

func TestJSON_Lifecycle_DropTable(t *testing.T) {
	tmpDir := setupPlanProject(t)
	m := destructivePlanMock(t, tmpDir)
	// Only the drop: keep orders in sync with YAML.
	legacy := backendtest.Live("dev", "silver", "legacy")
	m.SetFixture(jsonSilverRef, []*backend.LiveTable{liveOrders("id"), legacy})
	useBackend(t, m)

	stdout, _, err := executeCmdSplit("plan", "-t", "dev", "--json")
	require.NoError(t, err)
	var p planJSON
	decodeSingleJSON(t, stdout, &p)
	require.Len(t, p.Changes, 1)
	assert.True(t, p.Changes[0].Destructive)
	assert.Equal(t, "drop_table", p.Changes[0].Op)

	stdout, _, err = executeCmdSplit("apply", "-t", "dev", "--json", "--auto-approve")
	require.NoError(t, err)
	r := assertApplyJSONInvariants(t, stdout)
	assert.Equal(t, wantApplyJSON(1, 1, 0, ""), r)

	m.SetFixture(jsonSilverRef, []*backend.LiveTable{liveOrders("id")})
	stdout, stderr, err := executeCmdSplit("plan", "-t", "dev", "--json")
	require.NoError(t, err)
	p = planJSON{}
	decodeSingleJSON(t, stdout, &p)
	assert.Empty(t, p.Changes)
	assert.Contains(t, stderr, "drop: true but table not in UC")
}
