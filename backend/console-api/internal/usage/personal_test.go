package usage_test

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/usage"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
)

// personalFixture extends newFixture with a second active member in orgID so
// "only the caller's own rows" is observable within one Organization.
func personalFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_b', 'b@x.com', 'x', 'active')`, nil},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_b', 'usr_b', $1, 'viewer', 'active')`, []any{orgID}},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens) VALUES ('mdl_y', 'claude-x', 'anthropic', 'r2', ARRAY['text'], 1000, 100)`, nil},
	} {
		if _, err := f.db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed personal fixture: %v", err)
		}
	}
	return f
}

func personalSess(userID string) *auth.Session {
	return &auth.Session{UserID: userID, CurrentOrgID: orgID, Role: "viewer"}
}

func insertPersonalAggregate(t *testing.T, f *fixture, gran string, at time.Time, userID, modelID string, req, in, out, cache, total int64) {
	t.Helper()
	if _, err := f.db.Exec(`INSERT INTO usage_aggregates
		(granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id,
		 requests, input_tokens, output_tokens, cache_read_tokens, total_tokens)
		VALUES ($1,$2,$3,'prj_a','key_a',$4,$5,$6,$7,$8,$9,$10)`,
		gran, at, orgID, modelID, userID, req, in, out, cache, total); err != nil {
		t.Fatalf("insert personal aggregate: %v", err)
	}
}

func insertPersonalCost(t *testing.T, f *fixture, reqID string, at time.Time, org, userID any, modelID, modelName string, pt int64) {
	t.Helper()
	if _, err := f.db.Exec(`INSERT INTO usage_costs
		(request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
		 list_cost_micro, multiplier_micro, pt_micro, price_version_id)
		VALUES ($1,$2,$3,'prj_a','key_a',$4,$5,$6,$7,1000000,$7,NULL)`,
		reqID, at, org, userID, modelID, modelName, pt); err != nil {
		t.Fatalf("insert personal cost: %v", err)
	}
}

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// seedPersonalUsage builds the T-PQ-06 personal-usage fixture for usr_o in
// orgID around f.now (base hour = now truncated):
//
//	hour-2h: gpt-x 2 req / 200 tok (in 100, cache 50), claude-x 1 req / 80 tok; pt 1.5 + 3.2505
//	hour-1h: gpt-x 3 req / 500 tok (in 300, cache 100); pt 2.0
//	day 0:   gpt-x 5 req / 700 tok; pt 1.0
//	plus noise rows that must never appear: another user in the same org,
//	the same user in another org, and a project-key (user_id NULL) ledger row.
func seedPersonalUsage(t *testing.T, f *fixture) (hour time.Time, day time.Time) {
	t.Helper()
	hour = f.now.Truncate(time.Hour)
	day = time.Date(f.now.Year(), f.now.Month(), f.now.Day(), 0, 0, 0, 0, time.UTC)
	h2, h1 := hour.Add(-2*time.Hour), hour.Add(-time.Hour)

	insertPersonalAggregate(t, f, "hour", h2, "usr_o", "mdl_x", 2, 100, 50, 50, 200)
	insertPersonalAggregate(t, f, "hour", h2, "usr_o", "mdl_y", 1, 60, 20, 0, 80)
	insertPersonalAggregate(t, f, "hour", h1, "usr_o", "mdl_x", 3, 300, 100, 100, 500)
	insertPersonalAggregate(t, f, "day", day, "usr_o", "mdl_x", 5, 500, 100, 100, 700)

	// A different member of the same org and the same user in the other org.
	insertPersonalAggregate(t, f, "hour", h2, "usr_b", "mdl_x", 9, 900, 90, 0, 990)
	if _, err := f.db.Exec(`INSERT INTO usage_aggregates
		(granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id, requests, total_tokens)
		VALUES ('hour', $1, $2, 'prj_o', 'key_o', 'mdl_x', 'usr_o', 7, 700)`, h2, otherID); err != nil {
		t.Fatalf("insert other-org aggregate: %v", err)
	}

	insertPersonalCost(t, f, "req_pu_1", h2.Add(10*time.Minute), orgID, "usr_o", "mdl_x", "gpt-x", 1_500_000)
	insertPersonalCost(t, f, "req_pu_2", h2.Add(20*time.Minute), orgID, "usr_o", "mdl_y", "claude-x", 3_250_500)
	insertPersonalCost(t, f, "req_pu_3", h1.Add(5*time.Minute), orgID, "usr_o", "mdl_x", "gpt-x", 2_000_000)
	insertPersonalCost(t, f, "req_pu_4", day.Add(1*time.Hour), orgID, "usr_o", "mdl_x", "gpt-x", 1_000_000)
	// Noise: other member, project-key ledger row (user_id NULL), other org.
	insertPersonalCost(t, f, "req_pu_b", h2.Add(15*time.Minute), orgID, "usr_b", "mdl_x", "gpt-x", 9_000_000)
	insertPersonalCost(t, f, "req_pu_null", h2.Add(16*time.Minute), orgID, nil, "mdl_x", "gpt-x", 8_000_000)
	insertPersonalCost(t, f, "req_pu_org", h2.Add(17*time.Minute), otherID, "usr_o", "mdl_x", "gpt-x", 7_000_000)
	return hour, day
}

