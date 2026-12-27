package usage

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/timeparams"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

// Personal usage limits (docs/api/console-api.md §2.11, ADR-0023): the
// session user's own usage range is capped at 30 days and defaults to the
// last 24 hours at day granularity.
const (
	// PersonalMaxRangeDays caps GET /personal/usage; longer ranges are 400.
	PersonalMaxRangeDays = 30
	// PersonalPastBoundDays is the earliest allowed `from` (now - 30 days):
	// "最多可查过去 30 天" is enforced server-side, not only in the web client.
	PersonalPastBoundDays = 30
	// PersonalPastBoundGrace allows a small clock skew between the web page
	// that built `from` (e.g. 近 30 天 = page load time minus 30d) and the API
	// request a moment later, matching validatePersonalCustomRange's 1-minute
	// tolerance in web/src/lib/personalUsageModel.ts.
	PersonalPastBoundGrace = time.Minute
	// PersonalDefaultRange is the default window when `from` is omitted.
	PersonalDefaultRange = 24 * time.Hour
	// PersonalDefaultGranularity is the default granularity.
	PersonalDefaultGranularity = GranularityDay
)

// PersonalQueryInput is the input of QueryPersonalUsage.
type PersonalQueryInput struct {
	Granularity string
	Model       string
	From        string
	To          string
}

// PersonalModelSlice is one model's share of a personal usage bucket
// (「总量 / 按模型」 toggle).
type PersonalModelSlice struct {
	ModelID     string
	ModelName   string
	Requests    int64
	TotalTokens int64
	PTMicro     int64
}

// PersonalBucket is one UTC hour/day bucket of the session user's usage with
// its per-model breakdown, ordered ascending by BucketStart.
type PersonalBucket struct {
	BucketStart time.Time
	Requests    int64
	TotalTokens int64
	PTMicro     int64
	Models      []PersonalModelSlice
}

// PersonalModelRow is one row of the range's 按模型细分 breakdown.
type PersonalModelRow struct {
	ModelID         string
	ModelName       string
	Requests        int64
	InputTokens     int64
	CacheReadTokens int64
	TotalTokens     int64
	CacheHitRate    *float64
	PTMicro         int64
	Share           float64
}

// PersonalTotals is the range total for the session user's own calls.
type PersonalTotals struct {
	Requests      int64
	TotalTokens   int64
	PTMicro       int64
	CoveredModels int64
}

// PersonalUsageResult is the GET /personal/usage response.
type PersonalUsageResult struct {
	Granularity string
	From        time.Time
	To          time.Time
	Model       string
	Totals      PersonalTotals
	Buckets     []PersonalBucket
	ByModel     []PersonalModelRow
}

// modelNames tracks the display name of one model_id in the personal
// breakdown. Breakdowns group by model_id only (usage_costs snapshots
// model_name at event time, so a model renamed later would otherwise split
// into two rows); the display name prefers the current catalog name (models
// table) and falls back to the snapshotted ledger name when the model row is
// missing.
type modelNames struct {
	catalog  string
	snapshot string
}

func (n modelNames) display(id string) string {
	if n.catalog != "" {
		return n.catalog
	}
	if n.snapshot != "" {
		return n.snapshot
	}
	return id
}

type personalAcc struct {
	requests, input, cache, tokens, pt int64
}

