package usage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/timeparams"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/zeromicro/go-zero/core/logx"
)

// Export job statuses (usage_exports.status).
const (
	ExportPending   = "pending"
	ExportRunning   = "running"
	ExportCompleted = "completed"
	ExportFailed    = "failed"
	ExportExpired   = "expired"
)

// Export filter granularity values.
const (
	exportGranularityHour = "hour"
	exportGranularityDay  = "day"
)

// ExportJob is one asynchronous CSV export job (POST /usage/exports,
// GET /usage/exports/:id).
type ExportJob struct {
	ID          string
	Status      string
	DownloadURL *string
	RowCount    *int64
	Error       *string
	CreatedAt   time.Time
	CompletedAt *time.Time
}

// CreateExportInput is the input of CreateExport.
type CreateExportInput struct {
	Granularity string
	Project     string
	Key         string
	Model       string
	From        string
	To          string
}

// ExportFile is the completed CSV file returned by DownloadExport. Data holds
// the CSV bytes read from PostgreSQL (usage_exports.file_data) so any replica
// can serve the download; Path is only set for legacy rows written before
// migration 000008 stored bytes in PG (same-pod fallback).
type ExportFile struct {
	Data     []byte
	Path     string
	Filename string
}

type exportFilter struct {
	granularity string
	project     string
	key         string
	modelID     string
	from        time.Time
	to          time.Time
}

