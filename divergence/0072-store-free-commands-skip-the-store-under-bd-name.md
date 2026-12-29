---
id: 0072
title: store-free commands such as version skip the store under a store wrapper's BD_NAME, as they do under bd
isc: []
status: proposed
created: 2026-12-29
updated: 2026-12-29
commits: []
touches:
  - cmd/bd/main.go
  - cmd/bd/store_free_renamed_root_test.go
  - divergence/0072-store-free-commands-skip-the-store-under-bd-name.md
  - divergence/README.md
upstream_rebase_notes: |
  The isSubcommand line in PersistentPreRunE is upstream code. Upstream still
  compares the parent's name with the literal "bd"
  (`cmd.Parent().Name() != "bd"`), which upstream's own BD_NAME rename of the
  root command also breaks. If upstream changes that line to compare with the
  root command, take its version and drop this change; keep the test.
---

# Why

A store wrapper such as `day` exports `BD_NAME=day`, and `main()` renames the
root command to it. `PersistentPreRunE` decided whether a command is top level
by comparing its parent's name with the literal `bd`, so under every store
wrapper `day version` counted as a subcommand. It skipped the store-free list
(version, help, prime, where and the rest of `noDbCommands`), opened the store
and dialled the Dolt server.

When the server could not be reached, `day version --json` failed with
`Dolt server unreachable ... i/o timeout` while `bd version --json` answered.
The host check that asks every store wrapper for `version --json` then
reported a healthy wrapper as broken during a Wi-Fi stall, and its version
question added a server dial for every store.

# What changed

1. `PersistentPreRunE` treats a command as a subcommand only when its parent
   is not the root command itself, whatever the root is named. Under any
   `BD_NAME`, the top-level store-free commands skip store init as they do
   under `bd`. A subcommand that shares a store-free name, such as
   `backup init`, still opens the store.
2. A test renames the root to `day` and drives `version`, `where` and `prime`
   through `PersistentPreRunE` against a server-mode store with no server. It
   fails with the old comparison and passes with this change. A `backup init`
   control proves the same setup fails any command that opens the store.

# Brain-spec link

[`VISION.md`](../VISION.md),
[`0064`](0064-verify-host-judges-store-commands-under-every-agent-path.md)
(the host check that asks each store wrapper for `version --json`)
