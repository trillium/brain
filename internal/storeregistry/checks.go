package storeregistry

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Check statuses.
const (
	CheckOK   = "ok"
	CheckFail = "fail"
)

// Check is one machine's own verdict on one thing it checked, written by that
// machine ('brain stores verify-host --report'). Store is "" for a check that
// is not about one store. A passing row stays as "ok" so a reader can tell a
// machine that checked and passed from one that never checked.
type Check struct {
	Machine       string `json:"machine"`
	Check         string `json:"check"`
	Store         string `json:"store"`
	Status        string `json:"status"`
	Message       string `json:"message"`
	Fix           string `json:"fix"`
	Build         string `json:"build"`           // the checker's own version, build and commit
	FirstFailedAt string `json:"first_failed_at"` // "" while the check passes
	LastCheckedAt string `json:"last_checked_at"`
}

// ChecksDDL is created on the first report, like brain_registry_rollouts. It is
// separate from brain_registry_machines because every sync REPLACEs that
// table's row whole, which would wipe any column the checker added.
const ChecksDDL = "CREATE TABLE IF NOT EXISTS brain_registry_checks (\n" +
	"  machine varchar(128) NOT NULL,\n" +
	"  `check` varchar(64) NOT NULL,\n" +
	"  `store` varchar(128) NOT NULL,\n" +
	"  status varchar(8) NOT NULL,\n" +
	"  message text NOT NULL,\n" +
	"  fix text NOT NULL,\n" +
	"  build varchar(255) NOT NULL,\n" +
	"  first_failed_at varchar(32) NOT NULL,\n" +
	"  last_checked_at datetime NOT NULL,\n" +
	"  PRIMARY KEY (machine, `check`, `store`)\n" +
	")"

