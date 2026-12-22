# CI/CD

ucat is built for CI/CD: the plan is a reviewable step, `apply` is non-interactive with `--auto-approve`, and the
exit codes and `--json` are stable. Environments are separate runs: there is no "promote" command.

## Credentials in CI

Use a service principal with OAuth machine-to-machine credentials in environment variables (`DATABRICKS_HOST`,
`DATABRICKS_CLIENT_ID`, `DATABRICKS_CLIENT_SECRET`), or OIDC federation. For several parallel jobs do not use a
Databricks CLI profile with secure token storage: see [Troubleshooting](troubleshooting.md#cannot-configure-default-credentials).
The service principal needs the permissions listed in [Authentication](authentication.md#minimum-permissions).

## Exit codes in pipelines

| Command | 0 | 1 | 2 | 130 |
|---|---|---|---|---|
| `plan` | ok | error | | interrupted |
| `plan --detailed-exitcode` | no changes | error | changes present | interrupted |
| `apply` | ok | error, or the prompt was declined | | interrupted |
| `validate` | ok | a check failed | | |

`--detailed-exitcode` is the gate: `2` means "there are changes". Run `plan` on pull requests and `apply` on merge. A
cancelled job exits with 130; run `apply` again to continue, see [Commands](commands.md).

## GitHub Actions example

```yaml
name: tables
on:
  pull_request:
    paths: ["tables/**", "catalogs/**", "targets/**", "ucat.yml"]
  push:
    branches: [main]
    paths: ["tables/**", "catalogs/**", "targets/**", "ucat.yml"]

env:
  DATABRICKS_HOST: ${{ vars.DATABRICKS_HOST }}

jobs:
  plan:
    if: github.event_name == 'pull_request'
    runs-on: ubuntu-latest
    environment: prod-plan   # a read-only service principal, see "Running plan on pull requests"
    env:
      DATABRICKS_CLIENT_ID: ${{ secrets.DATABRICKS_CLIENT_ID }}
      DATABRICKS_CLIENT_SECRET: ${{ secrets.DATABRICKS_CLIENT_SECRET }}
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: { go-version: "1.26" }
      - run: go install github.com/ninilich/ucat@latest
      - run: ucat validate
      - run: ucat plan -t prod --show-sql

  apply:
    if: github.event_name == 'push'
    runs-on: ubuntu-latest
    environment: prod
    concurrency: { group: ucat-prod, cancel-in-progress: false }   # one apply at a time per target
    env:
      DATABRICKS_CLIENT_ID: ${{ secrets.DATABRICKS_CLIENT_ID }}
      DATABRICKS_CLIENT_SECRET: ${{ secrets.DATABRICKS_CLIENT_SECRET }}
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: { go-version: "1.26" }
      - run: go install github.com/ninilich/ucat@latest
      - run: ucat apply -t prod --auto-approve
```

The example builds the latest release of ucat with Go. To get the same ucat on every run, replace `latest` with a version tag (`@vX.Y.Z`, see the releases page) or download the binary of a release from
[GitHub Releases](https://github.com/ninilich/ucat/releases). Adjust the names and the paths to your project. The `prod` environment
can hold an approval rule, a manual gate before `apply`. `plan` and `apply` use different environments, each with its
own secrets (the same names, different values), so `plan` runs as a read-only service principal: see the next section.

## Running plan on pull requests

The example runs `plan` for a pull request. `plan` runs no SQL and needs no warehouse, but it still reads your real
Unity Catalog, so treat its credentials with care:

- Give `plan` its own service principal with **read-only** access to the schemas: no `MODIFY`, no `CREATE TABLE`.
  Keep the `apply` principal in a different environment (`prod`), with its approval rule.
- Do not run it on pull requests from forks, and do not work around the missing secrets (for example with
  `pull_request_target`). A pull request can also change the workflow file, so the credentials of the `prod-plan`
  environment must not be able to change anything.

## Plan and apply are separate runs

There is no saved plan, by design: ucat keeps no state between runs. `ucat apply` reads the live state again and
computes a new plan at that moment, then applies it. What you reviewed on the pull request is the plan of that day;
what `apply` runs is the plan of the merge. They differ if the live state or the files changed in between: a table
was edited by hand, or another pull request was merged first.

To stop an unexpected change, keep the approved plan as JSON and compare it with a fresh plan right before `apply`.
Compare only `op`, `path`, `column` and `previous_name`: `sql` and `description` are for people. For example:

```bash
# on the pull request: keep the approved plan (a build artifact)
ucat plan -t prod --json | jq -S '[.changes[] | {op, path, column, previous_name}]' > approved.json

# in the apply job, before `ucat apply`: a difference means the live state or the files changed since the review
ucat plan -t prod --json | jq -S '[.changes[] | {op, path, column, previous_name}]' > now.json
diff approved.json now.json
```

## Checking for drift on a schedule

Run `plan` on a schedule (for example once a night) and fail when the live state differs from the files, for example
after a manual edit in Unity Catalog:

```bash
ucat plan -t prod --json | jq -e '.changes | length == 0'
```

`jq -e` exits with 1 when there are changes. The `plan` principal can be the read-only one from the section above.

## Concurrent runs

ucat does not lock anything: two `apply` runs against one target at the same time can fail or apply the changes in an
order nobody reviewed. Make your CI run one `apply` at a time per target, as `concurrency` does in the example. Runs against different targets
are independent.

## Deleting tables from a pipeline

Two ways, both explicit:

- Set `drop: true` in the table file and merge; `apply --auto-approve` drops it. Delete the file in a later commit.
- Run `ucat drop -t prod --schema <s> --table <t> --auto-approve` for a table that has no YAML file. ucat does not read
  git: a script of your own can find the deleted files with `git diff --name-status`. The table name is the `name:`
  inside the file, so read it from the old version with `git show <base>:<path>`. A table that is already gone is only a
  warning (exit code 0), so a repeated run is safe; a view or an external table is refused.

## Machine-readable output

`ucat plan -t prod --json` prints the plan as JSON, for a bot that comments on the pull request, and
`ucat apply -t prod --auto-approve --json` prints the result (`applied`, `failures`, `skipped`). See
[Commands](commands.md#json-output). The contract is versioned and in 1.x only grows.

## Large projects

`plan` and `pull` read one list call per schema, and their time barely grows with the number of tables. By default `apply` runs the
statements one after another (about 1.6 s for a simple `CREATE TABLE` on a serverless 2X-Small warehouse), so a first
apply of a thousand tables takes tens of minutes. `apply_parallelism` or `--parallelism N` makes it run several at once
(see below). `--schema` and `--table` apply a part by name. Two `ucat` processes
with different selectors can run in parallel (measured: about 2x with two processes and about 4x with four), with service
principal credentials. For a pull request, give `plan` and `apply` the list of the files it changed with `--files-from`:
only those tables are compared and changed.

Write the list to a file in a step of its own, then use the file. Name the tables directory of the project (`tables_dir`
in `ucat.yml`, default `tables`) in the command, and keep deleted files out of the list (`--diff-filter=d`). If the name is
wrong, the list misses the table files, and the run reports `No changes`, so keep the two in step:

```bash
# the checkout needs the history of the base branch: fetch-depth: 0 (GitHub Actions) or a full clone
TABLES_DIR=tables   # the same as tables_dir in ucat.yml
git diff --name-only --relative --diff-filter=d origin/main... -- "$TABLES_DIR" ucat.yml catalogs targets > changed.txt

ucat plan -t dev --files-from changed.txt
ucat apply -t dev --files-from changed.txt --auto-approve
```

The same `changed.txt` can be passed between jobs as an artifact, so the review and the apply use one list. `apply` reads
the live state again and does not replay a plan; if a run stops in the middle, run it again with the same list. A
change in `ucat.yml`, `catalogs/` or `targets/` in the list compares the whole project. An empty list compares nothing,
exits with 0 and does not connect to Databricks. Only file paths are matched: a directory name such as `tables/silver` selects nothing. Names with non-ASCII characters need `git -c core.quotePath=false diff ...`.

The list can also come from stdin, but then set `set -o pipefail`, otherwise a failed `git` (no `origin/main`, a shallow
clone) gives an empty list, `No changes` and exit code 0:

```bash
set -o pipefail
git diff --name-only --relative --diff-filter=d origin/main... | ucat apply -t dev --files-from - --auto-approve
```

`apply --files-from -` needs `--auto-approve`, because stdin carries the list. See [Commands](commands.md#file-lists).

### Parallel apply

`apply_parallelism: 4` in `ucat.yml` or in a target file, or `ucat apply --parallelism 4` for one run, lets `apply` run up
to 4 changes at the same time. The flag wins over the target, the target over `ucat.yml`; the default is 1. A prod target
can ask for more than dev when its warehouse is bigger. This is a way to try, not a promise of speed: how much it helps
depends on the warehouse; see the example below.

- **What runs together.** Changes of different tables. The changes of one table keep their order, and a drop
  (`DROP COLUMN`, `DROP TABLE`) starts only after every step before the first destructive one is done; `plan` puts all drops last, so that is every change that is not a drop (drops of different tables can run together).
- **The warehouse sets the limit.** It runs only so many statements at once and queues the rest. A statement in the queue
  uses up ucat's 30-minute wait, and a value above what the warehouse can run puts statements in the queue instead of
  making the run faster. Start with a small value and look at the step times.
- **Requests.** A short statement is one request (ucat waits up to 50 seconds for it, without polling). A longer one is
  polled every 2 seconds; the client of the Databricks SDK allows 15 requests per second, which matters only when many
  long statements run at once.
- **Reading is not faster.** `plan` and the read before `apply` stay one list call per schema; `apply_parallelism` does not
  change them.
- **A repeated request.** The SDK repeats a request after a network error, also the one that sends a statement, so in
  theory a statement can run twice (a second `ADD COLUMN` fails with "already exists"). The more requests, the more likely.
  After a failure run `ucat plan` to see the state.
- **A failure.** After the first failed change no new change starts, the running ones are finished, and every failed change
  is in the output and in `failures` of `--json`. Run `apply` again to continue.
- **Ctrl+C.** ucat waits for the running statements (each up to 30 minutes) and starts no new one, then prints
  `interrupted; i of N steps applied, k steps not applied` (this text and the multi-line failure text appear whenever
  more than one step can run at once: N above 1, from the flag or from `apply_parallelism`, and a plan of two or more
  steps). A second signal ends the process at once, without the `interrupted` line. Statements already sent to Databricks still finish there (up to N of
  them); run `ucat plan` afterwards to see what is left.
- **Output.** Step lines come in the order the steps finish, `[i/N]` is the number of the step in the plan. For a script,
  read `apply --json`. `Apply complete in` is the wall-clock time.
- **Versions.** `apply_parallelism` needs ucat 1.3.0 or newer; older versions reject the key.

**An example, for one configuration only.** A small schema of 40 tables, 3 DDL statements per table (120 steps),
on a shared serverless 2X-Small warehouse; each value is the time of one `apply` (two runs, rounded):

| `apply_parallelism` | 1 | 2 | 4 | 8 | 16 | 32 |
|---|---|---|---|---|---|---|
| Time of `apply` | 88 s | 44 s | 22 s | 12 s | 9 s | 9 s |

The time fell almost in proportion up to about 8, then stayed near 9 to 10 seconds. At 32 the median time of a step grew
from 0.7 s to 1.9 s: the extra workers waited in the warehouse queue. No statement failed in these runs. This is not a
promise: another warehouse, size, load or kind of change gives other numbers. Measure on your own warehouse, with your
own tables, and raise the value only while the time falls.

Running several `ucat` processes with different selectors, as above, still works.
