---
id: 0058
title: the telemetry resource no longer exports the raw command line
isc: []
status: proposed
created: 2026-12-09
updated: 2026-12-09
commits: []
touches:
  - internal/telemetry/telemetry.go
  - internal/telemetry/telemetry_test.go
  - engdocs/design/otel/otel-architecture.md
  - engdocs/design/otel/otel-data-model.md
  - divergence/0058-telemetry-resource-drops-argv.md
  - divergence/README.md
upstream_rebase_notes: |
  The buildResource change, its comment, TestBuildResource_ProcessAttributesBounded
  and the otel-architecture.md row are taken unchanged from the open upstream
  beads pull request 7279 (branch fix/telemetry-bounded-process-attrs). If
  upstream lands it, those hunks
  rebase as identical and this record keeps only the brain-side extras:
  TestBuildResource_CommandLinePasswordNotExported and the otel-data-model.md
  rows. If upstream lands a different fix, keep whichever one leaves argv
  off the resource and keep the password test.
---

# Why

With telemetry turned on (`BD_OTEL_ENABLED=true`), `buildResource` used
`resource.WithProcess()`. That detector set includes the SDK's command-args
detector, which copies the raw `os.Args` into `process.command_args` on the
resource. The resource rides on every exported span and on every OTLP
metrics request. `bd.args` on the command span is scrubbed by
`scrubArgsForTelemetry`, but the resource bypassed that scrub, so a
password typed on the command line (for example
`bd federation add-peer ... --password <secret>`) reached the configured
OTLP endpoint in clear text.

Upstream bd has the same defect, reported there for a second reason: the
attribute has no size bound (a long `bd dep list` made a 96 KB attribute
that crash-looped a collector). Julian Knutsen's open upstream beads pull
request 7279 fixes it by listing the bounded process detectors one by one;
brain takes that fix as written.

# What changed

1. `buildResource` lists the process detectors one by one (PID, executable
   name and path, runtime name, version and description) instead of
   `resource.WithProcess()`. `process.command_args` is no longer exported,
   and neither is `process.owner`, the local user name, which upstream's
   fix also leaves out. The command line now reaches telemetry only as the
   scrubbed `bd.args` span attribute.
2. `TestBuildResource_ProcessAttributesBounded` (from upstream) checks the
   resource has no `process.command_args` or `process.command_line` and
   still has `process.pid` and `process.executable.name`.
3. `TestBuildResource_CommandLinePasswordNotExported` (brain) sets argv to
   an `add-peer` call with `--password` and checks no resource attribute
   carries the password, under any key.
4. `otel-data-model.md` and `otel-architecture.md` describe the new
   resource attributes.

# Brain-spec link

[`VISION.md`](../VISION.md),
[`engdocs/design/otel/otel-data-model.md`](../engdocs/design/otel/otel-data-model.md)
