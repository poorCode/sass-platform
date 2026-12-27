package metering

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zeromicro/go-zero/core/logc"
)

// FallbackConfig configures the gateway-side delivery chain
// (docs/architecture/data-plane-gateway.md §6, ADR-0011):
//
//	XADD metering:events → on failure direct PG write (short retry) →
//	on PG failure local disk spool file + alert → compensation replay.
type FallbackConfig struct {
	// Primary is the fast path (typically *RedisEnqueuer). nil means XADD
	// always fails (useful in tests).
	Primary Enqueuer
	// DB is used for the direct PG write fallback. nil skips direct write.
	DB *sql.DB
	// SpoolDir is the local disk spool directory (emptyDir in k8s). Empty or
	// unwritable means the event cannot be spooled (an error is returned and
	// a signal emitted; the caller still never fails the request).
	SpoolDir string
	// Retries is the number of direct PG write attempts (default 2).
	Retries int
	// RetryBackoff is the delay between direct PG attempts (default 50ms).
	RetryBackoff time.Duration
	// Observer receives alerting/metric signals (optional).
	Observer Observer
	// Sleep is the backoff wait function (tests inject a no-op). nil uses
	// a context-aware timer.
	Sleep func(ctx context.Context, d time.Duration) error
}

// FallbackEnqueuer delivers a metering event through the full fallback chain:
// XADD → direct PG (short retry) → local disk spool + alert. Enqueue never
// panics and never returns an error that would matter to the request when the
// event was spooled; a returned error means the event could not be persisted
// anywhere (the gateway logs it and still completes the request).
type FallbackEnqueuer struct {
	cfg     FallbackConfig
	writer  *PGWriter
	spooler *spooler
}

