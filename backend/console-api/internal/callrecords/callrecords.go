// Package callrecords implements the console call-record query endpoints
// (GET /call-records and GET /call-records/:request_id,
// docs/api/console-api.md §2.7, §4, §7; docs/data/metering-model.md §4.2):
// filters project/key/model/status/error_code/request_id/from/to, default
// last 24h, cursor pagination and a sort whitelist (recorded_at | latency_ms,
// optional leading "-" for descending; anything else 400 validation_failed).
// Cross-org request ids are 404 not_found (T-ISO-01).
package callrecords

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/timeparams"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

// DefaultWindow is the default time range when from/to are omitted (24h).
const DefaultWindow = 24 * time.Hour

// Sort fields accepted by GET /call-records (whitelist).
const (
	SortRecordedAt = "recorded_at"
	SortLatencyMs  = "latency_ms"
)

// Record is one call record row (GET /call-records item).
type Record struct {
	RequestID     string
	ProjectID     string
	APIKeyID      string
	Endpoint      string
	Stream        bool
	Model         *string
	HTTPStatus    int
	ErrorCode     *string
	ErrorMessage  *string
	LatencyMs     int
	TTFTMs        *int
	Metered       bool
	UsageNote     *string
	TokenSnapshot map[string]any
	UpstreamError map[string]any
	RecordedAt    time.Time
}

// ListInput is the input of ListRecords.
type ListInput struct {
	Project   string
	Key       string
	Model     string
	Status    string
	ErrorCode string
	RequestID string
	From      string
	To        string
	Limit     int
	Cursor    string
	Sort      string
}

// RecordPage is one cursor page of call records.
type RecordPage struct {
	Items      []Record
	NextCursor *string
}

// UsageEventLocator points at the UsageEvent matching a call record's
// request_id (the console detail drill-down, §2.7).
type UsageEventLocator struct {
	RequestID string
	Found     bool
	Status    string
}

// Detail is the GET /call-records/:request_id response.
type Detail struct {
	Record          Record
	UsageEventFound bool
	UsageEvent      UsageEventLocator
}

// Service implements the call-record query use cases.
type Service struct {
	db  *sql.DB
	clk clock.Clock
}

// NewService creates the call-records Service.
func NewService(db *sql.DB, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{db: db, clk: clk}
}

// parsedSort is a validated sort field + direction.
type parsedSort struct {
	field string
	desc  bool
}

func parseSort(raw string) (parsedSort, error) {
	if raw == "" {
		return parsedSort{field: SortRecordedAt, desc: true}, nil
	}
	desc := false
	f := raw
	if strings.HasPrefix(f, "-") {
		desc = true
		f = f[1:]
	} else if strings.HasPrefix(f, "+") {
		f = f[1:]
	}
	if f != SortRecordedAt && f != SortLatencyMs {
		return parsedSort{}, apperror.ValidationFailed("sort", "sort must be recorded_at or latency_ms (optionally prefixed with -)")
	}
	return parsedSort{field: f, desc: desc}, nil
}

// statusFilter converts a status class ("2xx"/"4xx"/"5xx" or an exact code)
// into an inclusive HTTP status range.
func statusFilter(raw string) (lo, hi int, err error) {
	if raw == "" {
		return 0, 0, nil
	}
	lower := strings.ToLower(raw)
	switch lower {
	case "success", "ok", "2xx":
		return 200, 299, nil
	case "client_error", "4xx":
		return 400, 499, nil
	case "server_error", "5xx":
		return 500, 599, nil
	case "error", "errors":
		return 400, 599, nil
	}
	if n, err := strconv.Atoi(raw); err == nil && n >= 100 && n <= 599 {
		return n, n, nil
	}
	return 0, 0, apperror.ValidationFailed("status", "status must be a 2xx/4xx/5xx class or an HTTP status code")
}

// encodeRecordCursor encodes the sort-dependent pagination key:
// sortField|sortValue|recordedAt(RFC3339Nano)|requestID.
func encodeRecordCursor(field string, r Record) string {
	var v string
	if field == SortLatencyMs {
		v = strconv.Itoa(r.LatencyMs)
	} else {
		v = r.RecordedAt.UTC().Format(time.RFC3339Nano)
	}
	return field + "|" + v + "|" + r.RecordedAt.UTC().Format(time.RFC3339Nano) + "|" + r.RequestID
}