// CreateExport validates the filter, enforces the row cap, persists a pending
// export job and schedules its asynchronous generation.
func (s *Service) CreateExport(ctx context.Context, sess *auth.Session, in CreateExportInput) (*ExportJob, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	gran := in.Granularity
	if gran == "" {
		gran = DefaultGranularity
	}
	if gran != exportGranularityHour && gran != exportGranularityDay {
		return nil, apperror.ValidationFailed("granularity", "granularity must be hour or day")
	}
	if in.From == "" {
		return nil, apperror.ValidationFailed("from", "from is required")
	}
	if in.To == "" {
		return nil, apperror.ValidationFailed("to", "to is required")
	}
	from, err := timeparams.ParseUTC("from", in.From)
	if err != nil {
		return nil, err
	}
	to, err := timeparams.ParseUTC("to", in.To)
	if err != nil {
		return nil, err
	}
	if err := timeparams.ValidateRange(from, to, MaxRangeDays); err != nil {
		return nil, err
	}
	modelID, err := resolveModel(ctx, s.db, in.Model)
	if err != nil {
		return nil, err
	}
	// Row cap check (stops scanning at cap+1 rows).
	var matched int64
	err = s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM (
			SELECT 1 FROM usage_events
			WHERE org_id = $1 AND event_time >= $2 AND event_time < $3
			  AND ($4 = '' OR project_id = $4) AND ($5 = '' OR api_key_id = $5) AND ($6 = '' OR model_id = $6)
			LIMIT $7
		) t`, scope.OrgID(), from, to, in.Project, in.Key, modelID, s.cfg.ExportMaxRows+1).Scan(&matched)
	if err != nil {
		return nil, fmt.Errorf("usage: export count: %w", err)
	}
	if matched > s.cfg.ExportMaxRows {
		return nil, apperror.ValidationFailed("to", fmt.Sprintf("export exceeds %d rows; narrow the time range", s.cfg.ExportMaxRows))
	}

	now := s.clk.Now().UTC()
	id := ids.Real("exp_")
	expiresAt := now.Add(ExportTTL)
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO usage_exports (id, org_id, created_by, status, granularity, project_id, api_key_id, model, from_ts, to_ts, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		id, scope.OrgID(), sess.UserID, ExportPending, gran,
		nullableString(in.Project), nullableString(in.Key), nullableString(modelID),
		from, to, now, expiresAt); err != nil {
		return nil, fmt.Errorf("usage: insert export: %w", err)
	}
	s.enqueueExport(id)
	return &ExportJob{ID: id, Status: ExportPending, CreatedAt: now}, nil
}

// GetExport returns one export job of the session's org. Cross-org ids are
// 404 not_found (T-ISO-01).
func (s *Service) GetExport(ctx context.Context, sess *auth.Session, id string) (*ExportJob, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	return s.loadExport(ctx, scope.OrgID(), id)
}

func (s *Service) loadExport(ctx context.Context, orgID, id string) (*ExportJob, error) {
	if !strings.HasPrefix(id, "exp_") {
		return nil, apperror.NotFound()
	}
	var job ExportJob
	var status string
	var rowCount sql.NullInt64
	var errMsg sql.NullString
	var completedAt sql.NullTime
	var expiresAt time.Time
	err := s.db.QueryRowContext(ctx, `
		SELECT id, status, row_count, error, created_at, completed_at, expires_at
		FROM usage_exports WHERE org_id = $1 AND id = $2`, orgID, id).
		Scan(&job.ID, &status, &rowCount, &errMsg, &job.CreatedAt, &completedAt, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("usage: load export: %w", err)
	}
	job.Status = status
	if rowCount.Valid {
		v := rowCount.Int64
		job.RowCount = &v
	}
	if errMsg.Valid {
		v := errMsg.String
		job.Error = &v
	}
	if completedAt.Valid {
		t := completedAt.Time
		job.CompletedAt = &t
	}
	if status == ExportCompleted {
		if !s.clk.Now().UTC().Before(expiresAt) {
			job.Status = ExportExpired
		} else {
			u := "/console/api/usage/exports/" + id + "/download"
			job.DownloadURL = &u
		}
	}
	return &job, nil
}

// DownloadExport resolves the completed CSV file of an export job, verifying
// it belongs to the session's org, is completed and not expired.
func (s *Service) DownloadExport(ctx context.Context, sess *auth.Session, id string) (*ExportFile, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	job, err := s.loadExport(ctx, scope.OrgID(), id)
	if err != nil {
		return nil, err
	}
	switch job.Status {
	case ExportCompleted:
	case ExportExpired:
		return nil, apperror.NotFound()
	default:
		return nil, apperror.Conflict("The export is not ready yet.")
	}
	var data []byte
	var filePath string
	if err := s.db.QueryRowContext(ctx, `SELECT file_data, coalesce(file_path, '') FROM usage_exports WHERE org_id = $1 AND id = $2`, scope.OrgID(), id).Scan(&data, &filePath); err != nil {
		return nil, fmt.Errorf("usage: load export file: %w", err)
	}
	if len(data) > 0 {
		return &ExportFile{Data: data, Filename: id + ".csv"}, nil
	}
	// Legacy rows completed before file_data existed: fall back to a local
	// file on this pod when present (best effort; new exports always store
	// bytes in PG).
	if filePath == "" {
		return nil, apperror.NotFound()
	}
	if _, err := os.Stat(filePath); err != nil {
		return nil, apperror.NotFound()
	}
	return &ExportFile{Path: filePath, Filename: id + ".csv"}, nil
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ---------------------------------------------------------------------------
// Async worker
// ---------------------------------------------------------------------------

// Start launches the export worker loop and recovers jobs left behind by a
// previous process (pending rows and stale running rows). It is safe to call
// multiple times and is called at server startup by svc.NewServiceContext so
// pending jobs are recovered on restart even before the next export request.
func (s *Service) Start() {
	s.ensureWorker()
}

func (s *Service) ensureWorker() {
	s.workerOnce.Do(func() {
		s.workerCh = make(chan string, 64)
		go s.workerLoop()
		go s.recoverPending()
	})
}

// enqueueExport schedules an export job for background generation. The worker
// goroutine is started lazily on first use. A full queue falls back to running
// the job in its own goroutine so a submission is never lost.
func (s *Service) enqueueExport(id string) {
	s.ensureWorker()
	select {
	case s.workerCh <- id:
	default:
		go s.runExport(id)
	}
}

func (s *Service) workerLoop() {
	for id := range s.workerCh {
		s.runExport(id)
	}
}

// RecoverPending resets stale `running` jobs (a replica crashed mid-generation;
// older than ExportStaleAfter) back to `pending` and re-schedules pending jobs
// left behind by a previous process. A job is claimed atomically when the
// worker picks it up so two replicas never generate the same row twice.
func (s *Service) RecoverPending() {
	s.ensureWorker()
	s.recoverPending()
}

func (s *Service) recoverPending() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	staleCutoff := s.clk.Now().UTC().Add(-ExportStaleAfter)
	if _, err := s.db.ExecContext(ctx, `
		UPDATE usage_exports SET status = $1, started_at = NULL
		WHERE status = $2 AND started_at IS NOT NULL AND started_at < $3`,
		ExportPending, ExportRunning, staleCutoff); err != nil {
		logx.WithContext(ctx).Errorf("usage export: reset stale running jobs: %v", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM usage_exports WHERE status = $1 ORDER BY created_at ASC LIMIT 100`, ExportPending)
	if err != nil {
		return
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			continue
		}
		ids = append(ids, id)
	}
	for _, id := range ids {
		select {
		case s.workerCh <- id:
		default:
			return
		}
	}
}