// NewFallbackEnqueuer builds the fallback chain enqueuer.
func NewFallbackEnqueuer(cfg FallbackConfig) *FallbackEnqueuer {
	if cfg.Retries <= 0 {
		cfg.Retries = 2
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 50 * time.Millisecond
	}
	if cfg.Observer == nil {
		cfg.Observer = NoopObserver{}
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleepCtx
	}
	return &FallbackEnqueuer{
		cfg:     cfg,
		writer:  NewPGWriter(),
		spooler: &spooler{dir: cfg.SpoolDir},
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Enqueue implements Enqueuer. The chain is tried in order; every stage that
// fails emits a Signal and advances to the next. The returned error is
// non-nil only if the event could not be handed to any stage (including the
// spool); callers must treat metering as best-effort regardless.
func (e *FallbackEnqueuer) Enqueue(ctx context.Context, ev Event) error {
	ev = NormalizeEvent(ev)
	if e.cfg.Primary != nil {
		if err := e.cfg.Primary.Enqueue(ctx, ev); err == nil {
			return nil
		} else {
			e.observe(Signal{Kind: SignalXAddFailed, RequestID: ev.CallRecord.RequestID, Detail: err.Error()})
			logc.Errorw(ctx, "metering: XADD failed, falling back to direct PG write",
				logc.Field("request_id", ev.CallRecord.RequestID), logc.Field("error", err))
		}
	} else {
		e.observe(Signal{Kind: SignalXAddFailed, RequestID: ev.CallRecord.RequestID, Detail: "no stream enqueuer"})
	}

	if e.cfg.DB != nil {
		var lastErr error
		for attempt := 1; attempt <= e.cfg.Retries; attempt++ {
			res, err := e.writer.Write(ctx, e.cfg.DB, ev)
			if err == nil {
				e.observe(Signal{Kind: SignalPGDirectWrite, RequestID: ev.CallRecord.RequestID})
				if res.PayloadMismatch {
					e.observe(Signal{Kind: SignalPayloadMismatch, RequestID: ev.CallRecord.RequestID})
					logc.Errorw(ctx, "metering: duplicate request_id with different payload (direct write)",
						logc.Field("request_id", ev.CallRecord.RequestID))
				}
				return nil
			}
			lastErr = err
			if attempt < e.cfg.Retries {
				_ = e.cfg.Sleep(ctx, e.cfg.RetryBackoff)
			}
		}
		e.observe(Signal{Kind: SignalPGDirectFailed, RequestID: ev.CallRecord.RequestID, Detail: lastErr.Error()})
		logc.Errorw(ctx, "metering: direct PG write failed, spooling to disk",
			logc.Field("request_id", ev.CallRecord.RequestID), logc.Field("error", lastErr))
	}

	if err := e.spooler.write(ev); err != nil {
		logc.Errorw(ctx, "metering: spool write failed; event lost",
			logc.Field("request_id", ev.CallRecord.RequestID), logc.Field("error", err))
		return fmt.Errorf("metering: spool event %s: %w", ev.CallRecord.RequestID, err)
	}
	e.observe(Signal{Kind: SignalSpooled, RequestID: ev.CallRecord.RequestID, Count: int64(CountSpoolFiles(e.cfg.SpoolDir))})
	return nil
}

func (e *FallbackEnqueuer) observe(s Signal) {
	if s.Time.IsZero() {
		s.Time = time.Now().UTC()
	}
	e.cfg.Observer.Observe(s)
}

// spooler writes one JSON file per event atomically (write temp + rename).
type spooler struct {
	dir string
}

func (s *spooler) write(ev Event) error {
	if s.dir == "" {
		return errors.New("no spool directory configured")
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%d-%s.json", time.Now().UTC().UnixNano(), randomHex(8))
	tmp := filepath.Join(s.dir, "."+name+".tmp")
	final := filepath.Join(s.dir, name)
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// CountSpoolFiles returns the number of spool files awaiting replay in dir
// (the same filter Replay uses: non-hidden *.json files). A missing or
// unreadable directory counts as zero. The gateway uses it for the
// metering_spool_files gauge (observability.md §3.3/§4).
func CountSpoolFiles(dir string) int {
	if dir == "" {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") && !strings.HasPrefix(e.Name(), ".") {
			n++
		}
	}
	return n
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// SpoolReplayReport summarises one spool replay run.
type SpoolReplayReport struct {
	Replayed  int
	Duplicate int
	Failed    int
}

// SpoolReplayer replays local spool files into PG (idempotent by request_id)
// and removes each file after successful replay (table of dependency faults,
// testing-strategy §2.4: "补偿任务重放后 PG 有且仅有一条").
type SpoolReplayer struct {
	db       *sql.DB
	dir      string
	observer Observer
	writer   *PGWriter
}

// NewSpoolReplayer builds a replayer for dir. A nil observer or writer picks
// the no-op/standard implementation.
func NewSpoolReplayer(db *sql.DB, dir string, observer Observer, writer *PGWriter) *SpoolReplayer {
	if observer == nil {
		observer = NoopObserver{}
	}
	if writer == nil {
		writer = NewPGWriter()
	}
	return &SpoolReplayer{db: db, dir: dir, observer: observer, writer: writer}
}

// Replay replays every spooled event file once. Files are processed in name
// order (timestamp prefix). A file whose event can't be written to PG is kept
// for the next run and counted as Failed; the first error is returned after
// attempting all files.
func (r *SpoolReplayer) Replay(ctx context.Context) (SpoolReplayReport, error) {
	var rep SpoolReplayReport
	if r.dir == "" {
		return rep, nil
	}
	if r.db == nil {
		entries, _ := os.ReadDir(r.dir)
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".json") && !e.IsDir() {
				rep.Failed++
				r.observe(ctx, Signal{Kind: SignalReplayFailed, Detail: "no database"})
			}
		}
		if rep.Failed > 0 {
			return rep, errors.New("metering: spool replay requires a database")
		}
		return rep, nil
	}
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return rep, nil
		}
		return rep, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var firstErr error
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		path := filepath.Join(r.dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			rep.Failed++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		var ev Event
		if err := json.Unmarshal(data, &ev); err != nil {
			// Corrupt file: move aside so it does not block replay forever;
			// keep it for inspection.
			_ = os.Rename(path, path+".corrupt")
			rep.Failed++
			r.observe(ctx, Signal{Kind: SignalReplayFailed, RequestID: ev.CallRecord.RequestID, Detail: "corrupt spool file"})
			if firstErr == nil {
				firstErr = fmt.Errorf("metering: corrupt spool file %s: %w", name, err)
			}
			continue
		}
		res, err := r.writer.Write(ctx, r.db, ev)
		if err != nil {
			rep.Failed++
			r.observe(ctx, Signal{Kind: SignalReplayFailed, RequestID: ev.CallRecord.RequestID, Detail: err.Error()})
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if res.CallRecordInserted || res.UsageEventInserted {
			rep.Replayed++
			r.observe(ctx, Signal{Kind: SignalReplayed, RequestID: ev.CallRecord.RequestID})
		} else {
			// Already present (idempotent replay after a crash between
			// commit and file deletion).
			rep.Duplicate++
			r.observe(ctx, Signal{Kind: SignalDuplicate, RequestID: ev.CallRecord.RequestID})
		}
		if res.PayloadMismatch {
			r.observe(ctx, Signal{Kind: SignalPayloadMismatch, RequestID: ev.CallRecord.RequestID})
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			rep.Failed++
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return rep, firstErr
}

func (r *SpoolReplayer) observe(ctx context.Context, s Signal) {
	if s.Time.IsZero() {
		s.Time = time.Now().UTC()
	}
	r.observer.Observe(s)
	if s.Kind == SignalReplayFailed {
		logc.Errorw(ctx, "metering: spool replay failed", logc.Field("request_id", s.RequestID), logc.Field("detail", s.Detail))
	}
}

// NormalizeEvent applies the metering rules' invariants shared by both the
// gateway producer and the consumer (docs/data/metering-model.md §2-§4):
//   - CallRecord.TokenSnapshot mirrors the paired UsageEvent.
//   - An absent Status defaults to success.
//   - An event without a UsageEvent has Metered=false.
//   - the owning user id (personal API key calls) is mirrored between the
//     CallRecord and its UsageEvent.
//   - upstream_error is whitelisted + scrubbed; error_message is scrubbed.
func NormalizeEvent(ev Event) Event {
	cr := &ev.CallRecord
	if ev.UsageEvent != nil {
		ue := ev.UsageEvent
		if ue.Status == "" {
			ue.Status = StatusSuccess
		}
		cr.Metered = true
		cr.TokenSnapshot = &TokenSnapshot{
			InputTokens:     ue.InputTokens,
			OutputTokens:    ue.OutputTokens,
			CacheReadTokens: ue.CacheReadTokens,
			TotalTokens:     ue.TotalTokens,
			Estimated:       ue.Estimated,
		}
		if ue.EventTime.IsZero() {
			ue.EventTime = cr.RecordedAt
		}
		// Attribution: personal API key calls carry the owning user on both
		// records; mirror it when only one side has it (project key calls
		// leave both empty).
		if ue.UserID == "" && cr.UserID != "" {
			ue.UserID = cr.UserID
		}
		if cr.UserID == "" && ue.UserID != "" {
			cr.UserID = ue.UserID
		}
	} else {
		cr.Metered = false
		cr.TokenSnapshot = nil
	}
	if cr.ErrorMessage != nil {
		s := SanitizeText(*cr.ErrorMessage)
		cr.ErrorMessage = &s
	}
	if len(cr.UpstreamError) > 0 {
		sanitized, changed := SanitizeUpstreamError(cr.UpstreamError)
		if changed {
			cr.UpstreamError = sanitized
		}
	}
	return ev
}
