# Changelog

What is new in each version of ucat, for users. The text of each version is also the description of its
[GitHub release](https://github.com/ninilich/ucat/releases). This file lists product features and notable behaviour
changes, not every fix.

## 1.3.0

What a `plan` or `apply` run compared, and which steps `apply` ran, is now part of its JSON output, and `apply` can run
several changes at once.

### What changed

- **`apply_parallelism` and `--parallelism N`.** `apply` runs up to N changes at the same time. N is `--parallelism`,
  else `apply_parallelism` in `targets/<t>.yml`, else in `ucat.yml`, else 1 (one at a time, as before). The changes of
  one table keep their order, and a drop starts after every step before the first drop is done (`plan` puts drops last, so after all changes that are not drops). After the first failed change no new change
  starts, the running ones finish, and every failed change is reported (`failures` in `--json`, one line each in the
  error, a multi-line text instead of the one-line text of a sequential run; this and the text `interrupted; i of N steps applied, k steps not applied` appear whenever more than one step can run at once, that is N above 1 from the flag or from `apply_parallelism` and a plan of two or more steps). Step lines appear when a step finishes. Ctrl+C waits for all running statements. The value must be a whole
  number of 1 or more. See [Commands](docs/commands.md#apply) and [CI/CD](docs/ci-cd.md#large-projects).
- **`--files-from` for `plan` and `apply`.** `ucat plan -t dev --files-from changed.txt` compares only the tables whose
  files are listed (one path per line, relative to the project root; `-` reads stdin), for example the files of a pull
  request from `git diff --name-only --relative --diff-filter=d origin/main...`. A change in `ucat.yml`, `catalogs/` or
  `targets/` in the list compares the whole project, with a warning. A YAML file in `tables_dir` that defines no table
  is a warning and goes to `scope.unmatched`. An empty list compares nothing, exits with 0 and does not connect to
  Databricks. Errors: with `--schema` or `--table`, `apply --files-from -` without `--auto-approve`, `tables_dir`
  outside the project, a UTF-16 file, a line in quotes. Without the flag nothing changes. See
  [Commands](docs/commands.md#file-lists) and [CI/CD](docs/ci-cd.md#large-projects).
- **A new field `scope` in `plan --json` and `apply --json`.** It says what was compared: `tables` is `null` for the
  whole project, or the list of tables picked by `--schema`, `--table` or `--files-from` (`catalog`, `schema`, `table`,
  `file`); `unmatched` lists the files of a `--files-from` list that define no table (empty otherwise). `schema_version` stays 1; this field is
  added, and the one exception is `failed`, which is replaced (see below).
- **`apply --json` lists the steps in two new fields.** `applied_steps` is the list of the step numbers that were
  applied, `failures` the list of failed changes (the same objects as the old `failed`; at most one unless `apply_parallelism` is above 1). Both are
  always arrays, and they come before `scope`. `applied` and `skipped` are unchanged.
- **`failed` in `apply --json` is replaced by `failures`.** The `failed` field is gone: read `failures[0]` instead (an
  empty list where `failed` was `null`), or the exit code. This is the one deliberate exception to "fields are only
  added" inside `schema_version` 1, which stays 1. Check scripts that read `failed`.
- **Partitioned tables are read correctly.** `plan` no longer prints the false warning `partitioning cannot be changed
  after creation; ignoring` for a table that is partitioned in Unity Catalog, and `pull` writes the `partitioning`
  block of such a table (before, the partition columns were lost: a single one, or the first of several).

### Good to know

- ucat 1.2.x and older do not know `apply_parallelism` and reject a `ucat.yml` or a target file that has it. Upgrade
  everyone who uses the project together. `ucat init` does not write the key.
- In `apply --json`, `aborted: "interrupted"` can now come together with `failures` (a running step failed while the
  signal arrived); the exit code is then 1.
- No speed-up is promised: how much a bigger N helps depends on the warehouse. See [CI/CD](docs/ci-cd.md#large-projects).

## 1.2.0

Where a new column goes, a shorter list of properties for `pull`, and a clearer error for a name that is already taken.

### What changed

- **New columns go where you write them.** A new optional key `new_column_position` in `ucat.yml`: `end` (the
  default, as before) or `declared`. With `declared`, a new column of an existing table is added after the column
  written before it in the table file (the first column goes first). `ucat init` writes `declared` in a new project.
  The order of existing columns is still not compared.
- **A project list of properties for `pull`.** A new optional key `pull_tblproperties` in `ucat.yml` lists the
  tblproperties (keys or prefixes ending in `*`) that `pull` writes to YAML, so you do not repeat `--tblproperties`
  on every run. The flag replaces the list for one run, and `--tblproperties none` writes no properties. `plan` and
  `apply` work as before.
- **A hint for a property that is already gone.** When a table file has `property: null` and the property is no longer
  on the table in that target, `plan` and `apply` print one warning per table saying the line can be removed.
- **A hint in the error for a taken name.** When the name of a table file is already used by a view, an external table or
  another object, the error now says what to do next.

### Good to know

- `--tblproperties none` now means "write no properties", so a property literally named `none` cannot be selected
  with the flag.
- ucat 1.0.x and 1.1.x do not know the new keys and reject a `ucat.yml` that has them. Upgrade everyone who uses the
  project together.

## 1.1.0

ucat now sees what kind of object a name is in Unity Catalog. Only managed Delta tables are managed; anything else is
refused with a clear message instead of failing in the middle of `apply`.

### What changed

- **Managed Delta only.** A table file whose name is already a view, an external table, a materialized view or a
  streaming table is a planning error in `plan`, `apply` and `validate -t` (exit code 1, before any SQL). Before,
  `plan` showed `create` and `apply` failed.
- **`ucat drop` checks the object type first.** A managed Delta table is dropped. A table that does not exist is a
  warning with exit code 0, so a repeated pipeline run does not fail. A view or any other object is refused and
  nothing is dropped. `drop: true` in a file works the same way.
- **JSON:** every change in `plan --json` and `apply --json` has `object` and `object_type`. `schema_version` stays 1;
  existing fields are unchanged.
- **`pull`** skips views, external tables, materialized views and streaming tables.

### Good to know

- **Managed Iceberg tables are not supported.** Unity Catalog reports them as managed Delta, so ucat cannot tell them
  apart and treats them as Delta tables. Do not point ucat at a schema with Iceberg tables you want to keep. See
  [Limitations](docs/limitations.md).

## 1.0.0

The first stable release: Unity Catalog managed tables as YAML in git. Declare, plan, apply.

### What it does

- Keeps the definitions of your Databricks managed tables in git as YAML, compares them with what is really in Unity
  Catalog, shows exactly what would change, and applies it from CI.
- The same definitions go to dev, test and prod, one target at a time. No state file.
- `ucat plan` prints the changes (add `--show-sql` to see the SQL). A plan with a destructive change asks you to type
  `yes`.
- Explicit renames with `rename_from`, and checks while planning, before any DDL runs: for example an unsupported
  column type change or a column drop without column mapping.
- `ucat pull` imports the managed tables you already have as YAML.
- Exit codes and JSON output for CI.

Commands: `init`, `validate`, `plan`, `apply`, `drop`, `pull`, `version`.

### Good to know

- v1 manages **managed tables** only. Schemas, external tables, volumes, streaming tables and materialized views are
  not managed. See [Limitations](docs/limitations.md) and the [Roadmap](ROADMAP.md).
