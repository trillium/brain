---
id: 0056
title: a registry that disagrees with the database fails the fleet proof again
isc: []
status: proposed
created: 2026-12-09
updated: 2026-12-09
commits: []
touches:
  - cmd/bd/brain_registry_fleet.go
  - cmd/bd/brain_registry_e2e_test.go
  - cmd/bd/brain_registry_identity_test.go
  - docs/brain/STORE_REGISTRY.md
  - divergence/0056-fleet-convergence-fails-on-registry-problems.md
  - divergence/README.md
upstream_rebase_notes: |
  Every touched file is brain-only. Nothing here changes an upstream file.
---

# Why

`brain stores doctor --fleet` cross-checks the registry with `brain_stores`
before it reaches any machine. A store registered in the database but missing
from the registry, or a registry store with no `brain_stores` row, is a
registry bug, and the fleet is not converged while it stands.

The store identity change added two prefixed registry findings: `FAIL` for a
registered store with no `_project_id` row, and `INFO` for a relay client that
cannot read the shared database to run the identity audit. To keep the `INFO`
note from failing the proof, the convergence check started failing only on
findings prefixed `FAIL `. The consistency problems carry no prefix, so from
then on the fleet doctor printed them, then `CONVERGED` and exited 0.

# What changed

- Every registry finding fails the fleet proof except an `INFO` note. A
  registry that disagrees with the database is `NOT CONVERGED` again, exits 1
  and prints `FAILING MACHINES: (registry inconsistent)`. This matches the
  fleet health rollup, which already treats an unprefixed registry problem as
  `degraded` and ignores `INFO`.
- A new test runs the fleet doctor the way a relay client does (client role,
  no database connection of its own) and checks that its skipped identity
  audit still converges.
- `docs/brain/STORE_REGISTRY.md` says which registry findings fail the proof.

# Brain-spec link

- [`VISION.md`](../VISION.md)
- [`docs/brain/STORE_REGISTRY.md`](../docs/brain/STORE_REGISTRY.md)
- [`docs/brain/FLEET_DOCTOR.md`](../docs/brain/FLEET_DOCTOR.md)
