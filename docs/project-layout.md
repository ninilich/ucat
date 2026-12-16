# Project layout

A ucat project is a directory with `ucat.yml` at its root. ucat finds the root by walking up from the current
directory, so you can run it from any subdirectory.

```
my-tables/
  ucat.yml                  project settings
  catalogs/
    main.yml                logical catalog -> Unity Catalog names
  targets/
    dev.yml                 one file per environment
    prod.yml
  tables/
    silver/
      orders.yml            one file per table
      customers.yml
```

Only files with a lower-case `.yml` extension are read. `*.yaml` and `*.YML` are ignored, and ucat warns about them.
A second YAML document in a file (after `---`) is ignored, with a warning.

## ucat.yml

```yaml
project: my-platform
tables_dir: tables          # where the table files are; relative to the project root; default "tables"
new_column_position: end    # where a new column of an existing table goes: end (default) or declared
apply_parallelism: 4        # up to this many changes at once in apply; default 1; needs ucat 1.3.0+
pull_tblproperties:         # keys or masks (trailing *) that pull writes; used by pull only
  - owner
  - quality.*
workspace:
  warehouse_id: abc123      # default SQL warehouse; a target can override it
```

Without `new_column_position` a new column is added at the end of the table, as before. Any other value is an error: `new_column_position must be "end" or "declared" (got "x")`, with the line in `ucat.yml`. ucat 1.0.x and 1.1.x reject a `ucat.yml` that has this key (unknown key).

`tables_dir` must be relative. `..` is allowed, so several projects can share one directory of tables. `pull` writes its
files under `tables_dir`, so with `..` it can write outside the project root. `plan --files-from` and
`apply --files-from` need `tables_dir` inside the project (no `..`): they compare the paths of the list with it after
cleaning (`./tables` and `tables/` are `tables`). Only those two runs fail on a `tables_dir` with `..`.

