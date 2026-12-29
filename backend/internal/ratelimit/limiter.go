package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/core/logc"
)

// Dimension names one rate-limit/quota dimension
// (docs/data/quota-and-rate-limit.md §1, §2).
type Dimension string

// Rate-limit dimensions.
const (
	DimensionNone         Dimension = ""
	DimensionConcurrency  Dimension = "concurrency"
	DimensionRPM          Dimension = "rpm"
	DimensionTPM          Dimension = "tpm"
	DimensionMonthlyQuota Dimension = "monthly_quota"
	// DimensionPersonalQuota is the fifth dimension: a Personal API Key's
	// monthly pt budget (Personal Quota, ADR-0023), decided after the
	// project's concurrency → RPM → TPM → monthly token quota.
	DimensionPersonalQuota Dimension = "personal_quota"
)

// Error is returned for invalid Acquire input or when the quota source (PG)
// cannot be read. Redis rate-limit failures never surface as errors: the
// limiter fails open (ADR-0007).
var (
	ErrInvalidInput  = errors.New("ratelimit: project_id and request_id are required")
	ErrLeaseReleased = errors.New("ratelimit: lease already released")
)

// EventKind classifies an observation emitted by the Limiter.
type EventKind string

// Observer event kinds.
const (
	// EventFailOpen fires when the limiter Redis failed and the request was
	// allowed anyway (ADR-0007, docs/operations/testing-strategy.md §2.4).
	EventFailOpen EventKind = "fail_open"
	// EventRejected fires when a request was rejected by a dimension.
	EventRejected EventKind = "rejected"
	// EventReconcileDiff fires when the daily monthly-quota reconciliation
	// corrects a Redis counter (daily reconciliation difference alert,
	// docs/operations/observability.md §4).
	EventReconcileDiff EventKind = "reconcile_diff"
)

// Event is emitted to an Observer for metrics/alerting.
type Event struct {
	Kind      EventKind
	ProjectID string
	// OrgID / UserID identify the member of an EventReconcileDiff event for
	// the personal quota reconciliation (empty for project events).
	OrgID     string
	UserID    string
	Dimension Dimension
	// Diff is the reconciliation difference (RedisBefore - UsageEventsTokens
	// for project events; RedisBefore - UsageCostsPTMicro for personal events)
	// for EventReconcileDiff events.
	Diff int64
	// Ratio is |Diff| / max(UsageEventsTokens, 1) for EventReconcileDiff
	// events (the alerting unit, > 0.001 = 0.1%).
	Ratio float64
	Err   error
}

// Observer receives limiter events. Implementations must be safe for
// concurrent use and must not block (called on the request hot path).
type Observer interface {
	Observe(Event)
}

// ObserverFunc adapts a function to Observer.
type ObserverFunc func(Event)

// Observe implements Observer.
func (f ObserverFunc) Observe(e Event) { f(e) }

// NoopObserver discards events.
type NoopObserver struct{}

// Observe implements Observer.
func (NoopObserver) Observe(Event) {}

// PersonalLimit is the personal quota context of an AcquireInput. A nil
// Personal on AcquireInput means no personal dimension (Project API Key, or a
// 不扣预算模型 / pt 倍率 = 0 call which skips the personal check entirely).
type PersonalLimit struct {
	// OrgID and UserID identify the owning Membership (the dimension is per
	// (org_id, user_id)).
	OrgID  string
	UserID string
	// ReservePTMicro is the reservation in pt micro-units computed from the
	// request estimates, the request-time model price and pt multiplier
	// (ptcalc.ReservePT). Must be >= 0.
	ReservePTMicro int64
}

// AcquireInput is the input of one rate-limit decision.
type AcquireInput struct {
	// ProjectID is the project owning the quota (all dimensions are per project).
	ProjectID string
	// RequestID is the unique request id (req_...); it is the RPM ZSET member
	// and the concurrency lease identity.
	RequestID string
	// ReserveTokens is the reservation for the TPM window and the monthly
	// quota: input estimate + min(max_completion_tokens, model default output
	// limit), see ReserveTokens.
	ReserveTokens int
	// Personal enables the fifth dimension (Personal Quota) when non-nil.
	Personal *PersonalLimit
}

