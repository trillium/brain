---
id: 0055
title: record the edge-id lookup as a read in the hook guard and notifying coverage tests
isc: []
status: proposed
created: 2026-12-09
updated: 2026-12-09
commits: []
touches:
  - internal/storage/hook_guard_coverage_test.go
  - internal/storage/uow/notifying_parity_test.go
  - divergence/0055-edge-id-lookup-guard-exemptions.md
  - divergence/README.md
upstream_rebase_notes: |
  brain-only: GetDependencyRecordByID and DependencyUseCase.GetByID came
  in with 0048 and do not exist upstream. Drop both entries if 0048 is
  ever reverted; the coverage tests then report them as stale.
---

# Why

0048 added two reads: `DoltStorage.GetDependencyRecordByID` and
`DependencyUseCase.GetByID`, which look a dependency edge up by its own id
for `bd dep remove <edge-id>`. Two coverage tests require every storage
method to be either wrapped by its decorator or listed with a reason, so a
new write cannot skip guards or hooks unnoticed. Neither test listed the new
reads, so `TestEveryStorageMethodIsGuardedOrAllowlisted` and
`TestRecordingDependencyUseCaseCoversItsSurface` have failed on `main` since
0048.

# What changed

1. `GetDependencyRecordByID` is on `HookGuardStore`'s pass-through list as a
   read. It runs one `SELECT` by id in a read transaction. The removal that
   follows goes through the guarded `DependencyEditor` role.
2. `DependencyUseCase.GetByID` is on the notifying unit of work's exempt
   list as a read. `HookFiringStore` fires no hook for the same lookup, and
   the removal that follows is recorded by `RemoveDependencyBySource`.

No runtime behavior changes; only the two tests' lists move.

# Brain-spec link

[`VISION.md`](../VISION.md), [`0048`](0048-dependency-edge-ids.md)