| Field | Required | Meaning |
|---|---|---|
| `project` | no | Name of the project, for people |
| `tables_dir` | no | Where the table files are; default `tables` |
| `new_column_position` | no | Where a new column of an existing table goes: `end` (default) or `declared`, after the column written before it in the table file (`FIRST` if it is the first one). See [Concepts](concepts.md#gotchas) |
| `apply_parallelism` | no | The largest number of changes `apply` runs at the same time; a whole number of 1 or more; default 1. A target can override it. Needs ucat 1.3.0 or newer |
| `pull_tblproperties` | no | List of tblproperties keys or masks (a trailing `*`) that `pull` writes to the table files when `--tblproperties` is not given |
| `workspace.host` | no | Workspace URL; a target can override it |
| `workspace.warehouse_id` | no | Default SQL warehouse; a target can override it |

`apply_parallelism` must be a whole number of 1 or more. Anything else (`0`, `-1`, `2.5`, a string, `true`, an empty value
or `~`, a list) is an error: `apply_parallelism must be a whole number of 1 or more (got 0)`, with the line in `ucat.yml`
(or in the target file); every command that reads the project (`validate`, `plan`, `apply`, `pull`, `drop`) fails on it.
The value used is `--parallelism` (only `apply`), else the target's key, else the key of `ucat.yml`, else 1. `ucat init`
does not write the key. ucat 1.2.x and older reject a `ucat.yml` or a target file that has this key (unknown key), so
upgrade everyone who uses the project together; the same holds for `new_column_position` and `pull_tblproperties`. See
[Commands](commands.md#apply).

`pull_tblproperties` has no effect on `plan` and `apply`. The flag `--tblproperties` replaces the list for one run
(`--tblproperties none` writes nothing). These are errors in the list, reported with the line of the entry: an empty
entry, an entry with surrounding spaces, a duplicate, a comma in an entry (write each key as its own entry), a lone
`*`, a `*` anywhere but the end of an entry, `all` (it stays a flag value) and `none`. Every command that reads the
project (`validate`, `plan`, `apply`, `pull`) loads `ucat.yml`, so a bad list fails all of them. A property that `pull`
has written is declared in the table file, so `plan` and `apply` manage it like any other. ucat 1.0.x and 1.1.x reject
a `ucat.yml` that has this key (unknown key), so upgrade everyone who uses the project together. The same holds for `new_column_position`.

An empty `ucat.yml` is valid.

## `catalogs/<name>.yml`

One file per **logical** catalog. `name` is authoritative (ucat warns when it differs from the file name).

```yaml
name: main                  # logical name, used in the project
uc_name: prod               # the real Unity Catalog catalog; a target can override it
schemas:
  silver:
    uc_name: silver         # optional; defaults to the key
  gold:
    uc_name: gold
```

Schemas are declared here, and table files refer to them by the logical name (`schema: silver`). A schema must exist in
Unity Catalog already: ucat does not create schemas.

| Field | Required | Meaning |
|---|---|---|
| `name` | yes | Logical name of the catalog |
| `uc_name` | in the file or in each target | The real catalog name |
| `schemas.<name>` | for every schema that tables use | A logical schema; a table with an unknown `schema:` fails `validate` |
| `schemas.<name>.uc_name` | no | The real schema name; default is the key |

## `targets/<name>.yml`

One file per environment. `-t <name>` selects it. There is no default target, so `plan`, `apply`, `pull` and `drop`
need `-t`. An empty target file is valid.

```yaml
# targets/prod.yml
workspace:
  host: https://prod.cloud.databricks.com   # optional; otherwise the SDK takes it from the environment or a profile
  warehouse_id: abc123prod
catalogs:
  main:
    uc_name: prod                            # the physical catalog of this environment
    schemas:
      silver:
        uc_name: silver_prod                 # optional per-schema override
```

Give every target its **own** `uc_name` for each logical catalog. Targets that do not set their own all use the catalog
of the catalog file, so their environments share one catalog: `plan`, `apply` and `validate` warn about it.

| Field | Required | Meaning |
|---|---|---|
| `workspace.host` | no | Workspace URL of this environment |
| `workspace.warehouse_id` | no | SQL warehouse; needed for `apply` and `drop` |
| `apply_parallelism` | no | The largest number of changes `apply` runs at the same time (whole number of 1 or more); overrides `ucat.yml`. Needs ucat 1.3.0 or newer |
| `catalogs.<logical>.uc_name` | no | The real catalog of this environment |
| `catalogs.<logical>.schemas.<s>.uc_name` | no | Per-schema override |

A target can also hold personal sandboxes (`targets/sandbox_username.yml`); add them to `.gitignore` if they are local.

Where the host and the warehouse come from when several places set them: see
[Authentication](authentication.md#workspace-host-and-sql-warehouse).

## Names

Logical names (catalog, schema, target) become file and directory names, so they use only letters, digits, `_` and `-`
(at most 100 characters) and may not be a reserved Windows device name (`CON`, `PRN`, `AUX`, `NUL`, `COM1`-`COM9`,
`LPT1`-`LPT9`). Real Unity Catalog names (`uc_name`) must be lower case, without whitespace, dots, slashes or control
characters.
Table and column names are compared without regard to case, as Unity Catalog does.

## The table files

See [Table YAML](table-yaml.md). The directory layout under `tables_dir` is a convention (`tables/<schema>/<table>.yml`);
ucat reads every `.yml` file under it, and the table name is the `name:` inside the file.

## Compatibility

In ucat 1.x new YAML keys are only added as optional ones. ucat reads files strictly: an unknown key is an error, with
a hint to upgrade ucat in case the file was written for a newer version.

### `x-` keys

Keys that start with `x-` are ignored at the top level of `ucat.yml`, a catalog file, a target file, a catalog entry
inside a target, a table and a column, so you can keep your own notes or YAML anchors there. They are not accepted
anywhere else (for example under `workspace`, `clustering` or a schema).