// ReleaseUsage is the actual usage reported when a Lease is released. The TPM
// window and project monthly quota reconcile by Tokens - reserved tokens; the
// personal quota reconciles by PTMicro - reserved pt (may be negative).
type ReleaseUsage struct {
	// Tokens is the actual total token count of the request.
	Tokens int
	// PTMicro is the actual pt cost from the shared pt rule (ptcalc) using
	// the request-start price/multiplier snapshot and the actual usage; 0
	// when the personal dimension was not used.
	PTMicro int64
}

// Result is the outcome of Acquire.
type Result struct {
	// Allowed is true when every dimension passed (or the limiter Redis was
	// unavailable and the request failed open).
	Allowed bool
	// Dimension is the first exceeded dimension when Allowed is false.
	Dimension Dimension
	// Quota is the effective quota used for the decision.
	Quota Quota
	// PersonalQuotaMicro is the effective monthly personal quota used for the
	// decision (0 when the personal dimension was not evaluated).
	PersonalQuotaMicro int64
	// Lease tracks the concurrency lease and is non-nil whenever Allowed is
	// true. The caller must Release it when the request finishes.
	Lease *Lease
	// FailOpen is true when the decision was allowed without consulting Redis
	// because the limiter Redis failed (or no store was configured).
	FailOpen bool

	// Rate-limit header values (docs/api/v1-contract.md §6).
	LimitRequests     int
	RemainingRequests int
	ResetRequestsMs   int64
	LimitTokens       int64
	RemainingTokens   int64
	ResetTokensMs     int64
	// RetryAfterMs is the suggested retry delay in milliseconds (0 when not
	// applicable, e.g. quota_exceeded).
	RetryAfterMs int64
}

// Lease is an active concurrency lease for one in-flight request.
type Lease struct {
	limiter   *Limiter
	projectID string
	requestID string
	reserved  int
	failOpen  bool
	released  atomic.Bool

	// Personal quota reservation state (personalEnabled is false when the
	// request did not use the personal dimension).
	personalEnabled  bool
	personalPrefix   string
	personalReserved int64
}

// ReleaseResult is the outcome of Lease.Release.
type ReleaseResult struct {
	// Released is true when the concurrency lease was still held and released.
	Released bool
	// Delta is actual - reserved applied to the TPM window and monthly quota.
	Delta         int64
	SliceTokens   int64
	TotalTokens   int64
	MonthlyTokens int64
	// PersonalPTMicro is the personal quota counter after the release
	// (0 when the personal dimension was not used).
	PersonalPTMicro int64
}

