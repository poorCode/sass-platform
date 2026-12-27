package server_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

type personalUsageModelSlice struct {
	ModelID     string `json:"model_id"`
	ModelName   string `json:"model_name"`
	Requests    int64  `json:"requests"`
	TotalTokens int64  `json:"total_tokens"`
	PTMicro     int64  `json:"pt_micro"`
}

type personalUsageBucket struct {
	BucketStart string                    `json:"bucket_start"`
	Requests    int64                     `json:"requests"`
	TotalTokens int64                     `json:"total_tokens"`
	PTMicro     int64                     `json:"pt_micro"`
	Models      []personalUsageModelSlice `json:"models"`
}

type personalUsageModelRow struct {
	ModelID         string   `json:"model_id"`
	ModelName       string   `json:"model_name"`
	Requests        int64    `json:"requests"`
	InputTokens     int64    `json:"input_tokens"`
	CacheReadTokens int64    `json:"cache_read_tokens"`
	TotalTokens     int64    `json:"total_tokens"`
	CacheHitRate    *float64 `json:"cache_hit_rate"`
	PTMicro         int64    `json:"pt_micro"`
	Share           float64  `json:"share"`
}

type personalUsageResp struct {
	Granularity string `json:"granularity"`
	From        string `json:"from"`
	To          string `json:"to"`
	Model       string `json:"model"`
	Totals      struct {
		Requests      int64 `json:"requests"`
		TotalTokens   int64 `json:"total_tokens"`
		PTMicro       int64 `json:"pt_micro"`
		CoveredModels int64 `json:"covered_models"`
	} `json:"totals"`
	Buckets []personalUsageBucket   `json:"buckets"`
	ByModel []personalUsageModelRow `json:"by_model"`
}

