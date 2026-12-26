# Commands

```
ucat <command> [flags]
```

| Command | What it does | Needs `-t` | Needs a warehouse |
|---|---|---|---|
| `init` | Create a project interactively | no | no |
| `validate` | Check the project files; with `-t` also check Unity Catalog | optional | with `-t`, to check connectivity |
| `plan` | Show what `apply` would change | yes | no |
| `apply` | Make Unity Catalog match the YAML | yes | yes |
| `drop` | Drop one table without its YAML file | yes | yes |
| `pull` | Write YAML from the tables in Unity Catalog | yes | no |
| `version` | Print the version | no | no |

Flags belong to commands. `ucat --help` lists the commands; `ucat <command> --help` lists the flags of a command with
examples. The root command has only `--version`, which prints the same text as `ucat version`.

`-t, --target <name>` selects `targets/<name>.yml`. There is no default target.

## init

```bash
ucat init
```

Asks for the project name, one logical catalog and schema, the target names and, per target, the workspace host, the
Unity Catalog catalog name and the SQL warehouse ID. An empty answer takes the default in brackets. Every answer is
checked before a file is written. With one target the default Unity Catalog catalog is the logical name; with several it
is `<logical>_<target>`. It creates `ucat.yml` (with default settings, adjust them as needed, see
[Project layout](project-layout.md#ucatyml)), `catalogs/<catalog>.yml`, `targets/<target>.yml` and the tables directory.
`init` does not roll back: after an error in the middle it lists the files it already created.

## validate

```bash
ucat validate            # local checks only
ucat validate -t dev     # plus Unity Catalog
```

Local checks cover `ucat.yml`, catalogs, targets and tables: syntax, unknown keys, names, types, duplicates, references
to schemas, mutually exclusive options. With `-t` ucat also checks that every catalog and schema exists, that the
warehouse is reachable, and reports the warnings of the diff (for example a `rename_from` that can be removed). The hint about a `null` property that is already absent is printed only by `plan` and `apply`. It also
reports planning errors such as an unsupported type change. When a check fails the command exits with code 1 and
`Error: live validation failed for <check>` (for example `schema dev.silver`) naming the first failed one; a schema
with planning errors still shows `✓ schema dev.silver exists`, the errors are printed on stderr. Permissions are not
checked.

## plan

```bash
ucat plan -t dev
ucat plan -t prod --show-sql
ucat plan -t prod --schema silver --table gold.customers
ucat plan -t dev --files-from changed.txt
ucat plan -t prod --json --detailed-exitcode
```

Reads the live state and prints the changes `apply` would run, in the order they would run. Nothing is changed.

| Flag | Meaning |
|---|---|
| `-t, --target` | Target (required) |
| `--show-sql` | Print the SQL of each change |
| `--json` | One JSON document on stdout, see below |
| `--detailed-exitcode` | Exit 0 when there are no changes, 2 when there are |
| `--schema <name>` | Only the tables of this schema; repeatable |
| `--table <schema.table>` or `<table>` | Only this table; repeatable. A bare name selects it in every schema |
| `--files-from <path\|->` | Only the tables whose files are listed in this file (`-` reads the list from stdin), see [File lists](#file-lists) |

The summary line counts `add` (create table), `destroy` (drop table, drop column) and `change` (everything else).

### Selectors

`--schema` and `--table` take the logical names of the YAML, without regard to case, and combine as a union. A name that
matches nothing fails before Unity Catalog is read and lists what is available. Only the selected tables are compared
and changed, but ucat reads from Unity Catalog every managed table of each schema that has a selected table (one list
call per schema); schemas without a selected table are not read. A table with `drop: true` is selected like any other.
A rename is selected by the new name. A live table that is not in the YAML is never touched. With `--json` the selection
is listed in `scope`.

### File lists

`--files-from <path|->` limits `plan` and `apply` to the tables whose files are in a list, for example the files a pull
request changed. It has no short form and no `ucat.yml` key. The list is a text file (or stdin with `-`), one path per
line, relative to the project root, in UTF-8. A relative path of the list file itself is relative to the current
directory. Run ucat from the project root, and when the project is in a subdirectory of the repository make git print
paths relative to it: `git diff --name-only --relative --diff-filter=d origin/main... > changed.txt`.

- A table file in the list: that table is compared. Order does not matter, and the tables are compared in the order of
  the files of the project.
- `ucat.yml`, anything under `catalogs/` or `targets/` (any depth, any extension, also the file of another target):
  the whole project is compared, as without the flag, with one warning:
  `<file> is in the file list: comparing the whole project` (it names the first such file).
- A `*.yml` or `*.yaml` file inside `tables_dir` that defines no table (a typo, a deleted or renamed file, a `.yaml`
  extension, a space or tab at the start or the end of the line): a warning `<path> is in the file list but defines no table` (with
  `(only *.yml files are read)` for `.yaml`, upper-case `.YML` and a name with leading or trailing whitespace; the line is kept
  as written, not trimmed into a selection; a line with whitespace before the path, such as `  tables/s/t.yml`, is treated the same way), and the path goes to `scope.unmatched`. Other files inside `tables_dir` (a README)
  are ignored silently, and so are files outside the project (docs, CI files).
- A non-empty list in which no path is a file of the project (`ucat.yml`, `catalogs/`, `targets/`, `tables_dir`) gives a
  warning with a hint about paths relative to the project root and `git diff --relative`.
- An empty list (or one of blank lines) compares nothing: exit code 0, `No changes. Infrastructure is up-to-date.`, no
  call to Databricks (ucat does not even connect). The whole project is still loaded and validated locally, like with
  `--schema`. The same holds when the list names no table at all: a list with nothing to select is not an error, so a
  typo in a path shows only as a warning and in `scope.unmatched`.
- Stderr gets one extra line: `--files-from: comparing 2 of 120 tables`, `--files-from: comparing all 120 tables` or
  `--files-from: no tables selected; nothing is compared`. It is printed only with `--files-from`.

ucat reads every managed table of each schema that has a selected table (one list call per schema), so the flag does not
make the reading faster per schema; it keeps the tables that were not changed, and the schemas without one, out of the
run.

Input: a UTF-8 byte order mark is removed, lines may end with CRLF, `\` is read as `/`, `./` and `//` are cleaned,
duplicates are dropped, and an absolute path inside the project root is made relative to it. A path is compared with the
file names exactly, so on macOS and Windows a path whose letter case differs from the file on disk is `unmatched`. Git
lists the path of a symbolic link, not of its target. Errors (exit code 1, nothing is printed on stdout, Databricks is
not called): a UTF-16 file (it has NUL bytes; PowerShell `>` writes UTF-16 by default), a line that starts with a quote
(git quotes names with special characters: use `git -c core.quotePath=false`), an unreadable file, an empty value
(`--files-from ""`).

`--files-from` cannot be combined with `--schema` or `--table`. It needs `tables_dir` inside the project (no `..` and not
absolute): that is an error only with this flag, other commands and runs without it are not affected.
`apply --files-from -` needs `--auto-approve`, because stdin carries the list and cannot also answer the confirmation
prompt (`apply --files-from changed.txt` asks as usual). `--files-from -` with a terminal as stdin is an error (its example is the `ucat apply ... --files-from - --auto-approve` pipeline for `apply`); stdin
from a pipe, a file or `/dev/null` is fine.

## apply

```bash
ucat apply -t dev
ucat apply -t prod --auto-approve
ucat apply -t prod --schema silver
ucat apply -t dev --files-from changed.txt
ucat apply -t prod --auto-approve --parallelism 4
```

Plans, runs the preflight checks, asks for confirmation if the plan has a destructive change, and runs the changes as SQL
on the target's warehouse, one at a time by default (several at once with `--parallelism`, see below). The first failure
stops the run with exit code 1. Each step line shows its duration: `[3/12] applied in 1.6s: ...`.

Flags: `-t`, `--auto-approve`, `--show-sql`, `--json`, `--schema`, `--table`, `--files-from` (as in `plan`) and
`--parallelism N`.

**Parallel apply.** `--parallelism N`, or `apply_parallelism` in `targets/<t>.yml` or `ucat.yml`, runs up to N changes
at the same time. The value is the flag, else the target, else `ucat.yml`, else 1 (one at a time, as before); it must be a
whole number of 1 or more, and there is no upper limit. Never more changes run at once than the plan has steps. What
runs in parallel is limited by the order of the plan:

- the changes of one table keep their order (a rename, then the properties and column changes of the renamed table);
  only the changes of different tables run at the same time;
- a destructive change (`DROP COLUMN`, `DROP TABLE`) starts only after every step that stands before the first destructive one in the plan is done; `plan` puts all drops last, so that is every change that is not a drop (drops of different tables can run together).

With more than one change at a time (N above 1 and a plan of two or more steps) ucat prints `Running up to N steps at a time; ...` first, and each step line is
printed when its step finishes, so the lines may not follow the plan; `[i/N]` is still the number of the step in the plan
(the same number as `step` in `plan --json`). `Apply complete in ...` is the real (wall-clock) time. After the first
failed change no new change starts; the changes that are running are finished, and every failed change is reported: one
line each in the error (`apply failed: 3 of 6 changes applied, 2 failed, 1 not started`) and in `failures` of
`--json`. A failed run is continued by running `apply` again. `apply_parallelism` needs ucat 1.3.0 or newer: older
versions reject the key. A bigger N does not mean a faster run, see [CI/CD](ci-cd.md#large-projects).

**Ctrl+C or SIGTERM:** the running steps are finished (a statement is not cut in the middle), no new step starts, ucat
prints `interrupted after step i/N; k steps not applied` (when more than one step can run at once, by `--parallelism` or `apply_parallelism`
and a plan of two or more steps: `interrupted; i of N steps applied, k steps not applied`) and exits with 130; if a running step failed, the exit code is 1. When several steps run at once ucat waits for
all running statements, and each can take up to 30 minutes. A second signal ends the process at once and can leave up to N
statements running on the warehouse: run `ucat plan` to see what is done. Run `apply` again to continue: the state is read
live.

**Without a terminal** and without `--auto-approve`, a plan with a destructive change is not applied (`apply cancelled`,
exit code 1).

## drop

```bash
ucat drop -t dev --schema silver --table orders --auto-approve
```

Drops one table without looking for its YAML file. It is meant for pipelines that find deleted files themselves (see
[CI/CD](ci-cd.md#deleting-tables-from-a-pipeline)). `--schema` is the logical name. `--auto-approve` is required.

Before it sends anything, `drop` reads the kind of the object (the table name is matched without regard to case, as in Unity Catalog). A managed Delta table is dropped (`DROP TABLE IF EXISTS`).
A view, an external table, a materialized view or a streaming table is refused with an error
(exit code 1) and nothing is dropped, because ucat manages managed Delta tables only. A managed Iceberg table is not
told from a Delta table (see [Limitations](limitations.md#not-in-v1)) and is dropped. A table that does not exist is a
warning with exit code 0 (`... does not exist or is not visible to you; nothing to drop`), so a repeated run of a pipeline
does not fail; a typo in `--table` shows up as that warning. A table that your principal is not allowed to see may give
the same warning.
`drop: true` in a file works the same way.
After Ctrl+C: before the `DROP` is sent (the lookup of the table included) nothing is dropped; once it is sent it is
awaited. After a second signal the outcome is unknown, so check with `ucat plan` or `ucat pull`.

## pull

```bash
ucat pull -t dev
ucat pull -t dev --catalog main --schema silver
ucat pull -t dev --force --tblproperties 'delta.*'
ucat pull -t dev --tblproperties none
```

Writes the managed Delta tables of the schemas declared in `catalogs/*.yml` as table files under `tables_dir`
(`tables/<schema>/<table>.yml`). Views, external tables, materialized views and streaming tables are skipped silently.
A managed Iceberg table is not told from a Delta table, so a file is written for it (see
[Limitations](limitations.md#not-in-v1)). Tables that are already defined in some file are skipped unless
`--force`, which rewrites that file. `varchar(n)`/`char(n)` columns are written as `STRING` with a warning. `tblproperties` are
written only if `--tblproperties` (comma-separated keys or prefixes ending in `*`, or `all`) or `pull_tblproperties` in
[`ucat.yml`](project-layout.md#ucatyml) selects them, because Delta and Databricks set many system properties of their
own, and applying them from your YAML could fail or upgrade the table protocol. The flag replaces the list from
`ucat.yml`; `--tblproperties none` turns the list off for one run; an empty value counts as no flag. `all` works only as
the flag, not in the list. With `--force` a property that is already in the file is dropped from it unless the selection
includes it. A property named exactly `none` or `all` can only be selected with a prefix mask (for example `non*`).

| Flag | Meaning |
|---|---|
| `--catalog <logical>` | Only this logical catalog |
| `--schema <logical>` | Only this schema (requires `--catalog`) |
| `--force` | Overwrite the files of tables that are already defined |
| `--tblproperties <list>` | Comma-separated keys or prefixes ending in `*` to write (replaces `pull_tblproperties`; default: that list, else none); `all` writes every key, `none` writes none |

## version

`ucat version` and `ucat --version` print the version, the commit and the build date. A binary built with
`go install github.com/ninilich/ucat@vX.Y.Z` reports that tag; any other build without release flags reports `dev`.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success. `plan --detailed-exitcode`: no changes |
| 1 | Error (also a failed step in an interrupted `apply`), or the destructive prompt was declined |
| 2 | `plan --detailed-exitcode`: changes present |
| 130 | Interrupted by Ctrl+C or SIGTERM, with no failed step |

## Output streams

stdout carries the result: the plan, the progress of `apply`, JSON. stderr carries warnings, errors and the prompt. With
`--json`, stdout holds only the JSON document.

## JSON output

`plan --json` and `apply --json` print one JSON document. The contract is versioned by `schema_version` (currently
`1`). Within a version fields are only added and new values of `op` may appear: ignore what you do not know. The one
deliberate exception: ucat 1.3 replaced the `failed` field of `apply --json` by `failures` and kept version 1; read
`failures` (or the exit code).

`plan --json`:

```json
{
  "schema_version": 1,
  "summary": {"add": 1, "change": 1, "destroy": 0},
  "changes": [
    {
      "op": "add_column",
      "object": "table",
      "object_type": "managed",
      "step": 1,
      "catalog": "dev",
      "schema": "silver",
      "table": "orders",
      "column": "discount",
      "path": "dev.silver.orders",
      "description": "add column \"discount\" DOUBLE",
      "sql": "ALTER TABLE `dev`.`silver`.`orders` ADD COLUMN `discount` DOUBLE",
      "destructive": false
    }
  ],
  "scope": {"tables": null, "unmatched": []}
}
```

`op` is one of `create_table`, `rename_table`, `set_tbl_properties`, `unset_tbl_properties`, `alter_clustering`,
`alter_table_comment`, `add_column`, `rename_column`, `alter_column`, `drop_column`, `drop_table`. `object` is the kind of
Unity Catalog object the change is about: always `table` today, and other values (such as `schema` or `volume`) may
appear later. `object_type` is the variety of the object: `managed` for a table today; it is absent for an object with
no variety. For an object that is not a table, `table` and `path` may be empty. Optional fields:
`column`, `previous_name` (a rename), `alter` (`type`, `comment` or `nullable`, for `alter_column`). `path` has no SQL
quotes. `description` and `sql` are for people; do not parse them. An empty plan prints `"changes": []`.
When planning fails, no JSON is printed and the exit code is 1.

`apply --json`:

```json
{"schema_version": 1, "total": 4, "applied": 1, "skipped": 3, "aborted": "interrupted", "applied_steps": [1], "failures": [], "scope": {"tables": null, "unmatched": []}}
```

`applied_steps` lists the numbers of the applied steps in ascending order (the same numbers as `step` in `plan --json`).
`failures` lists the failed changes, each as in the plan plus `error` (at most one with `apply_parallelism` 1, because the
run stops at the first failure; with more, every failed step, ascending by `step`). Both are always arrays, never `null`. `applied` is the length of `applied_steps`, and `total` is `applied` +
`skipped` + the length of `failures`. There is no `failed` field: it was replaced by `failures`. `aborted` appears when the run stopped before its end:
`declined` (the prompt was answered no), `input_error` (the prompt could not be read) or `interrupted`. `interrupted` can
come together with a non-empty `failures` when several steps run at once and one fails while the signal arrives; the exit
code is then 1. The plan,
the progress and the prompt go to stderr. `apply` without `warehouse_id` prints no JSON either.

`scope` says what was compared, and it is the last field of both documents. `tables` is `null` when the whole project was
compared (also when a global file is in a `--files-from` list). When `--schema`, `--table` or a `--files-from` list of
table files is given, it is the list of the selected tables (empty when none was selected), each with `catalog`, `schema`,
`table` (names in Unity Catalog, as in `changes`) and `file` (the path of the table file, relative to the project root,
with `/`). The list follows the order of the files of the project, not the order of the flags and not the order of
`changes`: match by name, not by position. A selected table is in the list even when it has no changes. `unmatched` is
always an array: the files of a `--files-from` list inside `tables_dir` that define no table (empty without the flag, and
also filled when `tables` is `null`). For the same selection `scope` is the same in
`plan --json` and `apply --json`:

```json
"scope": {"tables": [{"catalog": "dev", "schema": "silver", "table": "orders", "file": "tables/silver/orders.yml"}], "unmatched": []}
```

With a `--files-from` list that has a typo next to a table file, or only the typo:

```json
"scope": {"tables": [{"catalog": "dev", "schema": "silver", "table": "orders", "file": "tables/silver/orders.yml"}], "unmatched": ["tables/silver/ordres.yml"]}
"scope": {"tables": [], "unmatched": ["tables/silver/ordres.yml"]}
```