// Acquire runs the single atomic Lua decision + deduction
// (docs/data/quota-and-rate-limit.md §2, §3): concurrency → RPM → TPM
// (reserve) → monthly quota. The first exceeded dimension rejects the request
// and rolls back all earlier deductions; later dimensions are not recorded.
//
// Redis unavailability fails open: Acquire returns an allowed Result with
// FailOpen=true, increments the fail-open counter, notifies the Observer and
// logs a warning (ADR-0007). An error is returned only for invalid input or
// when the quota source cannot be read.
func (l *Limiter) Acquire(ctx context.Context, in AcquireInput) (*Result, error) {
	if in.ProjectID == "" || in.RequestID == "" {
		return nil, ErrInvalidInput
	}
	reserve := in.ReserveTokens
	if reserve < 0 {
		reserve = 0
	}
	var personalEnabled bool
	var personalPrefix string
	var reservePT int64
	var personalQuota int64
	if in.Personal != nil {
		if in.Personal.OrgID == "" || in.Personal.UserID == "" {
			return nil, ErrInvalidInput
		}
		reservePT = in.Personal.ReservePTMicro
		if reservePT < 0 {
			reservePT = 0
		}
		q, err := l.personalQuotaFor(ctx, in.Personal.OrgID, in.Personal.UserID)
		if err != nil {
			return nil, fmt.Errorf("ratelimit: resolve personal quota for %s/%s: %w", in.Personal.OrgID, in.Personal.UserID, err)
		}
		personalEnabled = true
		personalPrefix = PersonalQuotaPrefix(in.Personal.OrgID, in.Personal.UserID)
		personalQuota = q
	}
	quota, err := l.quotaFor(ctx, in.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("ratelimit: resolve quota for project %s: %w", in.ProjectID, err)
	}
	if l.rds == nil {
		return l.allowFailOpen(ctx, in, quota, personalQuota, errors.New("no redis store configured")), nil
	}

	keys := []string{
		ConcurrencyKey(in.ProjectID),
		LeaseKey(in.ProjectID, in.RequestID),
		ConcurrencyExpiryKey(in.ProjectID),
		RPMKey(in.ProjectID),
		TPMTotalKey(in.ProjectID),
	}
	windowMs := l.cfg.Window.Milliseconds()
	sliceMs := l.cfg.SliceDuration.Milliseconds()
	personalFlag := int64(0)
	if personalEnabled {
		personalFlag = 1
	}
	args := []any{
		in.RequestID,
		int64(quota.RPM),
		quota.TPM,
		int64(quota.Concurrency),
		quota.MonthlyTokenQuota,
		int64(reserve),
		windowMs,
		sliceMs,
		l.sliceCount(),
		l.cfg.LeaseTTL.Milliseconds(),
		l.cfg.SliceTTL.Milliseconds(),
		TPMSlicePrefix(in.ProjectID),
		MonthlyQuotaPrefix(in.ProjectID),
		personalFlag,
		personalQuota,
		reservePT,
		personalPrefix,
	}
	v, err := l.rds.ScriptRunCtx(ctx, acquireScriptObj, keys, args...)
	if err != nil {
		return l.allowFailOpen(ctx, in, quota, personalQuota, err), nil
	}
	vals, ok := toInt64s(v)
	if !ok || len(vals) != 10 {
		return l.allowFailOpen(ctx, in, quota, personalQuota, fmt.Errorf("unexpected acquire script reply: %v", v)), nil
	}

	res := &Result{
		Quota:              quota,
		PersonalQuotaMicro: personalQuota,
		LimitRequests:      int(vals[1]),
		RemainingRequests:  int(vals[2]),
		ResetRequestsMs:    vals[3],
		LimitTokens:        vals[4],
		RemainingTokens:    vals[5],
		ResetTokensMs:      vals[6],
		RetryAfterMs:       vals[7],
	}
	switch vals[0] {
	case 0:
		res.Allowed = true
		res.Lease = &Lease{
			limiter:          l,
			projectID:        in.ProjectID,
			requestID:        in.RequestID,
			reserved:         reserve,
			personalEnabled:  personalEnabled,
			personalPrefix:   personalPrefix,
			personalReserved: reservePT,
		}
	case 1:
		res.Dimension = DimensionConcurrency
	case 2:
		res.Dimension = DimensionRPM
	case 3:
		res.Dimension = DimensionTPM
	case 4:
		res.Dimension = DimensionMonthlyQuota
		// Monthly quota resets only at the next UTC month; retrying is
		// meaningless, so no Retry-After is returned (v1-contract §5.2, §6).
		res.RetryAfterMs = 0
	case 5:
		res.Dimension = DimensionPersonalQuota
		// The personal quota resets at the next UTC month; like the project
		// monthly quota, retrying is meaningless (no Retry-After).
		res.RetryAfterMs = 0
	default:
		return l.allowFailOpen(ctx, in, quota, personalQuota, fmt.Errorf("unknown acquire decision %d", vals[0])), nil
	}
	if !res.Allowed {
		l.rejectedCount.Add(1)
		l.obs.Observe(Event{Kind: EventRejected, ProjectID: in.ProjectID, Dimension: res.Dimension})
	}
	return res, nil
}