// QueryPersonalUsage returns the session user's own usage and pt spend in the
// session's current Organization over [from, to) (UTC, ≤ 30 days): totals,
// ascending hour/day buckets with per-model slices for the 「总量 / 按模型」
// toggle, and the range's by-model breakdown (cache hit rate = cache_read /
// (input + cache_read), nullable when the denominator is 0; share = model pt /
// range pt, 0 when range pt is 0). Requests/tokens come from
// usage_aggregates filtered by user_id; pt comes from the usage_costs ledger.
// A `model` filter (internal id or public model_name) narrows every series.
func (s *Service) QueryPersonalUsage(ctx context.Context, sess *auth.Session, in PersonalQueryInput) (*PersonalUsageResult, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	if sess == nil || sess.UserID == "" {
		return nil, apperror.Unauthenticated()
	}
	gran, err := parseGranularity(in.Granularity)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now().UTC()
	to, err := timeparams.ParseOptional("to", in.To, now)
	if err != nil {
		return nil, err
	}
	from, err := timeparams.ParseOptional("from", in.From, to.Add(-PersonalDefaultRange))
	if err != nil {
		return nil, err
	}
	if err := timeparams.ValidateRange(from, to, 0); err != nil {
		return nil, err
	}
	if to.Sub(from) > time.Duration(PersonalMaxRangeDays)*24*time.Hour {
		return nil, apperror.ValidationFailed("to", "time range must be at most 30 days")
	}
	if earliest := now.Add(-time.Duration(PersonalPastBoundDays) * 24 * time.Hour).Add(-PersonalPastBoundGrace); from.Before(earliest) {
		return nil, apperror.ValidationFailed("from", "time range must be within the last 30 days")
	}
	modelID, err := resolveModel(ctx, s.db, in.Model)
	if err != nil {
		return nil, err
	}

	scoped := tenant.NewScoped(s.db, scope)

	// names records the display names per model_id (catalog name preferred,
	// snapshotted ledger name as fallback) without splitting rows on rename.
	names := map[string]*modelNames{}
	observeName := func(id, catalog, snapshot string) {
		n, ok := names[id]
		if !ok {
			n = &modelNames{}
			names[id] = n
		}
		if catalog != "" {
			n.catalog = catalog
		}
		if snapshot != "" && n.snapshot == "" {
			n.snapshot = snapshot
		}
	}
	displayName := func(id string) string {
		if n, ok := names[id]; ok {
			return n.display(id)
		}
		return id
	}

	// 1) usage_aggregates: requests / input / cache_read / total tokens per
	// bucket × model (keyed by model_id).
	type bucketAcc struct {
		start                time.Time
		requests, tokens, pt int64
		models               map[string]*PersonalModelSlice
	}
	bucketsByStart := map[time.Time]*bucketAcc{}
	getBucket := func(at time.Time) *bucketAcc {
		at = at.UTC()
		b, ok := bucketsByStart[at]
		if !ok {
			b = &bucketAcc{start: at, models: map[string]*PersonalModelSlice{}}
			bucketsByStart[at] = b
		}
		return b
	}
	rangeAcc := map[string]*personalAcc{}
	getRange := func(id string) *personalAcc {
		a, ok := rangeAcc[id]
		if !ok {
			a = &personalAcc{}
			rangeAcc[id] = a
		}
		return a
	}
	getSlice := func(b *bucketAcc, id string) *PersonalModelSlice {
		m, ok := b.models[id]
		if !ok {
			m = &PersonalModelSlice{ModelID: id}
			b.models[id] = m
		}
		return m
	}

	// covered tracks the distinct model ids with an aggregate row in the range
	// (same口径 as GET /personal/quota's count(DISTINCT model_id)).
	covered := map[string]struct{}{}
	aggRows, err := scoped.Query(ctx, `
		SELECT ua.bucket_start, ua.model_id, coalesce(m.model_name, ''),
		       coalesce(sum(ua.requests), 0)::bigint, coalesce(sum(ua.input_tokens), 0)::bigint,
		       coalesce(sum(ua.cache_read_tokens), 0)::bigint, coalesce(sum(ua.total_tokens), 0)::bigint
		FROM usage_aggregates ua
		LEFT JOIN models m ON m.id = ua.model_id
		WHERE ua.org_id = $1 AND ua.user_id = $2 AND ua.granularity = $3
		  AND ua.bucket_start >= $4 AND ua.bucket_start < $5
		  AND ($6 = '' OR ua.model_id = $6)
		GROUP BY ua.bucket_start, ua.model_id, m.model_name
		ORDER BY ua.bucket_start ASC, ua.model_id ASC`, sess.UserID, gran, from, to, modelID)
	if err != nil {
		return nil, fmt.Errorf("usage: personal aggregate buckets: %w", err)
	}
	for aggRows.Next() {
		var at time.Time
		var id, catalogName string
		var req, inTok, cacheTok, tok int64
		if err := aggRows.Scan(&at, &id, &catalogName, &req, &inTok, &cacheTok, &tok); err != nil {
			aggRows.Close()
			return nil, fmt.Errorf("usage: scan personal aggregate bucket: %w", err)
		}
		observeName(id, catalogName, "")
		covered[id] = struct{}{}
		b := getBucket(at)
		b.requests += req
		b.tokens += tok
		sl := getSlice(b, id)
		sl.Requests += req
		sl.TotalTokens += tok
		ra := getRange(id)
		ra.requests += req
		ra.input += inTok
		ra.cache += cacheTok
		ra.tokens += tok
	}
	if err := aggRows.Close(); err != nil {
		return nil, fmt.Errorf("usage: close personal aggregate buckets: %w", err)
	}
	if err := aggRows.Err(); err != nil {
		return nil, fmt.Errorf("usage: personal aggregate buckets rows: %w", err)
	}

	// 2) usage_costs ledger: pt per bucket × model (event time truncated to
	// the UTC hour/day bucket). Grouped by model_id only; the snapshotted
	// model_name is the fallback display name when the model row is missing.
	costRows, err := scoped.Query(ctx, `
		SELECT date_trunc($6, uc.event_time AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS bucket,
		       uc.model_id, max(uc.model_name), coalesce(max(m.model_name), ''),
		       coalesce(sum(uc.pt_micro), 0)::bigint
		FROM usage_costs uc
		LEFT JOIN models m ON m.id = uc.model_id
		WHERE uc.org_id = $1 AND uc.user_id = $2
		  AND uc.event_time >= $3 AND uc.event_time < $4
		  AND ($5 = '' OR uc.model_id = $5)
		GROUP BY bucket, uc.model_id
		ORDER BY bucket ASC, uc.model_id ASC`, sess.UserID, from, to, modelID, gran)
	if err != nil {
		return nil, fmt.Errorf("usage: personal cost buckets: %w", err)
	}
	for costRows.Next() {
		var at time.Time
		var id, snapshotName, catalogName string
		var pt int64
		if err := costRows.Scan(&at, &id, &snapshotName, &catalogName, &pt); err != nil {
			costRows.Close()
			return nil, fmt.Errorf("usage: scan personal cost bucket: %w", err)
		}
		observeName(id, catalogName, snapshotName)
		b := getBucket(at)
		b.pt += pt
		getSlice(b, id).PTMicro += pt
		getRange(id).pt += pt
	}
	if err := costRows.Close(); err != nil {
		return nil, fmt.Errorf("usage: close personal cost buckets: %w", err)
	}
	if err := costRows.Err(); err != nil {
		return nil, fmt.Errorf("usage: personal cost buckets rows: %w", err)
	}

	// Assemble ascending buckets.
	starts := make([]time.Time, 0, len(bucketsByStart))
	for at := range bucketsByStart {
		starts = append(starts, at)
	}
	sort.Slice(starts, func(i, j int) bool { return starts[i].Before(starts[j]) })
	buckets := make([]PersonalBucket, 0, len(starts))
	for _, at := range starts {
		b := bucketsByStart[at]
		models := make([]PersonalModelSlice, 0, len(b.models))
		for id, m := range b.models {
			cp := *m
			cp.ModelName = displayName(id)
			models = append(models, cp)
		}
		sort.Slice(models, func(i, j int) bool {
			if models[i].PTMicro != models[j].PTMicro {
				return models[i].PTMicro > models[j].PTMicro
			}
			if models[i].Requests != models[j].Requests {
				return models[i].Requests > models[j].Requests
			}
			if models[i].ModelName != models[j].ModelName {
				return models[i].ModelName < models[j].ModelName
			}
			return models[i].ModelID < models[j].ModelID
		})
		buckets = append(buckets, PersonalBucket{
			BucketStart: b.start, Requests: b.requests, TotalTokens: b.tokens, PTMicro: b.pt, Models: models,
		})
	}

	var totals PersonalTotals
	for _, b := range buckets {
		totals.Requests += b.Requests
		totals.TotalTokens += b.TotalTokens
		totals.PTMicro += b.PTMicro
	}
	totals.CoveredModels = int64(len(covered))

	// Assemble the range by-model rows: ordered by pt desc, requests desc,
	// name asc; rates and shares filled from the range totals.
	ids := make([]string, 0, len(rangeAcc))
	for id := range rangeAcc {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := rangeAcc[ids[i]], rangeAcc[ids[j]]
		if a.pt != b.pt {
			return a.pt > b.pt
		}
		if a.requests != b.requests {
			return a.requests > b.requests
		}
		if ni, nj := displayName(ids[i]), displayName(ids[j]); ni != nj {
			return ni < nj
		}
		return ids[i] < ids[j]
	})
	byModel := make([]PersonalModelRow, 0, len(ids))
	for _, id := range ids {
		a := rangeAcc[id]
		row := PersonalModelRow{
			ModelID:         id,
			ModelName:       displayName(id),
			Requests:        a.requests,
			InputTokens:     a.input,
			CacheReadTokens: a.cache,
			TotalTokens:     a.tokens,
			PTMicro:         a.pt,
		}
		if denom := a.input + a.cache; denom > 0 {
			rate := float64(a.cache) / float64(denom)
			row.CacheHitRate = &rate
		}
		if totals.PTMicro > 0 {
			row.Share = float64(a.pt) / float64(totals.PTMicro)
		}
		byModel = append(byModel, row)
	}

	return &PersonalUsageResult{
		Granularity: gran,
		From:        from,
		To:          to,
		Model:       modelID,
		Totals:      totals,
		Buckets:     buckets,
		ByModel:     byModel,
	}, nil
}
