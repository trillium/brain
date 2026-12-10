---
id: 0059
title: the printed pk-fork recovery recipe stops and starts bd's dolt server around the delete in server mode
isc: []
status: proposed
created: 2026-12-09
updated: 2026-12-09
commits: []
touches:
  - cmd/bd/dolt.go
  - cmd/bd/dolt_test.go
  - docs/recovery/init-safety.md
  - divergence/0057-pk-fork-recipe-deletes-the-modes-dolt-dir.md
  - divergence/0059-pk-fork-recipe-restarts-the-managed-server.md
  - divergence/README.md
upstream_rebase_notes: |
  writeAncestorPKMismatchGuidance is upstream code (printAncestorPKMismatchGuidance
  upstream). Upstream prints `rm -rf .beads/dolt` then `bd bootstrap` in every
  mode. If upstream fixes the server-mode recipe itself, take its version and
  drop this change. The new test checks the order of the server-mode steps,
  so a rebase that drops the stop or start lines fails it.
---

# Why

[0057](0057-pk-fork-recipe-deletes-the-modes-dolt-dir.md) made the recipe bd
prints after a primary-key fork refusal delete the current mode's Dolt
directory. In server mode that is `.beads/dolt`, but bd's managed
`dolt sql-server` keeps running with the deleted database still open. The next
step, `bd bootstrap`, then fails with "clone from remote via server: ... Error
1007: can't create database ...; database exists", and every later bd command
fails with "no root value found in session" until the server restarts. The
recovery page had the same gap.

Stopping the server alone is not enough: `bd bootstrap` clones through a
running server and does not start one, so with the server stopped it fails
before it plans anything.

# What changed

1. In server mode the printed recipe runs `bd dolt stop` before
   `rm -rf .beads/dolt` and `bd dolt start` before `bd bootstrap`. Embedded
   mode is unchanged.
2. A test checks that order in server mode and that embedded mode prints
   neither command (both refuse in embedded mode).
3. `docs/recovery/init-safety.md#pk-fork-refused` gives the server-mode
   sequence on its own, says what to do when `.beads/dolt` was already deleted
   under a running server, and says `bd bootstrap` may retry for about a
   minute before it clones.

Checked end to end on disposable clones with a real primary-key fork and bd's
managed server: following the old recipe fails as above; following the new
one re-clones, `bd import` restores the local-only issue, and the next pull
completes.

# Known limit

After `bd dolt start` the server's data directory holds only its own metadata,
which `bd bootstrap` reads as a database that may be restarting: it retries
for about 70 seconds before it clones.

Shared-server mode, proxied-server mode, a remote server host and a custom
`dolt_data_dir` are not covered: the printed delete still names
`.beads/dolt`, which is not where those setups keep the database.

# Brain-spec link

[`VISION.md`](../VISION.md)
