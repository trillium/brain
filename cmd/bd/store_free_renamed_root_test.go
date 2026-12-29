package main

import (
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"

	"github.com/steveyegge/beads/internal/config"
	"github.com/steveyegge/beads/internal/configfile"
)

// TestPersistentPreRunSkipsStoreForStoreFreeCommandsUnderRenamedRoot covers the
// defect where a store wrapper's BD_NAME (main() renames the root command to it)
// made top-level store-free commands such as 'day version --json' open the store
// and fail with "Dolt server unreachable" whenever the server could not be
// reached, while 'bd version --json' answered.
//
// The store is server mode with no server, so any store open fails. The control
// proves that precondition under the same renamed root: 'backup init' shares the
// store-free name "init" but is a subcommand, so it must still reach store init,
// exactly as it does under the name bd.
func TestPersistentPreRunSkipsStoreForStoreFreeCommandsUnderRenamedRoot(t *testing.T) {
	repoDir := t.TempDir()
	beadsDir := filepath.Join(repoDir, ".beads")
	writeTestConfigYAML(t, beadsDir, "")
	writeMetadataConfig(t, beadsDir, configfile.DoltModeServer, "renamed_root_test")

	t.Chdir(repoDir)
	t.Setenv("BEADS_DIR", beadsDir)
	t.Setenv("BD_NAME", "day")
	t.Setenv("BEADS_DOLT_SHARED_SERVER", "")
	t.Setenv("BEADS_DOLT_SERVER_DATABASE", "")
	t.Setenv("BEADS_DOLT_SERVER_PORT", "")
	t.Setenv("BEADS_DOLT_AUTO_START", "0")

	config.ResetForTesting()
	t.Cleanup(config.ResetForTesting)
	savePersistentPreRunState(t)

	oldStore := store
	t.Cleanup(func() { store = oldStore })

	oldUse := rootCmd.Use
	rootCmd.Use = "day"
	t.Cleanup(func() { rootCmd.Use = oldUse })

	drive := func(cmd *cobra.Command) error {
		serverMode = false
		cmdCtx = nil
		dbPath = ""
		readonlyMode = false
		doltAutoCommit = ""
		store = nil
		return rootCmd.PersistentPreRunE(cmd, nil)
	}

	for _, cmd := range []*cobra.Command{versionCmd, whereCmd, primeCmd} {
		t.Run(cmd.Name(), func(t *testing.T) {
			if err := drive(cmd); err != nil {
				t.Fatalf("'day %s' must skip store init like 'bd %s', got: %v", cmd.Name(), cmd.Name(), err)
			}
			if store != nil {
				t.Fatalf("'day %s' must not open the store", cmd.Name())
			}
		})
	}

	if err := drive(backupInitCmd); err == nil {
		t.Fatal("'day backup init' should reach store init and fail to open the absent server; test precondition broken or subcommands now skip the store")
	}
}
