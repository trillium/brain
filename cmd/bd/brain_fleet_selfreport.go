package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/steveyegge/beads/internal/storeregistry"
)

// The self-report half of 'brain stores doctor --fleet': what every machine
// wrote about itself ('brain stores verify-host --report', run hourly by the
// com.brain.host-check launch agent), read from the shared database with no
// ssh. The ssh audit that follows is extra depth, not the source of this view.

// fleetNow is the clock the verdicts are judged against. Tests replace it.
var fleetNow = time.Now

// readSelfReports judges every non-retired machine from the database.
func readSelfReports(ctx context.Context, src registrySource) ([]storeregistry.FleetVerdict, error) {
	machines, err := src.Machines(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the machine reports: %w", err)
	}
	checks, err := src.Checks(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the self-reports: %w", err)
	}
	return storeregistry.FleetVerdicts(machines, checks, fleetNow().UTC()), nil
}

// selfReportsClean is false when a machine fails a check or stopped
// reporting. An asleep machine is not drift: it is not running anything.
func selfReportsClean(vs []storeregistry.FleetVerdict) bool {
	for _, v := range vs {
		if v.Verdict == storeregistry.VerdictFailing || v.Verdict == storeregistry.VerdictSilent {
			return false
		}
	}
	return true
}

// selfReportMachines names the machines that fail or went silent.
func selfReportMachines(vs []storeregistry.FleetVerdict) []string {
	var out []string
	for _, v := range vs {
		if v.Verdict == storeregistry.VerdictFailing || v.Verdict == storeregistry.VerdictSilent {
			out = append(out, v.Machine)
		}
	}
	return out
}

func printSelfReports(w io.Writer, vs []storeregistry.FleetVerdict) {
	fmt.Fprintln(w, "SELF-REPORT (each machine's own hourly check, read from the shared database)")
	if len(vs) == 0 {
		fmt.Fprintln(w, "  no machine has reported to this database")
		return
	}
	for _, v := range vs {
		build := ""
		if v.Build != "" {
			build = " [" + strings.TrimPrefix(v.Build, "bd version ") + "]"
		}
		fmt.Fprintf(w, "%-12s %-9s %s%s\n", v.Machine, strings.ToUpper(v.Verdict), v.Detail, build)
		for _, c := range v.Failing {
			where := c.Check
			if c.Store != "" {
				where += " " + c.Store
			}
			fmt.Fprintf(w, "%-12s   FAIL %s: %s\n", "", where, c.Message)
			if c.Fix != "" {
				fmt.Fprintf(w, "%-12s        fix: %s\n", "", c.Fix)
			}
		}
	}
}
