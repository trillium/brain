---
id: 0076
title: host-audit, host render, the host peer count and remote verify run each store wrapper without the caller's BD_NAME and BEADS_DIR, and no store command passes a wrapper the caller's BRAIN_KNOWLEDGE_ROOT
isc: []
status: proposed
created: 2026-12-29
updated: 2026-12-29
commits: []
touches:
  - cmd/bd/brain_fleet_audit.go
  - cmd/bd/brain_fleet_audit_test.go
  - cmd/bd/brain_host_render.go
  - cmd/bd/brain_host_render_test.go
  - cmd/bd/brain_host_peer.go
  - cmd/bd/brain_host_test.go
  - cmd/bd/brain_remote_verify.go
  - cmd/bd/brain_remote_test.go
  - cmd/bd/brain_stores_doctor.go
  - cmd/bd/brain_stores_doctor_test.go
  - cmd/bd/brain_stores_verify_paths_test.go
  - docs/brain/HOST_PREFIX.md
  - divergence/0076-host-audit-render-peer-and-remote-verify-run-wrappers-without-the-callers-store-identity.md
  - divergence/README.md
upstream_rebase_notes: |
  brain-only: host-audit, host render, host peer, remote verify and the store
  wrappers they run do not exist upstream.
---

# Why

Divergence 0073 stopped `brain stores doctor` and `brain stores status` from
passing their own store identity to the store wrappers they run. Four more
commands reach every store through its wrapper and still passed their whole
environment:

- `brain stores host-audit` runs each store's backup-age check and, with
  `--write-probe`, its write probe (both through `storeSQL`).
- `brain host render` runs `<store> render-all` for every store. Its launchd
  job runs `~/.local/bin/brain host render`.
- `brain host peer smoke`, which a promotion runs on the target through
  `~/.local/bin/brain`, counts every installed store through its wrapper.
- `brain remote verify` on the host runs `<store> list --limit 1 --json` for
  every store and checks the id prefix.

Each usually runs through the brain wrapper, which exports `BD_NAME=brain` and
the brain store's `BEADS_DIR`. A hand-written wrapper that sets them only when
they are unset kept the brain values. Host-audit then backup-checked and
write-probed the brain store in that store's place, host render rendered the
brain store again, the peer count reported the brain store's count, and
remote verify read `brain-` ids and failed the store as routed into the brain
store. For a store on the shared server, given `BD_NAME` alone, bd refused the
wrapper's own database with `PROJECT IDENTITY MISMATCH`.

The brain wrapper also exports `BRAIN_KNOWLEDGE_ROOT=$HOME/data/brain`, the
folder bd renders markdown into (`brainKnowledgeRoot`). A fleet Mac's
hand-written inbox wrapper sets that one only when unset too, defaulting it to
its own `BEADS_DIR`'s parent. Given back only its own `BD_NAME` and
`BEADS_DIR`, its `render-all` would have written inbox's beads into the brain
store's markdown, so the root has to go with them. The wrapper `brain stores
sync` generates for an embedded store exports no root at all, so under `brain
host render` its beads were already rendered into the brain store's markdown
instead of next to its own `.beads`.

# What changed

1. `storeSQL` (host-audit's backup and write probes), the render-all loop in
   `renderStoresViaWrappers`, `smokeOne` and `runStoreListOnce` start each
   wrapper with `storeWrapperEnv()`: this process's environment without the
   store identity. Their own additions (`BRAIN_NO_AUTO_FEATURE_REQUEST`,
   `BRAIN_REGISTRY=off`, `BRAIN_REMOTE=off` and the peer's `PATH`) are
   unchanged.
2. The store identity (`storeIdentityEnv`) is now `BD_NAME`, `BEADS_DIR` and
   `BRAIN_KNOWLEDGE_ROOT`. `stores doctor`, `stores status` and
   `stores verify-host` use the same list, so they stop passing the caller's
   markdown root to a wrapper too, and `docs/brain/HOST_PREFIX.md` names the
   three. A generated server-store wrapper exports its own root, so it renders
   exactly as before. A generated embedded-store wrapper exports none, so its
   `render-all` now writes into its own store's folder, where an agent's own
   writes through it already go.
3. `smokeOne`'s path for a staged store with no wrapper starts from the same
   environment and still pins that store's own `BEADS_DIR` and `BD_NAME`.
4. One test per command runs a wrapper of the hand-written shape with the
   brain wrapper's `BD_NAME`, `BEADS_DIR` and `BRAIN_KNOWLEDGE_ROOT` in the
   caller's environment, and checks that the bd it runs received the store's
   own three. The hand-written wrapper fixture gains the fleet wrapper's
   `BRAIN_KNOWLEDGE_ROOT` line, and the shared test home's bd now also answers
   `list`.

The wrappers themselves are unchanged.

# Brain-spec link

[`VISION.md`](../VISION.md),
[`0073`](0073-stores-doctor-and-status-run-wrappers-without-the-callers-store-identity.md),
[`0071`](0071-verify-host-probes-without-the-checkers-store-identity.md)