// ReportChecks replaces machine's rows with one run's results. A check that
// failed before and fails again keeps its first_failed_at; a pass clears it; a
// row the run no longer produces (a store removed, an agent process that
// exited) is deleted, so a verdict never rests on a check that stopped
// existing. Rows carry the machine named here whatever the input says.
func ReportChecks(ctx context.Context, db *sql.DB, machine, build string, checks []Check, at time.Time) error {
	if !ValidName(machine) {
		return fmt.Errorf("invalid machine name %q", machine)
	}
	if _, err := db.ExecContext(ctx, ChecksDDL); err != nil {
		return fmt.Errorf("provisioning the check record: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	prior, err := readChecksWhere(ctx, tx, "WHERE machine = ?", machine)
	if err != nil {
		return err
	}
	type key struct{ check, store string }
	firstFailed := map[key]string{}
	for _, p := range prior {
		if p.Status == CheckFail {
			firstFailed[key{p.Check, p.Store}] = p.FirstFailedAt
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM brain_registry_checks WHERE machine = ?", machine); err != nil {
		return fmt.Errorf("replacing %q's checks: %w", machine, err)
	}
	stamp := at.UTC().Format(timeFmt)
	for _, c := range checks {
		if c.Status != CheckOK && c.Status != CheckFail {
			return fmt.Errorf("check %q: invalid status %q", c.Check, c.Status)
		}
		first := ""
		if c.Status == CheckFail {
			first = firstFailed[key{c.Check, c.Store}]
			if first == "" {
				first = stamp
			}
		}
		if _, err := tx.ExecContext(ctx,
			"REPLACE INTO brain_registry_checks (machine, `check`, `store`, status, message, fix, build, first_failed_at, last_checked_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			machine, c.Check, c.Store, c.Status, c.Message, c.Fix, build, first, stamp); err != nil {
			return fmt.Errorf("recording check %q of %q: %w", c.Check, machine, err)
		}
	}
	return tx.Commit()
}

// ReadChecks returns every machine's rows ordered by machine, check, store. A
// database that never saw a report reads as empty.
func ReadChecks(ctx context.Context, q DBTX) ([]Check, error) {
	return readChecksWhere(ctx, q, "")
}

func readChecksWhere(ctx context.Context, q DBTX, where string, args ...any) ([]Check, error) {
	rows, err := q.QueryContext(ctx,
		"SELECT machine, `check`, `store`, status, message, fix, build, first_failed_at, CAST(last_checked_at AS CHAR) FROM brain_registry_checks "+where+" ORDER BY machine, `check`, `store`", args...)
	if err != nil {
		if isNoTable(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading checks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Check
	for rows.Next() {
		var c Check
		if err := rows.Scan(&c.Machine, &c.Check, &c.Store, &c.Status, &c.Message, &c.Fix, &c.Build, &c.FirstFailedAt, &c.LastCheckedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RetireMachine marks a machine as gone so the fleet views stop asking about
// it. It is an error for a machine that never reported. The machine's own next
// sync would clear the mark, which is right: a machine that syncs is not
// retired.
func RetireMachine(ctx context.Context, db *sql.DB, machine string) error {
	var retired int
	if err := db.QueryRowContext(ctx, "SELECT retired FROM brain_registry_machines WHERE machine = ?", machine).Scan(&retired); err != nil {
		if err == sql.ErrNoRows || isNoTable(err) {
			return fmt.Errorf("machine %q has never reported to this database", machine)
		}
		return err
	}
	if retired != 0 {
		return nil
	}
	_, err := db.ExecContext(ctx, "UPDATE brain_registry_machines SET retired = 1 WHERE machine = ?", machine)
	return err
}

// Fleet verdicts.
const (
	VerdictVerified = "verified"
	VerdictFailing  = "failing"
	VerdictSilent   = "silent"
	VerdictAsleep   = "asleep"
)

// SelfReportFreshness is how old a machine's newest self-report, or its sync
// heartbeat, may be before it counts as old. The checker runs hourly, so a
// healthy machine is never older than about an hour; two hours tolerates one
// missed run.
const SelfReportFreshness = 2 * time.Hour

// AsleepLimit is how long a machine may show neither a sync nor a self-report
// before it stops reading as asleep and counts as silent: a closed laptop is
// back within a day, a Mac whose launch agents stopped or whose pinned binary
// refuses every command is not.
const AsleepLimit = 24 * time.Hour

// FleetVerdict is what the shared database says about one machine.
type FleetVerdict struct {
	Machine string `json:"machine"`
	Verdict string `json:"verdict"`
	Detail  string `json:"detail"`
	Build   string `json:"build,omitempty"`
	// Failing lists each failing check with its message and fix.
	Failing []Check `json:"failing,omitempty"`
	// ReportedAt is the newest self-report time and HeartbeatAt the last sync,
	// both "" when never.
	ReportedAt  string `json:"reported_at,omitempty"`
	HeartbeatAt string `json:"heartbeat_at,omitempty"`
}

// FleetVerdicts judges every non-retired machine from what it wrote itself:
//
//	verified  the newest self-report is fresh and every row passes
//	failing   the newest self-report is fresh and a row fails
//	silent    the sync heartbeat is fresh but there is no fresh self-report:
//	          never (the build cannot self-check, or the job is not loaded) or
//	          older than SelfReportFreshness
//	asleep    both are old, for less than AsleepLimit
//	silent    also when both are older than AsleepLimit, or the machine never
//	          wrote either: it is not running anything it should
//
// A fresh self-report proves the machine is awake whatever its heartbeat says.
func FleetVerdicts(machines []Machine, checks []Check, now time.Time) []FleetVerdict {
	byMachine := map[string][]Check{}
	for _, c := range checks {
		byMachine[c.Machine] = append(byMachine[c.Machine], c)
	}
	var out []FleetVerdict
	for _, m := range machines {
		if m.Retired {
			continue
		}
		rows := byMachine[m.Machine]
		v := FleetVerdict{Machine: m.Machine, HeartbeatAt: m.CheckedAt}
		var newest time.Time
		for _, c := range rows {
			if t, ok := parseDBTime(c.LastCheckedAt); ok && t.After(newest) {
				newest = t
				v.Build = c.Build
			}
		}
		if !newest.IsZero() {
			v.ReportedAt = newest.Format(timeFmt)
		}
		reportFresh := !newest.IsZero() && now.Sub(newest) <= SelfReportFreshness
		hb, hbOK := parseDBTime(m.CheckedAt)
		heartbeatFresh := hbOK && now.Sub(hb) <= SelfReportFreshness
		for _, c := range rows {
			if c.Status == CheckFail {
				v.Failing = append(v.Failing, c)
			}
		}
		switch {
		case reportFresh && len(v.Failing) > 0:
			v.Verdict = VerdictFailing
			v.Detail = fmt.Sprintf("%d of %d checks fail", len(v.Failing), len(rows))
		case reportFresh:
			v.Verdict = VerdictVerified
			v.Detail = fmt.Sprintf("%d checks pass", len(rows))
		case heartbeatFresh && newest.IsZero():
			v.Verdict = VerdictSilent
			v.Detail = "syncs but has never self-reported: its build cannot self-check or its host-check job is not loaded (build " + firstNonEmptyStr(m.BdVersion, "unknown") + ")"
		case heartbeatFresh:
			v.Verdict = VerdictSilent
			v.Detail = fmt.Sprintf("syncs but its last self-report is %s old: its host-check job is not running", roundAge(now.Sub(newest)))
		case !hbOK && newest.IsZero(), quietFor(now, hb, hbOK, newest) > AsleepLimit:
			v.Verdict = VerdictSilent
			v.Detail = "no sync and no self-report for over " + AsleepLimit.String() + ": its launch agents are not running, its pinned binary refuses every command, or it has been closed or off for over a day"
			if len(v.Failing) > 0 {
				v.Detail += fmt.Sprintf("; its last report had %d failing checks", len(v.Failing))
			}
		default:
			v.Verdict = VerdictAsleep
			v.Detail = "no sync and no self-report for " + SelfReportFreshness.String()
			if len(v.Failing) > 0 {
				v.Detail += fmt.Sprintf("; its last report had %d failing checks", len(v.Failing))
			}
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Machine < out[j].Machine })
	return out
}

// quietFor is the age of the newer of the heartbeat and the self-report.
func quietFor(now, hb time.Time, hbOK bool, report time.Time) time.Duration {
	latest := report
	if hbOK && hb.After(latest) {
		latest = hb
	}
	return now.Sub(latest)
}

func parseDBTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{timeFmt, "2006-01-02 15:04:05.999999999", time.RFC3339} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func roundAge(d time.Duration) string { return d.Round(time.Minute).String() }

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
