#!/usr/bin/env bash
# E7 (removed --debug flag), version, --help, and the local part of E4
# (drop without a SQL warehouse). Local only, no UC.
#
# E4 for apply is NOT here: `apply` connects and reads live tables before it
# checks the warehouse (cmd/apply.go: runPipeline, then requireWarehouse), so
# it needs UC and belongs to the live scenarios.
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

new_project flags

# ---------------------------------------------------------------- E7
run plan -t dev --debug
expect_exit "E7 plan --debug" 1
expect_out "E7 plan --debug" 'Error: unknown flag: --debug'
run --debug version
expect_exit "E7 --debug version" 1
expect_out "E7 --debug version" 'Error: unknown flag: --debug'

# ---------------------------------------------------------------- version, help
run version
expect_exit "version" 0
expect_out "version" 'ucat '
expect_out "version" '(commit: '
expect_out "version" ', built: '
expect_not_out "version" 'built: )'
run --help
expect_exit "help" 0
for c in apply drop init plan pull validate version; do
  expect_out "help" "  $c "
done
expect_not_out "help" '--auto-approve'
expect_not_out "help" '--debug'

# ---------------------------------------------------------------- E4 (drop only)
new_project e4
printf 'workspace:\n  host: https://smoke.invalid\n' >targets/dev.yml
run drop -t dev --schema demo_schema --table mt_wh --auto-approve
expect_exit "E4 drop" 1
expect_out "E4 drop" 'Error: drop requires a SQL warehouse: set workspace.warehouse_id in targets/dev.yml (or ucat.yml), or DATABRICKS_WAREHOUSE_ID'
expect_not_out "E4 drop" 'dropped'
# E3: drop does not load tables, so a typo in tables_dir prints no warning.
printf 'project: smoke\ntables_dir: tabels\n' >ucat.yml
run drop -t dev --schema demo_schema --table mt_wh --auto-approve
expect_exit "E3 drop" 1
expect_out "E3 drop" 'drop requires a SQL warehouse'
expect_not_out "E3 drop" 'tables_dir'
# drop without --auto-approve is refused before anything else.
run drop -t dev --schema demo_schema --table mt_wh
expect_exit "drop no approve" 1
expect_out "drop no approve" 'Error: drop requires --auto-approve'

# ---------------------------------------------------------------- broken config files
# drop runs the local validation of catalogs/*.yml and targets/*.yml before it connects (it does not
# load the YAML of tables). The fixture has no warehouse_id, so a drop that passes the validation
# stops at "drop requires a SQL warehouse": that is the positive control of the broken cases.
new_project z62
printf 'workspace:\n  host: https://smoke.invalid\n' >targets/dev.yml
run drop -t dev --schema demo_schema --table mt_never --auto-approve
expect_exit "valid config" 1
expect_out "valid config" 'drop requires a SQL warehouse'
expect_not_out "valid config" 'is not supported'
# a broken catalog file
echo 'foo: 1' >>catalogs/demo_catalog.yml
run drop -t dev --schema demo_schema --table mt_never --auto-approve
expect_exit "broken catalog" 1
expect_out "broken catalog" 'error: field "foo" is not supported; if the file was written for a newer ucat, upgrade ucat (catalogs/demo_catalog.yml:'
expect_out "broken catalog" 'Error: failed to load catalog configs'
expect_not_out "broken catalog" 'requires a SQL warehouse'
expect_not_out "broken catalog" 'dropped'
# a broken target file (the catalog is restored)
printf 'name: demo_catalog\nuc_name: demo_catalog\nschemas:\n  demo_schema:\n    uc_name: demo_schema\n' \
  >catalogs/demo_catalog.yml
