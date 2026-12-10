---
id: 0061
title: a bootstrap re-clone records the cloned database's project id
isc: []
status: proposed
created: 2026-12-09
updated: 2026-12-09
commits: []
touches:
  - cmd/bd/bootstrap.go
  - cmd/bd/bootstrap_embedded_test.go
  - divergence/0061-bootstrap-reclone-adopts-the-clones-project-id.md
  - divergence/README.md
upstream_rebase_notes: |
  executeSyncAction is upstream code, and upstream still keeps the old
  project_id in metadata.json after the clone. If upstream records the
  clone's identity itself, take its version and drop this change. The new
  TestEmbeddedBootstrap subtest fails if a rebase brings the old behavior
  back.
---

# Why

When two clones run `bd init` on their own against one Dolt remote, their
histories share no ancestor and `bd dolt pull` is refused. The recovery bd
prints for that is to delete the local Dolt directory and run
`bd bootstrap`, which clones the remote. The clone carries the remote's
`_project_id`, but bootstrap kept the `project_id` that `metadata.json` had
for the deleted database. Every write command compares the two, so the next
`bd dolt pull` or `bd create` was refused with "workspace identity mismatch
detected". In server mode every command, reads included, was refused with
"PROJECT IDENTITY MISMATCH". `bd bootstrap` again reported nothing to do,
and `bd doctor --fix` does not run in embedded mode, so the clone stayed
stuck.

# What changed

1. After cloning, `bd bootstrap` writes `metadata.json` without the old
   `project_id`, opens the clone, and records the clone's `_project_id`.
   When that replaces a different id it prints both ids.
2. A clone with no `_project_id` keeps the id `metadata.json` had.
3. A `TestEmbeddedBootstrap` subtest re-clones over an independent
   history and checks that `bd dolt pull` and `bd create` then work.

Checked end to end on disposable clones in embedded mode and with bd's
managed Dolt server: after the re-clone the next pull, create and list
complete.

# Brain-spec link

[`VISION.md`](../VISION.md)
