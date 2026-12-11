---
id: 0064
title: verify-host judges store commands under every PATH an agent may carry
isc: []
status: proposed
created: 2026-12-11
updated: 2026-12-11
commits: []
touches:
  - cmd/bd/brain_stores_verify_host.go
  - cmd/bd/brain_stores_verify_paths.go
  - cmd/bd/brain_agent_procs.go
  - cmd/bd/brain_agent_procs_darwin.go
  - cmd/bd/brain_agent_procs_linux.go
  - cmd/bd/brain_stores_verify_paths_test.go
upstream_rebase_notes: |
  brain-only: verify-host and the store wrappers it judges do not exist
  upstream.
---

# Why

An agent started with Homebrew's bin first ran stock bd behind every
generated store wrapper, while `brain stores verify-host` reported the host
healthy because the checker's own PATH listed `~/.local/bin` first.

# What changed

1. `verify-host` judges store commands under five PATH sources: the
   Homebrew-first agent order, the ssh and rollout order, the bare system
   PATH, the job's own PATH, and each distinct PATH of the user's running
   agent processes. Only PATH is read from process data, through sysctl
   KERN_PROCARGS2 on macOS or /proc/<pid>/environ on Linux, behind a seam.
2. Per PATH, a store name must resolve to its generated wrapper, and one
   wrapper per kind must answer as the brain build with its full version and
   commit (equal to BD_WANT when a pin exists). An exit 78 refusal is a
   failure that names the refusal. Under the bare system PATH each wrapper
   runs by its full path.
3. `--json` gains a `paths` list. Each finding carries its own fix and a
   stable, space-free key.

The check only reports; it changes no machine.

# Brain-spec link

[`VISION.md`](../VISION.md)
