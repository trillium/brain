---
id: 0073
title: stores doctor and status run each store wrapper without the caller's BD_NAME and BEADS_DIR
isc: []
status: proposed
created: 2026-12-29
updated: 2026-12-29
commits: []
touches:
  - cmd/bd/brain_stores_doctor.go
  - cmd/bd/brain_stores_doctor_test.go
  - cmd/bd/brain_stores_status.go
  - cmd/bd/brain_stores_status_test.go
  - cmd/bd/brain_stores_verify_paths.go
  - divergence/0073-stores-doctor-and-status-run-wrappers-without-the-callers-store-identity.md
  - divergence/README.md
upstream_rebase_notes: |
  brain-only: stores doctor, stores status and the store wrappers they run
  do not exist upstream.
---

# Why

`brain stores doctor` and `brain stores status` read each registered store
through its own wrapper at `~/.local/bin/<name>`, the way an agent reaches
it. Both usually run through the brain wrapper, which exports `BD_NAME=brain`
and the brain store's `BEADS_DIR`, and both passed their whole environment to
every store wrapper they ran. A hand-written wrapper that sets `BD_NAME` and
`BEADS_DIR` only when they are unset kept the brain values. Its doctor read
then succeeded against the brain store, so a broken store of its own would
still read as healthy, and status showed the brain store's counts on its row.
For a store on the shared server, given `BD_NAME` alone, the same wrapper
paired the brain namespace with its own database, and bd refused it with
`PROJECT IDENTITY MISMATCH`.

Divergence 0071 fixed the same leak in `brain stores verify-host`.

# What changed

1. `storeWrapperEnv` builds the environment for running a store's wrapper:
   this process's, without `BD_NAME` and `BEADS_DIR` (`storeIdentityEnv`).
   Other variables still pass through.
2. The doctor's read probe and the status runner use it on the wrapper path.
   The path for a store with no wrapper already pins that store's own
   `BEADS_DIR` and `BD_NAME`, and is unchanged.
3. verify-host's `probeDroppedEnv` now names `storeIdentityEnv` beside `PATH`
   and `HOME`, so the two commands and verify-host share one list.
4. One test per command runs a wrapper of the hand-written shape with the
   brain wrapper's `BD_NAME` and `BEADS_DIR` in the caller's environment, and
   checks that every store command received the store's own identity.

The wrappers themselves are unchanged.

# Brain-spec link

[`VISION.md`](../VISION.md),
[`0071`](0071-verify-host-probes-without-the-checkers-store-identity.md)
