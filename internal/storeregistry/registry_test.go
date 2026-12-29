package storeregistry_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/storeregistry"
	"github.com/steveyegge/beads/internal/storeregistry/regtest"
)

var meta = storeregistry.Meta{Actor: "test", Machine: "mini0"}

func TestValidNameAndPath(t *testing.T) {
	for _, n := range []string{"task", "side-quests", "a_b", "x1"} {
		if !storeregistry.ValidName(n) {
			t.Errorf("%q should be valid", n)
		}
	}
	for _, n := range []string{"", "-a", "A", "a b", "a/b", "a.b", "a;rm", "$(x)", strings.Repeat("a", 65), "../x"} {
		if storeregistry.ValidName(n) {
			t.Errorf("%q should be invalid", n)
		}
	}
	for _, p := range []string{"data/task/.beads", "data/a-b/.beads"} {
		if err := storeregistry.ValidRelPath(p); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
	for _, p := range []string{"", "/etc/passwd", "~/x", "data/../x", "data//x", "data/x y", "data/$(id)", "data/`id`", "other/x", "data/a\"b", "data/a;b", "./data/x"} {
		if storeregistry.ValidRelPath(p) == nil {
			t.Errorf("%q should be refused", p)
		}
	}
}

func TestDigestStableAndSensitive(t *testing.T) {
	a, b := storeregistry.New("a"), storeregistry.New("b")
	d1 := storeregistry.Digest([]storeregistry.Entry{a, b})
	d2 := storeregistry.Digest([]storeregistry.Entry{b, a})
	if d1 != d2 || len(d1) != 64 {
		t.Fatalf("digest must be order independent and 64 hex: %s %s", d1, d2)
	}
	b2 := b
	b2.About = "line1\nline2|x"
	if storeregistry.Digest([]storeregistry.Entry{a, b2}) == d1 {
		t.Fatal("about must change the digest")
	}
	b3 := b
	b3.State = storeregistry.StateRemoved
	if storeregistry.Digest([]storeregistry.Entry{a, b3}) == d1 {
		t.Fatal("a tombstone must change the digest")
	}
	// Epoch bookkeeping fields are not part of the desired state.
	b4 := b
	b4.ChangedEpoch = 99
	if storeregistry.Digest([]storeregistry.Entry{a, b4}) != d1 {
		t.Fatal("changed_epoch must not change the digest")
	}
}

func TestEntryValidateRefusesPoisonedRows(t *testing.T) {
	e := storeregistry.New("ok")
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*storeregistry.Entry){
		"name":    func(e *storeregistry.Entry) { e.Name = "a;b" },
		"store":   func(e *storeregistry.Entry) { e.Store = "$(x)" },
		"path":    func(e *storeregistry.Entry) { e.RelPath = "data/../../x" },
		"kind":    func(e *storeregistry.Entry) { e.Kind = "evil" },
		"state":   func(e *storeregistry.Entry) { e.State = "" },
		"wrapper": func(e *storeregistry.Entry) { e.WrapperKind = "sh" },
	} {
		c := e
		mut(&c)
		if c.Validate() == nil {
			t.Errorf("%s: poisoned entry accepted", name)
		}
	}
}

