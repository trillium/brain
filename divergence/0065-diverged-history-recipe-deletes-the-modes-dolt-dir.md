---
id: 0065
title: the printed diverged-history recovery recipe deletes the current mode's dolt directory, restarting bd's server around it in server mode
isc: []
status: proposed
created: 2026-12-09
updated: 2026-12-12
commits: []
touches:
  - cmd/bd/dolt.go
  - cmd/bd/dolt_test.go
  - divergence/0057-pk-fork-recipe-deletes-the-modes-dolt-dir.md
  - divergence/0065-diverged-history-recipe-deletes-the-modes-dolt-dir.md
  - divergence/README.md
upstream_rebase_notes: |
  printDivergedHistoryGuidance is upstream code, and upstream still prints
  `rm -rf .beads/dolt` in every mode. If upstream fixes the recipe itself,
  take its version and drop this change. The helper that picks the directory
  was named pkForkLocalDoltDir in 0057; it is now recipeLocalDoltDir because
  both recipes use it. The new tests pin the directory per mode and the
  order of the server-mode stop, delete, start and bootstrap steps, so a
  rebase that brings the old lines back fails them.
---

# Why

When `bd dolt pull` or `push` is refused because the local and remote Dolt
histories share no common ancestor, bd prints three recovery options. Option 3,
"Manual recovery", printed `rm -rf .beads/dolt`, then `bd bootstrap`. In the
default embedded mode the database lives in `.beads/embeddeddolt`, so that step
deleted nothing. `bd bootstrap` then found the old database, reported
"Database already exists ... Nothing to do", and the next pull was refused
again. 0057 fixed the same defect in the primary-key fork recipe.

In server mode the step named the right directory, but bd's managed
`dolt sql-server` kept the deleted database open. `bd bootstrap` then failed
with "Error 1007: can't create database ...; database exists", and every later
command failed with "no root value found in session" until the server
restarted. Stopping the server alone is not enough: `bd bootstrap` clones
through a running server and does not start one.

# What changed

1. Option 3 names `.beads/embeddeddolt` when the command runs in embedded mode
   and `.beads/dolt` otherwise, chosen by `isEmbeddedMode()` at the point the
   refusal is printed.
2. The guidance is written through `writeDivergedHistoryGuidance`, which takes
   the writer and the mode, so the tests read it from a buffer.
3. The helper from 0057 is renamed `recipeLocalDoltDir` and shared by both
   recipes.
4. In server mode option 3 runs `bd dolt stop` before the delete and
   `bd dolt start` before `bd bootstrap`. Embedded mode prints neither, since
   both refuse there.
5. Tests check option 3's delete step for each mode, the order of the
   server-mode steps, and that embedded mode prints no stop or start.

Checked end to end on disposable clones that were initialized independently
against one file remote, following option 3 exactly as printed: in embedded
mode the step now deletes the database and `bd bootstrap` re-clones from the
remote; in server mode with bd's managed server, `bd bootstrap` re-clones
through the restarted server instead of failing with "database exists".

# Known limit

After `bd dolt start` the server's data directory holds only its own metadata,
which `bd bootstrap` reads as a database that may be restarting: it retries
for about 70 seconds before it clones.

After the re-clone, `bd bootstrap` records the cloned database's project id
in `.beads/metadata.json`
([0061](0061-bootstrap-reclone-adopts-the-clones-project-id.md)), so the next
command in that clone is not refused with a project identity mismatch.
Option 1 ran `bd bootstrap` alone, which does nothing while a database
exists. [0066](0066-diverged-history-keep-remote-option-re-clones.md) gives
option 1 these steps and drops option 3.

Every server mode other than bd's own per-project server is untested, and the
server-mode lines print there too:

- Shared-server mode keeps the data outside `.beads/dolt`, in
  `~/.beads/shared-server/dolt`, as 0057 notes. `bd dolt stop` stops that one
  server, which every project on the machine uses, until the next bd command
  starts it again (unless auto-start is off). `rm -rf .beads/dolt` then
  deletes nothing, so bootstrap does not re-clone.
- Proxied-server mode keeps the data in `.beads/dolt` unless a root path is
  configured. `bd dolt stop` shuts the proxy down, and `bd dolt start` always
  refuses in this mode.
- With a remote server host, `bd dolt stop` refuses, so the recipe stops at
  its first step.
- A custom `dolt_data_dir` keeps the data outside `.beads/dolt`, as 0057
  notes, so the delete names the wrong directory.

These are outside this change.

# Brain-spec link

[`VISION.md`](../VISION.md)
