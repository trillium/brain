---
id: 0070
title: verify-host stops reporting four healthy setups as faults
isc: []
status: proposed
created: 2026-12-28
updated: 2026-12-28
commits: []
touches:
  - cmd/bd/brain_stores_verify_host.go
  - cmd/bd/brain_stores_verify_paths.go
  - cmd/bd/brain_agent_procs.go
  - cmd/bd/brain_agent_procs_darwin.go
  - cmd/bd/brain_agent_procs_linux.go
  - cmd/bd/brain_registry_poller.go
  - cmd/bd/brain_stores_verify_host_test.go
  - cmd/bd/brain_stores_verify_paths_test.go
  - cmd/bd/brain_stores_selfreport_test.go
upstream_rebase_notes: |
  brain-only: verify-host, its hourly launch agent and the store wrappers it
  judges do not exist upstream.
---

# Why

Once every machine reported `verify-host` hourly, four of the faults it
reported were healthy setups, each with a fix that would not have helped:

- A link in Homebrew's bin to a generated wrapper was reported as a copy that
  shadows the wrapper. It runs the same file.
- A store made with `brain stores create --local-only --no-wrapper`, which a
  hand-written command drives, failed every hour for having no wrapper.
- A sealed evaluation run that started an agent with its own HOME and a PATH
  without `~/.local/bin` was judged as one of the user's agents. With another
  HOME it reaches none of the user's wrappers or their store host config.
- On a machine at a load average near 200, the hourly job, which runs at
  background priority, held healthy wrappers past the 20-second limit. They were
  reported as "does not run the brain build" and "failed: signal: killed".

A self-report that cries wolf gets ignored, and its wrong fixes send people to
rewrite wrappers that are fine.

# What changed

1. Under each agent PATH, a store name that resolves to the generated wrapper
   through a link (or a hard link) counts as the wrapper. A copy still fails.
2. Agent processes are read for `HOME` as well as `PATH`, and nothing else. An
   agent whose `HOME` is not the checker's is listed with verdict `skipped` and
   a note, and passes.
3. A store with no wrapper passes when the shared registry snapshot this
   machine last applied (`~/.config/brain/registry.cache.json`) does not list
   it. A store the snapshot lists, or any store when there is no snapshot,
   still fails.
4. A command that runs out of time is reported as a time-out, with a rerun as
   its fix. A wrapper that gives no readable answer for another reason now
   says why, and no longer claims to be stock bd.
5. The hourly `com.brain.host-check` job passes `--timeout 2m0s`.

# Brain-spec link

[`VISION.md`](../VISION.md)
