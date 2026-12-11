# brain

Personal agent infrastructure. A multi-scope memory and task system that AI agents can depend on, with markdown exfiltration so the same content is also human-readable and grep-friendly.

brain is a Go fork of [beads](https://github.com/gastownhall/beads). It keeps beads' versioned Dolt substrate and graph-shaped issue model, then layers a federation model on top: one binary, many named stores, one shared database, unified search.

## The model

**brain is a graph of beads.** It is an arbitrary collection of *data beads* (facts, learnings, decisions, ideas — `kind: knowledge`) and *task beads* (actionable work — `kind: task`), connected by interlocking dependency edges (`brain link`, `brain related`; e.g. `informs`, `extends`, `learned-from`, blocks/parent-child). A bead can be both (`kind: both`). The beads and the dependencies between them are what brain *is*; neither a particular database product nor a fixed set of stores defines it. Stores are a way of grouping beads, and one underlying database can hold the whole flexible model — including dependencies that cross stores.

brain is one Dolt database (`brain_unified`) holding a family of stores, each with a focused purpose and its own CLI wrapper. A store is a **namespace** of that database, not a database of its own: its beads are the rows whose ids carry the store's prefix, and ownership of the prefix is recorded in the database. Every wrapper is a thin shell script that sets `BEADS_DIR` and `BD_NAME` (and the shared server address) before dispatching to the brain binary; `BEADS_DIR` names the store's directory, whose `.beads/metadata.json` points at the shared database, and `BD_NAME` selects the store's namespace. See [engdocs/design/brain-single-database.md](engdocs/design/brain-single-database.md).

| CLI         | Store directory                  | Prefix      | Purpose                                      |
|-------------|----------------------------------|-------------|----------------------------------------------|
| `brain`     | `~/data/knowledge/.beads/`       | `brain-`    | Facts, learnings, concepts — the default hub |
| `task`      | `~/data/tasks/.beads/`           | `task-`     | Actionable work items (global, cross-project)|
| `project`   | `~/data/projects/.beads/`        | `project-`  | Active initiatives; links tasks + decisions  |
| `inbox`     | `~/data/inbox/.beads/`           | `inbox-`    | Frictionless capture — classify later        |
| `decide`    | `~/data/decisions/.beads/`       | `decide-`   | Decisions with rationale, dated              |
| `idea`      | `~/data/ideas/.beads/`           | `idea-`     | Greenfield, exploratory, not yet actionable  |
| `question`  | `~/data/questions/.beads/`       | `question-` | Open questions pending research or answer    |
| `assert`    | `~/data/assertions/.beads/`      | `assert-`   | AI assertion claims + verdicts               |
| `life`      | `~/data/life/.beads/`            | `life-`     | Personal context (health, habits, goals)     |

**One database, many namespaces.** Reads through a wrapper are narrow by default — they see only that store's namespace. Pass `--wide` to read every store's beads in the one database. Creates mint ids under the wrapper's own prefix, and a command with no store namespace pinned (no `BD_NAME`) refuses to create rather than guess.

**brain is the search hub.** `brain search X` finds entries across all registered stores (one wide read of the shared database, bucketed per store with `--federated`) and runs every search source declared in `~/.config/brain/sources.d` ([docs/brain/SEARCH_SOURCES.md](docs/brain/SEARCH_SOURCES.md)), printing each as an `=== name ===` section. Writes always go to the specific store via its wrapper — brain is never the write target for task/project/idea etc.

**Capture first, classify later.** Drop anything into `inbox` with zero classification overhead. Promote it to the right store when you have 30 seconds: `brain transfer inbox-abc task`.

**Per-project task tracking stays in the repo.** Each code repo has its own local `bd` store (`.beads/` in the repo), separate from the shared brain database. The `task` store is for global, cross-project work items that don't belong to a single codebase.

## Store registry

Stores are registered in `~/.config/brain/stores.yaml`. The registry drives both
the binary (for `brain search` federation and `brain transfer`) and shell wrappers (via
`~/.config/brain/stores.env`, generated with `brain stores env`).

`brain stores env` exports `BRAIN_STORE_*` / `BRAIN_STORES_LIST` variables.

```sh
brain stores create recipes              # provision new store end-to-end (namespace in the shared database, entries/, wrapper, registry, env)
brain stores add task ~/data/tasks/.beads  # register an existing store directory without creating files
brain stores list
brain stores env                         # regenerate ~/.config/brain/stores.env
brain stores remove recipes              # unregister (does NOT delete files)
brain stores doctor                      # assert every registered store answers a read
```

On a server that hosts the unified database, `brain stores create` adds the new store as a namespace of it rather than creating a separate database. `brain stores create` is idempotent — re-running with the same arguments resumes safely if a prior run was interrupted.

`brain stores doctor` probes each store the way an agent reaches it — through its `~/.local/bin/<name>` wrapper — and exits 1 naming the stores that failed. Every exit 1 carries a `FAILING STORES:` line; when the registry itself is unreadable the line carries the `__registry__` sentinel, since no store names are known. Run it from a scheduler: a store that is registered but never initialized answers `no beads database found` on every call, and for queue-shaped stores (`staleness`, `review`, `inbox`) that is indistinguishable from an empty queue, so nothing surfaces it on its own.

A store with no wrapper (registered with `--no-wrapper`, or one that was lost) is probed directly with `BEADS_DIR` pinned and reported as a *warning*, as is a store that answers but whose registry path no longer exists. Warnings do not change the exit code — pass `--strict` when a scheduler check should fail on them too.

## What brain adds to beads

- **Multi-store federation on one database.** `brain stores add/create/list/env`, `brain search` across all stores, `brain transfer` between stores — all stores are namespaces of the single `brain_unified` database, so cross-store reads and dependencies need no cross-database plumbing.
- **Ranked recall over full bodies and comments.** `brain recall <query>` scores every bead in the store with BM25 over title, description, design, notes, close reason, labels and every comment, and prints the best matches with scores. `brain search` stays the substring filter; recall is for "I remember writing about this somewhere". The database supplies metadata, character lengths, and, for beads matching a broad query prefilter, only the body/comment words that begin with a query term; recall tokenizes those words locally with the same rules it uses to rank them, so bodies never cross the wire whole. `--top N`, `--kind <type>`, `--json`, `--wide`. Fixed eval: `scripts/brain-recall-eval.sh`.
- **One-shot store provisioning.** `brain stores create <name>` does namespace provisioning in the shared database + entries dir + CLI wrapper + registry write + env regen in a single idempotent command — no manual steps.
- **Kind discriminator.** One bag of docs — `kind: task | knowledge | both | isa` — so tasks and knowledge live in the same substrate with the same query layer.
- **Markdown exfiltration on every mutation, every kind.** Every write renders a markdown file to `<store>/entries/<kind>/<slug>.md` — not just the brain trio (task/knowledge/both) but every IssueType bd recognizes (bug, feature, epic, decision, message, etc.). Dolt is canonical; markdown is the human view.
- **Store-derived exfil root.** Resolution is `BRAIN_KNOWLEDGE_ROOT` → `dirname($BEADS_DIR)/entries` → `~/data/brain/entries` — so each store's markdown lands next to its own store directory automatically.
- **On-demand re-render.** `bd render <id>` and `bd render-all` re-emit markdown from the substrate when the on-disk copy is missing, corrupted, or out of date. `render-all` prints a confirmation summary (`Exfiltrated N / M beads to <root>/entries/ (K failed)`) and supports `--json` for scripting.
- **ISA primitives.** First-class support for ISA (Ideal State Artifact) format v2.7 — `brain new isa`, `brain isa-section`, `brain isa-render`, per-section UPSERT semantics.
- **Auto-file feature requests.** Unknown flag on a `brain` command? It files a feature request automatically and prints the ID.

## How it ships

One Go binary (`~/.local/bin/bd`), many install names. Each wrapper is a shell script:

```sh
#!/bin/sh
export BEADS_DIR="$HOME/data/tasks/.beads"
export BD_NAME="task"
exec "$HOME/.local/bin/bd" "$@"
```

Argv[0] dispatch via `BD_NAME` controls display name and brain-mode behavior.

### Installing from the repo

Every host's installed binary must be built from this repo, so every machine
runs the commands the repo documents. The single repo-owned install path:

```sh
scripts/install-from-repo.sh            # build + install HEAD of this checkout
scripts/install-from-repo.sh --dry-run  # build + verify the stamp, install nothing
```

It builds the checked-out commit, stamps it (commit, dirty flag, build time,
source repo) and atomically installs it to `$BEADS_BIN` (default
`~/.local/bin/beads`; the `bd` federation wrapper is never touched).
`scripts/deploy-local.sh` (`make deploy`) does the same for `origin/main`.

Check any host's build against the repo:

```sh
bd version          # second line: commit <sha>  dirty <yes|no>  built <time>
bd version --json   # "stamp": {commit, dirty, build_time}
brain stores doctor # WARN binary ... if not repo main, dirty, or unstamped
```

`brain stores doctor` compares the stamp with the repo's `origin/main` (the
clone recorded in the stamp, or `$BRAIN_REPO`) and warns on a stale, unlanded,
dirty or unstamped binary (a plain `go build` carries no stamp), with the fix
command. A warning fails the run under `--strict`. A pre-stamp binary (e.g.
1.3.1) has no `stores` command, so it cannot run the doctor on itself: there
the signal is `bd version` printing no stamp line, or `stores` missing.

