---
id: 0063
title: search sources — programs declared in sources.d run alongside every brain search
isc: []
status: proposed
created: 2026-12-10
updated: 2026-12-10
commits: []
touches:
  - internal/searchsources/
  - cmd/bd/search_sources.go
  - cmd/bd/search_sources_test.go
  - cmd/bd/search.go
  - cmd/bd/search_proxied_server.go
  - cmd/bd/brain_search_federated.go
  - cmd/bd/capability_registry.go
  - docs/brain/SEARCH_SOURCES.md
  - README.md
  - docs/brain/README.md
  - docs/CLI_REFERENCE.md
  - docs/cli-reference/
  - divergence/0063-search-sources.md
  - divergence/README.md
upstream_rebase_notes: |
  New code is brain-only (internal/searchsources, cmd/bd/search_sources.go).
  Hotspots: cmd/bd/search.go (a start-sources block after the query is
  known, and one printSourceSections call before the final return),
  search_proxied_server.go (the same pair), brain_search_federated.go
  (start before collectPrimarySection; JSON output now []any so source
  sections follow store sections; federatedRow is unchanged), the source
  command opts out of store init with skipStoreAnnotation, and
  capability_registry.go (two permitted paths, "source list" and
  "source test"). Upstream bd search has no sources; keep the call sites.
---

# Why

The captain wants `brain search` to also return records held elsewhere, always
on, "much like a hook": a per-machine declaration rather than a flag. Hooks
already give brain a declared-program mechanism (divergence 0030), so search
sources reuse its shape: one TOML file per source, unknown keys refused by name,
`/bin/sh -c` with JSON on stdin, a store-blind environment.

# What changed

- `~/.config/brain/sources.d/<name>.toml` (override: `BRAIN_SOURCES_DIR`) with
  keys `run`, `timeout` (5s), `limit` (10), `about`.
- Plain and `--federated` text searches run every declared source alongside the
  store query and print `=== <name> ===` after the store results.
  `--federated --json` gains one object per source. Plain `--json` is
  unchanged and does not run sources.
- A failing source is one line in its section and on stderr; the store results
  print and the exit status is 0.
- `brain source list` and `brain source test <name> <words>`; neither opens a
  store.

# Why not

- A `--source` flag or a `search.default-sources` setting: rejected by the
  captain; the mechanism is always on and deleting the file turns it off.
- Copying external records into a store: rejected for the same reason; sources
  are read live and nothing is stored.
- Failing the search when a source fails: a source must never cost the person
  their store results, so failures are loud but non-fatal (hook guards fail
  closed because they gate writes; a search gates nothing).