func TestQueryPersonalUsage_HourBucketsTotalsAndByModel(t *testing.T) {
	f := personalFixture(t)
	hour, day := seedPersonalUsage(t, f)
	from := f.now.Add(-3 * time.Hour).Format(time.RFC3339)
	to := f.now.Add(time.Hour).Format(time.RFC3339)

	res, err := f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_o"), usage.PersonalQueryInput{
		Granularity: "hour", From: from, To: to,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Granularity != "hour" || len(res.Buckets) != 2 {
		t.Fatalf("result = %+v", res)
	}
	b0, b1 := res.Buckets[0], res.Buckets[1]
	if b0.BucketStart.After(b1.BucketStart) || !b0.BucketStart.Equal(hour.Add(-2*time.Hour)) || !b1.BucketStart.Equal(hour.Add(-time.Hour)) {
		t.Fatalf("buckets not ascending UTC hours: %v, %v", b0.BucketStart, b1.BucketStart)
	}
	if b0.Requests != 3 || b0.TotalTokens != 280 || b0.PTMicro != 4_750_500 {
		t.Fatalf("bucket0 totals = %+v", b0)
	}
	// Per-model breakdown inside a bucket, deterministic by model name.
	if len(b0.Models) != 2 || b0.Models[0].ModelID != "mdl_y" || b0.Models[0].ModelName != "claude-x" ||
		b0.Models[0].Requests != 1 || b0.Models[0].TotalTokens != 80 || b0.Models[0].PTMicro != 3_250_500 ||
		b0.Models[1].ModelID != "mdl_x" || b0.Models[1].Requests != 2 || b0.Models[1].TotalTokens != 200 || b0.Models[1].PTMicro != 1_500_000 {
		t.Fatalf("bucket0 models = %+v", b0.Models)
	}
	if b1.Requests != 3 || b1.TotalTokens != 500 || b1.PTMicro != 2_000_000 ||
		len(b1.Models) != 1 || b1.Models[0].ModelID != "mdl_x" || b1.Models[0].PTMicro != 2_000_000 {
		t.Fatalf("bucket1 = %+v", b1)
	}

	// Range totals: own rows only (never usr_b, org B or project-key rows).
	if res.Totals.Requests != 6 || res.Totals.TotalTokens != 780 || res.Totals.PTMicro != 6_750_500 || res.Totals.CoveredModels != 2 {
		t.Fatalf("totals = %+v", res.Totals)
	}
	if len(res.ByModel) != 2 {
		t.Fatalf("by_model = %+v", res.ByModel)
	}
	// gpt-x (3.5 pt) before claude-x (3.2505 pt).
	g, c := res.ByModel[0], res.ByModel[1]
	if g.ModelID != "mdl_x" || g.ModelName != "gpt-x" || g.Requests != 5 || g.InputTokens != 400 ||
		g.CacheReadTokens != 150 || g.TotalTokens != 700 || g.PTMicro != 3_500_000 {
		t.Fatalf("gpt-x row = %+v", g)
	}
	if g.CacheHitRate == nil || !approx(*g.CacheHitRate, 150.0/550.0) || !approx(g.Share, 3_500_000.0/6_750_500.0) {
		t.Fatalf("gpt-x rates = hit %v share %v", g.CacheHitRate, g.Share)
	}
	if c.ModelID != "mdl_y" || c.ModelName != "claude-x" || c.Requests != 1 || c.InputTokens != 60 ||
		c.CacheReadTokens != 0 || c.TotalTokens != 80 || c.PTMicro != 3_250_500 {
		t.Fatalf("claude-x row = %+v", c)
	}
	if c.CacheHitRate == nil || *c.CacheHitRate != 0 || !approx(c.Share, 3_250_500.0/6_750_500.0) {
		t.Fatalf("claude-x rates = hit %v share %v", c.CacheHitRate, c.Share)
	}
	// Shares sum to 1.
	if !approx(g.Share+c.Share, 1) {
		t.Fatalf("shares sum = %v", g.Share+c.Share)
	}

	// Day granularity reads the day bucket; the day range is longer than the hour buckets (only the day row).
	dayRes, err := f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_o"), usage.PersonalQueryInput{
		Granularity: "day", From: "2026-12-01T00:00:00Z", To: f.now.Add(time.Hour).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	if dayRes.Granularity != "day" || len(dayRes.Buckets) != 1 {
		t.Fatalf("day result = %+v", dayRes)
	}
	d := dayRes.Buckets[0]
	// The day bucket sums every same-UTC-day ledger row (all four cost rows)
	// while requests/tokens come from the day aggregate rows (gpt-x only).
	if !d.BucketStart.Equal(day) || d.Requests != 5 || d.TotalTokens != 700 || d.PTMicro != 7_750_500 ||
		len(d.Models) != 2 || d.Models[0].ModelID != "mdl_x" || d.Models[0].PTMicro != 4_500_000 ||
		d.Models[1].ModelID != "mdl_y" || d.Models[1].PTMicro != 3_250_500 || d.Models[1].Requests != 0 {
		t.Fatalf("day bucket = %+v", d)
	}
	if dayRes.Totals.Requests != 5 || dayRes.Totals.CoveredModels != 1 || dayRes.Totals.PTMicro != 7_750_500 {
		t.Fatalf("day totals = %+v", dayRes.Totals)
	}
}

