package dolt

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

// Bug fixed here: store commands on a laptop on Wi-Fi failed with "Dolt server
// unreachable at <host>:3307: dial tcp ...: i/o timeout" against a shared
// server that answered a moment later. A packet capture on that laptop showed
// a connection attempt to the server answered after 690 ms, while pings to the
// router stalled at the same moment; the fail-fast dial gave up at 500 ms.
func TestNewServerMode_RemoteServerAnsweringAfterAWiFiStallOpens(t *testing.T) {
	t.Setenv("BEADS_TEST_MODE", "1") // no circuit-breaker state files

	const handshake = 690 * time.Millisecond
	orig := dialServer
	t.Cleanup(func() { dialServer = orig })
	var dialed []string
	dialServer = func(network, addr string, timeout time.Duration) (net.Conn, error) {
		dialed = append(dialed, network+" "+addr)
		if timeout < handshake {
			// What net.DialTimeout returns when its limit passes first.
			return nil, &net.OpError{Op: "dial", Net: network, Err: os.ErrDeadlineExceeded}
		}
		client, server := net.Pipe()
		t.Cleanup(func() { _ = server.Close() })
		return client, nil
	}

	// A client machine's shared-server config: a tailnet address, the shared
	// server's port, no auto-start.
	cfg := &Config{
		Path:                   t.TempDir(),
		Database:               "brain_unified",
		ServerHost:             "100.64.0.10",
		ServerPort:             3307,
		ServerPortSharedServer: true,
	}

	// A cancelled context stops the open at its first query, right after the
	// fail-fast dial, so reaching it proves the dial was accepted.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newServerMode(ctx, cfg)

	if len(dialed) == 0 || dialed[0] != "tcp 100.64.0.10:3307" {
		t.Fatalf("fail-fast dial went to %v, want tcp 100.64.0.10:3307 first", dialed)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("open stopped before its first query; want it to pass the fail-fast dial and stop at the cancelled context, got: %v", err)
	}
}