echo 'foo: 1' >>targets/dev.yml
run drop -t dev --schema demo_schema --table mt_never --auto-approve
expect_exit "broken target" 1
expect_out "broken target" 'error: field "foo" is not supported; if the file was written for a newer ucat, upgrade ucat (targets/dev.yml:'
expect_out "broken target" 'failed to load target "dev"'
expect_not_out "broken target" 'requires a SQL warehouse'
expect_not_out "broken target" 'dropped'
# a broken YAML of a TABLE does not stop drop (it does not load tables)
printf 'workspace:\n  host: https://smoke.invalid\n' >targets/dev.yml
printf 'foo: 1\n' >tables/demo_schema/bad.yml
run drop -t dev --schema demo_schema --table mt_never --auto-approve
expect_exit "broken table yaml" 1
expect_out "broken table yaml" 'drop requires a SQL warehouse'
expect_not_out "broken table yaml" 'is not supported'

# ---------------------------------------------------------------- v1.2.0 pull --tblproperties
# "none" cannot be combined with other masks: rejected before any backend call.
new_project v120_pull
run pull -t dev --tblproperties none,x
expect_exit "v120 pull --tblproperties none,x" 1
expect_out "v120 pull --tblproperties none,x" '--tblproperties: "none" cannot be combined with other masks'

# ---------------------------------------------------------------- v1.3.0 --files-from
# The host is smoke.invalid and does not resolve: exit 0 of a run that selects nothing proves that
# UC was not touched (no connection is made). A list with ucat.yml is NOT used here: it compares the
# whole project and connects.
new_project files_from
printf 'name: orders\nschema: demo_schema\ncolumns:\n  - name: id\n    type: BIGINT\n' >tables/demo_schema/orders.yml
printf 'tables/demo_schema/orders.yml\n' >changed.txt
# combinations and input errors come first, also without -t
run plan --files-from changed.txt --schema demo_schema
expect_exit "files-from + --schema" 1
expect_out "files-from + --schema" '--files-from cannot be combined with --schema or --table'
run apply --files-from changed.txt --table orders --auto-approve
expect_exit "files-from + --table" 1
expect_out "files-from + --table" '--files-from cannot be combined with --schema or --table'
run plan -t dev --files-from ''
expect_exit "files-from empty path" 1
expect_out "files-from empty path" '--files-from needs a file path'
run plan -t dev --files-from missing-list.txt
expect_exit "files-from missing file" 1
expect_out "files-from missing file" 'failed to read the file list "missing-list.txt"'
run validate --files-from changed.txt
expect_exit "validate --files-from" 1
expect_out "validate --files-from" 'unknown flag: --files-from'
run_stdin "x" apply -t dev --files-from -
expect_exit "apply files-from - needs approve" 1
expect_out "apply files-from - needs approve" 'apply --files-from - needs --auto-approve'
# an empty list: exit 0, "No changes", no network
run_stdin "" plan -t dev --files-from -
expect_exit "empty list plan" 0
expect_out "empty list plan" 'No changes. Infrastructure is up-to-date.'
expect_out "empty list plan" '--files-from: no tables selected; nothing is compared'
expect_not_out "empty list plan" 'warning: --files-from'
run_stdin "" plan -t dev --files-from - --json
expect_exit "empty list plan --json" 0
expect_out "empty list plan --json" '"scope":{"tables":[],"unmatched":[]}'
run_stdin "" plan -t dev --files-from - --detailed-exitcode
expect_exit "empty list --detailed-exitcode" 0
run_stdin "" apply -t dev --files-from - --auto-approve
expect_exit "empty list apply" 0
expect_out "empty list apply" 'No changes'
printf '\n\n' >empty.txt
run apply -t dev --files-from empty.txt
expect_exit "empty list apply from a file" 0
expect_out "empty list apply from a file" 'No changes'
# nothing in the list is a project file: exit 0 and a hint
run_stdin $'README.md\n' plan -t dev --files-from -
expect_exit "files-from hint" 0
expect_out "files-from hint" 'none of the 1 paths in the file list is a file of the project'
expect_out "files-from hint" 'git diff --relative'
# a YAML file that defines no table
run_stdin $'tables/demo_schema/typo.yml\n' plan -t dev --files-from -
expect_exit "files-from typo" 0
expect_out "files-from typo" 'tables/demo_schema/typo.yml is in the file list but defines no table'
run_stdin $'tables/demo_schema/typo.yml\n' plan -t dev --files-from - --json
expect_exit "files-from typo --json" 0
expect_out "files-from typo --json" '"scope":{"tables":[],"unmatched":["tables/demo_schema/typo.yml"]}'
run_stdin $'tables/demo_schema/typo.yaml\n' plan -t dev --files-from -
expect_out "files-from .yaml" '(only *.yml files are read)'
# README and notes in tables_dir are ignored silently
run_stdin $'tables/README.md\n' plan -t dev --files-from -
expect_exit "files-from README" 0
expect_not_out "files-from README" 'warning: tables/README.md'
expect_not_out "files-from README" 'none of the'
# BOM + CRLF list: normalized, the same result as a clean list (the typo is found)
printf '\xEF\xBB\xBFtables/demo_schema/typo.yml\r\n' >bom.txt
run plan -t dev --files-from bom.txt
expect_exit "files-from BOM+CRLF" 0
expect_out "files-from BOM+CRLF" 'warning: tables/demo_schema/typo.yml is in the file list but defines no table'
# UTF-16 (NUL bytes) and a quoted line are errors
printf 'a\0b' >utf16.txt
run plan -t dev --files-from utf16.txt
expect_exit "files-from UTF-16" 1
expect_out "files-from UTF-16" 'is not UTF-8 text (it contains NUL bytes'
printf '"tables/demo_schema/\xc3\xbc.yml"\n' >quoted.txt
run plan -t dev --files-from quoted.txt
expect_exit "files-from quoted line" 1
expect_out "files-from quoted line" 'the path starts with a quote'
# tables_dir outside the project: --files-from is refused, validate goes on as before
printf 'project: smoke\ntables_dir: ../shared\n' >ucat.yml
run plan -t dev --files-from changed.txt
expect_exit "files-from tables_dir outside" 1
expect_out "files-from tables_dir outside" '--files-from requires tables_dir inside the project (got "../shared")'
run validate
expect_not_out "tables_dir outside, validate" '--files-from'