func TestMutateLifecycleOnDolt(t *testing.T) {
	s := regtest.New(t)
	ctx := context.Background()

	if _, found, err := storeregistry.ReadState(ctx, s.DB); err != nil || found {
		t.Fatalf("fresh database: found=%v err=%v", found, err)
	}
	if es, err := storeregistry.ReadEntries(ctx, s.DB); err != nil || len(es) != 0 {
		t.Fatalf("fresh entries: %v %v", es, err)
	}

	res, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanCreate(storeregistry.New("recipes")))
	if err != nil || res.Epoch != 1 || !res.Changed {
		t.Fatalf("create: %+v %v", res, err)
	}
	// Idempotent re-create: no new epoch.
	res, err = storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanCreate(storeregistry.New("recipes")))
	if err != nil || res.Epoch != 1 || res.Changed {
		t.Fatalf("re-create must not move the epoch: %+v %v", res, err)
	}
	if _, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanRename("recipes", "meals", "data/meals/.beads", false)); err != nil {
		t.Fatal(err)
	}
	snap, found, err := storeregistry.ReadSnapshot(ctx, s.DB)
	if err != nil || !found {
		t.Fatalf("snapshot: %v %v", found, err)
	}
	if snap.State.Epoch != 2 {
		t.Fatalf("epoch = %d, want 2", snap.State.Epoch)
	}
	by := map[string]storeregistry.Entry{}
	for _, e := range snap.Entries {
		by[e.Name] = e
	}
	if by["recipes"].State != storeregistry.StateRemoved || by["meals"].State != storeregistry.StateActive {
		t.Fatalf("rename: %+v", by)
	}
	if by["meals"].Store != "recipes" {
		t.Fatalf("a renamed store keeps its canonical namespace: %+v", by["meals"])
	}
	if by["meals"].CreatedEpoch != 2 || by["recipes"].CreatedEpoch != 1 || by["recipes"].ChangedEpoch != 2 {
		t.Fatalf("epoch bookkeeping: %+v", by)
	}

	if _, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanAlias("meals", "food")); err != nil {
		t.Fatal(err)
	}
	if _, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanAbout("meals", "what we eat")); err != nil {
		t.Fatal(err)
	}
	if _, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanEditBack("meals", true)); err != nil {
		t.Fatal(err)
	}
	// Remove cascades to aliases and leaves tombstones.
	if _, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanRemove("meals")); err != nil {
		t.Fatal(err)
	}
	snap, _, err = storeregistry.ReadSnapshot(ctx, s.DB)
	if err != nil {
		t.Fatal(err)
	}
	if snap.State.Epoch != 6 || len(storeregistry.Active(snap.Entries)) != 0 || len(storeregistry.Removed(snap.Entries)) != 3 {
		t.Fatalf("after remove: epoch=%d entries=%+v", snap.State.Epoch, snap.Entries)
	}
	// Removing twice is refused, not silently accepted.
	if _, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanRemove("meals")); err == nil {
		t.Fatal("second remove must be refused")
	}

	log, err := storeregistry.ReadLog(ctx, s.DB, 50)
	if err != nil || len(log) < 6 {
		t.Fatalf("log: %v %v", log, err)
	}
	if log[len(log)-1].Epoch != 1 || log[len(log)-1].Op != storeregistry.OpCreate || log[len(log)-1].Machine != "mini0" {
		t.Fatalf("oldest log row: %+v", log[len(log)-1])
	}
}

func TestMutateRollsBackEverythingWhenInTxFails(t *testing.T) {
	s := regtest.New(t)
	ctx := context.Background()
	if _, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanCreate(storeregistry.New("keep"))); err != nil {
		t.Fatal(err)
	}
	m := meta
	m.InTx = func(ctx context.Context, tx storeregistry.DBTX) error {
		if _, err := tx.ExecContext(ctx, "REPLACE INTO brain_unified_config (`store`,`key`,value) VALUES ('doomed','issue_prefix','doomed')"); err != nil {
			return err
		}
		return errors.New("namespace seed refused")
	}
	if _, err := storeregistry.Mutate(ctx, s.DB, m, storeregistry.PlanCreate(storeregistry.New("doomed"))); err == nil {
		t.Fatal("expected the in-transaction failure")
	}
	st, _, _ := storeregistry.ReadState(ctx, s.DB)
	if st.Epoch != 1 {
		t.Fatalf("a failed create must not move the epoch, got %d", st.Epoch)
	}
	es, _ := storeregistry.ReadEntries(ctx, s.DB)
	if len(es) != 1 || es[0].Name != "keep" {
		t.Fatalf("entries: %+v", es)
	}
	var n int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM brain_unified_config WHERE `store`='doomed'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("the namespace seed must roll back with the registry write: n=%d err=%v", n, err)
	}
}

func TestConcurrentCreatorsEachGetOneEpochNoLostUpdate(t *testing.T) {
	s := regtest.New(t)
	ctx := context.Background()
	if _, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanCreate(storeregistry.New("seed"))); err != nil {
		t.Fatal(err)
	}
	const writers = 6
	var wg sync.WaitGroup
	epochs := make([]int64, writers)
	errs := make([]error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			db := s.Open(t)
			r, err := storeregistry.Mutate(ctx, db, storeregistry.Meta{Actor: "w", Machine: fmt.Sprintf("m%d", i)},
				storeregistry.PlanCreate(storeregistry.New(fmt.Sprintf("store%d", i))))
			epochs[i], errs[i] = r.Epoch, err
		}(i)
	}
	wg.Wait()
	seen := map[int64]bool{}
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("writer %d: %v", i, errs[i])
		}
		if seen[epochs[i]] {
			t.Fatalf("two writers got epoch %d: %v", epochs[i], epochs)
		}
		seen[epochs[i]] = true
	}
	snap, _, err := storeregistry.ReadSnapshot(ctx, s.DB)
	if err != nil {
		t.Fatal(err)
	}
	if snap.State.Epoch != writers+1 || len(snap.Entries) != writers+1 {
		t.Fatalf("lost update: epoch=%d entries=%d", snap.State.Epoch, len(snap.Entries))
	}
	log, _ := storeregistry.ReadLog(ctx, s.DB, 100)
	if len(log) != writers+1 {
		t.Fatalf("log rows = %d, want %d", len(log), writers+1)
	}
}