// seedPersonalUsageHTTP seeds the T-PQ-06 /personal/usage fixture for userID
// in e.orgID at fixed timestamps inside the current UTC day (so the assertions
// hold at any run time): hour buckets at day+1h and day+2h on two models, a
// day aggregate at the day start, plus another member's rows, a project-key
// ledger row (user_id NULL) and the same user's rows in a second org. Returns
// the day start, the two hour bucket starts and the model ids.
func seedPersonalUsageHTTP(t *testing.T, e *env, userID string) (day, h2, h1 time.Time, gptID, claudeID string) {
	t.Helper()
	now := time.Now().UTC()
	day = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	gptID, claudeID = "mdl_pu_gpt", "mdl_pu_claude"
	h2 = day.Add(1 * time.Hour)
	h1 = day.Add(2 * time.Hour)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_pu_other', 'pu-other@example.com', 'x', 'active') ON CONFLICT DO NOTHING`, nil},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_pu_other', 'usr_pu_other', $1, 'viewer', 'active') ON CONFLICT DO NOTHING`, []any{e.orgID}},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens)
			VALUES ($1, 'gpt-x', 'openai', 'router-a', ARRAY['text'], 128000, 4096), ($2, 'claude-x', 'anthropic', 'router-b', ARRAY['text'], 200000, 8192)
			ON CONFLICT (id) DO NOTHING`, []any{gptID, claudeID}},
		{`INSERT INTO organizations (id, name, status) VALUES ('org_pu_other', 'OtherPU', 'active') ON CONFLICT DO NOTHING`, nil},
		{`INSERT INTO projects (id, org_id, name, status) VALUES ('prj_pu_other', 'org_pu_other', 'other-project', 'active') ON CONFLICT DO NOTHING`, nil},
	} {
		if _, err := e.db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed personal usage base: %v", err)
		}
	}
	agg := func(gran string, at time.Time, org, user, modelID string, req, in, out, cache, total int64) {
		t.Helper()
		if _, err := e.db.Exec(`INSERT INTO usage_aggregates
			(granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id,
			 requests, input_tokens, output_tokens, cache_read_tokens, total_tokens)
			VALUES ($1,$2,$3,'prj_pu_1','key_pu_1',$4,$5,$6,$7,$8,$9,$10)`,
			gran, at, org, modelID, user, req, in, out, cache, total); err != nil {
			t.Fatalf("seed personal aggregate: %v", err)
		}
	}
	cost := func(reqID string, at time.Time, org string, user any, modelID, modelName string, pt int64) {
		t.Helper()
		if _, err := e.db.Exec(`INSERT INTO usage_costs
			(request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
			 list_cost_micro, multiplier_micro, pt_micro, price_version_id)
			VALUES ($1,$2,$3,'prj_pu_1','key_pu_1',$4,$5,$6,$7,1000000,$7,NULL)`,
			reqID, at, org, user, modelID, modelName, pt); err != nil {
			t.Fatalf("seed personal cost: %v", err)
		}
	}
	agg("hour", h2, e.orgID, userID, gptID, 2, 100, 50, 50, 200)
	agg("hour", h2, e.orgID, userID, claudeID, 1, 60, 20, 0, 80)
	agg("hour", h1, e.orgID, userID, gptID, 3, 300, 100, 100, 500)
	agg("day", day, e.orgID, userID, gptID, 5, 500, 100, 100, 700)
	// Noise: another member, a project-key ledger row and the other org.
	agg("hour", h2, e.orgID, "usr_pu_other", gptID, 9, 900, 90, 0, 990)
	agg("hour", day, "org_pu_other", userID, gptID, 7, 700, 70, 0, 770)
	cost("req_pu_http_1", h2.Add(10*time.Minute), e.orgID, userID, gptID, "gpt-x", 1_500_000)
	cost("req_pu_http_2", h2.Add(20*time.Minute), e.orgID, userID, claudeID, "claude-x", 3_250_500)
	cost("req_pu_http_3", h1.Add(5*time.Minute), e.orgID, userID, gptID, "gpt-x", 2_000_000)
	// The fourth gpt-x cost row lands in the h1 hour bucket too (same day).
	cost("req_pu_http_4", h1.Add(30*time.Minute), e.orgID, userID, gptID, "gpt-x", 1_000_000)
	cost("req_pu_http_b", h2.Add(15*time.Minute), e.orgID, "usr_pu_other", gptID, "gpt-x", 9_000_000)
	cost("req_pu_http_null", h2.Add(16*time.Minute), e.orgID, nil, gptID, "gpt-x", 8_000_000)
	cost("req_pu_http_org", h2.Add(17*time.Minute), "org_pu_other", userID, gptID, "gpt-x", 7_000_000)
	return day, h2, h1, gptID, claudeID
}

func defaultRangeQuery(t *testing.T, now time.Time) url.Values {
	t.Helper()
	return url.Values{
		"granularity": {"hour"},
		"from":        {now.Add(-3 * time.Hour).Format(time.RFC3339)},
		"to":          {now.Add(time.Hour).Format(time.RFC3339)},
	}
}

func decodePersonalUsage(t *testing.T, body []byte) personalUsageResp {
	t.Helper()
	var out personalUsageResp
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode personal usage: %v (%s)", err, body)
	}
	return out
}

