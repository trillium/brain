---
id: 0053
title: sync-generated store wrappers never run the bd found on PATH
isc: []
status: proposed
created: 2026-12-09
updated: 2026-12-09
commits: []
touches:
  - cmd/bd/brain_registry_shims.go
  - cmd/bd/brain_wrapper_guard_test.go
  - cmd/bd/brain_stores.go
  - cmd/bd/brain_rollout_machine.go
upstream_rebase_notes: |
  brain-only: syncWrapperBody and the wrapper tests do not exist upstream.
  Stock bd ignores BD_NAME and uses the shared database's own issue_prefix,
  which is why running it from a wrapper is refused here.
---

# Why

Agents on some Macs wrote beads under the shared database's own prefix
(`lifespan-`) instead of the store's prefix. The generated wrapper ended in
`exec "${BD_BIN:-bd}"`; with no pin file it ran the first bd on PATH, and on
those Macs running agent processes had Homebrew's stock bd ahead of
`~/.local/bin`. Stock bd ignores `BD_NAME`. Tracked as bead lifespan-u2y1u5.

# What changed

1. The wrapper `brain stores sync` generates (shared and embedded kinds) ends
   in a block: a pinned `BD_BIN` is used as before. With none, it runs
   `$HOME/.local/bin/bd`, and exits 78 with a message when that file is
   missing or not executable, or when its `--version` contains `(Homebrew)`.
2. A test puts a Homebrew-reporting bd first on PATH and checks the wrapper
   uses the brain build, or refuses with 78.
3. Two stale mentions of `$BD_BIN or bd` in text are corrected.

Every Mac regenerates its wrappers with `brain stores sync` after release. A
Mac with no pin whose `~/.local/bin/bd` is a brain build keeps working; one
without that build now refuses instead of misrouting.

# Known limit

The local wrapper writers (`writeServerStoreWrapper`, `writeStoreWrapper` and
`writeStoreWrapperForAlias`, used by `create --local-only`, `alias` and `rename`
when no `--bd-binary` is given) still end in a bd found on PATH. They are
outside this change. The client forwarding wrapper is not affected: it execs
the brain binary by an absolute path.

# Brain-spec link

[`VISION.md`](../VISION.md)
