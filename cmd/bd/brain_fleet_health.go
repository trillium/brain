package main

// Docker-style health states for 'brain stores doctor' and '--fleet'. Every
// store, every roster machine and the fleet as a whole gets one of:
//
//   healthy    nothing found
//   degraded   drift or warnings only; everything still reads
//   unhealthy  a store does not read or write, a fail finding (identity
//              mismatch, dead routed repo), the live host does not answer,
//              or the registry is inconsistent at FAIL level
//   unknown    the machine could not be checked: ssh refused or failed, the
//              per-machine time limit ran out, the installed brain cannot
//              audit, or the roster marks it deliberately unmonitored
//
// The fleet rollup is the worst state of its monitored machines and its
// fleet-wide findings, ranked healthy < degraded < unknown < unhealthy: a
// machine nobody could look at is not vouched for. An unmonitored machine is
// listed by name with state unknown but does not move the rollup; it is
// counted separately so it is never silently absent.

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/steveyegge/beads/internal/storeregistry"
)

// Health states.
const (
	healthHealthy   = "healthy"
	healthDegraded  = "degraded"
	healthUnknown   = "unknown"
	healthUnhealthy = "unhealthy"
)

func healthRank(s string) int {
	switch s {
	case healthDegraded:
		return 1
	case healthUnknown:
		return 2
	case healthUnhealthy:
		return 3
	default:
		return 0
	}
}

func worseHealth(a, b string) string {
	if healthRank(b) > healthRank(a) {
		return b
	}
	return a
}

// storeHealthView is one store's state on one machine.
type storeHealthView struct {
	Name    string   `json:"name"`
	State   string   `json:"state"`
	Reasons []string `json:"reasons,omitempty"`
}

// machineHealthView is one machine's state (a roster machine, or one that reported itself).
type machineHealthView struct {
	Name        string            `json:"name"`
	State       string            `json:"state"`
	Reasons     []string          `json:"reasons,omitempty"`
	Unmonitored bool              `json:"unmonitored,omitempty"`
	TimedOut    bool              `json:"timed_out,omitempty"`
	Millis      int64             `json:"ms,omitempty"`
	Stores      []storeHealthView `json:"stores,omitempty"`
}

// fleetHealthView is the fleet rollup.
type fleetHealthView struct {
	State    string              `json:"state"`
	Counts   map[string]int      `json:"counts"`
	Reasons  []string            `json:"reasons,omitempty"` // fleet-wide findings
	Machines []machineHealthView `json:"machines"`
}

