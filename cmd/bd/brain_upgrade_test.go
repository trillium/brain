package main

import "testing"

// docs/brain/FEDERATION_BACKUP.md promises that --host and --port default to
// BEADS_DOLT_SERVER_HOST and BEADS_DOLT_SERVER_PORT, then 127.0.0.1:3307, for
// 'brain federation-backup' and the 'brain upgrade' steps.
func TestDoltServerAddrFallsBackToEnvironmentThenLoopback(t *testing.T) {
	cases := []struct {
		name             string
		flagHost         string
		flagPort         int
		envHost, envPort string
		wantHost         string
		wantPort         int
	}{
		{name: "nothing set", wantHost: "127.0.0.1", wantPort: 3307},
		{name: "environment", envHost: "10.0.0.5", envPort: "3308", wantHost: "10.0.0.5", wantPort: 3308},
		{name: "flags over environment", flagHost: "10.0.0.6", flagPort: 3309, envHost: "10.0.0.5", envPort: "3308", wantHost: "10.0.0.6", wantPort: 3309},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BEADS_DOLT_SERVER_HOST", tc.envHost)
			t.Setenv("BEADS_DOLT_SERVER_PORT", tc.envPort)
			host, port := doltServerAddr(tc.flagHost, tc.flagPort)
			if host != tc.wantHost || port != tc.wantPort {
				t.Fatalf("doltServerAddr(%q, %d) = %s:%d, want %s:%d", tc.flagHost, tc.flagPort, host, port, tc.wantHost, tc.wantPort)
			}
		})
	}
}