func (l *Limiter) quotaFor(ctx context.Context, projectID string) (Quota, error) {
	if l.quotas == nil {
		return l.cfg.DefaultQuota, nil
	}
	q, err := l.quotas.Quota(ctx, projectID)
	if err != nil {
		return Quota{}, err
	}
	// Defensive normalisation: a zero/negative dimension from a source other
	// than the configured quota source falls back to the platform default.
	def := l.cfg.DefaultQuota
	if q.RPM <= 0 {
		q.RPM = def.RPM
	}
	if q.TPM <= 0 {
		q.TPM = def.TPM
	}
	if q.Concurrency <= 0 {
		q.Concurrency = def.Concurrency
	}
	if q.MonthlyTokenQuota < 0 {
		q.MonthlyTokenQuota = def.MonthlyTokenQuota
	}
	return q, nil
}

func (l *Limiter) personalQuotaFor(ctx context.Context, orgID, userID string) (int64, error) {
	if l.personal == nil {
		return l.cfg.DefaultPersonalQuotaMicro, nil
	}
	q, err := l.personal.PersonalQuota(ctx, orgID, userID)
	if err != nil {
		return 0, err
	}
	// Defensive normalisation: a negative value falls back to the configured
	// platform default. Zero is preserved (an explicit 0 row forbids calls).
	if q < 0 {
		q = l.cfg.DefaultPersonalQuotaMicro
	}
	return q, nil
}

func (l *Limiter) allowFailOpen(ctx context.Context, in AcquireInput, quota Quota, personalQuota int64, err error) *Result {
	l.failOpenCount.Add(1)
	l.obs.Observe(Event{Kind: EventFailOpen, ProjectID: in.ProjectID, Err: err})
	logc.Errorw(ctx, "rate limiter fail-open: allowing request",
		logc.Field("project_id", in.ProjectID),
		logc.Field("error", err))
	windowMs := l.cfg.Window.Milliseconds()
	reserve := in.ReserveTokens
	if reserve < 0 {
		reserve = 0
	}
	lease := &Lease{
		limiter:   l,
		projectID: in.ProjectID,
		requestID: in.RequestID,
		reserved:  reserve,
		failOpen:  true,
	}
	if in.Personal != nil {
		reservePT := in.Personal.ReservePTMicro
		if reservePT < 0 {
			reservePT = 0
		}
		lease.personalEnabled = true
		lease.personalPrefix = PersonalQuotaPrefix(in.Personal.OrgID, in.Personal.UserID)
		lease.personalReserved = reservePT
	}
	return &Result{
		Allowed:            true,
		FailOpen:           true,
		Quota:              quota,
		PersonalQuotaMicro: personalQuota,
		LimitRequests:      quota.RPM,
		RemainingRequests:  quota.RPM,
		ResetRequestsMs:    windowMs,
		LimitTokens:        quota.TPM,
		RemainingTokens:    quota.TPM,
		ResetTokensMs:      windowMs,
		Lease:              lease,
	}
}

func (l *Limiter) sliceCount() int64 {
	n := l.cfg.Window.Milliseconds() / l.cfg.SliceDuration.Milliseconds()
	if n < 1 {
		n = 1
	}
	return n
}

// Heartbeat renews the concurrency lease (docs/data/quota-and-rate-limit.md
// §3: every 30s while the request is in flight; lease TTL 120s). It returns
// false when the lease was already lost (expired, released or never created).
func (le *Lease) Heartbeat(ctx context.Context) (bool, error) {
	if le == nil {
		return false, nil
	}
	if le.failOpen {
		return true, nil
	}
	if le.released.Load() {
		return false, ErrLeaseReleased
	}
	if le.limiter.rds == nil {
		return true, nil
	}
	keys := []string{
		LeaseKey(le.projectID, le.requestID),
		ConcurrencyExpiryKey(le.projectID),
		ConcurrencyKey(le.projectID),
	}
	v, err := le.limiter.rds.ScriptRunCtx(ctx, heartbeatScriptObj, keys,
		le.requestID, le.limiter.cfg.LeaseTTL.Milliseconds())
	if err != nil {
		le.limiter.failOpenCount.Add(1)
		le.limiter.obs.Observe(Event{Kind: EventFailOpen, ProjectID: le.projectID, Err: err})
		logc.Errorw(ctx, "rate limiter heartbeat failed",
			logc.Field("project_id", le.projectID),
			logc.Field("error", err))
		// Assume the lease is still alive; the request must not be aborted
		// because the limiter Redis blipped.
		return true, nil
	}
	n, _ := toInt64(v)
	return n == 1, nil
}