func TestQueryPersonalUsage_ModelFilterByNameOrID(t *testing.T) {
	f := personalFixture(t)
	seedPersonalUsage(t, f)
	from := f.now.Add(-3 * time.Hour).Format(time.RFC3339)
	to := f.now.Add(time.Hour).Format(time.RFC3339)

	for _, filter := range []string{"gpt-x", "mdl_x"} {
		res, err := f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_o"), usage.PersonalQueryInput{
			Granularity: "hour", From: from, To: to, Model: filter,
		})
		if err != nil {
			t.Fatalf("filter %q: %v", filter, err)
		}
		if len(res.Buckets) != 2 {
			t.Fatalf("filter %q: buckets = %+v", filter, res.Buckets)
		}
		if len(res.Buckets[0].Models) != 1 || res.Buckets[0].Models[0].ModelID != "mdl_x" ||
			res.Buckets[0].PTMicro != 1_500_000 || res.Buckets[1].PTMicro != 2_000_000 {
			t.Fatalf("filter %q: bucket0 = %+v", filter, res.Buckets[0])
		}
		if len(res.ByModel) != 1 || res.ByModel[0].ModelID != "mdl_x" || res.ByModel[0].PTMicro != 3_500_000 ||
			res.ByModel[0].Requests != 5 || !approx(res.ByModel[0].Share, 1) {
			t.Fatalf("filter %q: by_model = %+v", filter, res.ByModel)
		}
		if res.Totals.Requests != 5 || res.Totals.TotalTokens != 700 || res.Totals.PTMicro != 3_500_000 || res.Totals.CoveredModels != 1 {
			t.Fatalf("filter %q: totals = %+v", filter, res.Totals)
		}
	}

	// Unknown model filter: empty result, no error, JSON-safe empty slices.
	res, err := f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_o"), usage.PersonalQueryInput{
		Granularity: "hour", From: from, To: to, Model: "no-such-model",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Buckets == nil || res.ByModel == nil || len(res.Buckets) != 0 || len(res.ByModel) != 0 ||
		res.Totals.Requests != 0 || res.Totals.PTMicro != 0 || res.Totals.CoveredModels != 0 {
		t.Fatalf("unknown model result = %+v", res)
	}
}