# ---------------------------------------------------------------- v1.3.0 --parallelism
# The flag exists only on apply and is checked first: before the project is read and before any
# connection (the host does not resolve, so a run that got past the check would fail otherwise).
new_project parallelism
PAR_MSG='--parallelism must be a whole number of 1 or more'
run apply -t dev --parallelism 0
expect_exit "parallelism 0" 1
expect_out "parallelism 0" "Error: $PAR_MSG (got 0)"
run apply -t dev --parallelism -1 --auto-approve
expect_exit "parallelism -1" 1
expect_out "parallelism -1" "Error: $PAR_MSG (got -1)"
run apply -t dev --parallelism -1 --json
expect_exit "parallelism -1 --json" 1
if [ -z "$OUT" ]; then _pass "parallelism -1 --json" "stdout is empty"; else _fail "parallelism -1 --json" "stdout is empty"; fi
run apply --parallelism 0
expect_exit "parallelism 0 without -t" 1
expect_out "parallelism 0 without -t" "Error: $PAR_MSG (got 0)"
run apply -t dev --parallelism abc
expect_exit "parallelism abc" 1
expect_out "parallelism abc" 'invalid argument "abc" for "--parallelism" flag'
run apply -t dev --parallelism 2.5
expect_exit "parallelism 2.5" 1
expect_out "parallelism 2.5" 'invalid argument "2.5" for "--parallelism" flag'
# the flag is not on the other commands
for c in plan validate "pull -t dev" "drop -t dev" init version; do
  # shellcheck disable=SC2086
  run $c --parallelism 2
  expect_exit "$c --parallelism" 1
  expect_out "$c --parallelism" 'unknown flag: --parallelism'
done
# help: only apply mentions it
run apply --help
expect_exit "apply --help" 0
expect_out "apply --help" '--parallelism'
for c in plan validate pull drop init version; do
  run "$c" --help
  expect_not_out "$c --help" '--parallelism'
done
run --help
expect_not_out "root --help" '--parallelism'

summary
