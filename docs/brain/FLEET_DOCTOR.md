# Fleet doctor: are all stores on all systems pointing at the right store?

`brain stores doctor --fleet` answers that question for every machine in the
registry (self-reports, no ssh) and every machine in the roster (`~/.config/brain/fleet.yaml`; default mini0, mini1, macbook, plus
m2mini0 and m1studio1 listed as unmonitored). It extends
the registry convergence check that already existed; the audit below runs in
addition, and `--no-audit` restores the convergence-only view.

The command exits **1 on any drift** (0 clean, 2 registry unreadable) and prints
`FLEET DRIFT: <n> item(s) on <machines>` on stderr. `--json` carries the whole
report: the convergence verdicts, an `audit` object (`hosts`, `drift`,
`orphan_check`, `clean`) and a `health` object with the Docker-style state of
every machine and store and the fleet rollup (see [Health states](#health-states)).

## Self-report: every machine checks itself

The ssh audit below only sees machines in the roster and only what an ssh
session sees. Each machine therefore also checks itself, under the PATHs its
agents really use, and writes the result to the shared database that every
machine already writes to every 5 minutes. `brain stores doctor --fleet` reads
those reports first, with no ssh; `--no-ssh` stops there and contacts no
roster machine (a client machine still reads the database through its relay host). The ssh audit stays as extra depth.

**Writing.** `brain stores verify-host --report` upserts one row per machine,
check and store into `brain_registry_checks` (created on first write, like
`brain_registry_rollouts`; the beads issue schema is untouched):

| Column | Meaning |
| --- | --- |
| `machine`, `check`, `store` | the key; `store` is empty for a check that is not about one store, and is a stable id for an agent PATH |
| `status`, `message`, `fix` | `ok` or `fail`, what was found, the exact remedy (passing rows stay as `ok`, with no fix) |
| `build` | the checker's own identity: version, build and commit (for example `1.3.4+brain.0.6.0 (dev: d276bd216)`), never the bare version Homebrew's stock bd also prints; no branch, clipped to 64 bytes |
| `first_failed_at` | when this check started failing; kept while it keeps failing, cleared by a pass |
| `last_checked_at` | when the machine last ran the check |

A run replaces the machine's rows: a store that was removed or an agent process
that exited drops out instead of lingering as a failure. `brain_registry_machines.bd_version`
(written by every sync) holds the same identity (the column is 64 bytes wide, so a longer value would make Dolt refuse the sync's report). A client machine reports
through its relay host (`stores registry report-checks`) and reads the rows back with `stores registry checks`.

**Running it.** `brain stores poller install` installs a second launch agent,
`com.brain.host-check`: the absolute `~/.local/bin/brain` runs
`stores verify-host --report --quiet --timeout 2m0s` at load and every 3600
seconds, at background priority with low-priority I/O and nice 10, logging to
`~/Library/Logs/brain/host-check.log`. The two-minute limit per command (the
interactive default is 20 seconds) is because of that priority: on a busy
machine it held healthy wrappers past 20 seconds, and nobody waits on the job.
A machine installed before this change keeps the old plist until
`brain stores poller install` runs again. `poller print`, `status` and
`uninstall` cover both agents. On a Mac where a system daemon already runs the
sync (see [STORE_REGISTRY.md](STORE_REGISTRY.md#the-poller-backstop-for-idle-machines)),
`poller install` installs only this agent.

**The job's own PATH.** `verify-host` judges the PATH of the process that runs it
as one of its sources. launchd gives a job with no `EnvironmentVariables` the
PATH `/usr/bin:/bin:/usr/sbin:/sbin`, which lists no store command, so an
unconfigured job would fail every store every hour. Both agents therefore set
`PATH` in the plist, `~/.local/bin` first. A job that still runs with launchd's
default gets one finding naming the cause (fix: `brain stores poller install`)
instead of one finding per store.

**Reading it.** Each non-retired machine gets one verdict from its rows and its
sync heartbeat (`checked_at` in `brain_registry_machines`), with 2 hours as the
freshness window (the job runs hourly, so one missed run is tolerated):

| Verdict | Meaning | Exit |
| --- | --- | --- |
| `verified` | newest self-report is fresh and every row is `ok` | 0 |
| `failing` | newest self-report is fresh and a row fails; each failing check is listed with its message and fix | 1 |
| `silent` | the sync heartbeat is fresh but there is no self-report: never (its build cannot self-check, or its host-check job is not loaded) or none for 2 hours (the job stopped) | 1 |
| `silent` (also) | neither a sync nor a self-report for over 24 hours, or never either: the launch agents stopped, the pinned binary refuses every command, or the Mac has been closed or off for over a day | 1 |
| `asleep` | both are older than 2 hours, but one is under 24 hours old (a closed laptop) | 0 |

A fresh self-report proves the machine is awake whatever its heartbeat says.
`--json` carries `self_reports` and `self_reports_clean`. A machine that is gone
for good is removed from the view with `brain stores registry retire <machine>`
(it changes nothing on the machine; a machine that syncs again is no longer
retired).

**Who hears.** The report alone raises no alarm. The first mate reads
`brain stores doctor --fleet --no-ssh` each morning and starts the fix for a
failing or silent machine. No inbox beads are filed by the machines.

**The morning pass.** The first mate runs it at 7 AM Pacific on m1studio0. It
needs no ssh and no roster:

```sh
brain stores doctor --fleet --no-ssh --json | scripts/fleet-morning-pass.py --state ~/.local/state/brain/fleet-morning-pass.json
```

The script prints nothing, and the job stays quiet, when no check is newly
failing and no Mac is newly silent compared with the previous pass. Otherwise
it prints each new finding with its machine, check, store, message, `fix` line
and evidence (first failure time, last check time, build). For each one the
first mate starts a fix task carrying that fix line and evidence, and raises a
card only when the fix needs the captain. A finding that stays failing the next
morning is not new, since its fix task already exists; one that clears and
returns is new again. An `asleep` Mac is not a finding. If the command itself
cannot read the database, the script exits 2 and that is the finding. (`--fleet`
without `--no-ssh` also audits every roster machine over ssh, so the job does
not use it.)

A machine can only report once it runs a build that has `verify-host --report`
and its host-check job is installed, so a machine on an older build shows as
`silent` until the rollout carries the new build.

## What it reports per machine

| Item | Source | Drift when |
| --- | --- | --- |
| Installed binary | `stores host-audit` build stamp, compared with the orchestrating clone's `origin/main` using the same classification as single-host `stores doctor` (PR 72) | not on main, behind main, dirty, or unstamped; a binary too old to have `host-audit` is `audit-unavailable` |
| `store-host.env` | the file on that machine | missing, unusable, or different from the **live host** |
| Process env | `BEADS_DOLT_SERVER_HOST` in the audit process | differs from the expected host (it overrides the file), unless the `brain` wrapper's own pin or `store-host.env` supplies that value (then it is reported there) |
| Host pins | every literal `BEADS_DOLT_SERVER_HOST/PORT` in `~/.local/bin` wrappers, in env files those wrappers `.`/`source`, and in `~/.config/brain-remote/*.env` | differs from the machine's `store-host.env` (else the live host) |
| Unconditional wrapper pins | a wrapper (in `~/.local/bin`, or a copy in `~/.pi/agent/bin`) that sets `BEADS_DOLT_SERVER_HOST/PORT` itself instead of reading `store-host.env`, **even when the value agrees today**; a default that a later `. store-host.env` overrides is the conforming pattern and is not reported | fix: `brain stores rewrite-wrappers`; for an agent-bin copy, `ln -sf ~/.local/bin/<name> <copy>` (rewrite-wrappers repairs only `~/.local/bin`) |
| Relay store host | `store-host.env` names a loopback address but no `dolt sql-server` runs on that machine, so the host depends on a local relay/forwarder (not reported for a machine running Dolt, or one that declares `store_host` in `fleet.yaml`) | point `store-host.env` at the Dolt host, add its credentials entry, run `rewrite-wrappers`, then stop the relay |
| Fleet agreement | every reachable machine's `store-host.env` | machines do not resolve to the same store host (`store-host-disagree`) |
| Credentials | `~/.config/beads/credentials` (section names only, never passwords) | no `[host:port]` entry for the server `store-host.env` names, while the file has entries for other servers or reads fail (a `BEADS_DOLT_PASSWORD` in the environment or `store-host.env` satisfies it) |
| Wrapper `BEADS_DIR` | each wrapper's `BEADS_DIR` | the directory does not exist on this machine (e.g. a path under a retired home); fix is `rewrite-wrappers` for a foreign-home path, the link command for an agent copy, else restore or remove it |
| Store `metadata.json` | each registered store's `dolt_server_host/port` | it names a different server than `store-host.env` (grouped to one `metadata-host` item; the full list is in `--json` `subjects`). Callers that run `bd` with `BEADS_DIR` and no wrapper (hooks, the bridge, launchd jobs) follow it, so this decides whether a relay can be retired. Fix: `BEADS_DIR=<dir> bd dolt set host <h> && ... set port <p>` per store |
| Read probe | each store through its own wrapper (`list --limit 1`) | fails or times out |
| Write probe | each store through its own wrapper, see below | fails |
| Backup freshness | `backup status --json` through each wrapper | none recorded, unreadable, or older than `--backup-max-age` (default 48h; 0 disables) |
| Reachability | ssh | unreachable is reported for that machine only; the rest are still checked. It still counts as drift. A machine that hits the per-machine limit (`--fleet-timeout`) carries `timed_out` and how long it took (`ms`) |
| `beads-dir-mode` | each store's `.beads` directory (the wrapper's `BEADS_DIR`, else the registry path) | group or world bits set (e.g. 0755); fix `chmod 700 <dir>` |
| `registry-path-shape` | each registry path | it is not a `.beads` directory (e.g. the store's main folder); the other checks continue against `<path>/.beads` when it exists; fix: re-register at the `.beads` directory |
| `routed-repo-missing` | `repos.primary` / `repos.additional` in each store's `config.yaml` | names a path that does not exist (e.g. under a retired home): every read fails with `failed to open routed store`. Severity **fail** |
| `namespace-identity` | each store's `metadata.json` `project_id` (reported by `host-audit`) against the shared database's `brain_unified_metadata` `_project_id` for the namespace the store's wrapper opens | they differ, so every open refuses with PROJECT IDENTITY MISMATCH. Severity **fail**. It pairs each store with its own `BD_NAME`, so the `brain -C` false alarm never shows. Skipped when the orchestrator cannot read the database |
| `poller` | `com.brain.stores-sync` launch agent, or the system daemon of that label that runs the sync for this user (macOS only) | not installed, or installed but not loaded; fix `brain stores poller install`, or for the daemon `sudo launchctl bootstrap system /Library/LaunchDaemons/com.brain.stores-sync.plist` |
| `bridge-sql` | beads-bridge logs (`~/.local/share/beads-bridge/server.{err,out}.log`, or the path list in `$BRAIN_BRIDGE_LOG`) | an `Access denied for user` SQL fallback in the last hour (a line's own timestamp when it has one, else the log's modification time). Only the count and the fallback verbs are reported; no credential is read |

The **live host** is `--live-host host:port`, else the store-host.env of the
machine running the doctor. It is also dialled; a dead live host is drift.

This reproduces the 2026-10-18 manual audit: a machine with no `store-host.env`
(`store-host`), mini0's `task` wrapper pinned to mini1 although its
`store-host.env` named itself (`pin`), the retired
`~/.config/brain-remote/mini1.env` shim (`pin`, source `env-file`), per-machine
pin counts (`pin_count`), and mini2 unreachable (`unreachable`, never touched).

The single-host `brain stores doctor` reports the same host-level findings (as
`WARN host <kind>` lines, JSON `host_findings`, each with its fix) and warns on
a store whose `metadata.json` names a different server than `store-host.env`.
It runs the six store connection checks above too: a store finding joins that
store's line (a fail finding fails the store), `poller` and `bridge-sql` are
host findings, and JSON adds `health_findings` and a `state` for the machine
and each store. None of these checks edits credentials, `store-host.env`, any
directory mode or any service.

A failed read names the first real error line of the probe's output, skipping
advisory `Warning:` / `warning:` lines bd prints first (`beads.role not
configured`, directory permissions). The same extractor (`reasonLine`) serves
`stores status`, the read, write and backup probes, and `host-audit`.

## Health states

Every store, machine and the fleet gets one state, like a Docker health check:

| State | Meaning |
| --- | --- |
| `healthy` | nothing found |
| `degraded` | drift or warnings only; everything still reads |
| `unhealthy` | a store does not read or write, a fail finding (`namespace-identity`, `routed-repo-missing`), the live host does not answer, or a `FAIL` registry problem |
| `unknown` | the machine could not be checked: ssh refused, the per-machine time limit ran out, the installed brain cannot audit, or the roster marks it unmonitored |

The fleet state is the worst of its monitored machines and fleet-wide findings,
ranked healthy < degraded < unknown < unhealthy. The text report ends with
`HEALTH <machine> <state>` lines and `FLEET HEALTH: <STATE> (<counts>)`; `--json`
carries `health.state`, `health.counts`, and per machine `state`, `reasons`,
`unmonitored`, `timed_out`, `ms` and `stores[].state`. Exit codes are
unchanged.

## Machines checked elsewhere (unmonitored)

A machine the doctor deliberately does not reach (no ssh key from here; its own
operator runs `brain stores doctor` locally) is listed with `unmonitored`:

```yaml
machines:
  - name: m2mini0
    unmonitored: true
    reason: no ssh from mini0; its own mate runs the local check
```

It is never contacted, never counts as drift or failure, and is reported by
name as `UNMONITORED`, state `unknown`, so it is never silently absent.

## Write probe footprint

Per store, through the store's own wrapper (so a host pin that misroutes the
wrapper is caught), using `sql` statements:

1. `CREATE TABLE IF NOT EXISTS brain_fleet_probe_<nonce> (id, ts)`: a table of
   its own per probe, so machines probing the same store at once never collide
2. `INSERT` one row keyed by a random nonce
3. `SELECT` that row back
4. `DELETE` it
5. `DROP TABLE brain_fleet_probe_<nonce>`

No issue, dependency, label or other bead table is read or written. On success
the store is left exactly as found apart from what Dolt's auto-commit may record
for the create/drop. If a step fails the delete and drop are still attempted and
a leftover table is named in the result. Embedded stores (no SQL server) are
`skipped`. Disable with `--no-write-probe`; read probes still run.

## `--repair`

Default is report-only. `--repair` runs the existing `brain stores
rewrite-wrappers` on each **reachable** machine that has wrapper-pin drift and a
valid `store-host.env` that agrees with the expected store host (the live host,
or the machine's roster `store_host`), then re-audits it. A machine whose
`store-host.env` is missing, unusable, or names another host is refused with
the reason: rewriting its pins would follow the wrong host. It never installs binaries, edits
`store-host.env`, touches Dolt servers, edits env files (those pins are reported
with a manual fix), or acts on an unreachable machine.

## Orphan beads

The doctor compares the bead ids (`issues.id`) of every database on each
non-live Dolt server with the live host, per database: `--old-host host:port`
(repeatable) plus any `dolt sql-server` the machines report running locally
(stray servers). An id present there but not live is an orphan; a database the
live host lacks entirely is listed with `live_database_missing`. Any orphan is
drift. An `--old-host` that cannot be scanned (refused login, timeout, down) is
drift too, with the cause; a stray server that cannot be scanned is reported
but not fatal. Replay is only **offered**: the JSON lists a review-first
export/import command per database; nothing is replayed automatically.

Login: by default `BEADS_DOLT_SERVER_USER` (default root) and
`BEADS_DOLT_PASSWORD`. A read-only account is enough (the scan only runs `SHOW
DATABASES` and `SELECT id FROM issues`); name its credentials-file section with
`--orphan-credential <section>` or in the roster. The section holds `user=` (or
`username=`) and `password=`; only the section name is ever printed.

Known stray servers that are not retired can be excluded: they are listed as
`excluded` and never dialled. `--orphan-exclude host:port` (repeatable) adds to
the roster list. The host is the address the doctor dials: a loopback server on
the orchestrating machine stays `127.0.0.1`, one on another machine is reached
by its roster ssh host.

```yaml
orphan_scan:
  credential: brain-orphan-scan
  exclude: ["127.0.0.1:13406", "127.0.0.1:13316", "mini0:3307", "mini1:13316"]
```

## Machines that reach Dolt through a forwarder

A machine whose `store-host.env` legitimately holds a loopback address (a local
forwarder to the live host) declares it in `fleet.yaml` so it is not reported as
drift:

```yaml
machines:
  - name: mini3
    store_host: 127.0.0.1:3307
```

Hosts running an older `brain` without `stores host-audit` are reported as
`audit-unavailable` (not unreachable). Backup drift is grouped to one item per
distinct reason, and `pin_count` counts distinct wrapper/env files.

## Login and connect errors name the server

When a store open fails with a MySQL 1045, connection refused, timeout or
unknown host, `bd`/`brain` keeps the driver's error text and appends the tried
`host:port`, where it came from (wrapper pin, env file, `BEADS_DOLT_SERVER_HOST`,
`store-host.env`, `metadata.json`, `config.yaml`, built-in default), the live
host from `store-host.env` when it differs, and exactly one fix line that
replaces the store's generic hint and matches the cause: `brain stores
rewrite-wrappers` for a wrapper pin, `unset BEADS_DOLT_SERVER_HOST` (or
`_PORT`) for an environment override, the env file line to remove for an
env-file pin, running through the store wrapper (or `brain stores
rewrite-wrappers` when the wrapper is missing or stale) when bd ran without it
and took its address from `metadata.json`, `config.yaml`, the
`.beads/dolt-server.port` file or the built-in default (a bare `bd` never reads
`store-host.env`; a store command does, see [REMOTE.md](REMOTE.md#where-the-server-address-comes-from)), the `[host:port]` section of the credentials file (or
`BEADS_DOLT_PASSWORD`) to update for a rejected login, `bd dolt start` for an
unreachable loopback server, and the auto-start log when bd just auto-started
the server and it still does not answer. A fix never writes a host or port into
store config: `store-host.env` stays the one record of the live server. Only an
unknown cause falls back to `brain stores doctor`. It uses the same pin scan and
`store-host.env` reader as `stores doctor --fleet`, and never prints passwords.
