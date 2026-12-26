package output

import (
	"encoding/json"
	"io"
	"strings"

	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/executor"
)

// SchemaVersion is the version of the --json contract of plan and apply, the value of the
// "schema_version" field. Within one version fields are only added and "op" gains new values: a
// consumer must ignore what it does not know. Removing or renaming a field, or changing its meaning,
// is a new version. One deliberate exception: ucat 1.3 replaced the "failed" field of apply by
// "failures" and kept version 1, so scripts must read "failures" (or the exit code).
//
// Both documents end with "scope": what the run compared (see Scope).
const SchemaVersion = 1

type jsonOutput struct {
	SchemaVersion int          `json:"schema_version"`
	Summary       jsonSummary  `json:"summary"`
	Changes       []jsonChange `json:"changes"`
	Scope         Scope        `json:"scope"`
}

type jsonSummary struct {
	Add     int `json:"add"`
	Change  int `json:"change"`
	Destroy int `json:"destroy"`
}

// jsonChange is one change of the plan (and the failed change of an apply result).
// Object is the kind of Unity Catalog object ("table") and ObjectType its variety ("managed"; absent for
// an object without one), both taken from change.Detail. Step is the 1-based position in the plan.
// Catalog, Schema and Table are UC names; for a table rename Table is the new name and PreviousName
// the old one, for a column rename Column is the new name. Path is catalog.schema.table without SQL
// quoting.
type jsonChange struct {
	Op           string `json:"op"`
	Object       string `json:"object"`
	ObjectType   string `json:"object_type,omitempty"`
	Step         int    `json:"step"`
	Catalog      string `json:"catalog"`
	Schema       string `json:"schema"`
	Table        string `json:"table"`
	Column       string `json:"column,omitempty"`
	PreviousName string `json:"previous_name,omitempty"`
	Alter        string `json:"alter,omitempty"` // alter_column only: type, comment or nullable
	Path         string `json:"path"`
	Description  string `json:"description"`
	SQL          string `json:"sql"`
	Destructive  bool   `json:"destructive"`
}

// newJSONChange renders ch as the step-th (1-based) change of a plan.
func newJSONChange(step int, ch change.Change) jsonChange {
	d := ch.Detail()
	return jsonChange{
		Op:           ch.Type().Op(),
		Object:       d.Object,
		ObjectType:   d.ObjectType,
		Step:         step,
		Catalog:      d.Table.Catalog,
		Schema:       d.Table.Schema,
		Table:        d.Table.Name,
		Column:       d.Column,
		PreviousName: d.PreviousName,
		Alter:        d.Alter,
		Path:         strings.Join([]string{d.Table.Catalog, d.Table.Schema, d.Table.Name}, "."),
		Description:  ch.Describe(),
		SQL:          ch.SQL(),
		Destructive:  ch.IsDestructive(),
	}
}

// ScopeTable is one table of the compared selection, named as in changes[] (Unity Catalog names); File is
// the path of its YAML file relative to the project root, with "/".
type ScopeTable struct {
	Catalog string `json:"catalog"`
	Schema  string `json:"schema"`
	Table   string `json:"table"`
	File    string `json:"file"`
}

// Scope says what a run looked at. Tables is nil (JSON null) when the whole project was compared and a
// non-nil slice (possibly empty, JSON []) when the selection was narrowed. Unmatched (files of a
// --files-from list inside tables_dir that define no table) is always printed as
// an array. The zero value means the whole project.
type Scope struct {
	Tables    []ScopeTable `json:"tables"`
	Unmatched []string     `json:"unmatched"`
}

// normalized returns s with Unmatched set to an empty array instead of null; Tables is left as it is.
func (s Scope) normalized() Scope {
	if s.Unmatched == nil {
		s.Unmatched = []string{}
	}
	return s
}

// PrintJSON writes the plan and the scope of the run as JSON (one line) to w.
func PrintJSON(w io.Writer, changes []change.Change, scope Scope) error {
	out := jsonOutput{
		SchemaVersion: SchemaVersion,
		Changes:       make([]jsonChange, 0, len(changes)),
		Scope:         scope.normalized(),
	}

	for i, ch := range changes {
		switch classify(ch) {
		case kindAdd:
			out.Summary.Add++
		case kindDestroy:
			out.Summary.Destroy++
		default:
			out.Summary.Change++
		}
		out.Changes = append(out.Changes, newJSONChange(i+1, ch))
	}

	return json.NewEncoder(w).Encode(out)
}

// applyJSON is the apply result: Applied and Skipped count steps, AppliedSteps are the numbers of the
// applied steps and Failures the changes that failed (one with apply_parallelism 1, every failed step
// with more), both always arrays. A declined or unreadable confirmation skips everything, fails nothing and sets Aborted ("declined" or
// "input_error"); an interrupt (Ctrl+C, SIGTERM) sets Aborted "interrupted" and skips the steps that were
// not started; the field is absent in every other result. Scope is always the last field.
type applyJSON struct {
	SchemaVersion int            `json:"schema_version"`
	Total         int            `json:"total"`
	Applied       int            `json:"applied"`
	Skipped       int            `json:"skipped"`
	Aborted       string         `json:"aborted,omitempty"` // "declined", "input_error" or "interrupted": see above
	AppliedSteps  []int          `json:"applied_steps"`
	Failures      []failedChange `json:"failures"`
	Scope         Scope          `json:"scope"`
}

// failedChange is a failed change in the form of the plan plus the reason.
type failedChange struct {
	jsonChange
	Error string `json:"error"`
}

// PrintApplyJSON writes the apply result and the scope of the run as JSON (one line) to w.
func PrintApplyJSON(w io.Writer, res executor.Result, scope Scope) error {
	out := applyJSON{
		SchemaVersion: SchemaVersion,
		Total:         res.Total,
		Applied:       res.Applied,
		Skipped:       res.Skipped,
		Aborted:       res.Aborted,
		AppliedSteps:  append([]int{}, res.AppliedSteps...),
		Failures:      make([]failedChange, 0, len(res.Failures)),
		Scope:         scope.normalized(),
	}
	for _, f := range res.Failures {
		out.Failures = append(out.Failures, failedChange{jsonChange: newJSONChange(f.Step, f.Change), Error: f.Err.Error()})
	}
	return json.NewEncoder(w).Encode(out)
}