func TestSnapshotRefusesTornRead(t *testing.T) {
	s := regtest.New(t)
	ctx := context.Background()
	if _, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanCreate(storeregistry.New("a"))); err != nil {
		t.Fatal(err)
	}
	// A hand edit of the entries without the epoch moving.
	if _, err := s.DB.Exec("UPDATE brain_registry_entries SET about = 'sneaky' WHERE name = 'a'"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := storeregistry.ReadSnapshot(ctx, s.DB); !errors.Is(err, storeregistry.ErrTornRead) {
		t.Fatalf("want ErrTornRead, got %v", err)
	}
}

func TestBackfillIsIdempotentAndLeavesExistingRows(t *testing.T) {
	s := regtest.New(t)
	ctx := context.Background()
	a := storeregistry.New("a")
	a.About = "mine"
	if _, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanCreate(a)); err != nil {
		t.Fatal(err)
	}
	other := storeregistry.New("a")
	other.About = "theirs"
	b := storeregistry.New("b")
	r, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanBackfill([]storeregistry.Entry{other, b}))
	if err != nil || r.Epoch != 2 || len(r.Changes) != 1 {
		t.Fatalf("backfill: %+v %v", r, err)
	}
	r, err = storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanBackfill([]storeregistry.Entry{other, b}))
	if err != nil || r.Changed || r.Epoch != 2 {
		t.Fatalf("second backfill must be a no-op: %+v %v", r, err)
	}
	es, _ := storeregistry.ReadEntries(ctx, s.DB)
	if es[0].About != "mine" {
		t.Fatalf("backfill overwrote an existing row: %+v", es[0])
	}
}

func TestReportMachineDoesNotMoveEpoch(t *testing.T) {
	s := regtest.New(t)
	ctx := context.Background()
	if _, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanCreate(storeregistry.New("a"))); err != nil {
		t.Fatal(err)
	}
	st, _, _ := storeregistry.ReadState(ctx, s.DB)
	m := storeregistry.Machine{Machine: "mini1", Role: "direct", AppliedEpoch: 1, AppliedDigest: st.Digest, WrappersOK: 1}
	for i := 0; i < 2; i++ { // upsert
		if err := storeregistry.ReportMachine(ctx, s.DB, m, testNow()); err != nil {
			t.Fatal(err)
		}
	}
	ms, err := storeregistry.ReadMachines(ctx, s.DB)
	if err != nil || len(ms) != 1 || ms[0].Machine != "mini1" || ms[0].AppliedEpoch != 1 {
		t.Fatalf("machines: %+v %v", ms, err)
	}
	after, _, _ := storeregistry.ReadState(ctx, s.DB)
	if after.Epoch != st.Epoch {
		t.Fatalf("a machine report moved the epoch: %d -> %d", st.Epoch, after.Epoch)
	}
}

func TestEpochReadIsCheap(t *testing.T) {
	s := regtest.New(t)
	ctx := context.Background()
	if _, err := storeregistry.Mutate(ctx, s.DB, meta, storeregistry.PlanCreate(storeregistry.New("a"))); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := storeregistry.ReadEpoch(ctx, s.DB); err != nil { // warm the connection
		t.Fatal(err)
	}
	r := testing.Benchmark(func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, _, _, err := storeregistry.ReadEpoch(ctx, s.DB); err != nil {
				b.Fatal(err)
			}
		}
	})
	per := r.NsPerOp()
	t.Logf("ride-along epoch read: %.2f ms/op over %d iterations", float64(per)/1e6, r.N)
	if per > 10_000_000 { // 10ms, generous for a loaded CI box; measured ~0.3ms
		t.Fatalf("the epoch read costs %d ns/op, want well under 10ms", per)
	}
}