// buildFleetHealth derives every state from the self-report, convergence and
// audit parts of a fleet report. It is pure.
func buildFleetHealth(rep *fleetReport) *fleetHealthView {
	h := &fleetHealthView{State: healthHealthy, Counts: map[string]int{}}
	byName := map[string]*machineHealthView{}
	var order []string
	machine := func(name string) *machineHealthView {
		if m, ok := byName[name]; ok {
			return m
		}
		m := &machineHealthView{Name: name, State: healthHealthy}
		byName[name] = m
		order = append(order, name)
		return m
	}
	raise := func(m *machineHealthView, state, reason string) {
		m.State = worseHealth(m.State, state)
		if reason != "" {
			m.Reasons = append(m.Reasons, reason)
		}
	}

	for _, r := range rep.Machines {
		m := machine(r.Name)
		m.Millis, m.TimedOut = r.Millis, m.TimedOut || r.TimedOut
		switch r.Verdict {
		case verdictUnmonitored:
			m.Unmonitored = true
			raise(m, healthUnknown, "unmonitored: "+r.Detail)
		case verdictUnreachable, verdictAsleepOK:
			raise(m, healthUnknown, "registry check: "+r.Detail)
		case verdictLagging, verdictDrifted:
			raise(m, healthDegraded, "registry "+r.Verdict+": "+r.Detail)
		}
	}
	for _, v := range rep.SelfReports {
		m := machine(v.Machine)
		switch v.Verdict {
		case storeregistry.VerdictFailing:
			raise(m, healthDegraded, "self-report: "+v.Detail)
		case storeregistry.VerdictSilent, storeregistry.VerdictAsleep:
			raise(m, healthUnknown, "self-report "+v.Verdict+": "+v.Detail)
		}
	}
	for _, p := range rep.Consistent {
		switch {
		case strings.HasPrefix(p, "FAIL "):
			h.State = worseHealth(h.State, healthUnhealthy)
			h.Reasons = append(h.Reasons, "registry: "+strings.TrimPrefix(p, "FAIL "))
		case strings.HasPrefix(p, "INFO "):
		default:
			h.State = worseHealth(h.State, healthDegraded)
			h.Reasons = append(h.Reasons, "registry: "+p)
		}
	}

	if a := rep.Audit; a != nil {
		for _, host := range a.Hosts {
			m := machine(host.Name)
			if host.Millis > m.Millis {
				m.Millis = host.Millis
			}
			m.TimedOut = m.TimedOut || host.TimedOut
			switch {
			case host.Unmonitored:
				if !m.Unmonitored {
					m.Unmonitored = true
					raise(m, healthUnknown, "unmonitored: "+host.Error)
				}
				continue
			case host.Audit == nil && host.TimedOut:
				raise(m, healthUnknown, fmt.Sprintf("audit timed out after %.1fs", float64(host.Millis)/1000))
				continue
			case host.Audit == nil && host.Reachable:
				raise(m, healthUnknown, "audit unavailable: "+host.Error)
				continue
			case host.Audit == nil:
				raise(m, healthUnknown, "unreachable: "+host.Error)
				continue
			}
			stores := map[string]*storeHealthView{}
			for _, s := range host.Audit.Stores {
				stores[s.Name] = &storeHealthView{Name: s.Name, State: healthHealthy}
			}
			storeFor := func(name string) *storeHealthView {
				if s, ok := stores[name]; ok {
					return s
				}
				s := &storeHealthView{Name: name, State: healthHealthy}
				stores[name] = s
				return s
			}
			for _, d := range host.Drift {
				state := healthDegraded
				if d.Severity == healthSeverityFail {
					state = healthUnhealthy
				}
				if d.Kind == driftUnreachable || d.Kind == driftAuditMissing {
					state = healthUnknown
				}
				reason := d.Kind + ": " + d.Detail
				switch {
				case d.Store != "":
					s := storeFor(d.Store)
					s.State = worseHealth(s.State, state)
					s.Reasons = append(s.Reasons, reason)
				case len(d.Subjects) > 0:
					for _, name := range d.Subjects {
						s := storeFor(name)
						s.State = worseHealth(s.State, state)
						s.Reasons = append(s.Reasons, reason)
					}
				}
				raise(m, state, reason)
			}
			for _, name := range sortedKeys(stores) {
				m.Stores = append(m.Stores, *stores[name])
			}
		}
		for _, d := range a.Drift {
			if d.Machine != "fleet" {
				continue
			}
			state := healthDegraded
			if d.Kind == driftLiveHost || d.Kind == driftNoLiveHost {
				state = healthUnhealthy
			}
			h.State = worseHealth(h.State, state)
			h.Reasons = append(h.Reasons, d.Kind+": "+d.Detail)
		}
	}

	for _, name := range order {
		m := byName[name]
		h.Machines = append(h.Machines, *m)
		if m.Unmonitored {
			h.Counts["unmonitored"]++
			continue
		}
		h.Counts[m.State]++
		h.State = worseHealth(h.State, m.State)
	}
	sort.SliceStable(h.Machines, func(i, j int) bool { return h.Machines[i].Name < h.Machines[j].Name })
	return h
}

// printFleetHealth renders the state block of the text report.
func printFleetHealth(w io.Writer, h *fleetHealthView) {
	if h == nil {
		return
	}
	_, _ = fmt.Fprintln(w)
	for _, m := range h.Machines {
		label := m.State
		if m.Unmonitored {
			label += " (unmonitored)"
		}
		bad := 0
		for _, s := range m.Stores {
			if s.State != healthHealthy {
				bad++
			}
		}
		line := fmt.Sprintf("HEALTH %-12s %s", m.Name, label)
		if len(m.Stores) > 0 {
			line += fmt.Sprintf("  stores %d/%d healthy", len(m.Stores)-bad, len(m.Stores))
		}
		_, _ = fmt.Fprintln(w, line)
		storeReasons := map[string]bool{}
		for _, s := range m.Stores {
			for _, r := range s.Reasons {
				storeReasons[r] = true
			}
			if s.State == healthHealthy {
				continue
			}
			_, _ = fmt.Fprintf(w, "       %-12s   %-9s %s: %s\n", "", s.State, s.Name, strings.Join(s.Reasons, "; "))
		}
		// The machine's own reasons (poller, bridge, pins, unreachable...),
		// once each; store reasons are already on their store's line.
		for _, r := range m.Reasons {
			if !storeReasons[r] {
				_, _ = fmt.Fprintf(w, "       %-12s   %s\n", "", r)
			}
		}
	}
	for _, r := range h.Reasons {
		_, _ = fmt.Fprintf(w, "HEALTH %-12s %s\n", "fleet", r)
	}
	var counts []string
	for _, k := range []string{healthHealthy, healthDegraded, healthUnknown, healthUnhealthy, "unmonitored"} {
		if n := h.Counts[k]; n > 0 {
			counts = append(counts, fmt.Sprintf("%d %s", n, k))
		}
	}
	_, _ = fmt.Fprintf(w, "FLEET HEALTH: %s (%s)\n", strings.ToUpper(h.State), strings.Join(counts, ", "))
}