type recordCursor struct {
	field      string
	latency    int
	recordedAt time.Time
	requestID  string
}

func decodeRecordCursor(raw, wantField string) (recordCursor, error) {
	parts := strings.Split(raw, "|")
	if len(parts) != 4 || parts[0] != wantField || parts[3] == "" {
		return recordCursor{}, fmt.Errorf("invalid cursor for sort %q", wantField)
	}
	rt, err := time.Parse(time.RFC3339Nano, parts[2])
	if err != nil {
		return recordCursor{}, err
	}
	cur := recordCursor{field: parts[0], recordedAt: rt, requestID: parts[3]}
	if wantField == SortLatencyMs {
		n, err := strconv.Atoi(parts[1])
		if err != nil || n < 0 {
			return recordCursor{}, fmt.Errorf("invalid latency cursor")
		}
		cur.latency = n
		return cur, nil
	}
	if _, err := time.Parse(time.RFC3339Nano, parts[1]); err != nil {
		return recordCursor{}, err
	}
	return cur, nil
}

const recordColumns = `request_id, project_id, api_key_id, endpoint, stream, model, http_status,
	error_code, error_message, latency_ms, ttft_ms, metered, usage_note, token_snapshot, upstream_error, recorded_at`

func scanRecord(sc interface{ Scan(...any) error }) (Record, error) {
	var r Record
	var model, errCode, errMsg, usageNote sql.NullString
	var ttft sql.NullInt64
	var tokenSnap, upstreamErr sql.NullString
	if err := sc.Scan(&r.RequestID, &r.ProjectID, &r.APIKeyID, &r.Endpoint, &r.Stream, &model,
		&r.HTTPStatus, &errCode, &errMsg, &r.LatencyMs, &ttft, &r.Metered, &usageNote,
		&tokenSnap, &upstreamErr, &r.RecordedAt); err != nil {
		return Record{}, err
	}
	r.Model = nullStringPtr(model)
	r.ErrorCode = nullStringPtr(errCode)
	r.ErrorMessage = nullStringPtr(errMsg)
	r.UsageNote = nullStringPtr(usageNote)
	if ttft.Valid {
		v := int(ttft.Int64)
		r.TTFTMs = &v
	}
	r.TokenSnapshot = decodeJSONMap(tokenSnap)
	r.UpstreamError = decodeJSONMap(upstreamErr)
	return r, nil
}

func nullStringPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

func decodeJSONMap(ns sql.NullString) map[string]any {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(ns.String), &m); err != nil {
		return nil
	}
	return m
}

