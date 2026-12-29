---
id: 0074
title: verify-host names a stale copy of the shared registry name and fixes it with a link
isc: []
status: proposed
created: 2026-12-29
updated: 2026-12-29
commits: []
touches:
  - cmd/bd/brain_stores_verify_host.go
  - cmd/bd/brain_stores_verify_registry.go
  - cmd/bd/brain_stores_verify_host_test.go
  - cmd/bd/brain_stores_verify_registry_test.go
upstream_rebase_notes: |
  brain-only: verify-host and both registry files exist only in brain.
---

# Why

`verify-host` reads two registry files: `~/.config/brain/stores.yaml`, which
every brain command reads and `brain stores sync` writes, and
`~/.config/trillium-stores/stores.yaml`, the name other tooling reads. The
second one should be a link to the first. Nothing in brain writes it.

On one machine the second file was a separate copy, two months old. It listed
two stores the shared registry had since removed, and every path in it
belonged to another machine. `verify-host` read both files together. It
reported the two removed stores as missing wrappers, with
`brain stores rewrite-wrappers` as the fix, and reported the differing entries
as a disagreement, with `brain stores sync` as the fix. Neither command touches
that file, so the faults stayed. The rollout then read them as missing
wrappers.

# What changed

1. Stores are judged from `~/.config/brain/stores.yaml` only. The shared copy's
   stores are judged instead only when that file cannot be read.
2. `~/.config/trillium-stores/stores.yaml` passes when it leads to the brain
   registry: a link, a chain of links (home-manager links it to a file in its
   store, which links to the brain registry), or a separate copy that agrees.
3. A separate copy that disagrees fails one `registry` check. The finding
   names the stores the copy lists that the brain registry does not, saying
   which ones the shared registry removed. It also names the stores the copy
   lacks and the entries that differ, with one path pair as an example. The
   fix keeps the copy aside and makes the link:
   `mv <file> <file>.stale && ln -s ../brain/stores.yaml <file>`.
4. A missing `~/.config/trillium-stores/stores.yaml` gets the link as its fix
   too, because `brain stores sync` never creates it. A link that leads to a
   missing brain registry passes. The brain registry's own finding then gives
   the fix.

# Brain-spec link

[`VISION.md`](../VISION.md)
