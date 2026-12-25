package usage

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// ExportFile is the completed CSV file returned by DownloadExport.
type ExportFile struct {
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
	var filePath string
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(file_path, '') FROM usage_exports WHERE org_id = $1 AND id = $2`, scope.OrgID(), id).Scan(&filePath); err != nil {
		return nil, fmt.Errorf("usage: load export file: %w", err)
	}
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

// enqueueExport schedules an export job for background generation. The worker
// goroutine is started lazily on first use. A full queue falls back to running
// the job in its own goroutine so a submission is never lost.
func (s *Service) enqueueExport(id string) {
	s.workerOnce.Do(func() {
		s.workerCh = make(chan string, 64)
		go s.workerLoop()
		go s.recoverPending()
	})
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

// recoverPending re-schedules pending jobs left behind by a previous process.
func (s *Service) recoverPending() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM usage_exports WHERE status = $1 ORDER BY created_at ASC LIMIT 100`, ExportPending)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			continue
		}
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
	if _, err := s.db.ExecContext(ctx, `UPDATE usage_exports SET status = $1, started_at = now() WHERE id = $2 AND status = $3`, ExportRunning, id, ExportPending); err != nil {
		log.Errorf("usage export %s: mark running: %v", id, err)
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
	rowCount, filePath, err := s.writeExportCSV(ctx, orgID, id, exportFilter{
		granularity: gran, project: project, key: key, modelID: modelID, from: from, to: to,
	})
	if err != nil {
		log.Errorf("usage export %s: generate: %v", id, err)
		s.failExport(ctx, id, "export generation failed")
		return
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE usage_exports SET status = $1, row_count = $2, file_path = $3, completed_at = now(), error = NULL
		WHERE id = $4`, ExportCompleted, rowCount, filePath, id); err != nil {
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

// writeExportCSV streams UsageEvent-level rows into a temporary file and
// atomically renames it into place, enforcing the row cap.
func (s *Service) writeExportCSV(ctx context.Context, orgID, id string, f exportFilter) (int64, string, error) {
	if err := os.MkdirAll(s.cfg.ExportDir, 0o700); err != nil {
		return 0, "", fmt.Errorf("create export dir: %w", err)
	}
	tmp, err := os.CreateTemp(s.cfg.ExportDir, ".export-*.tmp")
	if err != nil {
		return 0, "", fmt.Errorf("create export file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()
	w := csv.NewWriter(tmp)
	if err := w.Write(exportHeader); err != nil {
		return 0, "", err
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
		return 0, "", fmt.Errorf("query usage events: %w", err)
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
			return 0, "", fmt.Errorf("scan usage event: %w", err)
		}
		rec := []string{
			reqID, eventTime.UTC().Format(time.RFC3339Nano), f.granularity,
			projID, keyID, mdlID, mdlName,
			strconv.FormatInt(inTok, 10), strconv.FormatInt(outTok, 10),
			strconv.FormatInt(cacheTok, 10), strconv.FormatInt(totalTok, 10),
			strconv.FormatBool(estimated), status,
		}
		if err := w.Write(rec); err != nil {
			return 0, "", err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, "", fmt.Errorf("usage event rows: %w", err)
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return 0, "", err
	}
	if err := tmp.Close(); err != nil {
		return 0, "", err
	}
	finalPath := filepath.Join(s.cfg.ExportDir, id+".csv")
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return 0, "", fmt.Errorf("finalize export file: %w", err)
	}
	return count, finalPath, nil
}

func defaultExportDir() string {
	return filepath.Join(os.TempDir(), "sass-platform-usage-exports")
}
