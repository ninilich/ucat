#!/usr/bin/env bash
# v1.1: ucat manages managed Delta tables only. Offline checks of what the built binary shows for it:
# the drop help, the argument errors of drop (all raised before any connection), validate and --help.
# Local only, no UC.
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

new_project dr

# ---------------------------------------------------------------- drop --help
run drop --help
expect_exit "drop help" 0
expect_out "drop help" 'managed Delta table'
expect_out "drop help" 'does not exist'
expect_out "drop help" 'nothing is dropped'
expect_out "drop help" 'view, an external table or an Iceberg table is refused'
expect_out "drop help" '--auto-approve'
expect_out "drop help" '--schema'
expect_out "drop help" '--table'
expect_out "drop help" 'exit code 130'
run help drop
expect_exit "help drop" 0
expect_out "help drop" 'managed Delta table'

# ---------------------------------------------------------------- argument errors of drop
run drop --schema demo_schema --table t --auto-approve
expect_exit "drop no target" 1
expect_out "drop no target" 'drop requires -t'
expect_not_out "drop no target" 'dropped'
run drop -t dev --table t --auto-approve
expect_exit "drop no schema" 1
expect_out "drop no schema" 'required flag(s) "schema" not set'
run drop -t dev --schema demo_schema --auto-approve
expect_exit "drop no table" 1
expect_out "drop no table" 'required flag(s) "table" not set'
run drop -t dev --schema demo_schema --table t
expect_exit "drop no approve" 1
expect_out "drop no approve" 'Error: drop requires --auto-approve'
run drop -t dev --schema nope --table t --auto-approve
expect_exit "drop unknown schema" 1
expect_out "drop unknown schema" 'unknown schema "nope"'
expect_not_out "drop unknown schema" 'dropped'
run drop -t nosuchtarget --schema demo_schema --table t --auto-approve
expect_nonzero "drop unknown target"
expect_not_out "drop unknown target" 'dropped'

# ---------------------------------------------------------------- validate (offline) is unchanged by the rule
run validate
expect_exit "validate empty project" 0
expect_not_out "validate empty project" 'managed Delta tables only'
expect_not_out "validate empty project" 'Iceberg'
printf 'name: t1\nschema: demo_schema\ncolumns:\n  - name: id\n    type: BIGINT\n' >tables/demo_schema/t1.yml
run validate
expect_exit "validate one table" 0
expect_not_out "validate one table" 'managed Delta tables only'
expect_not_out "validate one table" 'error'

# ---------------------------------------------------------------- the commands are listed
run --help
for c in apply drop init plan pull validate version; do
  expect_out "help" "  $c "
done
run plan --help
expect_exit "plan help" 0
expect_out "plan help" '--json'

summary
