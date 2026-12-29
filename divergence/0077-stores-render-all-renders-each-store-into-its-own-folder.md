---
id: 0077
title: stores render-all renders each store's markdown into that store's own folder, not the caller's BRAIN_KNOWLEDGE_ROOT
isc: []
status: proposed
created: 2026-12-29
updated: 2026-12-29
commits: []
touches:
  - cmd/bd/brain_stores.go
  - cmd/bd/brain_stores_render_all_test.go
  - divergence/0077-stores-render-all-renders-each-store-into-its-own-folder.md
  - divergence/README.md
upstream_rebase_notes: |
  brain-only: stores render-all and the markdown render root do not exist
  upstream.
---

# Why

`brain stores render-all` re-renders the markdown of every store in the
registry. For each store it runs this bd binary's `render-all` with that
store's `BEADS_DIR` and `BD_NAME` pinned, and it passed the rest of its own
environment along. It usually runs through the brain wrapper, which exports
`BRAIN_KNOWLEDGE_ROOT=$HOME/data/brain`, and `brainKnowledgeRoot` takes that
variable before `BEADS_DIR`. So every store's markdown was written into the
brain store's folder. In a scratch home with brain (3 beads), inbox (1) and
emb (2), one run through the brain wrapper left all six beads' markdown in
`data/brain` and none in `data/inbox` or `data/emb`.

Divergence 0073 and the wrapper fixes beside it stop store commands from
passing the caller's store identity to another store's wrapper. This is the
same leak in the one federation command that runs bd directly rather than a
wrapper.

# What changed

1. `renderAllStoreEnv` builds the environment for one store's `render-all`:
   this process's, without `BRAIN_KNOWLEDGE_ROOT`, with the store's
   `BEADS_DIR` and `BD_NAME` and `BRAIN_NO_AUTO_FEATURE_REQUEST=1` pinned as
   before. Other variables still pass through.
2. Without the variable, bd derives each store's render root from the pinned
   `BEADS_DIR` and `BD_NAME`: the store's own folder, nested under the store's
   name when that folder belongs to another store. This is the folder a
   generated store wrapper exports.
3. A test sets the brain wrapper's three variables in the caller's
   environment and checks that inbox's render resolves to inbox's own folder.

# Brain-spec link

[`VISION.md`](../VISION.md),
[`0073`](0073-stores-doctor-and-status-run-wrappers-without-the-callers-store-identity.md)
