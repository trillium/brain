---
id: 0069
title: the fail-fast dial to a Dolt server on another machine waits 2 s, so a Wi-Fi stall no longer fails a store command
isc: []
status: proposed
created: 2026-12-29
updated: 2026-12-29
commits: []
touches:
  - internal/storage/dolt/store.go
  - internal/storage/dolt/precheck_dial_test.go
  - internal/storage/dolt/unreachable_host_test.go
  - docs/brain/REMOTE.md
  - divergence/0069-remote-store-dial-waits-out-wifi-stalls.md
  - divergence/README.md
upstream_rebase_notes: |
  newServerMode's fail-fast dial is upstream code. Upstream still dials with
  a fixed 500 ms limit, through a dialServer var of its own
  (`var dialServer = net.DialTimeout`); this change adds the same var under
  the same name so a rebase can keep upstream's and drop this declaration.
  Keep preCheckDialTimeout at both dial sites. If upstream makes the limit
  depend on where the server is, take its version and drop this change.
---

# Why

Store commands on a MacBook on Wi-Fi failed now and then with `Dolt server
unreachable at <host>:3307: dial tcp ...: i/o timeout`, against a shared server
on another machine that answered a moment later. The hourly host check reported
the machine as failing for it, a few stores per run, different ones each time.

The cause is the laptop's Wi-Fi, not the server or the tailnet. Measured on the
MacBook over 25 minutes: pings to its own router, to the server's LAN address,
to another Mac and over the tailnet all stalled together, 0.3-0.9 s at a time,
several times in ten seconds, while pings from a wired Mac to the server stayed
under 3 ms. A packet capture on the tailnet interface showed a connection
attempt to the server's port sent, retried, and answered all at once after
690 ms when a stall ended. The fail-fast dial before any MySQL traffic gave up
at 500 ms, so any command that dialled during a stall failed. The MySQL
driver itself would have waited 5 s.

# What changed

1. The fail-fast dial in `newServerMode` waits 2 s for a server on another
   machine. A server on this machine (loopback host or a unix socket) keeps the
   500 ms limit: it refuses at once when it is not running, and the short
   limit lets auto-start take over.
2. The dial goes through a `dialServer` var, as upstream's does, so a test can
   stand in for a slow network path.
3. A unit test opens a store against a remote server whose handshake takes the
   690 ms measured on the MacBook. It failed at the fail-fast dial with the
   500 ms limit and passes the dial with this change.
4. `docs/brain/REMOTE.md` says a direct client fails in about 2 s when the
   host is down or off the tailnet, and why the limit is not 500 ms.

# Known limit

A stall longer than 2 s still fails the dial. None was seen in the
measurements; the longest was 0.9 s.

When the Dolt host is powered off or off the tailnet, each store command now
takes about 2 s to fail instead of half a second, until the circuit breaker
opens after five failures in a minute and later commands fail at once. A host
that is up with no Dolt server is refused at once, as before.

Write commands still retry a failed open three times (1 s, 3 s, 9 s); read
commands, such as the host check's dry-run mint, are not retried.

# Brain-spec link

[`VISION.md`](../VISION.md), [`docs/brain/REMOTE.md`](../docs/brain/REMOTE.md)
