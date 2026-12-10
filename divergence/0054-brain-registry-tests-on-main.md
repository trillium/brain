---
id: 0054
title: the fleet test fixture carries a project_id, and every brain verb has a proxied capability row again
isc: []
status: proposed
created: 2026-12-09
updated: 2026-12-09
commits: []
touches:
  - cmd/bd/brain_capability_rows.go
  - cmd/bd/brain_registry_e2e_test.go
  - cmd/bd/brain_registry_identity_test.go
  - cmd/bd/brain_registry_more_test.go
  - cmd/bd/brain_wrapper_launcher_test.go
  - divergence/0054-brain-registry-tests-on-main.md
  - divergence/README.md
upstream_rebase_notes: |
  Every touched file is brain-only. Nothing here changes an upstream file.
---

# Why

Thirty-eight `cmd/bd` tests failed on `main`, most of them brain registry
tests, so a red run there said nothing about the change under test.

- Reconcile refuses a store whose local `metadata.json` has no `project_id`
  (store identity, `brain_registry_identity.go`). The fleet fixture still
  wrote `{}` for the long-lived `task` store, so every test that adopts the
  registry stopped at adoption. The database-only reconcile test decided two
  stores that had no `metadata.json` at all.
- `brain federation-backup` (0047) and `brain stores status` were added
  without a proxied-server capability row, which every runnable command needs.
- Two identity tests called `Execute` on a subcommand. cobra runs the root
  command with `os.Args` whatever command `Execute` is called on, so neither
  test ever reached the command it names. The reconcile test's child process
  also lost the machine's `HOME` to `TestMain`, which points `HOME` at its own
  temporary directory.

# What changed

- The fleet fixture's `task` store has a `metadata.json` with the same
  `project_id` that adoption records in the database (`fleetProjectID`). The
  two tests that need a store without a local id now write `{}` themselves.
  The launcher test drops its own copy of the id, and the database-only
  reconcile test gives its two decided stores one.
- `brain federation-backup` and `stores status` get the `proxy.brain.unsupported`
  refusal row that every other brain verb has. On a proxied-server workspace
  they are now refused at the front door; brain hosts run no such workspace,
  so nothing changes on them.
- The reconcile and sync identity tests drive the subcommand's own flags and
  `Run`, and the reconcile child receives the machine's `HOME` in a variable
  of its own.

# Brain-spec link

- [`VISION.md`](../VISION.md)
- [`docs/brain/WHAT_BRAIN_ADDS.md`](../docs/brain/WHAT_BRAIN_ADDS.md) (every brain verb has a typed refusal row)
- [`docs/brain/STORE_REGISTRY.md`](../docs/brain/STORE_REGISTRY.md)
