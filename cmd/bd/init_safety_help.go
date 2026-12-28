package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/steveyegge/beads/internal/metrics"
)

// initSafetyHelpCmd documents the init flag surface and the destroy-token
// format. Its contents are the authoritative runtime reference for the
// error-message-no-echo invariant: refusal texts point here rather than
// constructing copy-pasteable destructive invocations. See
// engdocs/adr/0002-init-safety-invariants.md.
var initSafetyHelpCmd = &cobra.Command{
	Use:   "init-safety",
	Short: "Explain bd init flag semantics and the destroy-token format",
	Long: `bd init flag safety contract.

Every bd init invocation resolves project_id from exactly one explicitly
named source (local reinit, remote adoption, or a fresh mint). When the
source is ambiguous, bd init refuses.

FLAG SURFACE

  bd init                       Mint a new identity. Bootstraps from
                                origin if it has refs/dolt/data.

  bd init --reinit-local        Re-initialize local .beads/ over existing
                                local data. Keeps the existing database
                                and its issues (see WHAT RE-INIT KEEPS).
                                Does NOT authorize discarding remote
                                history. If origin has Dolt data this
                                will refuse — pair with --discard-remote
                                to override. Nor does it
                                authorize recreating a missing server-mode
                                database; that takes --recreate-missing.

  bd init --reinit-local \      Discard the remote's Dolt history and
      --discard-remote          replace it with the local reinit. First
                                bd dolt push after this will be a
                                history-replacing force-push.

  bd init --force               Deprecated alias for --reinit-local, with
                                the same limits. Kept working for ≥2
                                releases.

  bd init --recreate-missing    Authorize creating a fresh, empty database
                                when this project's configured server-mode
                                database is missing or unreachable. Opt-in
                                per invocation only: never implied by
                                --force/--reinit-local, config, or env.
                                Without it, bd init REFUSES rather than
                                silently recreating a lost database as
                                empty (be-5up5). First rule out a stopped
                                server or a wrong port or data dir, and
                                restore if you can; the playbook is
                                init-missing-server-db in
                                docs/recovery/init-safety.md. Only when
                                nothing is recoverable:

                                  bd init --recreate-missing --prefix <prefix>

  bd init --from-jsonl          Import from configured import.path. If
                                origin has Dolt data, this refuses unless
                                --discard-remote authorizes replacing that
                                remote history.

WHAT RE-INIT KEEPS

  bd init --reinit-local does not delete or empty the database. It
  reopens the database the workspace already uses, so its issues,
  dependencies, Dolt commit history and the settings stored in it,
  such as the issue prefix and custom types, all stay. --prefix does
  not rename the prefix of an existing database.

  The issues stop showing only when a re-init points the workspace at
  another database: --database with a new name, or --server on an
  embedded workspace. The old database stays where it was, with its
  issues.

  To start over from an empty database, follow "Start from an empty
  database" under init-local-exists in docs/recovery/init-safety.md.

ADOPTING A REMOTE

  If you want to use the remote's existing history, use:

      bd bootstrap

  bd init will automatically suggest this when a remote is detected.

DESTROY-TOKEN (non-interactive only)

  When running with no TTY (CI, agents, piped input), --discard-remote
  and --reinit-local over existing issues each require an explicit
  --destroy-token value. For --reinit-local the token confirms the
  re-init; the issues stay (see WHAT RE-INIT KEEPS). The token format
  is:

      DESTROY-<issue-prefix>

  <issue-prefix> is the prefix of the workspace being re-initialized,
  the one its issue IDs carry: issue-prefix in .beads/config.yaml when
  set, otherwise the prefix stored in its database. --prefix does not
  change it: a re-init given a different --prefix still names the
  existing one. Only with no local database (--discard-remote on a fresh
  clone) is it the prefix init will use: --prefix, then config.yaml,
  then the directory name.

  For example, if your issue prefix is "bd", the token is "DESTROY-bd":

      bd init --reinit-local --discard-remote --destroy-token=DESTROY-bd

  In interactive (TTY) mode you confirm via a typed prompt instead. The
  token is not echoed by bd's runtime error messages — this is a
  deliberate guard against pattern-matched one-liners (see
  engdocs/adr/0002-init-safety-invariants.md).

EXIT CODES

  10    refused: remote has Dolt history and you selected local history
        without --discard-remote
  11    refused: existing local issues and you declined the re-init
        confirmation (interactive mode only)
  12    refused: --discard-remote, or --reinit-local over existing
        issues, without a valid --destroy-token (non-interactive
        mode); also returned when the interactive --discard-remote
        typed-token confirmation is declined
  15    refused: run directly in your home directory, which is not itself
        a git repository, with no BEADS_DIR named by the caller

RECOVERY

  If you hit a refusal, see docs/recovery/init-safety.md for step-by-step recovery
  playbooks for each exit code.

RE-CLONE GOTCHAS

  Setting a damaged or superseded database directory aside by hand, or
  relying on a fresh clone right away? Two gotchas from live recovery:

  Crash-loop: a set-aside store left INSIDE data_dir makes the sql-server
  treat it as a database and crash-loop with "root hash doesn't exist:
  <hash>". Move it OUTSIDE data_dir instead.

  Missing tables: a fresh clone lacks clone-local tables (leases, wisps,
  events, ...) until you run "bd migrate schema" (no --force). You'll see
  "table not found: leases" until then; "Schema already at v<N>" after
  running it is expected, not an error.

  See docs/recovery/init-safety.md#re-clone-gotchas for full detail.
`,
	Run: func(cmd *cobra.Command, _ []string) {
		evt := metrics.NewCommandEvent("init-safety")
		defer func() {
			if c := metrics.Global(); c != nil {
				c.CloseEventAndAdd(evt)
			}
		}()

		fmt.Print(cmd.Long)
	},
}

func init() {
	rootCmd.AddCommand(initSafetyHelpCmd)
}