// T-PQ-06 (personal usage part): GET /personal/usage returns only the
// session user's own data: hour/day buckets, totals, per-model slices,
// by_model with cache hit rate and share, the model filter (by public name or
// internal id) including the daily trend, the 30-day cap and 400 validation.
// Any active role (including Viewer) can read only their own rows; another
// member in the same org never sees them and another org's rows are excluded.
func TestHTTP_PersonalUsage(t *testing.T) {
	e, _ := startServer(t)
	e.seedUser("usr_pu_viewer", "mem_pu_viewer", "pu-viewer@example.com", rbac.RoleViewer)
	e.seedUser("usr_pu_dev", "mem_pu_dev", "pu-dev@example.com", rbac.RoleDeveloper)
	ownerCookies, _ := e.login(e.email, e.pw)
	viewerCookies, _ := e.login("pu-viewer@example.com", e.pw)
	devCookies, _ := e.login("pu-dev@example.com", e.pw)

	// The owner has no rows yet: 200 with empty JSON arrays.
	resp, body := e.doJSON(http.MethodGet, "/console/api/personal/usage", nil, ownerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET empty = %d %s", resp.StatusCode, body)
	}
	empty := decodePersonalUsage(t, body)
	if empty.Buckets == nil || empty.ByModel == nil || len(empty.Buckets) != 0 || len(empty.ByModel) != 0 ||
		empty.Totals.Requests != 0 || empty.Totals.PTMicro != 0 || empty.Totals.CoveredModels != 0 || empty.Granularity != "day" {
		t.Fatalf("empty personal usage = %+v (%s)", empty, body)
	}

	day, _, _, gptID, claudeID := seedPersonalUsageHTTP(t, e, "usr_pu_viewer")
	now := time.Now().UTC()
	// The whole current UTC day covers both fixed hour buckets (h2, h1).
	fromDay := day.Format(time.RFC3339)
	toDay := day.Add(24 * time.Hour).Format(time.RFC3339)
	q := url.Values{
		"granularity": {"hour"},
		"from":        {fromDay},
		"to":          {toDay},
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/usage?"+q.Encode(), nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer GET = %d %s", resp.StatusCode, body)
	}
	got := decodePersonalUsage(t, body)
	if got.Granularity != "hour" || got.From != fromDay || got.To != toDay {
		t.Fatalf("meta = %+v", got)
	}
	// Ascending buckets; own rows only (never usr_pu_other, user_id NULL, or
	// org_pu_other).
	var bucketHours []string
	for _, b := range got.Buckets {
		bucketHours = append(bucketHours, b.BucketStart)
	}
	if len(bucketHours) != 2 || bucketHours[0] >= bucketHours[1] {
		t.Fatalf("buckets = %+v", got.Buckets)
	}
	if got.Buckets[0].Requests != 3 || got.Buckets[0].TotalTokens != 280 || got.Buckets[0].PTMicro != 4_750_500 {
		t.Fatalf("bucket0 = %+v", got.Buckets[0])
	}
	if len(got.Buckets[0].Models) != 2 || got.Buckets[0].Models[0].ModelID != claudeID ||
		got.Buckets[0].Models[0].ModelName != "claude-x" || got.Buckets[0].Models[0].PTMicro != 3_250_500 ||
		got.Buckets[0].Models[1].ModelID != gptID || got.Buckets[0].Models[1].PTMicro != 1_500_000 {
		t.Fatalf("bucket0 models = %+v", got.Buckets[0].Models)
	}
	if got.Buckets[1].Requests != 3 || got.Buckets[1].PTMicro != 3_000_000 || len(got.Buckets[1].Models) != 1 {
		t.Fatalf("bucket1 = %+v", got.Buckets[1])
	}
	// Totals: own rows only (6 requests / 780 tokens / 7.7505 pt / 2 models).
	if got.Totals.Requests != 6 || got.Totals.TotalTokens != 780 || got.Totals.PTMicro != 7_750_500 || got.Totals.CoveredModels != 2 {
		t.Fatalf("totals = %+v", got.Totals)
	}
	if len(got.ByModel) != 2 {
		t.Fatalf("by_model = %+v", got.ByModel)
	}
	g, c := got.ByModel[0], got.ByModel[1]
	if g.ModelID != gptID || g.ModelName != "gpt-x" || g.Requests != 5 || g.InputTokens != 400 ||
		g.CacheReadTokens != 150 || g.TotalTokens != 700 || g.PTMicro != 4_500_000 {
		t.Fatalf("gpt-x = %+v", g)
	}
	// hit rate = 150 / (400 + 150) = 0.2727; share = 4.5 / 7.7505 = 0.5806.
	if g.CacheHitRate == nil || *g.CacheHitRate < 0.2727 || *g.CacheHitRate > 0.2728 || g.Share < 0.5806 || g.Share > 0.5807 {
		t.Fatalf("gpt-x rates = hit %v share %v", g.CacheHitRate, g.Share)
	}
	if c.ModelID != claudeID || c.ModelName != "claude-x" || c.Requests != 1 || c.InputTokens != 60 ||
		c.CacheReadTokens != 0 || c.TotalTokens != 80 || c.PTMicro != 3_250_500 || c.CacheHitRate == nil || *c.CacheHitRate != 0 {
		t.Fatalf("claude-x = %+v", c)
	}
	if c.Share < 0.4193 || c.Share > 0.4194 {
		t.Fatalf("claude-x share = %v", c.Share)
	}
	for _, leak := range []string{"990", "8000000", "7000000", "usr_pu_other"} {
		if strings.Contains(string(body), leak) {
			t.Fatalf("personal usage leaked other data (%s): %s", leak, body)
		}
	}

	// The dev sees their own (empty) view; never the viewer's rows.
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/usage?"+q.Encode(), nil, devCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dev GET = %d %s", resp.StatusCode, body)
	}
	if dev := decodePersonalUsage(t, body); len(dev.Buckets) != 0 || len(dev.ByModel) != 0 || dev.Totals.Requests != 0 {
		t.Fatalf("dev saw another member's usage: %+v", dev)
	}

	// The owner's view is also empty (the viewer's rows are not visible).
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/usage?"+q.Encode(), nil, ownerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner GET = %d %s", resp.StatusCode, body)
	}
	if own := decodePersonalUsage(t, body); len(own.Buckets) != 0 || own.Totals.Requests != 0 {
		t.Fatalf("owner saw viewer's usage: %+v", own)
	}

	// Model filter by public name and internal id: same narrowed result.
	for _, model := range []string{"gpt-x", gptID} {
		fq := url.Values{}
		for k, v := range q {
			fq[k] = v
		}
		fq.Set("model", model)
		resp, body = e.doJSON(http.MethodGet, "/console/api/personal/usage?"+fq.Encode(), nil, viewerCookies, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("model=%s GET = %d %s", model, resp.StatusCode, body)
		}
		m := decodePersonalUsage(t, body)
		if m.Model != gptID {
			t.Fatalf("model=%s resolved to %q, want %s", model, m.Model, gptID)
		}
		if len(m.Buckets) != 2 || m.Buckets[0].PTMicro != 1_500_000 || m.Buckets[1].PTMicro != 3_000_000 ||
			len(m.Buckets[0].Models) != 1 || m.Buckets[0].Models[0].ModelID != gptID {
			t.Fatalf("model=%s buckets = %+v", model, m.Buckets)
		}
		if len(m.ByModel) != 1 || m.ByModel[0].ModelID != gptID || m.ByModel[0].PTMicro != 4_500_000 || m.ByModel[0].Share != 1 {
			t.Fatalf("model=%s by_model = %+v", model, m.ByModel)
		}
		if m.Totals.Requests != 5 || m.Totals.TotalTokens != 700 || m.Totals.PTMicro != 4_500_000 || m.Totals.CoveredModels != 1 {
			t.Fatalf("model=%s totals = %+v", model, m.Totals)
		}
	}

	// Single-model daily trend: same endpoint with model + granularity=day.
	dq := url.Values{
		"granularity": {"day"},
		"model":       {"gpt-x"},
		"from":        {day.Add(-24 * time.Hour).Format(time.RFC3339)},
		"to":          {now.Add(24 * time.Hour).Format(time.RFC3339)},
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/usage?"+dq.Encode(), nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("day trend GET = %d %s", resp.StatusCode, body)
	}
	trend := decodePersonalUsage(t, body)
	if trend.Granularity != "day" || len(trend.Buckets) == 0 {
		t.Fatalf("day trend buckets = %+v", trend.Buckets)
	}
	// Today's UTC day bucket carries the 5 gpt-x requests / 700 tokens / 4.5 pt
	// (1.5 + 2.0 + 1.0 from the three gpt-x cost rows in the day range).
	var todayBucket *personalUsageBucket
	for i := range trend.Buckets {
		if trend.Buckets[i].BucketStart == day.Format(time.RFC3339) {
			todayBucket = &trend.Buckets[i]
		}
	}
	if todayBucket == nil || todayBucket.Requests != 5 || todayBucket.TotalTokens != 700 || todayBucket.PTMicro != 4_500_000 {
		t.Fatalf("today day bucket = %+v (all %+v)", todayBucket, trend.Buckets)
	}
	if len(trend.ByModel) != 1 || trend.ByModel[0].ModelID != gptID {
		t.Fatalf("day trend by_model = %+v", trend.ByModel)
	}

	// Range cap: exactly 30 days allowed; 30 days + 1 second → 400 with the
	// personal-specific message; from >= to and bad timestamps → 400.
	nowStr := now.Format(time.RFC3339)
	ok30 := url.Values{"from": {now.Add(-30 * 24 * time.Hour).Format(time.RFC3339)}, "to": {nowStr}}
	if resp, body := e.doJSON(http.MethodGet, "/console/api/personal/usage?"+ok30.Encode(), nil, viewerCookies, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("exactly 30 days = %d %s", resp.StatusCode, body)
	}
	for _, tc := range []struct {
		name, query, param string
	}{
		{"over 30 days", "from=" + url.QueryEscape(now.Add(-30*24*time.Hour-time.Second).Format(time.RFC3339)) + "&to=" + url.QueryEscape(nowStr), "to"},
		{"bad granularity", "granularity=minute", "granularity"},
		{"bad from", "from=yesterday&to=" + url.QueryEscape(nowStr), "from"},
		{"bad to", "from=" + url.QueryEscape(now.Add(-time.Hour).Format(time.RFC3339)) + "&to=tomorrow", "to"},
		{"non-UTC offset", "from=" + url.QueryEscape(now.Add(-time.Hour).Format("2006-01-02T15:04:05+08:00")) + "&to=" + url.QueryEscape(nowStr), "from"},
		{"from equals to", "from=" + url.QueryEscape(nowStr) + "&to=" + url.QueryEscape(nowStr), "from"},
		{"from after to", "from=" + url.QueryEscape(nowStr) + "&to=" + url.QueryEscape(now.Add(-time.Hour).Format(time.RFC3339)), "from"},
	} {
		resp, body := e.doJSON(http.MethodGet, "/console/api/personal/usage?"+tc.query, nil, viewerCookies, "")
		if resp.StatusCode != http.StatusBadRequest || errorCodeFromBody(t, body) != "validation_failed" {
			t.Errorf("%s: status = %d %s, want 400 validation_failed", tc.name, resp.StatusCode, body)
		}
		var env struct {
			Error struct {
				Param *string `json:"param"`
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &env)
		if env.Error.Param == nil || *env.Error.Param != tc.param {
			t.Errorf("%s: param = %v, want %s", tc.name, env.Error.Param, tc.param)
		}
	}
	_, body = e.doJSON(http.MethodGet, "/console/api/personal/usage?from="+url.QueryEscape(now.Add(-30*24*time.Hour-time.Second).Format(time.RFC3339))+"&to="+url.QueryEscape(nowStr), nil, viewerCookies, "")
	if !strings.Contains(string(body), "time range must be at most 30 days") {
		t.Fatalf("30-day span limit message missing: %s", body)
	}

	// Past bound: a 30-day window ending yesterday is rejected (now - 31d is
	// outside「最多可查过去 30 天」) even though its span is <= 30 days.
	pastBound := url.Values{
		"from": {now.Add(-31 * 24 * time.Hour).Format(time.RFC3339)},
		"to":   {now.Add(-24 * time.Hour).Format(time.RFC3339)},
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/usage?"+pastBound.Encode(), nil, viewerCookies, "")
	if resp.StatusCode != http.StatusBadRequest || errorCodeFromBody(t, body) != "validation_failed" {
		t.Fatalf("past bound status = %d %s, want 400 validation_failed", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), `"param":"from"`) || !strings.Contains(string(body), "time range must be within the last 30 days") {
		t.Fatalf("past bound body = %s, want param=from + within-last-30-days message", body)
	}

	// Unauthenticated → 401.
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/usage", nil, nil, "")
	if resp.StatusCode != http.StatusUnauthorized || errorCodeFromBody(t, body) != "unauthenticated" {
		t.Fatalf("unauthenticated = %d %s", resp.StatusCode, body)
	}
}