// RunHeartbeat renews the lease every cfg.HeartbeatInterval until ctx is
// cancelled, the lease is released, or the lease is lost. It is a convenience
// for the gateway: run it in a goroutine and cancel ctx before Release.
func (le *Lease) RunHeartbeat(ctx context.Context) {
	if le == nil || le.failOpen {
		return
	}
	ticker := time.NewTicker(le.limiter.cfg.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if le.released.Load() {
				return
			}
			ok, err := le.Heartbeat(ctx)
			if err != nil {
				return
			}
			if !ok {
				return
			}
		}
	}
}

// HeartbeatInterval returns how often the lease should be renewed.
func (le *Lease) HeartbeatInterval() time.Duration {
	if le == nil {
		return 0
	}
	return le.limiter.cfg.HeartbeatInterval
}

// Release ends the request: it releases the concurrency lease (DECR + delete
// lease key) and reconciles the TPM window and project monthly quota by the
// delta actual.Tokens - reservedTokens (may be negative) and the personal
// quota by the delta actual.PTMicro - reservedPTMicro (may be negative).
// Calling Release more than once returns ErrLeaseReleased.
func (le *Lease) Release(ctx context.Context, actual ReleaseUsage) (ReleaseResult, error) {
	if le == nil {
		return ReleaseResult{}, nil
	}
	if !le.released.CompareAndSwap(false, true) {
		return ReleaseResult{}, ErrLeaseReleased
	}
	if actual.Tokens < 0 {
		actual.Tokens = 0
	}
	if actual.PTMicro < 0 {
		actual.PTMicro = 0
	}
	delta := int64(actual.Tokens - le.reserved)
	personalDelta := int64(0)
	if le.personalEnabled {
		personalDelta = actual.PTMicro - le.personalReserved
	}
	if le.failOpen || le.limiter.rds == nil {
		// Nothing was reserved in Redis (fail-open); the daily reconciliation
		// fixes the monthly and personal counters from usage_events/usage_costs.
		return ReleaseResult{Delta: delta}, nil
	}
	personalFlag := int64(0)
	if le.personalEnabled {
		personalFlag = 1
	}
	keys := []string{
		ConcurrencyKey(le.projectID),
		LeaseKey(le.projectID, le.requestID),
		ConcurrencyExpiryKey(le.projectID),
		TPMTotalKey(le.projectID),
	}
	v, err := le.limiter.rds.ScriptRunCtx(ctx, releaseScriptObj, keys,
		le.requestID,
		delta,
		le.limiter.cfg.SliceDuration.Milliseconds(),
		le.limiter.cfg.SliceTTL.Milliseconds(),
		TPMSlicePrefix(le.projectID),
		MonthlyQuotaPrefix(le.projectID),
		personalFlag,
		le.personalPrefix,
		personalDelta,
	)
	if err != nil {
		le.limiter.failOpenCount.Add(1)
		le.limiter.obs.Observe(Event{Kind: EventFailOpen, ProjectID: le.projectID, Err: err})
		logc.Errorw(ctx, "rate limiter release failed",
			logc.Field("project_id", le.projectID),
			logc.Field("error", err))
		return ReleaseResult{Delta: delta}, nil
	}
	vals, ok := toInt64s(v)
	if !ok || len(vals) != 5 {
		return ReleaseResult{Delta: delta}, nil
	}
	return ReleaseResult{
		Released:        vals[0] == 1,
		Delta:           delta,
		SliceTokens:     vals[1],
		TotalTokens:     vals[2],
		MonthlyTokens:   vals[3],
		PersonalPTMicro: vals[4],
	}, nil
}

