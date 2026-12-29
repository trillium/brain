---
id: 0075
title: brain counts a system daemon that runs the sync as the poller and installs only the host check beside it
isc: []
status: proposed
created: 2026-12-29
updated: 2026-12-29
commits: []
touches:
  - cmd/bd/brain_registry_poller.go
  - cmd/bd/brain_registry_cmd.go
  - cmd/bd/brain_registry_fleet.go
  - cmd/bd/brain_health_checks.go
  - cmd/bd/brain_rollout_machine.go
  - cmd/bd/brain_rollout_steps.go
  - cmd/bd/brain_registry_poller_daemon_test.go
  - cmd/bd/brain_health_checks_test.go
  - cmd/bd/test_repo_beads_guard_test.go
  - docs/brain/STORE_REGISTRY.md
  - docs/brain/FLEET_DOCTOR.md
  - docs/CLI_REFERENCE.md
  - docs/cli-reference/brain.md
  - docs/cli-reference/stores.md
  - divergence/0075-poller-counts-the-system-daemon.md
  - divergence/README.md
upstream_rebase_notes: |
  brain-only: the store registry, its launchd poller, the host check and
  brain rollout do not exist upstream.
---

# Why

Some Macs declare the sync job in their own system configuration: nix-darwin
writes `/Library/LaunchDaemons/com.brain.stores-sync.plist`, a system daemon
that runs `brain stores sync` every five minutes as the user its `UserName`
names. Brain looked only at its own launch agent,
`~/Library/LaunchAgents/com.brain.stores-sync.plist`, in the user's gui domain.
On those Macs it found no poller, so the daemon's own first sync with a new
build, and every `brain stores poller install`, wrote and loaded brain's agent
of the same label beside the daemon. Two jobs then ran every sync.

The system configuration can retire that stray agent at each switch, but brain
would add it back: `brain rollout` runs the machine's `brain stores sync`
without `--no-poller`, and `brain stores doctor` would report the poller as
missing and name `brain stores poller install`, which writes the agent again.

# What changed

1. `pollerDaemonInstalled` reads the daemon plist and counts it when its
   `UserName` is the current user. A daemon for another user or for root, or a
   plist it cannot read, does not count, and brain behaves as before.
2. `pollerInstalled` is true for brain's agent or that daemon, and
   `pollerLoaded` also asks launchd's system domain for the daemon. Poller
   status, the verify report (`poller_daemon` is new) and the doctor's
   `poller` check therefore accept the daemon.
3. `brain stores poller install` beside the daemon writes and loads only
   `com.brain.host-check` and says it left the sync to the daemon.
   `brain stores sync` beside it installs only a missing host check.
4. An unloaded daemon is reported with the fix
   `sudo launchctl bootstrap system /Library/LaunchDaemons/com.brain.stores-sync.plist`,
   locally and in `stores doctor --fleet`, not `poller install`.
5. `poller status` names the daemon and says so when brain's agent also runs
   beside it; `poller uninstall` says the daemon keeps running.
6. The rollout's sync script passes `--no-poller` when the daemon runs the sync
   for the user the script runs as and the machine's build knows the flag. The
   script decides, so a build older than this change cannot add the agent back.

Brain never writes, loads or removes the daemon. A stray agent already beside
it is left in place for the system configuration to retire.

# Brain-spec link

[`VISION.md`](../VISION.md)
