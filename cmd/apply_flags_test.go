package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/ninilich/ucat/internal/change"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestApply_RemovedFlags_UnknownFlag verifies apply does not accept flags that
// belong to other commands or were removed.
func TestApply_RemovedFlags_UnknownFlag(t *testing.T) {
	cases := map[string][]string{
		"dry-run":  {cmdApply, "-t", litDev, "--dry-run"},
		"replace":  {cmdApply, "-t", litDev, "--replace"},
		litCatalog: {cmdApply, "-t", litDev, flagCatalog, "x"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			stdout, _, err := executeCmdSplit(args...)
			require.Error(t, err)
			assert.Empty(t, stdout, "an error is reported on stderr, nothing on stdout")
			assert.Contains(t, err.Error(), "unknown flag")
		})
	}
}

// The flag is checked first: before the project is read, before the backend is made, whatever the plan is;
// the text names the value; pflag words the errors of a value that is not a whole number itself.
func TestApply_ParallelismFlag_Validation(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{"0", "--parallelism must be a whole number of 1 or more (got 0)"},
		{"-1", "--parallelism must be a whole number of 1 or more (got -1)"},
		{"-100", "--parallelism must be a whole number of 1 or more (got -100)"},
	} {
		for name, setup := range map[string]func(*testing.T){
			"plan with changes": func(t *testing.T) { setupPlanProject(t) },
			"no project":        func(t *testing.T) { emptyDir(t) },
		} {
			t.Run(tc.value+"/"+name, func(t *testing.T) {
				setup(t)
				spy := useSpy(t, newSpy(nil))
				stdout, stderr, err := executeCmdSplit("apply", "-t", litDev, argParallelism, tc.value, flagAutoApprove, flagJSON)
				require.Error(t, err)
				assert.Equal(t, 1, codeOf(err))
				assert.Equal(t, tc.want, err.Error())
				assert.Empty(t, stdout, "no JSON before the flag is accepted")
				assert.Contains(t, stderr, tc.want)
				spy.assertUntouched(t)
			})
		}
	}
	t.Run("empty plan", func(t *testing.T) {
		setupPlanProject(t)
		spy := useSpy(t, newSpy(upToDateMock()))
		stdout, _, err := executeCmdSplit("apply", "-t", litDev, argParallelism, "0")
		require.EqualError(t, err, "--parallelism must be a whole number of 1 or more (got 0)")
		assert.Empty(t, stdout, "an error is reported on stderr, nothing on stdout")
		spy.assertUntouched(t)
	})
	t.Run("not a whole number", func(t *testing.T) {
		for _, v := range []string{"abc", valFraction, ""} {
			t.Run(v, func(t *testing.T) {
				setupPlanProject(t)
				spy := useSpy(t, newSpy(nil))
				stdout, _, err := executeCmdSplit("apply", "-t", litDev, argParallelism, v)
				require.Error(t, err, v)
				assert.Empty(t, stdout, "an error is reported on stderr, nothing on stdout")
				assert.Contains(t, err.Error(), fmt.Sprintf(`invalid argument %q for "--parallelism" flag`, v))
				assert.Equal(t, 1, codeOf(err))
				spy.assertUntouched(t)
			})
		}
	})
	t.Run("accepted", func(t *testing.T) {
		for _, v := range []string{"1", "3", "1000000"} {
			setupPlanProject(t)
			useSpy(t, newSpy(upToDateMock()))
			out, err := executeCmd("apply", "-t", litDev, argParallelism, v)
			require.NoError(t, err, v)
			assert.Contains(t, out, "No changes")
		}
	})
}

// fourTablesProject is a project of four tables a..d in silver with ucat.yml and the target given as the body
// ("" = the default), and a spy whose live state has the four tables without the column: four independent steps.
func fourTablesProject(t *testing.T, project, target string) (*spyBackend, *backendtest.MockUCBackend) {
	t.Helper()
	files := map[string]string{}
	var live []*backend.LiveTable
	for _, name := range []string{"a", "b", "c", "d"} {
		files["tables/silver/"+name+".yml"] = tableYAMLOf(name, litSilver)
		live = append(live, backendtest.Live(litDev, litSilver, name))
	}
	newProject(t, projectOpts{Project: project, Target: target, Files: files})
	mock := &backendtest.MockUCBackend{}
	mock.SetFixture(jsonSilverRef, live)
	return useSpy(t, newSpy(mock)), mock
}

// holdUntil makes every apply call of mock wait until n calls are inside at the same time (so a run with
// fewer than n workers could never get on: the wait ends with an error after hangLimit), and returns the
// error the hook gives for a table (nil if none).
func holdUntil(mock *backendtest.MockUCBackend, n int) {
	var mu sync.Mutex
	entered := 0
	all := make(chan struct{})
	mock.SetApplyHook(func(context.Context, change.Change) error {
		mu.Lock()
		entered++
		if entered == n {
			close(all)
		}
		mu.Unlock()
		select {
		case <-all:
			return nil
		case <-time.After(10 * time.Second):
			return errors.New("test hang: fewer than the expected steps ran at the same time")
		}
	})
}

// Precedence of the number of changes apply runs at once: the flag, then the target, then ucat.yml, then 1.
// It is seen in the intro line (W = min(N, steps)) and in how many calls the backend had inside at the same time.
func TestApply_Parallelism_Precedence(t *testing.T) {
	const intro = "Running up to "
	yml := func(n int) string {
		return fmt.Sprintf("project: testproj\ntables_dir: tables\napply_parallelism: %d\n", n)
	}
	tgt := func(n int) string {
		return fmt.Sprintf("workspace:\n  host: https://dev.example.com\n  warehouse_id: wh123\napply_parallelism: %d\n", n)
	}
	for name, tc := range map[string]struct {
		project, target string
		args            []string
		workers         int // effective workers; 1 = no intro line
	}{
		"nothing set":                    {"", "", nil, 1},
		"only ucat.yml":                  {yml(2), "", nil, 2},
		"only the target":                {"", tgt(3), nil, 3},
		"target wins over ucat.yml":      {yml(2), tgt(3), nil, 3},
		"ucat.yml wins over the default": {yml(4), "", nil, 4},
		"flag wins over the target":      {yml(2), tgt(3), []string{argParallelism, "2"}, 2},
		"flag 1 turns it off":            {yml(4), tgt(3), []string{argParallelism, "1"}, 1},
		"flag above the number of steps": {"", "", []string{argParallelism, "8"}, 4},
		"huge value in ucat.yml":         {yml(1000000), "", nil, 4},
	} {
		t.Run(name, func(t *testing.T) {
			spy, mock := fourTablesProject(t, tc.project, tc.target)
			holdUntil(mock, tc.workers)
			args := append([]string{"apply", "-t", litDev, flagAutoApprove}, tc.args...)

			stdout, _, err := executeCmdSplit(args...)
			require.NoError(t, err, stdout)

			assert.Equal(t, 4, spy.applyCalls)
			assert.Equal(t, tc.workers, mock.MaxInFlight())
			if tc.workers == 1 {
				assert.NotContains(t, stdout, intro)
				return
			}
			assert.Contains(t, stdout, fmt.Sprintf("%s%d steps at a time; each line is printed when its step finishes", intro, tc.workers))
			assert.Equal(t, 4, strings.Count(stdout, "] applied in "))
		})
	}
}