// RateLimitHeaders returns the six x-ratelimit-* headers (docs/api/v1-contract.md
// §6) reflecting the project's current window values. Reset values are Go
// duration strings (e.g. "12s", "6m0s").
func (r *Result) RateLimitHeaders() map[string]string {
	if r == nil {
		return nil
	}
	return map[string]string{
		"x-ratelimit-limit-requests":     strconv.Itoa(r.LimitRequests),
		"x-ratelimit-remaining-requests": strconv.Itoa(r.RemainingRequests),
		"x-ratelimit-reset-requests":     FormatResetDuration(r.ResetRequestsMs),
		"x-ratelimit-limit-tokens":       strconv.FormatInt(r.LimitTokens, 10),
		"x-ratelimit-remaining-tokens":   strconv.FormatInt(r.RemainingTokens, 10),
		"x-ratelimit-reset-tokens":       FormatResetDuration(r.ResetTokensMs),
	}
}

// Headers returns all response headers for this decision: the six
// x-ratelimit-* headers on every response, plus Retry-After, retry-after-ms
// and x-should-retry on rejections. quota_exceeded carries no Retry-After /
// retry-after-ms and x-should-retry: false (docs/data/quota-and-rate-limit.md
// §4).
func (r *Result) Headers() map[string]string {
	if r == nil {
		return nil
	}
	h := r.RateLimitHeaders()
	if r.Allowed {
		return h
	}
	switch r.Dimension {
	case DimensionMonthlyQuota, DimensionPersonalQuota:
		h["x-should-retry"] = "false"
	default:
		h["x-should-retry"] = "true"
		ms := r.RetryAfterMs
		if ms < 1 {
			ms = 1
		}
		h["retry-after-ms"] = strconv.FormatInt(ms, 10)
		h["Retry-After"] = strconv.Itoa(RetryAfterSeconds(ms))
	}
	return h
}

// Error maps a rejected Result to the /v1 platform error envelope
// (docs/api/v1-contract.md §5.2): 429 with code rate_limit_exceeded (RPM or
// TPM), concurrency_limit_exceeded or quota_exceeded, a message naming the
// dimension and its limit, param null, and the rate-limit/retry headers on
// apperror.Error.Headers. It returns nil when the Result was allowed.
func (r *Result) Error() *apperror.Error {
	if r == nil || r.Allowed {
		return nil
	}
	var code, msg string
	switch r.Dimension {
	case DimensionConcurrency:
		code = "concurrency_limit_exceeded"
		msg = fmt.Sprintf("Concurrency limit exceeded: concurrent requests limit is %d", r.Quota.Concurrency)
	case DimensionRPM:
		code = "rate_limit_exceeded"
		msg = fmt.Sprintf("Rate limit exceeded: requests per minute limit is %d", r.Quota.RPM)
	case DimensionTPM:
		code = "rate_limit_exceeded"
		msg = fmt.Sprintf("Rate limit exceeded: tokens per minute limit is %d", r.Quota.TPM)
	case DimensionMonthlyQuota:
		code = "quota_exceeded"
		msg = fmt.Sprintf("Monthly token quota exceeded: monthly token quota limit is %d", r.Quota.MonthlyTokenQuota)
	case DimensionPersonalQuota:
		code = "quota_exceeded"
		msg = fmt.Sprintf("Personal quota exceeded: monthly personal quota limit is %s", FormatPT(r.PersonalQuotaMicro))
	default:
		return nil
	}
	e := apperror.NewV1(code, msg)
	h := r.Headers()
	if r.Dimension != DimensionMonthlyQuota && r.Dimension != DimensionPersonalQuota {
		e.RetryAfter = RetryAfterSeconds(r.RetryAfterMs)
	}
	e.Headers = h
	return e
}