func TestRolloutRecord_UpsertKeepsEarlierVerifiedTimeAndIsIndependentOfTheMachineReports(t *testing.T) {
	srv := regtest.New(t)
	ctx := context.Background()
	db := srv.DB
	at := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)

	if rows, err := storeregistry.ReadRollouts(ctx, db); err != nil || len(rows) != 0 {
		t.Fatalf("a database that never saw a rollout reads as empty: %v %v", rows, err)
	}
	ok := storeregistry.Rollout{Machine: "mini1", Role: "direct", BdVersion: "1.1.0 (aaa)", PinState: "ok", PinWant: "1.1.0 (aaa)",
		BinaryPath: "/h/.local/bin/bd.real", PreviousBinary: "/h/.local/bin/bd.pre-bbb", Epoch: 42, Outcome: storeregistry.RolloutVerified,
		Step: "prove", Detail: "ok", Actor: "rollout:t", VerifiedAt: "2026-10-22 12:00:00"}
	if err := storeregistry.ReportRollout(ctx, db, ok, at); err != nil {
		t.Fatal(err)
	}
	// a later failed run does not erase when the machine was last proved
	failed := storeregistry.Rollout{Machine: "mini1", Role: "direct", BdVersion: "1.1.0 (aaa)", PinState: "stale", PinWant: "old", Epoch: 43,
		Outcome: storeregistry.RolloutRefused, Step: "pin", Detail: "pin wants old", Actor: "rollout:t"}
	if err := storeregistry.ReportRollout(ctx, db, failed, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	// the machine's own sync report REPLACEs its row in brain_registry_machines and must not touch the rollout record
	if err := storeregistry.ReportMachine(ctx, db, storeregistry.Machine{Machine: "mini1", Role: "direct", AppliedEpoch: 43, AppliedDigest: "d", BdVersion: "x"}, at); err != nil {
		t.Fatal(err)
	}
	rows, err := storeregistry.ReadRollouts(ctx, db)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %v, err = %v", rows, err)
	}
	got := rows[0]
	if got.Outcome != storeregistry.RolloutRefused || got.PinState != "stale" || got.Epoch != 43 ||
		got.VerifiedAt != "2026-10-22 12:00:00" || got.PreviousBinary != "/h/.local/bin/bd.pre-bbb" || got.UpdatedAt == "" {
		t.Fatalf("record = %+v", got)
	}
}

