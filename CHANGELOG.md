# Changelog

What is new in each version of ucat, for users. The text of each version is also the description of its
[GitHub release](https://github.com/ninilich/ucat/releases). This file lists product features and notable behaviour
changes, not every fix. In 1.x only optional YAML keys and JSON fields are added; existing files keep their meaning.

## 1.2.0 (unreleased)

Where a new column goes, a shorter list of properties for `pull`, and clearer messages.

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
- **Clearer messages.** The error for a name that is taken by a view, an external table or another object now says
  what to do next. `ucat drop` says that a table it does not find may also be one you cannot see. A column rename or
  drop is refused when the same plan removes column mapping.

### Good to know

- `--tblproperties none` is now a reserved word of the flag (like `all`). A property literally named `none` can no
  longer be selected with it.
- ucat 1.0.x and 1.1.x do not know the new keys and reject a `ucat.yml` that has them. Upgrade everyone who uses the
  project together.

## 1.1.0 (2026-12-03)

ucat now sees what kind of object a name is in Unity Catalog. Only managed Delta tables are managed; anything else is
refused with a clear message instead of failing in the middle of `apply`.

### What changed

- **Managed Delta only.** A table file whose name is already a view, an external table, a materialized view or a
  streaming table is a planning error in `plan`, `apply` and `validate -t` (exit code 1, before any SQL). Before,
  `plan` showed `create` and `apply` failed.
- **`ucat drop` checks the object type first.** A managed Delta table is dropped with `DROP TABLE IF EXISTS`. A table
  that does not exist is a warning with exit code 0, so a repeated pipeline run does not fail. A view or any other
  object is refused and nothing is dropped. The table name is matched without regard to case. `drop: true` in a file
  works the same way.
- **JSON:** every change in `plan --json` and `apply --json` has `object` and `object_type`. `schema_version` stays 1;
  existing fields are unchanged.
- **`pull`** skips views, external tables, materialized views and streaming tables.

### Good to know

- **Managed Iceberg tables are not supported.** Unity Catalog reports them as managed Delta, so ucat cannot tell them
  apart and treats them as Delta tables. Do not point ucat at a schema with Iceberg tables you want to keep. See
  [Limitations](docs/limitations.md).
- `pull` can write outside the project root if `tables_dir` contains `..`.

## 1.0.0 (2026-11-15)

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