// FormatPT formats a pt amount in micro-pt (1 pt = 1_000_000 micro-pt) for
// human-readable error messages: whole pt values render without decimals
// ("200 pt", "0 pt") and fractional values keep up to 6 trimmed decimals
// ("0.5 pt", "0.0005 pt").
func FormatPT(micro int64) string {
	if micro < 0 {
		micro = 0
	}
	whole := micro / 1_000_000
	frac := micro % 1_000_000
	if frac == 0 {
		return strconv.FormatInt(whole, 10) + " pt"
	}
	s := fmt.Sprintf("%06d", frac)
	for len(s) > 0 && s[len(s)-1] == '0' {
		s = s[:len(s)-1]
	}
	return strconv.FormatInt(whole, 10) + "." + s + " pt"
}

// RetryAfterSeconds converts a millisecond retry delay to the Retry-After
// header value: nearest second, minimum 1 (matches the 429 golden fixture
// where retry-after-ms 12345 pairs with Retry-After 12 / reset 12s).
func RetryAfterSeconds(ms int64) int {
	if ms < 1 {
		return 1
	}
	s := int(math.Round(float64(ms) / 1000))
	if s < 1 {
		s = 1
	}
	return s
}

// FormatResetDuration formats a millisecond reset delay as a Go duration
// string rounded to whole seconds, e.g. "12s", "6m0s", "1h30m0s".
func FormatResetDuration(ms int64) string {
	s := RetryAfterSeconds(ms)
	return (time.Duration(s) * time.Second).String()
}

// Key helpers (docs/data/quota-and-rate-limit.md §3). Exported so tests and
// operational tooling can inspect the Redis state directly.

// ConcurrencyKey is rl:conc:<project_id>.
func ConcurrencyKey(projectID string) string { return "rl:conc:" + projectID }

// LeaseKey is rl:conc:lease:<project_id>:<request_id>.
func LeaseKey(projectID, requestID string) string {
	return "rl:conc:lease:" + projectID + ":" + requestID
}

// ConcurrencyExpiryKey is the ZSET rl:conc:exp:<project_id> indexing lease
// expiry times (score = lease expiry in Redis TIME milliseconds) so expired
// leases are released by the lease TTL and concurrency Retry-After can name
// the nearest release.
func ConcurrencyExpiryKey(projectID string) string { return "rl:conc:exp:" + projectID }

// RPMKey is rl:rpm:<project_id> (ZSET member=request_id, score=ms timestamp).
func RPMKey(projectID string) string { return "rl:rpm:" + projectID }

// TPMSlicePrefix is rl:tpm:<project_id>: (append the slice index).
func TPMSlicePrefix(projectID string) string { return "rl:tpm:" + projectID + ":" }

// TPMTotalKey is rl:tpm:total:<project_id>.
func TPMTotalKey(projectID string) string { return "rl:tpm:total:" + projectID }

// MonthlyQuotaPrefix is quota:month:<project_id>: (append yyyymm).
func MonthlyQuotaPrefix(projectID string) string { return "quota:month:" + projectID + ":" }

// MonthlyQuotaKey is quota:month:<project_id>:<yyyymm> for the UTC calendar
// month containing t.
func MonthlyQuotaKey(projectID string, t time.Time) string {
	return MonthlyQuotaPrefix(projectID) + t.UTC().Format("200601")
}

// MonthBounds returns the half-open UTC calendar month [start, end) containing
// t.
func MonthBounds(t time.Time) (start, end time.Time) {
	t = t.UTC()
	start = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	return start, start.AddDate(0, 1, 0)
}

// QuotaMonthExpiry is when a month's counter expires: the start of the next
// UTC month + 7 days (docs/data/quota-and-rate-limit.md §3).
func QuotaMonthExpiry(t time.Time) time.Time {
	_, end := MonthBounds(t)
	return end.AddDate(0, 0, 7)
}

func toInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	case []byte:
		n, err := strconv.ParseInt(string(x), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func toInt64s(v any) ([]int64, bool) {
	items, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]int64, len(items))
	for i, e := range items {
		n, ok := toInt64(e)
		if !ok {
			return nil, false
		}
		out[i] = n
	}
	return out, true
}