func TestCheckRecord_RoundTripKeepsFirstFailureClearsOnPassAndDropsVanishedRows(t *testing.T) {
	srv := regtest.New(t)
	ctx := context.Background()
	db := srv.DB
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	const build = "bd version 1.3.4 (dev: d276bd216)"

	if rows, err := storeregistry.ReadChecks(ctx, db); err != nil || len(rows) != 0 {
		t.Fatalf("a database that never saw a check reads as empty: %v %v", rows, err)
	}
	run1 := []storeregistry.Check{
		{Check: "wrapper", Store: "task", Status: "ok", Message: "wrapper present"},
		{Check: "agent-path", Store: "agent-process-ab12cd34", Status: "fail", Message: "task resolves to /opt/homebrew/bin/task", Fix: "put ~/.local/bin first"},
		{Check: "registry", Status: "ok", Message: "stores.yaml present"},
	}
	if err := storeregistry.ReportChecks(ctx, db, "m2mini0", build, run1, t0); err != nil {
		t.Fatal(err)
	}
	// another machine's rows are never touched by m2mini0's report
	if err := storeregistry.ReportChecks(ctx, db, "mini0", build, []storeregistry.Check{{Check: "registry", Status: "ok", Message: "ok"}}, t0); err != nil {
		t.Fatal(err)
	}
	rows, err := storeregistry.ReadChecks(ctx, db)
	if err != nil || len(rows) != 4 {
		t.Fatalf("rows = %+v, err = %v", rows, err)
	}
	var failing storeregistry.Check
	for _, r := range rows {
		if r.Machine == "m2mini0" && r.Check == "agent-path" {
			failing = r
		}
	}
	if failing.Status != "fail" || failing.Fix != "put ~/.local/bin first" || failing.Build != build ||
		failing.FirstFailedAt != "2026-12-09 10:00:00" || failing.LastCheckedAt != "2026-12-09 10:00:00" {
		t.Fatalf("failing row = %+v", failing)
	}

	// An hour later the same check still fails (first failure kept), the wrapper
	// row's store was removed (row dropped) and the registry row passes.
	run2 := []storeregistry.Check{
		{Check: "agent-path", Store: "agent-process-ab12cd34", Status: "fail", Message: "still", Fix: "f"},
		{Check: "registry", Status: "ok", Message: "ok"},
	}
	if err := storeregistry.ReportChecks(ctx, db, "m2mini0", build, run2, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	rows, _ = storeregistry.ReadChecks(ctx, db)
	if len(rows) != 3 {
		t.Fatalf("a row the run no longer produces must be deleted: %+v", rows)
	}
	for _, r := range rows {
		if r.Machine == "m2mini0" && r.Check == "agent-path" && (r.FirstFailedAt != "2026-12-09 10:00:00" || r.LastCheckedAt != "2026-12-09 11:00:00" || r.Message != "still") {
			t.Fatalf("a repeated failure keeps its first_failed_at: %+v", r)
		}
	}

	// A pass clears first_failed_at and stays as an ok row; a later failure starts a new streak.
	run3 := []storeregistry.Check{{Check: "agent-path", Store: "agent-process-ab12cd34", Status: "ok", Message: "fine"}}
	if err := storeregistry.ReportChecks(ctx, db, "m2mini0", build, run3, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	rows, _ = storeregistry.ReadChecks(ctx, db)
	for _, r := range rows {
		if r.Machine == "m2mini0" && (r.Status != "ok" || r.FirstFailedAt != "") {
			t.Fatalf("a passing row stays as ok with no first failure: %+v", r)
		}
	}
	run4 := []storeregistry.Check{{Check: "agent-path", Store: "agent-process-ab12cd34", Status: "fail", Message: "again"}}
	if err := storeregistry.ReportChecks(ctx, db, "m2mini0", build, run4, t0.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	rows, _ = storeregistry.ReadChecks(ctx, db)
	for _, r := range rows {
		if r.Machine == "m2mini0" && r.FirstFailedAt != "2026-12-09 13:00:00" {
			t.Fatalf("a new failure after a pass starts a new streak: %+v", r)
		}
	}

	if err := storeregistry.ReportChecks(ctx, db, "m2mini0", build, []storeregistry.Check{{Check: "x", Status: "maybe"}}, t0); err == nil {
		t.Fatal("an unknown status must be refused")
	}
	if err := storeregistry.ReportChecks(ctx, db, "Bad Name", build, nil, t0); err == nil {
		t.Fatal("an invalid machine name must be refused")
	}
}

func TestRetireMachine_HidesItFromVerdictsAndNextSyncClearsTheMark(t *testing.T) {
	srv := regtest.New(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	if err := storeregistry.RetireMachine(ctx, srv.DB, "ghost"); err == nil {
		t.Fatal("retiring a machine that never reported must fail")
	}
	if err := storeregistry.ReportMachine(ctx, srv.DB, storeregistry.Machine{Machine: "mini2", Role: "direct", AppliedEpoch: 1, AppliedDigest: "d", BdVersion: "1.3.4 (dev: abc)"}, at); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // retiring twice is not an error
		if err := storeregistry.RetireMachine(ctx, srv.DB, "mini2"); err != nil {
			t.Fatal(err)
		}
	}
	ms, _ := storeregistry.ReadMachines(ctx, srv.DB)
	if len(ms) != 1 || !ms[0].Retired || ms[0].BdVersion != "1.3.4 (dev: abc)" {
		t.Fatalf("machines = %+v", ms)
	}
	if v := storeregistry.FleetVerdicts(ms, nil, at); len(v) != 0 {
		t.Fatalf("a retired machine has no verdict: %+v", v)
	}
	if err := storeregistry.ReportMachine(ctx, srv.DB, storeregistry.Machine{Machine: "mini2", Role: "direct", AppliedEpoch: 2, AppliedDigest: "d"}, at); err != nil {
		t.Fatal(err)
	}
	ms, _ = storeregistry.ReadMachines(ctx, srv.DB)
	if ms[0].Retired {
		t.Fatal("a machine that syncs again is not retired")
	}
}

func TestFleetVerdicts_FromRecordedRows(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	at := func(ago time.Duration) string { return now.Add(-ago).Format("2006-01-02 15:04:05") }
	machine := func(name string, heartbeatAgo time.Duration) storeregistry.Machine {
		return storeregistry.Machine{Machine: name, CheckedAt: at(heartbeatAgo), BdVersion: "1.3.4"}
	}
	ok := func(m string, ago time.Duration) storeregistry.Check {
		return storeregistry.Check{Machine: m, Check: "registry", Status: "ok", LastCheckedAt: at(ago), Build: "bd version 1.3.4 (dev: aaa)"}
	}
	bad := func(m string, ago time.Duration, check, store, fix string) storeregistry.Check {
		return storeregistry.Check{Machine: m, Check: check, Store: store, Status: "fail", Message: check + " failed", Fix: fix, LastCheckedAt: at(ago)}
	}
	retired := machine("old", 10*time.Minute)
	retired.Retired = true
	machines := []storeregistry.Machine{
		machine("good", 3*time.Minute),
		machine("broken", 3*time.Minute),
		machine("nojob", 4*time.Minute),
		machine("jobstopped", 4*time.Minute),
		machine("lid", 6*time.Hour),
		machine("stopped", 30*time.Hour), // neither a sync nor a report for over a day
		machine("stoppedreport", 40*time.Hour),
		machine("fresher", 30*time.Hour),
		machine("hbonly", 10*time.Hour),  // heartbeat newer than any report, none ever: quiet under a day
		machine("selfonly", 5*time.Hour), // old heartbeat, fresh self-report: it is awake
		machine("hbunder", 20*time.Hour), // heartbeat under a day, report over a day old: still asleep
		machine("under", 23*time.Hour),   // just under the 24h limit
		machine("over", 25*time.Hour),    // just over the 24h limit
		retired,
	}
	checks := []storeregistry.Check{
		ok("good", 20*time.Minute), ok("good", 20*time.Minute),
		ok("broken", 10*time.Minute), bad("broken", 10*time.Minute, "agent-path", "agent-process-1", "fix one"), bad("broken", 10*time.Minute, "wrapper", "task", "fix two"),
		ok("jobstopped", 3*time.Hour),
		ok("lid", 7*time.Hour), bad("lid", 7*time.Hour, "wrapper", "task", "x"),
		ok("stopped", 31*time.Hour),
		ok("stoppedreport", 50*time.Hour),
		ok("fresher", 3*time.Hour), // old heartbeat, report 3h: still under the limit, not fresh
		ok("selfonly", 1*time.Hour),
		ok("hbunder", 30*time.Hour),
		ok("under", 23*time.Hour),
		ok("over", 25*time.Hour),
		ok("old", time.Minute),
	}
	got := map[string]storeregistry.FleetVerdict{}
	for _, v := range storeregistry.FleetVerdicts(machines, checks, now) {
		got[v.Machine] = v
	}
	want := map[string]string{"good": "verified", "broken": "failing", "nojob": "silent", "jobstopped": "silent", "lid": "asleep", "stopped": "silent", "stoppedreport": "silent", "fresher": "asleep", "hbonly": "asleep", "selfonly": "verified", "hbunder": "asleep", "under": "asleep", "over": "silent"}
	if len(got) != len(want) {
		t.Fatalf("verdicts = %+v", got)
	}
	for m, w := range want {
		if got[m].Verdict != w {
			t.Errorf("%s: verdict %q, want %q (%s)", m, got[m].Verdict, w, got[m].Detail)
		}
	}
	if f := got["broken"].Failing; len(f) != 2 || f[0].Fix != "fix one" || f[1].Fix != "fix two" {
		t.Errorf("a failing machine lists each failing check with its fix: %+v", f)
	}
	if !strings.Contains(got["nojob"].Detail, "never self-reported") || !strings.Contains(got["jobstopped"].Detail, "3h0m0s old") {
		t.Errorf("silent details must tell never from stale: %q / %q", got["nojob"].Detail, got["jobstopped"].Detail)
	}
	if got["good"].Build != "bd version 1.3.4 (dev: aaa)" {
		t.Errorf("verdict carries the reported build: %q", got["good"].Build)
	}
	if !strings.Contains(got["stopped"].Detail, "over 24h") {
		t.Errorf("a machine quiet past the limit says why: %q", got["stopped"].Detail)
	}
	if !strings.Contains(got["lid"].Detail, "1 failing") {
		t.Errorf("an asleep machine still says what its last report held: %q", got["lid"].Detail)
	}
}
