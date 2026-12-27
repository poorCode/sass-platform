package usage_test

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/usage"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

const (
	orgID   = "org_01USAGETEST00000000000000001"
	otherID = "org_01USAGETEST00000000000000002"
)

type fixture struct {
	t   *testing.T
	db  *sql.DB
	svc *usage.Service
	now time.Time
	dir string
}

func (f *fixture) dbH() *sql.DB { return f.db }

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	// A fixed mid-month 12:30 UTC "now" keeps the hour buckets deterministic
	// (11:00 holds two calls, 12:00 holds one) while staying inside the
	// current month's call_records partition.
	realNow := time.Now().UTC()
	day := realNow.Day()
	if day < 2 {
		day = 2
	}
	now := time.Date(realNow.Year(), realNow.Month(), day, 12, 30, 0, 0, time.UTC)
	dir := t.TempDir()
	svc := usage.NewService(db, clock.NewFake(now), usage.Config{})
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name) VALUES ($1, 'A'), ($2, 'B')`, []any{orgID, otherID}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_o', 'o@x.com', 'x', 'active'), ('usr_other', 'other@x.com', 'x', 'active')`, nil},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_o', 'usr_o', $1, 'owner', 'active'), ('mem_other', 'usr_other', $2, 'owner', 'active')`, []any{orgID, otherID}},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens) VALUES ('mdl_x', 'gpt-x', 'openai', 'r', ARRAY['text'], 1000, 100)`, nil},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	// Aggregates: two hour buckets (now-2h, now-1h) for two dimensions; one older day bucket for summary filters.
	hour := now.Truncate(time.Hour)
	aggregates := []struct {
		gran  string
		at    time.Time
		org   string
		proj  string
		key   string
		model string
		req   int64
		in    int64
		out   int64
		cache int64
		total int64
		intr  int64
		est   int64
	}{
		{"hour", hour.Add(-2 * time.Hour), orgID, "prj_a", "key_a", "mdl_x", 3, 30, 20, 5, 50, 1, 1},
		{"hour", hour.Add(-2 * time.Hour), orgID, "prj_b", "key_a", "mdl_x", 2, 10, 10, 0, 20, 0, 0},
		{"hour", hour.Add(-time.Hour), orgID, "prj_a", "key_a", "mdl_x", 4, 40, 40, 10, 80, 0, 2},
		{"hour", hour.Add(-time.Hour), otherID, "prj_o", "key_o", "mdl_x", 99, 990, 990, 0, 1980, 0, 0},
		{"day", hour.Add(-24 * time.Hour), orgID, "prj_a", "key_a", "mdl_x", 5, 50, 50, 0, 100, 0, 0},
	}
	for _, a := range aggregates {
		if _, err := db.Exec(`INSERT INTO usage_aggregates (granularity, bucket_start, org_id, project_id, api_key_id, model_id, requests, input_tokens, output_tokens, cache_read_tokens, total_tokens, interrupted_requests, estimated_events)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
			a.gran, a.at, a.org, a.proj, a.key, a.model, a.req, a.in, a.out, a.cache, a.total, a.intr, a.est); err != nil {
			t.Fatalf("insert aggregate: %v", err)
		}
	}
	// Call records for /usage/summary (within last 2h): 3 calls, one error, latencies 100/200/300.
	// Two calls in the 11:00 bucket, one 5xx call in the 12:00 bucket.
	calls := []struct {
		reqID  string
		status int
		err    any
		lat    int
		snap   any
		at     time.Time
	}{
		{"req_1", 200, nil, 100, []byte(`{"total_tokens":10}`), now.Add(-90 * time.Minute)},
		{"req_2", 200, nil, 200, []byte(`{"total_tokens":20}`), now.Add(-60 * time.Minute)},
		{"req_3", 500, "upstream_error", 300, nil, now.Add(-10 * time.Minute)},
	}
	for _, c := range calls {
		if _, err := db.Exec(`INSERT INTO call_records (request_id, org_id, project_id, api_key_id, endpoint, http_status, error_code, latency_ms, metered, token_snapshot, recorded_at)
			VALUES ($1,$2,'prj_a','key_a','/v1/chat/completions',$3,$4,$5,true,$6,$7)`,
			c.reqID, orgID, c.status, c.err, c.lat, c.snap, c.at); err != nil {
			t.Fatalf("insert call: %v", err)
		}
	}
	return &fixture{t: t, db: db, svc: svc, now: now, dir: dir}
}

func sess() *auth.Session {
	return &auth.Session{UserID: "usr_o", CurrentOrgID: orgID, Role: "owner"}
}

func TestQueryUsage_GranularityDimensionRangeAndTenant(t *testing.T) {
	f := newFixture(t)
	from := f.now.Add(-3 * time.Hour).Format(time.RFC3339)
	to := f.now.Add(time.Hour).Format(time.RFC3339)

	// Hour, project dimension: ascending, summed across keys/models.
	res, err := f.svc.QueryUsage(context.Background(), sess(), usage.QueryInput{Granularity: "hour", Dimension: "project", From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	if res.Granularity != "hour" || res.Dimension != "project" || len(res.Buckets) != 3 {
		t.Fatalf("result = %+v", res)
	}
	b := res.Buckets[0]
	if res.Buckets[0].BucketStart.After(res.Buckets[1].BucketStart) || res.Buckets[1].BucketStart.After(res.Buckets[2].BucketStart) || !res.Buckets[1].BucketStart.Before(res.Buckets[2].BucketStart) {
		t.Fatalf("buckets not ascending: %+v", res.Buckets)
	}
	if b.ProjectID != "prj_a" || b.DimensionValue != "prj_a" || b.Requests != 3 || b.InputTokens != 30 || b.OutputTokens != 20 || b.CacheReadTokens != 5 || b.TotalTokens != 50 || b.InterruptedRequests != 1 || b.EstimatedEvents != 1 {
		t.Fatalf("bucket 0 = %+v", b)
	}
	if res.Buckets[1].ProjectID != "prj_b" || res.Buckets[1].Requests != 2 {
		t.Fatalf("bucket 1 = %+v", res.Buckets[1])
	}
	if res.Buckets[2].ProjectID != "prj_a" || res.Buckets[2].Requests != 4 || res.Buckets[2].TotalTokens != 80 {
		t.Fatalf("bucket 2 = %+v", res.Buckets[2])
	}
	// Other org's bucket never appears.
	for _, bk := range res.Buckets {
		if bk.ProjectID == "prj_o" || bk.Requests == 99 {
			t.Fatalf("cross-org bucket leaked: %+v", bk)
		}
	}

	// Key dimension aggregates across projects.
	res, err = f.svc.QueryUsage(context.Background(), sess(), usage.QueryInput{Granularity: "hour", Dimension: "key", From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Buckets) != 2 || res.Buckets[0].APIKeyID != "key_a" || res.Buckets[0].DimensionValue != "key_a" || res.Buckets[0].Requests != 5 || res.Buckets[0].ProjectID != "prj_a" {
		t.Fatalf("key dim = %+v", res.Buckets)
	}

	// Model dimension, filtered by public model name.
	res, err = f.svc.QueryUsage(context.Background(), sess(), usage.QueryInput{Granularity: "hour", Dimension: "model", Model: "gpt-x", From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	// The model dimension's dimension_value is the public model_name (the
	// internal id stays in model_id) so the console can show a model ranking.
	if len(res.Buckets) != 2 || res.Buckets[0].ModelID != "mdl_x" || res.Buckets[0].DimensionValue != "gpt-x" || res.Buckets[0].Requests != 5 {
		t.Fatalf("model dim = %+v", res.Buckets)
	}

	// Day granularity picks the day bucket.
	res, err = f.svc.QueryUsage(context.Background(), sess(), usage.QueryInput{Granularity: "day", From: f.now.Add(-48 * time.Hour).Format(time.RFC3339), To: to})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Buckets) != 1 || res.Buckets[0].Requests != 5 {
		t.Fatalf("day = %+v", res.Buckets)
	}

	// Defaults: day granularity, project dimension, 7-day range; empty buckets slice not nil.
	res, err = f.svc.QueryUsage(context.Background(), sess(), usage.QueryInput{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Granularity != "day" || res.Dimension != "project" || res.Buckets == nil {
		t.Fatalf("defaults = %+v", res)
	}

	// Validation errors.
	var aerr *apperror.Error
	for _, tc := range []struct {
		in    usage.QueryInput
		param string
	}{
		{usage.QueryInput{Granularity: "minute"}, "granularity"},
		{usage.QueryInput{Dimension: "user"}, "dimension"},
		{usage.QueryInput{From: "yesterday"}, "from"},
		{usage.QueryInput{From: f.now.Format(time.RFC3339), To: f.now.Add(-time.Hour).Format(time.RFC3339)}, "from"},
		{usage.QueryInput{From: f.now.Add(-367 * 24 * time.Hour).Format(time.RFC3339), To: f.now.Format(time.RFC3339)}, "from"},
	} {
		_, err := f.svc.QueryUsage(context.Background(), sess(), tc.in)
		if !errors.As(err, &aerr) || aerr.Code != "validation_failed" || aerr.Param == nil || *aerr.Param != tc.param {
			t.Errorf("invalid %+v: err = %v, want validation_failed param=%s", tc.in, err, tc.param)
		}
	}
}

func TestGetSummary_KPIsAndSeries(t *testing.T) {
	f := newFixture(t)
	sum, err := f.svc.GetSummary(context.Background(), sess(), "")
	if err != nil {
		t.Fatal(err)
	}
	if sum.Requests != 3 || sum.TotalTokens != 30 || sum.AvgLatencyMs != 200 {
		t.Fatalf("summary = %+v", sum)
	}
	if diff := sum.ErrorRate - 1.0/3.0; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("error_rate = %v, want 1/3", sum.ErrorRate)
	}
	// Two hour buckets: the two 2xx calls in the previous hour and the 5xx
	// call in the current hour.
	if len(sum.Series) != 2 || sum.Series[0].Requests != 2 || sum.Series[0].TotalTokens != 30 || sum.Series[0].ErrorRate != 0 || sum.Series[1].Requests != 1 || sum.Series[1].ErrorRate != 1 {
		t.Fatalf("series = %+v", sum.Series)
	}
	// 7d uses hour buckets too.
	if s7, err := f.svc.GetSummary(context.Background(), sess(), "7d"); err != nil || s7.Requests != 3 {
		t.Fatalf("7d = %+v err=%v", s7, err)
	}
	// Invalid range.
	_, err = f.svc.GetSummary(context.Background(), sess(), "1y")
	var aerr *apperror.Error
	if !errors.As(err, &aerr) || aerr.Code != "validation_failed" || aerr.Param == nil || *aerr.Param != "range" {
		t.Fatalf("bad range err = %v", err)
	}
}

func waitExport(t *testing.T, f *fixture, id string) *usage.ExportJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		job, err := f.svc.GetExport(context.Background(), sess(), id)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status == usage.ExportCompleted || job.Status == usage.ExportFailed {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("export %s still %s", id, job.Status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestExport_AsyncCSVDownloadAndCrossOrg(t *testing.T) {
	f := newFixture(t)
	now := f.now
	// Insert two UsageEvents for orgID in range (one with a newline/quote-free simple data) + one outside range.
	for i, at := range []time.Time{now.Add(-2 * time.Hour), now.Add(-time.Hour), now.Add(-48 * time.Hour)} {
		if _, err := f.db.Exec(`INSERT INTO usage_events (request_id, org_id, project_id, api_key_id, model_id, model_name, input_tokens, output_tokens, total_tokens, status, event_time)
			VALUES ($1,$2,'prj_a','key_a','mdl_x','gpt-x',10,20,30,'success',$3)`, "req_exp_"+string(rune('0'+i)), orgID, at); err != nil {
			t.Fatalf("insert usage event: %v", err)
		}
	}
	from := now.Add(-3 * time.Hour).Format(time.RFC3339)
	to := now.Add(time.Hour).Format(time.RFC3339)
	job, err := f.svc.CreateExport(context.Background(), sess(), usage.CreateExportInput{From: from, To: to, Project: "prj_a"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(job.ID, "exp_") || job.Status != usage.ExportPending || job.DownloadURL != nil {
		t.Fatalf("created job = %+v", job)
	}
	done := waitExport(t, f, job.ID)
	if done.Status != usage.ExportCompleted || done.RowCount == nil || *done.RowCount != 2 || done.DownloadURL == nil || *done.DownloadURL != "/console/api/usage/exports/"+job.ID+"/download" || done.CompletedAt == nil || done.Error != nil {
		t.Fatalf("completed job = %+v", done)
	}
	// Download the CSV: header + 2 rows, served from PostgreSQL (file_data) so
	// any replica can serve it.
	file, err := f.svc.DownloadExport(context.Background(), sess(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(file.Data) == 0 || file.Path != "" {
		t.Fatalf("download file = %+v, want inline Data bytes and no local path", file)
	}
	recs, err := csv.NewReader(strings.NewReader(string(file.Data))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 3 || len(recs[0]) != 13 || recs[1][0] != "req_exp_0" || recs[2][0] != "req_exp_1" {
		t.Fatalf("csv = %v", recs)
	}
	if recs[0][0] != "request_id" || recs[0][1] != "event_time" {
		t.Fatalf("header = %v", recs[0])
	}

	// Cross-org export id: 404 for GetExport and DownloadExport; creating as the other org is not possible.
	otherSess := &auth.Session{UserID: "usr_other", CurrentOrgID: otherID, Role: "owner"}
	var aerr *apperror.Error
	if _, err := f.svc.GetExport(context.Background(), otherSess, job.ID); !errors.As(err, &aerr) || aerr.Code != "not_found" {
		t.Fatalf("cross-org get err = %v", err)
	}
	if _, err := f.svc.DownloadExport(context.Background(), otherSess, job.ID); !errors.As(err, &aerr) || aerr.Code != "not_found" {
		t.Fatalf("cross-org download err = %v", err)
	}
	// Unknown export id: 404.
	if _, err := f.svc.GetExport(context.Background(), sess(), "exp_nope"); !errors.As(err, &aerr) || aerr.Code != "not_found" {
		t.Fatalf("unknown export err = %v", err)
	}

	// Pending job cannot be downloaded (409 conflict).
	pendingID := "exp_01PENDING0000000000000000001"
	if _, err := f.db.Exec(`INSERT INTO usage_exports (id, org_id, created_by, status, granularity, from_ts, to_ts, created_at, expires_at) VALUES ($1,$2,'usr_o','pending','hour',$3,$4,$5,$6)`,
		pendingID, orgID, now.Add(-time.Hour), now, now, now.Add(usage.ExportTTL)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.DownloadExport(context.Background(), sess(), pendingID); !errors.As(err, &aerr) || aerr.Code != "conflict" {
		t.Fatalf("pending download err = %v", err)
	}
	// Expired completed job: status reported expired, no download URL, download 404.
	expiredID := "exp_01EXPIRED0000000000000000001"
	if _, err := f.db.Exec(`INSERT INTO usage_exports (id, org_id, created_by, status, granularity, from_ts, to_ts, created_at, expires_at) VALUES ($1,$2,'usr_o','completed','hour',$3,$4,$5,$6)`,
		expiredID, orgID, now.Add(-time.Hour), now, now.Add(-10*24*time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	exp, err := f.svc.GetExport(context.Background(), sess(), expiredID)
	if err != nil || exp.Status != usage.ExportExpired || exp.DownloadURL != nil {
		t.Fatalf("expired job = %+v err=%v", exp, err)
	}
	if _, err := f.svc.DownloadExport(context.Background(), sess(), expiredID); !errors.As(err, &aerr) || aerr.Code != "not_found" {
		t.Fatalf("expired download err = %v", err)
	}

	// Validation: missing from/to, non-UTC offset, from >= to, >366d, bad granularity.
	for _, tc := range []struct {
		in    usage.CreateExportInput
		param string
	}{
		{usage.CreateExportInput{To: to}, "from"},
		{usage.CreateExportInput{From: from}, "to"},
		{usage.CreateExportInput{From: "2026-01-01T00:00:00+08:00", To: to}, "from"},
		{usage.CreateExportInput{From: to, To: from}, "from"},
		{usage.CreateExportInput{From: now.Add(-367 * 24 * time.Hour).Format(time.RFC3339), To: to}, "from"},
		{usage.CreateExportInput{From: from, To: to, Granularity: "week"}, "granularity"},
	} {
		_, err := f.svc.CreateExport(context.Background(), sess(), tc.in)
		if !errors.As(err, &aerr) || aerr.Code != "validation_failed" || aerr.Param == nil || *aerr.Param != tc.param {
			t.Errorf("invalid export %+v: err = %v, want validation_failed param=%s", tc.in, err, tc.param)
		}
	}
}

func TestExport_RowCapEnforced(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	svc := usage.NewService(db, clock.NewFake(now), usage.Config{ExportMaxRows: 2})
	if _, err := db.Exec(`INSERT INTO organizations (id, name) VALUES ($1, 'A')`, orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_o', 'o@x.com', 'x', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_o', 'usr_o', $1, 'owner', 'active')`, orgID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := db.Exec(`INSERT INTO usage_events (request_id, org_id, project_id, api_key_id, model_id, model_name, input_tokens, output_tokens, total_tokens, status, event_time)
			VALUES ($1,$2,'prj_a','key_a','mdl_x','gpt-x',10,20,30,'success',$3)`, "req_cap_"+string(rune('0'+i)), orgID, now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	_, err := svc.CreateExport(context.Background(), sess(), usage.CreateExportInput{
		From: now.Add(-2 * time.Hour).Format(time.RFC3339), To: now.Format(time.RFC3339),
	})
	var aerr *apperror.Error
	if !errors.As(err, &aerr) || aerr.Code != "validation_failed" || aerr.Param == nil || *aerr.Param != "to" {
		t.Fatalf("row cap err = %v, want validation_failed param=to", err)
	}
	// Narrowing to a range with 0 rows succeeds and produces a header-only CSV.
	job, err := svc.CreateExport(context.Background(), sess(), usage.CreateExportInput{
		From: now.Add(-4 * time.Hour).Format(time.RFC3339), To: now.Add(-3 * time.Hour).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, err := svc.GetExport(context.Background(), sess(), job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status == usage.ExportCompleted {
			if j.RowCount == nil || *j.RowCount != 0 {
				t.Fatalf("empty export row_count = %v", j.RowCount)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("empty export did not complete")
}

// Failed export: a generation error marks the job failed (error recorded,
// download unavailable) instead of crashing the worker. The failure is
// induced by making the usage_events query fail while the job runs.
func TestExport_GenerationFailureMarksJobFailed(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	svc := usage.NewService(db, clock.NewFake(now), usage.Config{})
	if _, err := db.Exec(`INSERT INTO organizations (id, name) VALUES ($1, 'A')`, orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_o', 'o@x.com', 'x', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_o', 'usr_o', $1, 'owner', 'active')`, orgID); err != nil {
		t.Fatal(err)
	}
	// A pending job written directly, then the source table is taken offline
	// so buildExportCSV fails when the worker claims and runs it.
	jobID := "exp_01FAILGEN0000000000000000001"
	if _, err := db.Exec(`INSERT INTO usage_exports (id, org_id, created_by, status, granularity, from_ts, to_ts, created_at, expires_at)
		VALUES ($1, $2, 'usr_o', 'pending', 'hour', $3, $4, $5, $6)`,
		jobID, orgID, now.Add(-time.Hour), now, now, now.Add(usage.ExportTTL)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE usage_events RENAME TO usage_events_offline`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec(`ALTER TABLE usage_events_offline RENAME TO usage_events`) })
	svc.RecoverPending()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, err := svc.GetExport(context.Background(), sess(), jobID)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status == usage.ExportFailed {
			if j.Error == nil || *j.Error == "" || j.DownloadURL != nil {
				t.Fatalf("failed job = %+v", j)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("export did not fail")
}

// Review A23: pending and stale running jobs are recovered at startup (not
// only lazily on the next export request); a job claimed by one worker is not
// run twice.
func TestExport_RecoverPendingAndClaimAreAtomic(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	svc := usage.NewService(db, clock.NewFake(now), usage.Config{})
	if _, err := db.Exec(`INSERT INTO organizations (id, name) VALUES ($1, 'A')`, orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_o', 'o@x.com', 'x', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_o', 'usr_o', $1, 'owner', 'active')`, orgID); err != nil {
		t.Fatal(err)
	}
	// One pending job left by a previous process + one stale running job
	// (worker crashed > 30min ago). A fresh running job must be left alone.
	pendingID := "exp_01RECOVERPEND0000000000000001"
	staleID := "exp_01RECOVERSTALE000000000000001"
	freshID := "exp_01RECOVERFRESH000000000000001"
	if _, err := db.Exec(`INSERT INTO usage_exports (id, org_id, created_by, status, granularity, from_ts, to_ts, created_at, expires_at) VALUES
		($1, $4, 'usr_o', 'pending', 'hour', $5, $6, $7, $8),
		($2, $4, 'usr_o', 'running', 'hour', $5, $6, $7, $8),
		($3, $4, 'usr_o', 'running', 'hour', $5, $6, $7, $8)`,
		pendingID, staleID, freshID, orgID, now.Add(-time.Hour), now, now, now.Add(usage.ExportTTL)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE usage_exports SET started_at = $1 WHERE id = $2`, now.Add(-2*time.Hour), staleID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE usage_exports SET started_at = $1 WHERE id = $2`, now.Add(-time.Minute), freshID); err != nil {
		t.Fatal(err)
	}
	svc.RecoverPending()
	wait := func(id, want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var status string
			if err := db.QueryRow(`SELECT status FROM usage_exports WHERE id = $1`, id).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status == want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("job %s did not reach %s", id, want)
	}
	wait(pendingID, usage.ExportCompleted)
	wait(staleID, usage.ExportCompleted)
	// The fresh running job is still owned by a live worker and untouched.
	var status string
	if err := db.QueryRow(`SELECT status FROM usage_exports WHERE id = $1`, freshID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != usage.ExportRunning {
		t.Fatalf("fresh running job status = %q, want running (not reset)", status)
	}
}

func TestDefaultsAndSummaryRanges(t *testing.T) {
	t.Parallel()
	// Zero Config gets a default export dir and row cap.
	db, _ := dbtest.TempDB(t)
	svc := usage.NewService(db, nil, usage.Config{})
	if svc == nil {
		t.Fatal("nil service")
	}
	got := usage.SummaryRange()
	want := []string{"24h", "7d", "30d", "90d"}
	if len(got) != len(want) {
		t.Fatalf("SummaryRange = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("SummaryRange = %v", got)
		}
	}
}

// T-PQ-04 regression: existing GET /usage queries (project / key / model
// dimensions) sum across the user_id dimension without change — a personal
// call and a project key call sharing every other dimension add up in the
// project bucket.
func TestQueryUsage_SumsAcrossUserDimension(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	now := time.Now().UTC().Truncate(time.Hour)
	svc := usage.NewService(db, clock.NewFake(now), usage.Config{})
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name) VALUES ($1, 'A')`, []any{orgID}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_o', 'o@x.com', 'x', 'active')`, nil},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_o', 'usr_o', $1, 'owner', 'active')`, []any{orgID}},
		{`INSERT INTO usage_aggregates (granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id, requests, total_tokens)
			VALUES ('hour', $1, $2, 'prj_a', 'pky_1', 'mdl_x', 'usr_a', 2, 20),
			       ('hour', $1, $2, 'prj_a', 'key_a', 'mdl_x', '', 3, 30)`, []any{now.Add(-time.Hour), orgID}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	res, err := svc.QueryUsage(context.Background(), sess(), usage.QueryInput{
		Granularity: "hour", Dimension: "project",
		From: now.Add(-2 * time.Hour).Format(time.RFC3339), To: now.Add(time.Hour).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Buckets) != 1 || res.Buckets[0].Requests != 5 || res.Buckets[0].TotalTokens != 50 {
		t.Fatalf("project bucket = %+v, want 5 requests / 50 tokens summed across users", res.Buckets)
	}
}
