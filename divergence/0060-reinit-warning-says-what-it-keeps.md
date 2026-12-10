---
id: 0060
title: the re-init warning and bd help init-safety say re-init keeps the database
isc: []
status: proposed
created: 2026-12-09
updated: 2026-12-09
commits: []
touches:
  - cmd/bd/init.go
  - cmd/bd/init_safety_help.go
  - cmd/bd/bootstrap.go
  - cmd/bd/init_embedded_test.go
  - docs/CLI_REFERENCE.md
  - docs/cli-reference/init.md
  - docs/cli-reference/init-safety.md
  - docs/cli-reference/bootstrap.md
  - docs/recovery/init-safety.md
  - divergence/0060-reinit-warning-says-what-it-keeps.md
  - divergence/README.md
upstream_rebase_notes: |
  Upstream still prints "Re-initializing will destroy the existing
  database ... permanently lost" in runInitReinitPreflight, and its re-init
  still reopens the existing database, so the warning is wrong there too.
  If upstream rewrites the warning or makes re-init drop the database,
  take its behavior and re-check this text against it: the new embedded
  subtest (reinit_over_issues_keeps_them_and_says_so) fails if re-init
  stops keeping the issues or the warning stops saying so. The typed
  confirmation phrase changed from "destroy N issues" to
  "reinit over N issues"; the destroy-token format and exit codes did not.
---

# Why

An accepted `bd init --reinit-local` over existing issues printed
"Re-initializing will destroy the existing database ... All issues,
dependencies, and Dolt commit history will be permanently lost", then kept
all of them. Init reopens the database the workspace already uses (its name
comes from `metadata.json`), in embedded and in server mode, so `bd show`
and `bd count` found the same issues afterwards. The existing
`force_reinit` test already expects re-init to keep Dolt history.

Someone re-initializing for a clean slate did not get one, and the
confirmation warned about a loss that does not happen. Making re-init delete
the database would turn a command that has always kept data into one that
deletes it, including for databases the preflight cannot count and so never
confirms. The words change instead.

# What changed

1. The re-init warning says the database's issues, dependencies and Dolt
   history stay and that re-init does not give an empty database. It names
   the two ways a re-init hides the issues (`--database` with a new name,
   `--server` on an embedded workspace) and points at `bd help init-safety`
   for starting empty.
2. The typed confirmation is `reinit over N issues`, and the
   non-interactive refusal says it refuses to re-initialize over N issues.
   The destroy-token format and exit codes 11 and 12 are unchanged.
3. `bd help init-safety` gains WHAT RE-INIT KEEPS, and its flag, token and
   exit-code lines no longer call re-init destructive. The `--reinit-local`
   and `--destroy-token` flag help and `bd bootstrap` help match.
4. The recovery page's init-token-missing and init-local-exists playbooks
   say re-init keeps the issues and add embedded-mode steps for starting
   from an empty database.
5. An embedded subtest runs an accepted re-init over one issue and checks
   the issue is still there and the warning says so.

# Brain-spec link

[`VISION.md`](../VISION.md)