## Versioning

Double semver: upstream beads version + brain fork version.

```
bd version 1.1.0-rc.1+brain.0.5.0 (abc1234: feat/isa-substrate-f1@abc1234)
```

- **`1.1.0-rc.1`** — upstream beads base the fork is rebased on
- **`+brain.0.5.0`** — brain fork version, derived from the most recent `brain/vX.Y.Z` git tag, appended as SemVer build metadata so the beads core stays version-sortable

The combined token `<beadsVersion>+brain.<brainVersion>` is canonical. Print it alone with `bd version --combined`, or read the `brain` and `combined` fields from `bd version --json`.

To cut a release:

```sh
make brain-release BUMP=minor   # tags brain/vX.Y.Z locally
make build && cp bd ~/.local/bin/bd
git push origin brain/v0.5.0    # push when online
```

## Key verbs

```sh
# Capture
brain create --type=knowledge "title" [-d "description"]
task create --title="..." --type=task
inbox create --title="..."           # classify later

# Promote
brain transfer inbox-abc task        # creates task, closes inbox entry

# Search (federated)
brain search "dolt migration"        # all registered stores, plus any search sources (docs/brain/SEARCH_SOURCES.md)
brain recall "kokoro speak daemon"   # BM25-ranked, reads bodies and comments

# Graph
brain link brain-abc task-xyz --type=informs
brain related brain-abc

# ISA (Ideal State Artifacts)
brain new isa "title" --slug=my-slug
brain isa-section brain-abc criteria --value-stdin
brain isa-render brain-abc

# Stores
brain stores list
brain stores create idea                 # one-shot provisioning
brain stores add idea ~/data/ideas/.beads  # register an existing path
brain stores env
brain stores doctor                      # health probe; exit 1 names the unreadable stores
brain stores doctor --strict             # warnings (missing wrapper, stale path) also exit 1
brain stores doctor --json               # structured: {stores[], ok, warnings, failed, failing[]}

# Render markdown (after corruption, deletion, or layout change)
bd render <id>                           # one bead
bd render-all                            # every bead; prints summary on stderr
bd render-all --json                     # structured: {rendered, failed, total, root, results[]}
```

## Status

Active personal infrastructure. APIs may break without notice. No external contributions accepted — this repo exists so agents I run can depend on it.

## Upstream

Forked from [gastownhall/beads](https://github.com/gastownhall/beads). Periodic rebases bring beads fixes forward. Brain-specific code lives under `cmd/bd/brain_*.go`, `internal/brain/`, and `divergence/`.

## License

Inherits the upstream beads license. See `LICENSE`.
