# A store's prefix is its identity: minting and `stores verify-host`

A bead's id prefix decides which store it is in. A task bead minted as
`lifespan-…` is in the wrong store, not just oddly named.

## How the minted prefix is chosen

1. **Unified database (`brain_unified`), brain build.** The store a wrapper
   pins (`BD_NAME`) reads its own row of `brain_unified_config`, so `task`
   mints `task-…` and `robots` mints `agent-…` whatever the database-wide
   `config.issue_prefix` says. That value is the template store's seed
   (`lifespan`) and is never the answer for a pinned store.
2. **Anywhere the store's own row cannot be consulted** (a database that is not
   unified, or a shape probe that failed), a pinned store takes the
   `issue-prefix` in its `config.yaml` before the database-wide value
   (`issueops.ResolveMintPrefix`). A failed probe is no longer cached for the
   life of the process.
3. **Stock bd** mints from the database-wide `config.issue_prefix` and ignores
   `BD_NAME` and `config.yaml`. On the shared database every store therefore
   mints `lifespan-…`. A host running stock bd cannot be fixed by its wrapper;
   it needs the brain build.

The database-wide `issue_prefix` is shared state and is not changed by any of
this.

## `brain stores verify-host`

```
brain stores verify-host [--json] [--timeout 20s] [--report] [--quiet]
```

Exit 1, with one `FAIL` line and a fix per cause, when:

| check | fails when |
| --- | --- |
| `bd-build` | the bd a store's own wrapper runs has no `brain` key in `version --json` (checked per wrapper, so a wrapper pinned to a brain binary with `--bd-binary` is still probed), or the wrapper gives no readable answer (the finding says why: a time-out, a signal, an exit status) |
| `registry` | `~/.config/brain/stores.yaml`, the registry every brain command reads and `brain stores sync` writes, is missing; or `~/.config/trillium-stores/stores.yaml`, the name other tooling reads, is missing or is a separate file that disagrees with it. That file's healthy form is a link to the brain registry (directly, or through a chain of links such as home-manager's); a separate copy that agrees also passes. Nothing in brain writes it, so its fix makes the link (keeping a disagreeing copy aside as `stores.yaml.stale`), never `brain stores sync`. The finding names the stores the copy lists that the brain registry does not (and which of them the shared registry removed), the stores it lacks and the entries that differ. Stores are judged from the brain registry; a store only a stale copy lists is not judged for a wrapper. When the brain registry cannot be read, the copy's stores are judged instead |
| `wrapper` | a store in the registry has no executable `~/.local/bin/<store>`. A store with no wrapper that the shared registry this machine last applied (`~/.config/brain/registry.cache.json`) does not list passes: `brain stores create --local-only --no-wrapper` makes such a store for a command of its own, so there is no store command to check. With no readable snapshot it fails as before |
| `mint-prefix` | a dry-run mint through the store's wrapper does not carry that store's prefix, or carries a prefix the store does not own; the finding also gives the database `issue_prefix` |
| `agent-path` | under any PATH an agent may carry, a store name does not resolve to its generated `~/.local/bin` wrapper or a link to it (the file that wins is named) (except under the bare system PATH, where each wrapper is run by its full path), or one wrapper per kind does not answer as the brain build with its full version and commit (equal to `BD_WANT` when a pin exists), or it refuses with exit 78 |

A command that runs out of time (`--timeout`, per command) fails as a
time-out, with a rerun as its fix, rather than as a wrong build or a failed
mint: on a busy machine the hourly job's background priority can hold a
healthy wrapper past the limit.

`--report` also writes the result to the shared database (one row per machine,
check and store in `brain_registry_checks`) and `--quiet` prints nothing when
the host verifies; the hourly `com.brain.host-check` launch agent runs both,
with `--timeout 2m0s` because it runs at background priority
(see [FLEET_DOCTOR.md](FLEET_DOCTOR.md#self-report-every-machine-checks-itself)).
If the report cannot be written the exit code is 2. A job that carries
launchd's default PATH (`/usr/bin:/bin:/usr/sbin:/sbin`) gets one `agent-path:job`
finding naming the cause rather than one per store.

The build check and the mint probe run under the Homebrew-first agent PATH, not
the checker's own. The `agent-path` check judges five PATH sources: the agent
launch order (`/opt/homebrew/bin:/opt/homebrew/sbin:~/.local/bin:/usr/bin:/bin`),
the ssh/rollout/poller order (`~/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin`),
`/usr/local/bin:/usr/bin:/bin` (no `~/.local/bin`, so each wrapper is run by its full path and fails when it finds no bd, runs stock bd, or refuses), the checker job's own PATH, and each distinct PATH of the user's
running agent processes (claude, codex, pi, node agents; only the `PATH` and
`HOME` variables are read, through sysctl on macOS or `/proc` on Linux). An
agent whose `HOME` is not this user's (a sealed evaluation run) reaches neither
this user's wrappers nor the store host config they read, so its PATH is listed
with verdict `skipped` and a `note`, and passes. Each failing
finding has a stable, space-free key (`agent-path:<source>`, e.g.
`agent-path:agent-homebrew`; agent processes are `agent-process-<hash of the
PATH>`) and its own fix. `--json` adds `paths`: per PATH its `number`,
`source`, `id`, `agents`, `path`, `resolved_bd`, `verdict` (`ok`, `fail` or
`skipped`), `note`, `findings`, `fixes` and the wrappers it ran.

The expected prefix is the store's `config.yaml` `issue-prefix`, else its
`BD_NAME`, else its registry name (a store's prefix is not always its name:
`ideas` mints `idea-…`). Backup copies of wrappers are ignored; only registered
stores are checked.

The dry-run is `<wrapper> store-prefix probe --json`: it resolves the prefix with
the create path's own code and inserts nothing, so no bead is left behind. It is
not attempted under stock bd (which has no such verb, and a real mint would
leave a bead); the `bd-build` failure already names that cause.

Every wrapper the check runs (the build check, the mint probe and each
`agent-path` probe) starts without the checker's own `BD_NAME`, `BEADS_DIR` and
`BRAIN_KNOWLEDGE_ROOT`, as an agent's shell would. The checker usually runs through a store's wrapper
(the hourly job runs `~/.local/bin/brain`), so it carries that store's identity.
A wrapper that sets `BD_NAME` and `BEADS_DIR` only when they are unset would
otherwise probe the checker's store: with both inherited, `inbox` would report
prefix `brain`; with only `BD_NAME` inherited, bd would refuse inbox's database
for the brain namespace (`PROJECT IDENTITY MISMATCH`), which the build check
reported as a wrapper that does not run the brain build.

`--json` prints one object (`ok`, `bd`, `checks`, `stores`, `failing`) for
dotfiles drift checks; the exit code is the same.
