---
title: Recovery Playbooks
description: Step-by-step recovery for bd init and bd dolt push/pull refusals, including the primary-key fork playbook
---

Last reviewed: 2026-12-09

Freshness source: `cmd/bd/init.go`, `cmd/bd/init_safety.go`,
`cmd/bd/init_safety_test.go`, and `cmd/bd/dolt.go`.

This document matches the structure of `bd`'s error messages: each named
refusal in `bd init` and `bd dolt push`/`pull` has a labeled anchor here with
step-by-step recovery instructions. The
`bd dolt push`/`pull` fork refusal deep-links its anchor directly; since
[#5310](https://github.com/gastownhall/beads/pull/5310) the `bd init`
refusals point at `bd help init-safety`, which links this document as a
whole — match those by exit code and symptom text.

See also: `bd help init-safety`, and
[ADR 0002 — `bd init` safety invariants](https://github.com/gastownhall/beads/blob/main/engdocs/adr/0002-init-safety-invariants.md).

## Table of contents

- [init-force-refused — `bd init --force`/`--reinit-local` refused because origin has Dolt history](#init-force-refused)
- [init-token-missing — a destructive re-init refused because `--destroy-token` is missing or wrong](#init-token-missing)
- [init-local-exists — `bd init --reinit-local` refused because local data already exists](#init-local-exists)
- [pk-fork-refused — `bd dolt pull`/`push` refused because a table has different primary keys in its common ancestor](#pk-fork-refused)

---

## init-force-refused

**Exit code:** `10` (`ExitRemoteDivergenceRefused`)

**Symptom**

```
bd init refuses: remote 'origin' already has Dolt history (refs/dolt/data).
  Why: this init mode would create or reuse local history instead of
       adopting the remote. ...
```

**Why this happens**

`bd init --force` (or `--reinit-local`) tells `bd` to bypass the local
data-safety guard. `bd init --from-jsonl` selects a local JSONL export as
the source. But the remote already has project history. Proceeding would
create an orphan local Dolt branch with no common ancestor on origin. The
next `bd dolt push` would either fail (no common ancestor) or — worse, if
force-pushed — destroy the team's data.

**Recovery paths**

Pick the one that matches your intent.

### 1. You want to adopt the remote's history (most common)

```
bd bootstrap
```

This clones the remote's Dolt database into a fresh local `.beads/`.
Your local state is ignored; the team's history becomes yours.

### 2. You want to diagnose what went wrong before deciding

```
bd doctor
bd dolt status
```

`bd doctor` walks the local + remote state and names concrete problems.
`bd dolt status` shows the Dolt-level view. Neither modifies anything.

### 3. You intentionally want to overwrite the remote's history (destructive)

This is a cross-boundary operation that affects every collaborator. You
need to pair the local-source init (`--reinit-local` or `--from-jsonl`)
with `--discard-remote`. In interactive mode `bd` will prompt for
confirmation; in non-interactive mode you must supply a `--destroy-token`.
See `bd help init-safety` for the token format.

After `bd init --reinit-local --discard-remote`, your next
`bd dolt push` must be a history-replacing push. Coordinate with your
team before doing this.

---

## init-token-missing

**Exit code:** `12` (`ExitDestroyTokenMissing`)

**Symptom**

```
bd init refuses: --discard-remote requires an explicit destroy-token in non-interactive mode.
```

Or, re-initializing over existing local issues with no TTY:

```
Refusing to re-initialize over N existing issues in non-interactive mode.
  See 'bd help init-safety' for the required --destroy-token format.
```

Or, in a TTY, you typed something other than the token at the
`--discard-remote` confirmation prompt — so a `12` alone does not prove the
run was non-interactive:

```
Aborted. See 'bd help init-safety' for details.
```

**Why this happens**

You're running non-interactively (CI, agent, piped input) and asked for a
re-init that needs confirmation. `bd` cannot prompt without a TTY, so it
requires `--destroy-token` in place of the interactive confirmation.

Two paths need the token, not just the cross-boundary one:

- `--discard-remote`, which would discard the remote's Dolt history.
- plain `--reinit-local` over existing local issues. That re-init keeps
  the issues; the token only confirms it (see
  [init-local-exists](#init-local-exists)).

**Recovery paths**

### 1. Run interactively

Re-run in a TTY. `bd init --reinit-local --discard-remote` will prompt
you to type the destroy-token at confirmation time.

### 2. Supply the token explicitly (CI/automation)

The token format is `DESTROY-<issue-prefix>`, where the prefix is the one
the workspace being re-initialized gives its issue IDs: `issue-prefix` in
`.beads/config.yaml` when set, otherwise the prefix stored in its database.
Passing `--prefix` does not change it: a re-init given a different
`--prefix` still names the existing one. With no local database, such as
`--discard-remote` on a fresh clone, the token names the prefix init will
use instead: `--prefix`, then `config.yaml`, then the directory name.

For a project whose issue prefix is `bd`:

```
# Local re-init only; the existing issues stay:
bd init --reinit-local --destroy-token=DESTROY-bd

# Also discards the remote's Dolt history:
bd init --reinit-local --discard-remote --destroy-token=DESTROY-bd
```

Automation should template the token from project state, not from error
output. See [ADR 0002 — Invariant 4](https://github.com/gastownhall/beads/blob/main/engdocs/adr/0002-init-safety-invariants.md)
for why the token is never echoed in `bd`'s error messages.

---

## init-local-exists

**Exit code:** `11` (`ExitLocalExistsRefused`) interactively;
`12` (`ExitDestroyTokenMissing`) non-interactively

**Symptom**

Interactive (TTY): you declined the typed `reinit over N issues`
confirmation. This is the only path that exits `11`.

```
Type 'reinit over N issues' to confirm:
Aborted. Database was NOT modified.
```

Non-interactive (CI, agent, piped input) — note this exits `12`, not `11`:

```
Refusing to re-initialize over N existing issues in non-interactive mode.
  See 'bd help init-safety' for the required --destroy-token format.
```

**Why this happens**

Local `.beads/` has existing issues, and `bd init --reinit-local` (or its
deprecated alias `--force`) asks before it runs init over them: the typed
prompt in a TTY, and a `--destroy-token` when there is no TTY. This applies
to `--reinit-local` on its own — `--discard-remote` is not required to
trigger it.

The re-init keeps those issues. It reopens the database the workspace
already uses, so its issues, dependencies and Dolt commit history stay. They
stop showing only when the re-init points the workspace at another
database: `--database` with a new name, or `--server` on an embedded
workspace. The old database keeps them.

A plain `bd init` over an initialized workspace does not reach either code:
the local-safety guard refuses it with an ordinary error before this point.

**Recovery paths**

### 1. Confirm the re-init

```
bd export > issue-export.jsonl

# Interactive: confirm at the typed prompt.
bd init --reinit-local

# Non-interactive: the token stands in for the prompt. Without it this
# re-runs straight back into the exit-12 refusal above.
bd init --reinit-local --destroy-token=DESTROY-<issue-prefix>
```

The export is a safety net for a re-init that also switches databases.
`issue-export.jsonl` lets you re-import individual issues if needed. It is not
a full database backup; use `bd backup` when the Dolt database is healthy
enough to create a restorable backup before reinitializing.

### 2. Start from an empty database

Re-init does not empty the database. In embedded mode (the default) the
database lives in `.beads/embeddeddolt/`; delete it, then initialize again:

```
bd export -o issue-export.jsonl    # optional: keep the issue records
rm -rf .beads/embeddeddolt          # deletes the database and its Dolt history
bd init --prefix <issue-prefix>
```

Deleting the database cannot be undone. If origin has Dolt history
(`refs/dolt/data`), a plain `bd init` bootstraps from it, so you get the
remote's issues back rather than an empty database. In server mode the
database lives on the Dolt server, so these steps do not apply.

### 3. Investigate why you hit this

If you did NOT expect `bd init` to be the right command here, run
`bd doctor` first — you may be looking at a server config issue that a
re-init won't fix.

---

## pk-fork-refused

**Symptom**

```
$ bd dolt pull
Error: ... cannot merge because table dependencies has different primary keys in its common ancestor
```

(or the variant without `in its common ancestor`). `bd` follows the error
with a short version of the recovery recipe below.

**Why this happens**

The two histories being merged disagree about a table's *primary key set* —
not about row contents. Dolt can cell-merge rows, but it refuses outright to
merge a table whose primary key was reshaped differently on each side (or
whose common ancestor had a different primary key than both sides). The
refusal happens before any row conflicts materialize, so `bd dolt pull`'s
conflict auto-resolver never gets a chance to run. **Retrying never helps**:
the histories are permanently un-mergeable.

The usual cause is upgrading `bd` independently on two clones while un-synced
changes existed on both sides, across a release whose schema migrations
reshape a primary key. Concretely: the
[#4259](https://github.com/gastownhall/beads/issues/4259) incident — clones
straddling the `0041`/`0043`/`0050` reshapes of `dependencies` (v1.0.4 →
v1.0.6) hit exactly this on the first post-upgrade pull if both sides had
unpushed dependency edits.

The remote-migrate prevention gate (v1.0.6+) exists to stop this from being
created: it refuses to auto-migrate a remote-backed database and tells you to
designate a single migrator. This playbook is for when the fork already
exists.

**Recovery: bootstrap from one canonical clone**

The forked histories cannot be merged, so one side must be chosen as
canonical and every other clone re-cloned from it. Issue *data* survives via
JSONL export/import; only the un-mergeable Dolt *history* is discarded on the
non-canonical clones.

### 1. Pick the canonical clone

Usually the most complete / most recently active clone. To compare, run on
each clone (read-only):

```
bd stats
bd dolt status
```

### 2. On the canonical clone: upgrade, migrate, force-push

```
bd version                 # confirm the new bd binary
bd doctor                  # sanity-check before publishing
bd dolt push --force       # make the remote authoritative
```

(`bd`'s migration gate may block here; that is exactly the designated-migrator
case the gate is asking about — follow the guidance it prints on the canonical
clone.)

### 3. On EVERY other clone: save local-only work, re-clone, re-apply

```
bd export --all -o /tmp/beads-local.jsonl    # safety net for un-synced work
rm -rf .beads/embeddeddolt                   # discard the un-mergeable history
bd bootstrap                                 # re-clone from the remote
bd import /tmp/beads-local.jsonl             # re-apply local-only work
```

In server mode the history lives in `.beads/dolt/`, and bd's Dolt server keeps
the database open after the directory is deleted, so `bd bootstrap` fails with
`can't create database ...; database exists`. Stop the server before the
delete and start it again before re-cloning:

```
bd export --all -o /tmp/beads-local.jsonl    # safety net for un-synced work
bd dolt stop                                 # release the database
rm -rf .beads/dolt                           # discard the un-mergeable history
bd dolt start                                # bd bootstrap needs a running server
bd bootstrap                                 # re-clone from the remote
bd import /tmp/beads-local.jsonl             # re-apply local-only work
```

`bd bootstrap` may report the database as not found and retry for about a
minute before it clones. If you already deleted `.beads/dolt` with the server
running, run `bd dolt stop` and `bd dolt start`, then continue from
`bd bootstrap`.

`bd import` has upsert semantics: issues that only existed on this clone are
re-created, newer local edits are applied, and rows older than what the
remote already has are skipped. Spot-check with `bd stats` afterwards.

### Prevention (upgrades across PK-reshaping migrations)

- **Sync before upgrading**: `bd dolt push` + `bd dolt pull` on every clone
  while all clones still run the *old* version, then stop editing. Once the new
  binary is installed, `bd dolt push`/`bd dolt pull` are gated too, so this must
  happen first.
- **One designated migrator**: upgrade one machine, let it migrate, then
  `bd dolt push`.
- **Every other clone adopts, does not pull**: after the migrator pushes, each
  other clone upgrades the binary and runs `bd bootstrap` to adopt the migrated
  database. `bd dolt pull` is *refused* while the clone still has pending
  migrations, so do not rely on it; the "sync before" step above is what
  preserves these clones' work, because `bd bootstrap` replaces the local
  database.