// runExport generates the CSV for one job. Errors are recorded on the job row
// (status failed + error); the job never panics the process.
func (s *Service) runExport(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	log := logx.WithContext(ctx)
	// Atomic claim: only one replica can move the row pending → running.
	var claimed string
	if err := s.db.QueryRowContext(ctx, `UPDATE usage_exports SET status = $1, started_at = now() WHERE id = $2 AND status = $3 RETURNING id`, ExportRunning, id, ExportPending).Scan(&claimed); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Errorf("usage export %s: claim: %v", id, err)
		}
		return
	}
	var orgID, gran, project, key, modelID string
	var from, to time.Time
	err := s.db.QueryRowContext(ctx, `
		SELECT org_id, granularity, coalesce(project_id, ''), coalesce(api_key_id, ''), coalesce(model, ''), from_ts, to_ts
		FROM usage_exports WHERE id = $1`, id).Scan(&orgID, &gran, &project, &key, &modelID, &from, &to)
	if err != nil {
		s.failExport(ctx, id, "export job disappeared")
		return
	}
	rowCount, data, err := s.buildExportCSV(ctx, orgID, exportFilter{
		granularity: gran, project: project, key: key, modelID: modelID, from: from, to: to,
	})
	if err != nil {
		log.Errorf("usage export %s: generate: %v", id, err)
		s.failExport(ctx, id, "export generation failed")
		return
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE usage_exports SET status = $1, row_count = $2, file_data = $3, file_path = NULL, completed_at = now(), error = NULL
		WHERE id = $4`, ExportCompleted, rowCount, data, id); err != nil {
		log.Errorf("usage export %s: mark completed: %v", id, err)
	}
}

func (s *Service) failExport(ctx context.Context, id, msg string) {
	if _, err := s.db.ExecContext(ctx, `UPDATE usage_exports SET status = $1, error = $2, completed_at = now() WHERE id = $3`, ExportFailed, msg, id); err != nil {
		logx.WithContext(ctx).Errorf("usage export %s: mark failed: %v", id, err)
	}
}

// exportHeader is the CSV header (UsageEvent-level detail, metering §8).
var exportHeader = []string{
	"request_id", "event_time", "granularity",
	"project_id", "api_key_id", "model_id", "model_name",
	"input_tokens", "output_tokens", "cache_read_tokens", "total_tokens",
	"estimated", "status",
}

// buildExportCSV renders the UsageEvent-level CSV rows in memory (stored in
// usage_exports.file_data by runExport) and enforces the row cap. Memory use
// is bounded by ExportMaxRows (~1M rows, tens of MB in the worst case); the
// column/row order is stable so a re-run yields byte-identical output.
func (s *Service) buildExportCSV(ctx context.Context, orgID string, f exportFilter) (int64, []byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write(exportHeader); err != nil {
		return 0, nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT request_id, event_time, project_id, api_key_id, model_id, model_name,
		       input_tokens, output_tokens, cache_read_tokens, total_tokens, estimated, status
		FROM usage_events
		WHERE org_id = $1 AND event_time >= $2 AND event_time < $3
		  AND ($4 = '' OR project_id = $4) AND ($5 = '' OR api_key_id = $5) AND ($6 = '' OR model_id = $6)
		ORDER BY event_time ASC, request_id ASC
		LIMIT $7`, orgID, f.from, f.to, f.project, f.key, f.modelID, s.cfg.ExportMaxRows)
	if err != nil {
		return 0, nil, fmt.Errorf("query usage events: %w", err)
	}
	defer rows.Close()
	var count int64
	for rows.Next() {
		var reqID, projID, keyID, mdlID, mdlName, status string
		var eventTime time.Time
		var inTok, outTok, cacheTok, totalTok int64
		var estimated bool
		if err := rows.Scan(&reqID, &eventTime, &projID, &keyID, &mdlID, &mdlName,
			&inTok, &outTok, &cacheTok, &totalTok, &estimated, &status); err != nil {
			return 0, nil, fmt.Errorf("scan usage event: %w", err)
		}
		rec := []string{
			reqID, eventTime.UTC().Format(time.RFC3339Nano), f.granularity,
			projID, keyID, mdlID, mdlName,
			strconv.FormatInt(inTok, 10), strconv.FormatInt(outTok, 10),
			strconv.FormatInt(cacheTok, 10), strconv.FormatInt(totalTok, 10),
			strconv.FormatBool(estimated), status,
		}
		if err := w.Write(rec); err != nil {
			return 0, nil, err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, nil, fmt.Errorf("usage event rows: %w", err)
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return 0, nil, err
	}
	return count, buf.Bytes(), nil
}
