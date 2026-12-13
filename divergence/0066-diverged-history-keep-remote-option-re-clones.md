---
id: 0066
title: the diverged-history recipe's keep-remote option deletes the local database before bootstrap, replacing the manual-recovery option
isc: []
status: proposed
created: 2026-12-12
updated: 2026-12-12
commits: []
touches:
  - cmd/bd/dolt.go
  - cmd/bd/dolt_test.go
  - divergence/0065-diverged-history-recipe-deletes-the-modes-dolt-dir.md
  - divergence/0066-diverged-history-keep-remote-option-re-clones.md
  - divergence/README.md
upstream_rebase_notes: |
  printDivergedHistoryGuidance is upstream code; brain writes it through
  writeDivergedHistoryGuidance (0065). Upstream still prints three options
  with a bare `bd bootstrap` under option 1. If upstream fixes the recipe
  itself, take its version and drop this change and 0065. The tests read
  the options by heading, so a rebase that brings back a bare
  `bd bootstrap` under any option fails them.
---

# Why

When `bd dolt pull` or `push` is refused because the local and remote Dolt
histories share no common ancestor, bd printed three recovery options. Option 1,
"Keep remote, discard local", printed only `bd bootstrap # re-clone from
remote`. `bd bootstrap` never replaces an existing database: while the local
Dolt directory exists it reports "Database already exists ... Nothing to do"
and exits 0. Following option 1 therefore changed nothing, in embedded and
server mode alike, and the next pull was refused again.

Option 3, "Manual recovery", already printed the steps that work (0065): delete
the current mode's Dolt directory, stopping and starting bd's server around the
delete in server mode, then `bd bootstrap`. Options 1 and 3 meant the same
thing, so the fix gives option 1 option 3's steps and drops option 3.

Giving `bd bootstrap` a mode that replaces an existing database was the other
way. It is not taken here: bootstrap's help promises it never deletes existing
data, and a destructive flag is new command surface.

# What changed

1. Option 1, "Keep remote, discard local", prints the current mode's delete
   step before `bd bootstrap`: `rm -rf .beads/embeddeddolt` in embedded mode;
   `bd dolt stop`, `rm -rf .beads/dolt` and `bd dolt start` in server mode.
2. Option 3, "Manual recovery", is gone. The recipe offers two options: keep
   the remote (re-clone) or keep local (`bd dolt push --force`), unchanged.
3. The tests read the recipe's options by heading. They check that the
   keep-remote option runs `bd bootstrap`, that no option runs it before
   deleting the mode's directory, the server-mode stop, delete, start and
   bootstrap order, and that embedded mode prints no stop or start.

Checked end to end on disposable clones initialized separately against one
file remote, following option 1 exactly as printed: with bd from main,
bootstrap reported "Nothing to do" and the next pull was refused again in both
modes; with this change, bootstrap re-cloned the remote and the next create
and pull completed in both modes.

# Known limit

Option 1 now carries every limit 0065 lists for the delete step: the 70-second
bootstrap retry on a freshly started server, and the shared-server,
proxied-server, remote-host and custom `dolt_data_dir` setups, where the
server lines or the delete target are wrong.

Option 1 deletes local-only issues without saving them, as its heading says.
The primary-key fork recipe exports them first; this recipe does not.

# Brain-spec link

[`VISION.md`](../VISION.md)
