---
id: 0071
title: verify-host runs every store command without the checker's BD_NAME and BEADS_DIR
isc: []
status: proposed
created: 2026-12-28
updated: 2026-12-29
commits: []
touches:
  - cmd/bd/brain_stores_verify_paths.go
  - cmd/bd/brain_stores_verify_paths_test.go
  - docs/brain/HOST_PREFIX.md
  - divergence/0071-verify-host-probes-without-the-checkers-store-identity.md
  - divergence/README.md
upstream_rebase_notes: |
  brain-only: verify-host and the store wrappers it judges do not exist
  upstream.
---

# Why

`brain stores verify-host` usually runs through a store's own wrapper: the
hourly `com.brain.host-check` job runs `~/.local/bin/brain stores verify-host`,
and that wrapper exports `BD_NAME=brain` and the brain store's `BEADS_DIR`. The
checker passed its whole environment to every store command it ran. A
hand-written wrapper that sets `BD_NAME` and `BEADS_DIR` only when they are
unset kept the brain values, so its mint probe opened the brain store and
reported prefix `brain`. Run with neither variable set, the same probe reported
the store's own prefix. The finding was false, and it repeated in every hourly
self-report.

A checker started with `BD_NAME=brain` alone gave the same wrapper the brain
namespace with its own database. bd refused to open that pair (`PROJECT
IDENTITY MISMATCH`), and the check reported that the wrapper does not run the
brain build. On two Macs with such a wrapper, both false findings went away
once the check dropped the two variables; with it, the wrapper's dry-run mint
carried its own prefix under either checker environment.

# What changed

1. `pathEnv`, which builds the environment for the build check, the mint probe
   and every per-PATH probe, drops `BD_NAME` and `BEADS_DIR` from the checker's
   environment, as it already replaced `PATH` and `HOME`. Other variables still
   pass through.
2. A test runs verify-host with the brain wrapper's `BD_NAME` and `BEADS_DIR`
   in its environment against a wrapper of the hand-written shape. It checks
   that the store mints under its own prefix and that every store command
   received the store's own identity.

The wrappers themselves are unchanged.

# Brain-spec link

[`VISION.md`](../VISION.md)