func TestQueryPersonalUsage_CostOnlyModelZeroPTAndNilHitRate(t *testing.T) {
	f := personalFixture(t)
	hour := f.now.Truncate(time.Hour)
	// Cost-only model (ledger row without an aggregate row) and a model whose
	// tokens have no cache input (hit rate 0, not null). The cost-only model
	// appears in the bucket/bymodel breakdowns but not in covered_models
	// (which counts distinct aggregate model ids, matching GET /personal/quota).
	insertPersonalCost(t, f, "req_pu_c1", hour.Add(-time.Hour), orgID, "usr_o", "mdl_cost", "legacy-model", 4_000_000)
	insertPersonalAggregate(t, f, "hour", hour.Add(-2*time.Hour), "usr_o", "mdl_x", 1, 0, 10, 0, 10)
	insertPersonalCost(t, f, "req_pu_c2", hour.Add(-2*time.Hour), orgID, "usr_o", "mdl_x", "gpt-x", 0)
	from := f.now.Add(-3 * time.Hour).Format(time.RFC3339)
	to := f.now.Add(time.Hour).Format(time.RFC3339)

	res, err := f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_o"), usage.PersonalQueryInput{
		Granularity: "hour", From: from, To: to,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ByModel) != 2 || res.ByModel[0].ModelID != "mdl_cost" || res.ByModel[0].ModelName != "legacy-model" ||
		res.ByModel[0].Requests != 0 || res.ByModel[0].PTMicro != 4_000_000 || res.ByModel[0].CacheHitRate != nil ||
		!approx(res.ByModel[0].Share, 1) {
		t.Fatalf("by_model[0] = %+v", res.ByModel[0])
	}
	// gpt-x: only tokens, zero pt → share 0 even though it has activity; the
	// cache hit rate denominator (input 0 + cache 0) is 0 → null.
	g := res.ByModel[1]
	if g.ModelID != "mdl_x" || g.PTMicro != 0 || g.Share != 0 || g.CacheHitRate != nil || g.Requests != 1 || g.TotalTokens != 10 {
		t.Fatalf("by_model[1] = %+v", g)
	}
	// The cost-only model appears in its bucket with 0 requests/tokens.
	if len(res.Buckets) != 2 || len(res.Buckets[0].Models) != 1 || res.Buckets[0].Models[0].ModelID != "mdl_x" ||
		res.Buckets[0].Models[0].Requests != 1 || res.Buckets[0].Models[0].PTMicro != 0 ||
		len(res.Buckets[1].Models) != 1 || res.Buckets[1].Models[0].ModelID != "mdl_cost" ||
		res.Buckets[1].Models[0].Requests != 0 || res.Buckets[1].Models[0].PTMicro != 4_000_000 {
		t.Fatalf("cost-only bucket = %+v", res.Buckets)
	}
	if res.Totals.CoveredModels != 1 || res.Totals.PTMicro != 4_000_000 || res.Totals.Requests != 1 {
		t.Fatalf("totals = %+v", res.Totals)
	}

	// Zero total pt: all shares are 0 (no division by zero) and a model with
	// no input/cache tokens has a null cache hit rate.
	insertPersonalAggregate(t, f, "hour", hour.Add(-2*time.Hour), "usr_b", "mdl_x", 2, 0, 10, 0, 10)
	empty, err := f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_b"), usage.PersonalQueryInput{
		Granularity: "hour", From: from, To: to,
	})
	if err != nil {
		t.Fatal(err)
	}
	if empty.Totals.PTMicro != 0 || empty.Totals.Requests != 2 || len(empty.ByModel) != 1 || empty.ByModel[0].Share != 0 ||
		empty.ByModel[0].CacheHitRate != nil {
		t.Fatalf("zero-pt result = %+v", empty)
	}
}

