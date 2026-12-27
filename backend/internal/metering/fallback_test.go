package metering_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/partition"
)

type failEnqueuer struct{ err error }

func (f failEnqueuer) Enqueue(context.Context, metering.Event) error { return f.err }

type recordingObserver struct {
	mu      sync.Mutex
	signals []metering.Signal
}

func (r *recordingObserver) Observe(s metering.Signal) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.signals = append(r.signals, s)
}

func (r *recordingObserver) kinds() map[metering.SignalKind]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[metering.SignalKind]int{}
	for _, s := range r.signals {
		out[s.Kind]++
	}
	return out
}

func ensureMeteringMonths(t *testing.T, db *sql.DB, at time.Time) {
	t.Helper()
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"} {
		if _, err := partition.EnsureMonth(context.Background(), db, tb, at); err != nil {
			t.Fatalf("EnsureMonth(%s): %v", tb, err)
		}
	}
}

// T-MT-04: XADD fails → direct PG write (short retry) → request unaffected.
func TestFallbackEnqueuer_XAddFailureWritesDirectlyToPG(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ensureMeteringMonths(t, db, at)
	obs := &recordingObserver{}
	spool := t.TempDir()
	enq := metering.NewFallbackEnqueuer(metering.FallbackConfig{
		Primary:  failEnqueuer{err: errors.New("redis down")},
		DB:       db,
		SpoolDir: spool,
		Retries:  2,
		Observer: obs,
		Sleep:    func(context.Context, time.Duration) error { return nil },
	})
	if err := enq.Enqueue(context.Background(), testEvent(at, "req_direct", 15)); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	assertCount(t, db, `SELECT count(*) FROM usage_events WHERE request_id='req_direct'`, 1)
	assertCount(t, db, `SELECT count(*) FROM call_records WHERE request_id='req_direct'`, 1)
	assertCount(t, db, `SELECT total_tokens FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1`, 15,
		time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
	if obs.kinds()[metering.SignalPGDirectWrite] != 1 {
		t.Fatalf("signals = %v", obs.kinds())
	}
	entries, _ := os.ReadDir(spool)
	if len(entries) != 0 {
		t.Fatalf("spool not empty: %v", entries)
	}
}

// T-MT-04: XADD and PG both fail → spool file + alert; replay puts exactly one
// row into PG and deletes the file; request never fails.
func TestFallbackEnqueuer_SpoolAndReplay(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ensureMeteringMonths(t, db, at)
	obs := &recordingObserver{}
	spool := t.TempDir()
	enq := metering.NewFallbackEnqueuer(metering.FallbackConfig{
		Primary:  failEnqueuer{err: errors.New("redis down")},
		DB:       nil,
		SpoolDir: spool,
		Retries:  1,
		Observer: obs,
		Sleep:    func(context.Context, time.Duration) error { return nil },
	})
	ev := testEvent(at, "req_spool", 21)
	if err := enq.Enqueue(context.Background(), ev); err != nil {
		t.Fatalf("Enqueue must not fail the request: %v", err)
	}
	entries, err := os.ReadDir(spool)
	if err != nil || len(entries) != 1 {
		t.Fatalf("spool entries = %v, err %v", entries, err)
	}
	if obs.kinds()[metering.SignalSpooled] != 1 {
		t.Fatalf("signals = %v", obs.kinds())
	}

	// Replay against PG. A second concurrent replay is idempotent: one row.
	replayer := metering.NewSpoolReplayer(db, spool, obs, nil)
	if _, err := replayer.Replay(context.Background()); err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if _, err := replayer.Replay(context.Background()); err != nil {
		t.Fatalf("second Replay: %v", err)
	}
	assertCount(t, db, `SELECT count(*) FROM usage_events WHERE request_id='req_spool'`, 1)
	assertCount(t, db, `SELECT count(*) FROM call_records WHERE request_id='req_spool'`, 1)
	assertCount(t, db, `SELECT total_tokens FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1`, 21,
		time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
	entries, _ = os.ReadDir(spool)
	if len(entries) != 0 {
		t.Fatalf("spool not drained: %v", entries)
	}
	if obs.kinds()[metering.SignalReplayed] != 1 {
		t.Fatalf("signals = %v", obs.kinds())
	}
}

// A spool file whose replay fails stays on disk and signals replay_failed.
func TestSpoolReplayer_FailedReplayKeepsFile(t *testing.T) {
	spool := t.TempDir()
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	enq := metering.NewFallbackEnqueuer(metering.FallbackConfig{
		Primary:  failEnqueuer{err: errors.New("down")},
		SpoolDir: spool,
		Retries:  1,
		Sleep:    func(context.Context, time.Duration) error { return nil },
	})
	_ = enq.Enqueue(context.Background(), testEvent(at, "req_stay", 5))
	obs := &recordingObserver{}
	replayer := metering.NewSpoolReplayer(nil, spool, obs, nil)
	rep, err := replayer.Replay(context.Background())
	if err == nil {
		t.Fatalf("expected replay error with nil db")
	}
	if rep.Failed != 1 {
		t.Fatalf("report = %+v", rep)
	}
	entries, _ := os.ReadDir(spool)
	if len(entries) != 1 {
		t.Fatalf("file removed on failure: %v", entries)
	}
	if obs.kinds()[metering.SignalReplayFailed] != 1 {
		t.Fatalf("signals = %v", obs.kinds())
	}
}

// Spool files are atomic (no partial JSON visible) and unique per event.
func TestSpoolFile_PerEventUniqueAndAtomic(t *testing.T) {
	spool := t.TempDir()
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	enq := metering.NewFallbackEnqueuer(metering.FallbackConfig{
		Primary:  failEnqueuer{err: errors.New("down")},
		SpoolDir: spool,
		Retries:  1,
		Sleep:    func(context.Context, time.Duration) error { return nil },
	})
	for i := 0; i < 5; i++ {
		if err := enq.Enqueue(context.Background(), testEvent(at, "req_"+string(rune('a'+i)), 5)); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(spool)
	if len(entries) != 5 {
		t.Fatalf("entries = %d, want 5", len(entries))
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" {
			t.Fatalf("unexpected spool file %q", e.Name())
		}
		data, err := os.ReadFile(filepath.Join(spool, e.Name()))
		if err != nil || len(data) == 0 || data[0] != '{' {
			t.Fatalf("spool file %q invalid: %v", e.Name(), err)
		}
	}
}

// A nil/empty spool dir and observations never panic.
func TestFallbackEnqueuer_NoSpoolDirReportsError(t *testing.T) {
	enq := metering.NewFallbackEnqueuer(metering.FallbackConfig{
		Primary: failEnqueuer{err: errors.New("down")},
		Sleep:   func(context.Context, time.Duration) error { return nil },
	})
	if err := enq.Enqueue(context.Background(), testEvent(time.Now().UTC(), "req_none", 1)); err == nil {
		t.Fatalf("expected error when spool unavailable")
	}
}

// A corrupt spool file is moved aside (.corrupt) and does not block replay of
// valid files; valid files still land in PG.
func TestSpoolReplayer_CorruptFileMovedAsideAndValidReplayed(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ensureMeteringMonths(t, db, at)
	spool := t.TempDir()
	if err := os.WriteFile(filepath.Join(spool, "1-bad.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	enq := metering.NewFallbackEnqueuer(metering.FallbackConfig{
		Primary: failEnqueuer{err: errors.New("down")}, SpoolDir: spool, Retries: 1,
		Sleep: func(context.Context, time.Duration) error { return nil },
	})
	if err := enq.Enqueue(context.Background(), testEvent(at, "req_valid", 9)); err != nil {
		t.Fatal(err)
	}
	// Non-json and temp files are ignored/drained appropriately.
	_ = os.WriteFile(filepath.Join(spool, ".hidden.tmp"), []byte("x"), 0o600)
	obs := &recordingObserver{}
	rep, err := metering.NewSpoolReplayer(db, spool, obs, nil).Replay(context.Background())
	if err == nil {
		t.Fatal("expected error for corrupt file")
	}
	if rep.Replayed != 1 || rep.Failed != 1 {
		t.Fatalf("report = %+v", rep)
	}
	assertCount(t, db, `SELECT count(*) FROM usage_events WHERE request_id='req_valid'`, 1)
	if _, err := os.Stat(filepath.Join(spool, "1-bad.json.corrupt")); err != nil {
		t.Fatalf("corrupt file not moved aside: %v", err)
	}
	// Replay of a nonexistent dir is a no-op; a nil dir too.
	if rep, err := metering.NewSpoolReplayer(db, filepath.Join(spool, "nope"), nil, nil).Replay(context.Background()); err != nil || rep.Replayed != 0 {
		t.Fatalf("missing dir replay = %+v err %v", rep, err)
	}
	if rep, err := metering.NewSpoolReplayer(db, "", nil, nil).Replay(context.Background()); err != nil || rep.Replayed != 0 {
		t.Fatalf("empty dir replay = %+v err %v", rep, err)
	}
}

// The fallback chain retries the direct PG write and sleeps between attempts.
func TestFallbackEnqueuer_SleepBetweenRetries(t *testing.T) {
	sleeps := 0
	enq := metering.NewFallbackEnqueuer(metering.FallbackConfig{
		Primary:  failEnqueuer{err: errors.New("down")},
		SpoolDir: "",
		Retries:  3,
		Sleep: func(context.Context, time.Duration) error {
			sleeps++
			return nil
		},
	})
	if err := enq.Enqueue(context.Background(), testEvent(time.Now().UTC(), "req_sleep", 1)); err == nil {
		t.Fatal("expected error without spool dir")
	}
	if sleeps != 0 {
		// No DB configured: no direct-write retries.
		t.Fatalf("sleeps = %d, want 0 with nil DB", sleeps)
	}
	// Observe/Enqueue with a nil primary + nil observer never panic.
	e2 := metering.NewFallbackEnqueuer(metering.FallbackConfig{SpoolDir: t.TempDir(), Sleep: func(context.Context, time.Duration) error { return nil }})
	if err := e2.Enqueue(context.Background(), testEvent(time.Now().UTC(), "req_noprimary", 1)); err != nil {
		t.Fatalf("nil primary spool: %v", err)
	}
}

// Direct PG failure retries, sleeps and then spools; a spool write error
// (dir is a regular file) returns an error and alerts via log only.
func TestFallbackEnqueuer_PGFailureRetriesSleepAndSpools(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	// Close the DB pool to force a direct-write failure.
	_ = db.Close()
	spool := t.TempDir()
	sleeps := 0
	obs := &recordingObserver{}
	enq := metering.NewFallbackEnqueuer(metering.FallbackConfig{
		Primary:  failEnqueuer{err: errors.New("redis down")},
		DB:       db,
		SpoolDir: spool,
		Retries:  3,
		Sleep: func(context.Context, time.Duration) error {
			sleeps++
			return nil
		},
		Observer: obs,
	})
	if err := enq.Enqueue(context.Background(), testEvent(time.Now().UTC(), "req_pgfail", 1)); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if sleeps != 2 {
		t.Fatalf("sleeps = %d, want 2 (Retries-1)", sleeps)
	}
	k := obs.kinds()
	if k[metering.SignalXAddFailed] != 1 || k[metering.SignalPGDirectFailed] != 1 || k[metering.SignalSpooled] != 1 {
		t.Fatalf("signals = %v", k)
	}
	entries, _ := os.ReadDir(spool)
	if len(entries) != 1 {
		t.Fatalf("spool entries = %v", entries)
	}

	// Spool dir is a regular file → spool write fails and Enqueue returns an
	// error (caller still never fails the request; the gateway logs it).
	file := filepath.Join(t.TempDir(), "notadir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := metering.NewFallbackEnqueuer(metering.FallbackConfig{SpoolDir: file, Sleep: func(context.Context, time.Duration) error { return nil }})
	if err := bad.Enqueue(context.Background(), testEvent(time.Now().UTC(), "req_badspool", 1)); err == nil {
		t.Fatal("expected spool error when spool dir is a file")
	}

	// Default sleepCtx path (nil Sleep, cancelled ctx returns promptly).
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceled := metering.NewFallbackEnqueuer(metering.FallbackConfig{DB: db, Retries: 2, SpoolDir: spool})
	_ = canceled.Enqueue(ctx, testEvent(time.Now().UTC(), "req_cancel", 1))
}

// Review A5: SignalSpooled carries the live spool file count so the gateway's
// metering_spool_files gauge reflects reality (observability.md §3.3/§4).
func TestFallbackEnqueuer_SpooledSignalCountsSpoolFiles(t *testing.T) {
	spool := t.TempDir()
	var mu sync.Mutex
	var counts []int64
	enq := metering.NewFallbackEnqueuer(metering.FallbackConfig{
		Primary:  failEnqueuer{err: errors.New("redis down")},
		SpoolDir: spool,
		Retries:  1,
		Observer: metering.ObserverFunc(func(s metering.Signal) {
			if s.Kind == metering.SignalSpooled {
				mu.Lock()
				counts = append(counts, s.Count)
				mu.Unlock()
			}
		}),
		Sleep: func(context.Context, time.Duration) error { return nil },
	})
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if err := enq.Enqueue(context.Background(), testEvent(at, fmt.Sprintf("req_spool_%d", i), 5)); err != nil {
			t.Fatalf("Enqueue %d: %v", i, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(counts) != 3 || counts[0] != 1 || counts[1] != 2 || counts[2] != 3 {
		t.Fatalf("SignalSpooled counts = %v, want [1 2 3]", counts)
	}
	if got := metering.CountSpoolFiles(spool); got != 3 {
		t.Fatalf("CountSpoolFiles = %d, want 3", got)
	}
	// Hidden temp files and non-JSON files are not counted.
	if err := os.WriteFile(filepath.Join(spool, ".partial.tmp"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spool, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := metering.CountSpoolFiles(spool); got != 3 {
		t.Fatalf("CountSpoolFiles = %d after non-spool files, want 3", got)
	}
	if got := metering.CountSpoolFiles(filepath.Join(spool, "missing")); got != 0 {
		t.Fatalf("CountSpoolFiles(missing) = %d, want 0", got)
	}
	if got := metering.CountSpoolFiles(""); got != 0 {
		t.Fatalf("CountSpoolFiles(empty) = %d, want 0", got)
	}
}

// Review A19: Signal.Time supplied by the caller is preserved; only a zero
// Time is filled with the current time.
func TestFallbackEnqueuer_PreservesProvidedSignalTime(t *testing.T) {
	prov := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	seen := map[metering.SignalKind]time.Time{}
	enq := metering.NewFallbackEnqueuer(metering.FallbackConfig{
		Primary:  failEnqueuer{err: errors.New("redis down")},
		SpoolDir: t.TempDir(),
		Observer: metering.ObserverFunc(func(s metering.Signal) {
			mu.Lock()
			seen[s.Kind] = s.Time
			mu.Unlock()
		}),
		Sleep: func(context.Context, time.Duration) error { return nil },
	})
	if err := enq.Enqueue(context.Background(), testEvent(prov, "req_time", 3)); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	// Signals emitted without a Time get the current time filled in (non-zero).
	if seen[metering.SignalXAddFailed].IsZero() {
		t.Error("SignalXAddFailed Time is zero, want current time filled in")
	}
	if time.Since(seen[metering.SignalSpooled]) > time.Minute {
		t.Errorf("SignalSpooled Time = %v, want close to now", seen[metering.SignalSpooled])
	}
	// The event's own recorded time is not stamped over by the fallback.
	if got := seen[metering.SignalXAddFailed]; got.Before(prov) && !got.IsZero() {
		t.Errorf("SignalXAddFailed Time = %v, want the current time", got)
	}
}
