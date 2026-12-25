package metering_test

import (
	"context"
	"database/sql"
	"errors"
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
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates"} {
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