func TestQueryPersonalUsage_DefaultsAndValidation(t *testing.T) {
	f := personalFixture(t)

	// Defaults: day granularity, to = now, from = now - 24h.
	res, err := f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_o"), usage.PersonalQueryInput{})
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if res.Granularity != "day" || !res.To.Equal(f.now) || !res.From.Equal(f.now.Add(-usage.PersonalDefaultRange)) {
		t.Fatalf("defaults = from %v to %v granularity %q", res.From, res.To, res.Granularity)
	}
	if res.Buckets == nil || res.ByModel == nil {
		t.Fatalf("defaults returned nil slices: %+v", res)
	}

	// from defaults to to - 24h when only to is supplied.
	explicitTo := f.now.Add(-30 * time.Minute).Format(time.RFC3339)
	res, err = f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_o"), usage.PersonalQueryInput{To: explicitTo})
	if err != nil {
		t.Fatalf("to only: %v", err)
	}
	if !res.To.Equal(f.now.Add(-30*time.Minute)) || !res.From.Equal(f.now.Add(-30*time.Minute-usage.PersonalDefaultRange)) {
		t.Fatalf("to-only bounds = %v .. %v", res.From, res.To)
	}

	// Exactly 30 days is allowed.
	okFrom := f.now.Add(-30 * 24 * time.Hour).Format(time.RFC3339)
	if _, err := f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_o"), usage.PersonalQueryInput{
		From: okFrom, To: f.now.Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("30-day range rejected: %v", err)
	}

	var aerr *apperror.Error
	nowStr := f.now.Format(time.RFC3339)
	for _, tc := range []struct {
		name  string
		in    usage.PersonalQueryInput
		code  string
		param string
	}{
		{"bad granularity", usage.PersonalQueryInput{Granularity: "minute"}, "validation_failed", "granularity"},
		{"bad from", usage.PersonalQueryInput{From: "yesterday", To: nowStr}, "validation_failed", "from"},
		{"bad to", usage.PersonalQueryInput{From: f.now.Add(-time.Hour).Format(time.RFC3339), To: "tomorrow"}, "validation_failed", "to"},
		{"non-UTC offset", usage.PersonalQueryInput{From: f.now.Add(-time.Hour).Format("2006-01-02T15:04:05+08:00"), To: nowStr}, "validation_failed", "from"},
		{"from equals to", usage.PersonalQueryInput{From: nowStr, To: nowStr}, "validation_failed", "from"},
		{"from after to", usage.PersonalQueryInput{From: nowStr, To: f.now.Add(-time.Hour).Format(time.RFC3339)}, "validation_failed", "from"},
		{"span over 30 days", usage.PersonalQueryInput{From: f.now.Add(-30*24*time.Hour - time.Second).Format(time.RFC3339), To: nowStr}, "validation_failed", "to"},
	} {
		_, err := f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_o"), tc.in)
		if !errors.As(err, &aerr) || aerr.Code != tc.code || aerr.Param == nil || *aerr.Param != tc.param {
			t.Errorf("%s: err = %v, want %s param=%s", tc.name, err, tc.code, tc.param)
		}
	}
	// The 30-day span limit message is specific to personal usage.
	_, err = f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_o"), usage.PersonalQueryInput{
		From: f.now.Add(-30*24*time.Hour - time.Second).Format(time.RFC3339), To: nowStr,
	})
	if !errors.As(err, &aerr) || aerr.Message != "time range must be at most 30 days" {
		t.Fatalf("30-day message = %v", err)
	}

	// Server-side past bound: 「最多可查过去 30 天」 rejects a `from` earlier
	// than now - 30 days even when the span itself is <= 30 days (param from).
	// A start exactly 30 days ago, or within the 1-minute page clock-skew
	// grace, is accepted; an older start is rejected.
	for _, tc := range []struct {
		name  string
		from  time.Time
		to    time.Time
		valid bool
	}{
		{"from now-31d to now-1d", f.now.Add(-31 * 24 * time.Hour), f.now.Add(-24 * time.Hour), false},
		// Page loaded 2 minutes ago: from = that moment - 30d, to = that
		// moment -> span 30d, but from is older than server now - 30d by 2m.
		{"from now-30d-2m", f.now.Add(-30*24*time.Hour - 2*time.Minute), f.now.Add(-2 * time.Minute), false},
		{"from old window inside 30d", f.now.AddDate(-1, 0, 0), f.now.AddDate(-1, 0, 0).Add(7 * 24 * time.Hour), false},
		{"from now-30d exactly", f.now.Add(-30 * 24 * time.Hour), f.now, true},
		// Page loaded 30s ago: from = now-30d-30s is within the 1-minute grace.
		{"from now-30d within grace", f.now.Add(-30*24*time.Hour - 30*time.Second), f.now.Add(-30 * time.Second), true},
	} {
		_, err := f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_o"), usage.PersonalQueryInput{
			From: tc.from.Format(time.RFC3339), To: tc.to.Format(time.RFC3339),
		})
		if tc.valid {
			if err != nil {
				t.Errorf("%s: rejected: %v", tc.name, err)
			}
			continue
		}
		aerr = nil
		if !errors.As(err, &aerr) || aerr.Code != "validation_failed" || aerr.Param == nil || *aerr.Param != "from" {
			t.Errorf("%s: err = %v, want validation_failed param=from", tc.name, err)
			continue
		}
		if aerr.Message != "time range must be within the last 30 days" {
			t.Errorf("%s: message = %q", tc.name, aerr.Message)
		}
	}

	// Permissions: a user without an active membership in the org is 403; nil session is 401.
	_, err = f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_other"), usage.PersonalQueryInput{})
	if !errors.As(err, &aerr) || aerr.Code != "forbidden" {
		t.Fatalf("non-member err = %v, want forbidden", err)
	}
	_, err = f.svc.QueryPersonalUsage(context.Background(), nil, usage.PersonalQueryInput{})
	if !errors.As(err, &aerr) || aerr.Code != "unauthenticated" {
		t.Fatalf("nil session err = %v, want unauthenticated", err)
	}
}

