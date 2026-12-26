# Limitations

What ucat v1 does and does not do, stated plainly.

## In v1

ucat manages **managed tables** of Unity Catalog:

- `CREATE TABLE`, adding, altering and dropping columns, table and column comments, nullability
- `SET` and `UNSET TBLPROPERTIES`
- Liquid clustering (`CLUSTER BY` columns or `AUTO`); partitioning at creation
- Renaming tables and columns by hint (`rename_from`)
- Dropping tables (`drop: true`, `ucat drop`)
- `pull` to write YAML from existing managed Delta tables

## Not in v1

1. **Only managed Delta tables are managed.** Views, external tables, streaming tables and materialized views are not
   ucat's: `pull` skips them silently and `drop` refuses them. If a YAML table has the name of one of them, `plan`,
   `apply` and `validate -t` stop with an error before any SQL runs, for example
   `table "silver.orders": exists in Unity Catalog as a VIEW; ucat manages managed Delta tables only. Rename or remove the table file`.
   **Managed Iceberg tables are not supported and ucat does not tell them from Delta tables.** Unity Catalog reports a
   managed Iceberg table (`CREATE TABLE ... USING ICEBERG`) as `table_type: MANAGED`, `data_source_format: DELTA`, the
   same as a Delta table, so ucat treats it as a Delta table: `pull` writes a file for it, and `plan`, `apply`,
   `ucat drop` and `drop: true` act on it. Do not point ucat at a schema that holds managed Iceberg tables you want to
   keep. Delta tables with UniForm are Delta tables and work as before.
2. **No catalogs or schemas are created.** A schema must exist in Unity Catalog before ucat uses it.
3. **No views, tags, owners, grants, primary and foreign keys, row filters or column masks.**
4. **No change of a column type**, except `varchar(n)`/`char(n)` to `STRING`. Anything else (`INT` to `BIGINT`, a wider
   `DECIMAL`, nested types) is an error at planning time. For ways around it see
   [Troubleshooting](troubleshooting.md#-changing-the-type-from-x-to-y-is-not-supported-in-v1).
5. **No new `NOT NULL` column on an existing table.** Add it as nullable, fill it, then set `nullable: false`.
6. **Partitioning is set only at creation.** A change on an existing table is a warning.
7. **Clustering on a nested field** (`a.b`) is not supported.
8. **Renaming or dropping a column needs column mapping.** This is a Databricks requirement for Delta tables
   ([column mapping](https://docs.databricks.com/aws/en/delta/delta-column-mapping)). ucat expects
   `delta.columnMapping.mode: name` and does not turn it on itself, because enabling it upgrades the table protocol and
   older readers can no longer read the table.
9. **Properties are one-way, comments and nullability are authoritative, column order is not managed.**
   A new column goes where `new_column_position` says (see [Project layout](project-layout.md)). See
   [Gotchas](concepts.md#gotchas).
10. **`apply` runs one statement at a time by default.** `apply_parallelism` (ucat 1.3.0 or newer) or `--parallelism N`
    runs several at once for different tables; the changes of one table keep their order. The gain is limited by the
    warehouse: in our example runs the time stopped falling at about 16 workers, and more workers only queue on the
    warehouse. A statement sent twice after a network error of the SDK is possible in theory; we did not confirm it in our
    runs. A second Ctrl+C or SIGTERM ends the process at once; statements already sent still finish on the warehouse, so run
    `ucat plan` afterwards. See [CI/CD](ci-cd.md#parallel-apply) and [CI/CD](ci-cd.md#large-projects).
    `--files-from` compares only the listed tables: a table whose file is not in the list is not looked at, a live table
    that is not in the YAML is never touched, and a deleted file is not detected. ucat still reads every managed table of
    each schema that has a selected table. See [Commands](commands.md#file-lists).
11. **Names.** Unity Catalog allows names of up to 255 characters, without periods, spaces, slashes or control
    characters, and stores them in lower case ([naming rules](https://docs.databricks.com/aws/en/sql/language-manual/sql-ref-names)).
    ucat adds two rules of its own: logical names (catalog, schema, target) use only letters, digits, `_` and `-`,
    because they become file names, and the real name of a catalog or a schema must be lower case.
12. **Column types are checked by shape, not fully parsed.** A type that passes `validate` but is invalid in Databricks
    fails when `apply` runs it. See [Table YAML](table-yaml.md#column-types).
13. **Permissions are not checked up front.**
14. **No saved plan and no lock, by design.** ucat keeps no state between runs: `apply` reads the live state and
    computes a new plan when it runs, and two runs against one target are not serialized. Use one pipeline per target
    and the concurrency control of your CI. See [CI/CD](ci-cd.md#plan-and-apply-are-separate-runs) and
    [CI/CD](ci-cd.md#concurrent-runs).
15. **No history table and no data migrations.** ucat keeps no record of what was applied where: git and the output of
    `plan` are the audit trail. It changes the structure of tables, not their data; a backfill is a job of your own.
16. **`pull` can write outside the project root.** It writes under `tables_dir`, and `tables_dir` may contain `..`
    (see [Project layout](project-layout.md)), so with `tables_dir: ../tables` the files land next to the project, not in it.

## Requirements

- A SQL warehouse for `apply` and `drop`; Databricks Runtime 14.3 or newer for liquid clustering. `CLUSTER BY AUTO`,
  `VARIANT` and the type change need newer versions.
- Linux, macOS and Windows (amd64; arm64 on macOS and Linux).

## What comes next

See the [Roadmap](../ROADMAP.md). It is a plan, not a promise: open an issue to say what you need.