// ListRecords returns the current org's call records, newest first by default
// (or per the whitelisted sort), cursor-paginated. from/to default to the
// last 24h when omitted (docs/api/console-api.md §4).
func (s *Service) ListRecords(ctx context.Context, sess *auth.Session, in ListInput) (*RecordPage, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	limit := in.Limit
	if limit == 0 {
		limit = pagination.DefaultLimit
	}
	if limit < 1 || limit > pagination.MaxLimit {
		return nil, apperror.ValidationFailed("limit", fmt.Sprintf("limit must be between 1 and %d", pagination.MaxLimit))
	}
	sort, err := parseSort(in.Sort)
	if err != nil {
		return nil, err
	}
	lo, hi, err := statusFilter(in.Status)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now().UTC()
	from, err := timeparams.ParseOptional("from", in.From, now.Add(-DefaultWindow))
	if err != nil {
		return nil, err
	}
	to, err := timeparams.ParseOptional("to", in.To, now)
	if err != nil {
		return nil, err
	}
	if !from.Before(to) {
		return nil, apperror.ValidationFailed("from", "from must be before to")
	}
	var cursor recordCursor
	hasCursor := false
	if in.Cursor != "" {
		raw, derr := pagination.DecodeCursor(in.Cursor)
		if derr != nil {
			return nil, apperror.ValidationFailed("cursor", "cursor is invalid")
		}
		cursor, derr = decodeRecordCursor(raw, sort.field)
		if derr != nil {
			return nil, apperror.ValidationFailed("cursor", "cursor is invalid")
		}
		hasCursor = true
	}

	scoped := tenant.NewScoped(s.db, scope)
	// Sort whitelist: only the two literal ORDER BY expressions below are
	// ever possible (never interpolated user input). Placeholders:
	// $1 org, $2 from, $3 to, $4 project, $5 key, $6 model, $7/$8 status range,
	// $9 error_code, $10 request_id, $11 cursor time, $12 cursor id,
	// $13 cursor latency, $14 limit.
	orderBy := "recorded_at DESC, request_id DESC"
	cursorClause := ""
	switch {
	case sort.field == SortRecordedAt && sort.desc:
		if hasCursor {
			cursorClause = "AND (recorded_at, request_id) < ($11, $12)"
		}
	case sort.field == SortRecordedAt:
		orderBy = "recorded_at ASC, request_id ASC"
		if hasCursor {
			cursorClause = "AND (recorded_at, request_id) > ($11, $12)"
		}
	case sort.field == SortLatencyMs && sort.desc:
		orderBy = "latency_ms DESC, request_id DESC, recorded_at DESC"
		if hasCursor {
			cursorClause = "AND (latency_ms, request_id, recorded_at) < ($13, $12, $11)"
		}
	default:
		orderBy = "latency_ms ASC, request_id ASC, recorded_at ASC"
		if hasCursor {
			cursorClause = "AND (latency_ms, request_id, recorded_at) > ($13, $12, $11)"
		}
	}
	args := []any{from, to, in.Project, in.Key, in.Model, lo, hi, in.ErrorCode, in.RequestID}
	limitPlaceholder := "$11"
	if hasCursor {
		if sort.field == SortLatencyMs {
			args = append(args, cursor.recordedAt, cursor.requestID, cursor.latency)
			limitPlaceholder = "$14"
		} else {
			args = append(args, cursor.recordedAt, cursor.requestID)
			limitPlaceholder = "$13"
		}
	}
	args = append(args, limit+1)
	rows, err := scoped.Query(ctx, `
		SELECT `+recordColumns+`
		FROM call_records
		WHERE org_id = $1
		  AND recorded_at >= $2 AND recorded_at < $3
		  AND ($4 = '' OR project_id = $4)
		  AND ($5 = '' OR api_key_id = $5)
		  AND ($6 = '' OR model = $6)
		  AND ($7 = 0 OR (http_status >= $7 AND http_status <= $8))
		  AND ($9 = '' OR error_code = $9)
		  AND ($10 = '' OR request_id = $10)
		  `+cursorClause+`
		ORDER BY `+orderBy+`
		LIMIT `+limitPlaceholder, args...)
	if err != nil {
		return nil, fmt.Errorf("callrecords: list records: %w", err)
	}
	defer rows.Close()
	items := make([]Record, 0, limit)
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("callrecords: scan record: %w", err)
		}
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("callrecords: records rows: %w", err)
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		c := pagination.EncodeCursor(encodeRecordCursor(sort.field, items[len(items)-1]))
		next = &c
	}
	return &RecordPage{Items: items, NextCursor: next}, nil
}

// GetRecord returns one call record of the current org and whether a matching
// UsageEvent exists for the same request_id. Cross-org or missing ids are 404
// not_found (T-ISO-01).
func (s *Service) GetRecord(ctx context.Context, sess *auth.Session, requestID string) (*Detail, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	if requestID == "" {
		return nil, apperror.NotFound()
	}
	scoped := tenant.NewScoped(s.db, scope)
	row := scoped.QueryRow(ctx, `
		SELECT `+recordColumns+`
		FROM call_records
		WHERE org_id = $1 AND request_id = $2
		ORDER BY recorded_at DESC
		LIMIT 1`, requestID)
	rec, err := scanRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("callrecords: get record: %w", err)
	}
	detail := &Detail{Record: rec}
	// UsageEvent locator: the record's request_id may or may not have a
	// matching usage_events row (unmetered calls have none). Only the same
	// org's rows are visible.
	var status string
	err = scoped.QueryRow(ctx, `
		SELECT status FROM usage_events WHERE org_id = $1 AND request_id = $2
		ORDER BY event_time DESC LIMIT 1`, requestID).Scan(&status)
	if err == nil {
		detail.UsageEventFound = true
		detail.UsageEvent = UsageEventLocator{RequestID: requestID, Found: true, Status: status}
	} else if errors.Is(err, sql.ErrNoRows) {
		detail.UsageEvent = UsageEventLocator{RequestID: requestID, Found: false}
	} else {
		return nil, fmt.Errorf("callrecords: locate usage event: %w", err)
	}
	return detail, nil
}