// M10: a model renamed after historical usage was recorded must not split
// into two rows in by_model / buckets[].models. Breakdowns are keyed by
// model_id only; the display name is the current catalog name, falling back to
// the snapshotted ledger name when the model row is missing.
func TestQueryPersonalUsage_RenamedModelStaysOneRow(t *testing.T) {
	f := personalFixture(t)
	hour := f.now.Truncate(time.Hour)
	// Historical ledger rows (snapshot name "gpt-old") + aggregate rows for
	// the same model id; the catalog now names it "gpt-x" (from the fixture).
	insertPersonalCost(t, f, "req_rn_1", hour.Add(-time.Hour), orgID, "usr_o", "mdl_x", "gpt-old", 1_500_000)
	insertPersonalCost(t, f, "req_rn_2", hour.Add(10*time.Minute), orgID, "usr_o", "mdl_x", "gpt-x", 2_500_000)
	insertPersonalAggregate(t, f, "hour", hour.Add(-time.Hour), "usr_o", "mdl_x", 2, 100, 50, 10, 150)
	// A removed model with no catalog row keeps its snapshotted name.
	insertPersonalCost(t, f, "req_rn_old", hour.Add(-time.Hour), orgID, "usr_o", "mdl_gone", "legacy-model", 1_000_000)
	from := f.now.Add(-3 * time.Hour).Format(time.RFC3339)
	to := f.now.Add(time.Hour).Format(time.RFC3339)

	res, err := f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_o"), usage.PersonalQueryInput{
		Granularity: "hour", From: from, To: to,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Two rows total: mdl_x (renamed) once + mdl_gone once.
	if len(res.ByModel) != 2 {
		t.Fatalf("by_model = %+v, want 2 rows (renamed model not split)", res.ByModel)
	}
	if res.ByModel[0].ModelID != "mdl_x" || res.ByModel[0].ModelName != "gpt-x" ||
		res.ByModel[0].PTMicro != 4_000_000 || res.ByModel[0].Requests != 2 {
		t.Fatalf("by_model[0] = %+v, want mdl_x merged with catalog name gpt-x (4 pt, 2 requests)", res.ByModel[0])
	}
	if res.ByModel[1].ModelID != "mdl_gone" || res.ByModel[1].ModelName != "legacy-model" || res.ByModel[1].PTMicro != 1_000_000 {
		t.Fatalf("by_model[1] = %+v, want mdl_gone fallback snapshot name legacy-model", res.ByModel[1])
	}
	// Buckets: each bucket has one slice per model id (merged names, no split).
	if len(res.Buckets) != 2 {
		t.Fatalf("buckets = %+v", res.Buckets)
	}
	for _, b := range res.Buckets {
		seen := map[string]int{}
		for _, m := range b.Models {
			seen[m.ModelID]++
			if m.ModelName == "gpt-old" {
				t.Errorf("bucket %v still carries the stale snapshot name for mdl_x: %+v", b.BucketStart, m)
			}
		}
		if seen["mdl_x"] != 1 {
			t.Errorf("bucket %v mdl_x slices = %d, want 1 merged slice", b.BucketStart, seen["mdl_x"])
		}
	}
	// The first bucket has mdl_x (2.5 pt from the snapshot-named row) and
	// mdl_gone (1 pt); the second has mdl_x (2.5 pt).
	b0 := res.Buckets[0]
	var x0, gone0 *usage.PersonalModelSlice
	for i := range b0.Models {
		switch b0.Models[i].ModelID {
		case "mdl_x":
			x0 = &b0.Models[i]
		case "mdl_gone":
			gone0 = &b0.Models[i]
		}
	}
	if x0 == nil || x0.ModelName != "gpt-x" || x0.PTMicro != 1_500_000 {
		t.Fatalf("bucket0 mdl_x = %+v, want merged name gpt-x pt 1500000", x0)
	}
	if gone0 == nil || gone0.ModelName != "legacy-model" {
		t.Fatalf("bucket0 mdl_gone = %+v", gone0)
	}
	if res.Totals.PTMicro != 5_000_000 {
		t.Fatalf("totals pt = %d, want 5000000", res.Totals.PTMicro)
	}
	// Filtering by the catalog name also includes the snapshot-named rows of
	// the same model id (filter resolves to mdl_x).
	filtered, err := f.svc.QueryPersonalUsage(context.Background(), personalSess("usr_o"), usage.PersonalQueryInput{
		Granularity: "hour", From: from, To: to, Model: "gpt-x",
	})
	if err != nil || len(filtered.ByModel) != 1 || filtered.ByModel[0].ModelID != "mdl_x" || filtered.ByModel[0].PTMicro != 4_000_000 {
		t.Fatalf("filtered by renamed model = %+v %v", filtered, err)
	}
}
