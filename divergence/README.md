# divergence/

This directory holds the **divergence trail** — the running record of how brain departs from upstream bd toward the brain vision ([`../VISION.md`](../VISION.md)). The retired v0.3 project ISA is kept as a frozen historical record at [`../docs/brain/archive/ISA-v03.md`](../docs/brain/archive/ISA-v03.md); it is no longer the spec.

## Purpose

brain is a fork of [bd](https://github.com/gastownhall/beads). Every code-changing commit on brain must be paired with a divergence doc that answers two questions:

1. **What changed** in this commit.
2. **Why** that change brings the repo closer to what brain is supposed to be.

This is the mechanism that keeps the fork legible. When we rebase against upstream, when we cherry-pick a bd fix in, when we look back six months from now and ask "why does brain do this instead of what bd does," the divergence trail is the answer.

## When a divergence doc is required

Every commit that changes code, schema, build, or runtime behavior on the `main` branch.

## When a divergence doc is NOT required (exception)

Commits with the trailer `divergence:skip` in the commit message are exempt. Intended uses:

- **Upstream pulls** — `git fetch upstream && git merge upstream/main` and the merge commits that result. The upstream side already has its own commit history.
- **Mechanical infrastructure** — pre-commit hook installation, CI plumbing, formatter runs.
- **Doc-only changes** — README typos, comment fixes, formatting in this `divergence/` directory itself.

Use the trailer sparingly. If in doubt, write the doc.

A pre-commit hook will eventually enforce this pairing (once tracked as deferred follow-up in the retired ISA — see its `Decisions` 2026-05-31, archived at [`../docs/brain/archive/ISA-v03.md`](../docs/brain/archive/ISA-v03.md)). Until then it's enforced by review.

## Naming

`NNNN-<slug>.md` — four-digit zero-padded, chronological:

- `0001-brain-repo-genesis.md`
- `0002-schema-edges-extends-learned-from.md`
- `0003-cobra-brain-new-aliases.md`
- ...

IDs never get reissued. A superseded doc keeps its number; the superseding doc gets the next free number and links back.

## Frontmatter contract

Every divergence doc starts with this YAML block:

```yaml
---
id: 0001
title: short imperative phrase, lowercase
isc: [ISC-100, ISC-101]           # historical ISA criteria (retired ISA: docs/brain/archive/ISA-v03.md)
status: proposed                   # proposed | landed | superseded | reverted
created: 2026-05-31
updated: 2026-05-31
commits: [<sha>]                   # filled in after the commit lands
touches: [path/one, path/two]      # files/dirs changed in this commit
upstream_rebase_notes: |
  Anything a future rebase against upstream/main needs to know:
  conflict hotspots, files that are brain-only, files where upstream
  may have moved on. Plain English.
---
```

### Status values

- **proposed** — written before the commit; describes intended change. Rare; usually you write the doc as part of the commit.
- **landed** — the commit is in `main`. The default for finished work.
- **superseded** — a later divergence doc replaces this one. Add a `superseded_by: NNNN` field and explain why in the body.
- **reverted** — the commit was reverted out of `main`. Keep the doc; add a `reverted_by: <sha>` field.

## Body sections (required)

Three headings, in this order:

### `# Why`

The fork-vision-driven reason for this change. Cite the vision section, the design doc, the ISC range (historical ISCs live in the retired ISA, `docs/brain/archive/ISA-v03.md`), or the decision record that drives it. Plain English — readable on a phone.

### `# What changed`

The minimal, factual list of code/schema/build/runtime changes. Not a diff dump — a scannable summary.

### `# Brain-spec link`

A relative markdown link back to the record this commit advances. Always include [`VISION.md`](../VISION.md) at minimum; design docs under `docs/design/` or `docs/brain/` are the usual second link. The retired ISA (`docs/brain/archive/ISA-v03.md`) may still be cited when a change responds to something only the historical record holds.

## How to add a new divergence doc

1. Make your code changes.
2. Pick the next free `NNNN` (last entry + 1).
3. Write the doc with `status: proposed` and `commits: []`.
4. `git add` everything together.
5. Commit with a message that references the doc.
6. After the commit lands, edit the doc: set `status: landed` and fill `commits: [<sha>]`.
7. Amend the commit so the doc and commit reference each other consistently. (For the genesis commit this amend is the only path; for normal divergence docs a follow-up commit is fine if you prefer flat history.)

## Index

| ID | Title | Status |
| --- | --- | --- |
| [0001](0001-brain-repo-genesis.md) | brain repo genesis — fork from bd | landed |
| [0002](0002-first-tranche-decisions.md) | first-tranche decisions | landed |
| [0003](0003-modularity-first.md) | modularity-first architecture | landed |
| [0004](0004-brain-verb-seam-and-parent.md) | brain verb seam and parent | landed |
| [0005](0005-brain-vs-bd-vocabulary-doc.md) | brain-vs-bd vocabulary doc | landed |
| [0006](0006-brain-primitives-reframe.md) | brain primitives reframe | landed |
| [0007](0007-brain-new.md) | brain new | landed |
| [0008](0008-brain-link.md) | brain link | landed |
| [0009](0009-brain-related.md) | brain related | landed |
| [0010](0010-brain-recast.md) | brain recast | landed |
| [0011](0011-first-tranche-isc-marks.md) | first-tranche ISC marks | landed |
| [0012](0012-exfiltration-decorator.md) | exfiltration decorator | landed |
| [0014](0014-isa-show-json-drops-progress.md) | isa-show json drops progress | open |
| [0015](0015-create-missing-slug-flag.md) | create missing slug flag | open |
| [0016](0016-isa-by-slug-json-returns-text.md) | isa-by-slug json returns text | open |
| [0017](0017-dep-add-silent-orphan-cross-store.md) | dep-add silent orphan cross-store | landed |
| [0019](0019-create-edit-compose.md) | create/edit compose | proposed |
| [0020](0020-brain-feature-inventory.md) | brain feature inventory | landed |
| [0021](0021-brain-prefix-release-design.md) | brain prefix release and history (design + implementation) | landed |
| [0022](0022-brain-cutover-rehearsal.md) | brain cutover rehearsal | landed |
| [0023](0023-vision-landing.md) | VISION.md landed — the captain-approved vision, verbatim | proposed |
| [0024](0024-isa-retirement.md) | ISA retired — historical record; primer corrected for staleness | landed |
| [0025](0025-brain-collision-duplication-records.md) | duplication-records design — the vision's collision model, designed not built | landed |
| [0026](0026-external-stores-design.md) | external-store model — a store's command runs where its database lives (design only) | landed |
| [0027](0027-brain-unify-replay.md) | unify replay — keep a merged database current with the sources it was built from | built |
| [0028](0028-brain-unify-conflict-beads.md) | unify conflict beads — duplicated ids whose copies differ keep every copy | built |
| [0029](0029-brain-markdown-editback.md) | opt-in edit-back from rendered markdown, and mark-for-deletion | landed |
| [0030](0030-brain-hooks-guard-observer.md) | hooks — declared guards refuse a write, observers fail open, unset hooks warn with a durable record | built |
| [0031](0031-durable-event-outbox.md) | durable event outbox — events are rows in the store, delivered with retries until acknowledged | landed |
| [0032](0032-shared-database-backup.md) | back a shared database up once — one destination, one throttle, one lock | proposed |
| [0033](0033-event-payload-elision.md) | cap string values in audit `events` rows so appends stop growing the table quadratically | proposed |
| [0034](0034-review-fixes-hooks-outbox-backup.md) | small fixes from the adversarial review of the 2026-10-07..09 changes | proposed |
| [0035](0035-brain-host-promote.md) | brain host promote — move the brain host role between machines, and clients that correct themselves | proposed |
| [0036](0036-config-keys-single-where.md) | one WHERE on the scoped key-list config read | proposed |
| [0037](0037-store-host-single-source.md) | one shared store-host config — the Dolt server is one fact per machine, read at run time | landed |
| [0040](0040-store-writes-stamp-filing-agent.md) | store writes stamp the filing agent, not the human's git identity | proposed |
| [0041](0041-author-kind-stamp.md) | new issues record whether a human, an agent or a procedure wrote them | proposed |
| [0042](0042-bookkeeping-expiry.md) | bookkeeping issues expire after a retention period once closed | proposed |
| [0043](0043-finish-line-groups.md) | finish-line groups track a push with non-blocking edges and close themselves | proposed |
| [0044](0044-exfil-render-comments.md) | the markdown mirror includes each bead's comment trail | proposed |
| [0045](0045-github-sync-pairings.md) | pair a store with a github repository and choose the sync direction | proposed |
| [0046](0046-github-sync-project-scope.md) | scope a github sync to one project's items and send them to that project's repository | proposed |
| [0047](0047-federation-backup.md) | back every registered store's database up with DOLT_BACKUP and prove each backup on a Dolt server of its own | proposed |
| [0048](0048-dependency-edge-ids.md) | give dependency edges their own id in list --include-deps and dep remove | proposed |
| [0049](0049-knowledge-kind-guards.md) | refuse claim, close and blocks edges on knowledge beads, with --force for triage | proposed |
| [0050](0050-brain-recall.md) | brain recall ranks beads with BM25 over full bodies and comments | proposed |
| [0051](0051-store-host-default-in-bd.md) | store commands read the machine's store-host file themselves, under a flag and the environment | proposed |
| [0052](0052-required-label-prefix.md) | a store can require a project: label on every bead and refuse removing the last one | proposed |
| [0053](0053-store-wrappers-never-run-path-bd.md) | sync-generated store wrappers never run the bd found on PATH | proposed |
| [0054](0054-brain-registry-tests-on-main.md) | the fleet test fixture carries a project_id, and every brain verb has a proxied capability row again | proposed |
| [0055](0055-edge-id-lookup-guard-exemptions.md) | record the edge-id lookup as a read in the hook guard and notifying coverage tests | proposed |
| [0056](0056-fleet-convergence-fails-on-registry-problems.md) | a registry that disagrees with the database fails the fleet proof again | proposed |
| [0057](0057-pk-fork-recipe-deletes-the-modes-dolt-dir.md) | the printed pk-fork recovery recipe deletes the current mode's dolt directory | proposed |
| [0058](0058-telemetry-resource-drops-argv.md) | the telemetry resource no longer exports the raw command line | proposed |
| [0059](0059-pk-fork-recipe-restarts-the-managed-server.md) | the printed pk-fork recovery recipe stops and starts bd's dolt server around the delete in server mode | proposed |
| [0060](0060-reinit-warning-says-what-it-keeps.md) | the re-init warning and bd help init-safety say re-init keeps the database | proposed |
| [0061](0061-bootstrap-reclone-adopts-the-clones-project-id.md) | a bootstrap re-clone records the cloned database's project id | proposed |
| [0062](0062-destroy-token-names-the-workspace-prefix.md) | the destroy token names the issue prefix of the workspace being re-initialized | proposed |
| [0063](0063-search-sources.md) | programs declared in sources.d run alongside every brain search and print as extra sections | proposed |
| [0064](0064-verify-host-judges-store-commands-under-every-agent-path.md) | verify-host judges store commands under every PATH an agent may carry | proposed |
| [0065](0065-diverged-history-recipe-deletes-the-modes-dolt-dir.md) | the printed diverged-history recovery recipe deletes the current mode's dolt directory, restarting bd's server around it in server mode | proposed |
| [0066](0066-diverged-history-keep-remote-option-re-clones.md) | the diverged-history recipe's keep-remote option deletes the local database before bootstrap, replacing the manual-recovery option | proposed |
| [0069](0069-remote-store-dial-waits-out-wifi-stalls.md) | the fail-fast dial to a Dolt server on another machine waits 2 s, so a Wi-Fi stall no longer fails a store command | proposed |
| [0070](0070-verify-host-stops-four-false-faults.md) | verify-host passes a link to a wrapper, a local-only store with no wrapper and an agent with its own HOME, and names a time-out as a time-out; the hourly job allows 2 minutes per command | proposed |
| [0071](0071-verify-host-probes-without-the-checkers-store-identity.md) | verify-host runs every store command without the checker's BD_NAME and BEADS_DIR | proposed |
| [0072](0072-store-free-commands-skip-the-store-under-bd-name.md) | store-free commands such as version skip the store under a store wrapper's BD_NAME, as they do under bd | proposed |
| [0073](0073-stores-doctor-and-status-run-wrappers-without-the-callers-store-identity.md) | stores doctor and status run each store wrapper without the caller's BD_NAME and BEADS_DIR | proposed |
| [0074](0074-verify-host-names-a-stale-shared-registry-copy.md) | verify-host judges stores from the brain registry, names a separate copy at the shared registry name that disagrees with it, and fixes that copy with a link rather than 'brain stores sync' | proposed |
| [0075](0075-poller-counts-the-system-daemon.md) | brain counts a system daemon that runs the sync as the poller and installs only the host check beside it | proposed |
| [0076](0076-host-audit-render-peer-and-remote-verify-run-wrappers-without-the-callers-store-identity.md) | host-audit, host render, the host peer count and remote verify run each store wrapper without the caller's BD_NAME and BEADS_DIR, and no store command passes a wrapper the caller's BRAIN_KNOWLEDGE_ROOT | proposed |
| [0077](0077-stores-render-all-renders-each-store-into-its-own-folder.md) | stores render-all renders each store's markdown into that store's own folder, not the caller's BRAIN_KNOWLEDGE_ROOT | proposed |
