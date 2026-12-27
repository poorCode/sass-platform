package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/catalog"
	"github.com/poorCode/sass-platform/backend/gateway/internal/proxy"
	"github.com/poorCode/sass-platform/backend/gateway/internal/tracing"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/estimator"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/otelx"
	"github.com/poorCode/sass-platform/backend/internal/ptcalc"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
	"github.com/zeromicro/go-zero/core/logc"
	"go.opentelemetry.io/otel/trace"
)

// maxBodyBytes is the request body limit (8MB, covers chunked requests via
// http.MaxBytesReader; data-plane-gateway §1, T-GW-08).
const maxBodyBytes = 8 << 20

// handleChatCompletions serves POST /v1/chat/completions (non-streaming in
// IMP-10; streaming is added by IMP-11).
func (s *service) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	s.handleInference(w, r, proxy.KindChat)
}

// handleEmbeddings serves POST /v1/embeddings.
func (s *service) handleEmbeddings(w http.ResponseWriter, r *http.Request) {
	s.handleInference(w, r, proxy.KindEmbeddings)
}

// handleInference runs the /v1 request pipeline in the documented order
// (data-plane-gateway §2, T-GW-01): RequestID (middleware) →
// X-Client-Request-Id validation → auth → body read (8MB) + minimal parse →
// catalog check → rate limit → forward → usage/metering.
func (s *service) handleInference(w http.ResponseWriter, r *http.Request, kind proxy.RequestKind) {
	// Graceful shutdown: once draining, new inference requests are rejected
	// with 503 service_unavailable (T-GW-11).
	if s.drainer.Draining() {
		writeV1Error(w, r, apperror.NewV1("service_unavailable", ""))
		return
	}
	start := time.Now()
	now := s.clk.Now()
	rec := &metering.CallRecord{RequestID: reqid.FromContext(r.Context()), Endpoint: r.URL.Path, RecordedAt: now}
	var usageEv *metering.UsageEvent
	enqueue := func() { s.enqueueMetering(r, rec, usageEv) }

	// 1. X-Client-Request-Id (before auth, T-GW-01).
	clientID, ok := s.clientRequestID(w, r)
	if !ok {
		return
	}
	if clientID != "" {
		rec.ClientRequestID = &clientID
	}

	// 2. API-key auth (span: auth).
	authCtx, authSpan := otelx.StartSpan(r.Context(), "auth", trace.SpanKindInternal)
	p, appErr := s.auth.Authenticate(authCtx, r.Header.Get("Authorization"))
	if appErr != nil {
		otelx.SetSpanAttr(authCtx, "error_code", appErr.Code)
		otelx.MarkFailed(authCtx, appErr.Code)
		authSpan.End()
		// Auth failures carry no project identity, so no CallRecord is
		// emitted (metering-model §2: platform rejections are not metered).
		writeV1Error(w, r, appErr)
		return
	}
	authSpan.End()
	obslog.SetTenant(r.Context(), p.OrgID, p.ProjectID, p.KeyID)
	otelx.SetTenantAttrs(r.Context(), p.OrgID, p.ProjectID, p.KeyID)

	// Per-Project canary hop (deployment.md §6.2): after auth identifies the
	// Project, a canary-listed Project's original request is relayed to
	// gateway-canary with X-Canary-Hop: 1. The canary runs the full pipeline
	// and meters the request itself, so the stable gateway stops here (no
	// CallRecord, no forwarding).
	if s.maybeCanary(w, r, p.ProjectID) {
		return
	}

	rec.OrgID, rec.ProjectID, rec.APIKeyID = p.OrgID, p.ProjectID, p.KeyID
	if p.Personal {
		// Personal API Key calls belong to the owning user (T-PQ-04); Project
		// API Key calls leave UserID empty (stored as NULL).
		rec.UserID = p.UserID
	}

	// From here on every outcome emits a CallRecord (metered=false on
	// preflight rejection).
	defer func() {
		rec.LatencyMs = int(time.Since(start).Milliseconds())
		enqueue()
	}()
	fail := func(e *apperror.Error) {
		writeV1Error(w, r, e)
		rec.HTTPStatus = e.Status
		rec.ErrorCode = &e.Code
		rec.ErrorMessage = &e.Message
	}
	failPreflight := func(e *apperror.Error) {
		note := metering.NotePreflightRejected
		rec.UsageNote = &note
		fail(e)
	}

	// 3. Body read with 8MB cap (covers chunked bodies too) → 413.
	body, appErr := readBodyLimit(w, r)
	if appErr != nil {
		failPreflight(appErr)
		return
	}

	// 4. Minimal parse: model (required), stream (chat only). Everything else
	// is passed through verbatim.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		failPreflight(apperror.NewV1("invalid_request", "The request body is malformed."))
		return
	}
	modelName, appErr := parseModelField(fields)
	if appErr != nil {
		failPreflight(appErr)
		return
	}
	rec.Model = &modelName
	obslog.SetModel(r.Context(), modelName)
	otelx.SetSpanAttr(r.Context(), "model", modelName)
	clientIncludeUsage := false
	if kind == proxy.KindChat {
		var stream bool
		if raw, ok := fields["stream"]; ok {
			if err := json.Unmarshal(raw, &stream); err != nil {
				failPreflight(apperror.NewV1("invalid_request", "stream must be a boolean.").WithParam("stream"))
				return
			}
		}
		rec.Stream = stream
		if stream {
			includeUsage, appErr := parseStreamIncludeUsage(fields)
			if appErr != nil {
				failPreflight(appErr)
				return
			}
			clientIncludeUsage = includeUsage
		}
	}

	// 5. Catalog check (before rate limit): model must be active/deprecated.
	model, appErr := s.catalog.Resolve(modelName)
	if appErr != nil {
		failPreflight(appErr)
		return
	}

	// 6. Rate limit/quota decision (concurrency → RPM → TPM → monthly quota
	// → personal pt quota for Personal API Keys on budget models; span:
	// quota).
	reserve, reservePT := s.estimateRequest(kind, modelName, model, body, fields)
	// Personal Quota (ADR-0023): enabled only for Personal API Keys and models
	// with pt 倍率 > 0; 不扣预算模型 (multiplier 0) skips the dimension entirely.
	var personal *ratelimit.PersonalLimit
	if p.Personal && p.UserID != "" && model.PTMultiplierMicro > 0 {
		personal = &ratelimit.PersonalLimit{
			OrgID:          p.OrgID,
			UserID:         p.UserID,
			ReservePTMicro: reservePT,
		}
	}
	reqID := reqid.FromContext(r.Context())
	quotaCtx, quotaSpan := otelx.StartSpan(r.Context(), "quota", trace.SpanKindInternal)
	res, err := s.limiter.Acquire(quotaCtx, ratelimit.AcquireInput{
		ProjectID:     p.ProjectID,
		RequestID:     reqID,
		ReserveTokens: reserve,
		Personal:      personal,
	})
	quotaSpan.End()
	if err != nil {
		logc.Errorw(r.Context(), "gateway: rate limiter acquire failed", logc.Field("error", err))
		failPreflight(apperror.NewV1("service_unavailable", ""))
		return
	}
	if !res.Allowed {
		failPreflight(res.Error())
		return
	}
	for k, v := range res.Headers() {
		w.Header().Set(k, v)
	}
	lease := res.Lease
	actualTokens := reserve
	hbCtx, stopHeartbeat := context.WithCancel(r.Context())
	go lease.RunHeartbeat(hbCtx)
	defer func() {
		stopHeartbeat()
		rctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
		defer cancel()
		// Actual pt uses the request-start catalog snapshot price/multiplier
		// and the metered usage (same ptcalc rule as the usage_costs ledger);
		// an unmetered request (no UsageEvent) has 0 actual pt, releasing the
		// whole reservation.
		actualPT := int64(0)
		if personal != nil && usageEv != nil {
			actualPT = actualPTMicro(model, usageEv.InputTokens, usageEv.OutputTokens, usageEv.CacheReadTokens)
		}
		if _, err := lease.Release(rctx, ratelimit.ReleaseUsage{Tokens: actualTokens, PTMicro: actualPT}); err != nil && !errors.Is(err, ratelimit.ErrLeaseReleased) {
			logc.Errorw(rctx, "gateway: release rate limit lease failed", logc.Field("error", err))
		}
	}()

	// 7. Forward to the upstream Router. Streaming requests run the SSE
	// pipeline; everything else is a single non-stream call. Both are a
	// client span (router.forward) with the W3C traceparent injected for the
	// Router.
	fwdCtx, fwdSpan := otelx.StartSpan(r.Context(), "router.forward", trace.SpanKindClient)
	traceparent := otelx.TraceparentFromContext(fwdCtx)
	if traceparent == "" {
		// No active OTel tracer provider (unit tests / tracing not
		// configured): keep emitting a valid W3C traceparent header.
		traceparent = tracing.Traceparent(r.Header.Get("traceparent"))
	}
	if rec.Stream {
		actualTokens = s.serveStream(w, r, streamRequest{
			model:              model,
			modelName:          modelName,
			reqID:              reqID,
			traceparent:        traceparent,
			body:               body,
			rec:                rec,
			usageEvTarget:      &usageEv,
			clientIncludeUsage: clientIncludeUsage,
			start:              start,
			fwdCtx:             fwdCtx,
		})
		if rec.ErrorCode != nil {
			otelx.SetSpanAttr(fwdCtx, "error_code", *rec.ErrorCode)
			otelx.MarkFailed(fwdCtx, *rec.ErrorCode)
		}
		otelx.SetSpanAttr(fwdCtx, "http.status_code", rec.HTTPStatus)
		fwdSpan.End()
		return
	}
	fwd, appErr := s.forwarder.Forward(fwdCtx, proxy.ForwardInput{
		RequestID:     reqID,
		Traceparent:   traceparent,
		Path:          r.URL.Path,
		Body:          body,
		RouterModelID: model.RouterModelID,
		ModelName:     modelName,
		Kind:          kind,
	})
	if appErr != nil {
		otelx.SetSpanAttr(fwdCtx, "error_code", appErr.Code)
		otelx.MarkFailed(fwdCtx, appErr.Code)
	} else {
		otelx.SetSpanAttr(fwdCtx, "http.status_code", fwd.StatusCode)
	}
	fwdSpan.End()
	if fwd != nil && fwd.UpstreamRequestID != "" {
		id := fwd.UpstreamRequestID
		rec.UpstreamRequestID = &id
	}
	if appErr != nil {
		if fwd != nil && len(fwd.Body) > 0 {
			// Whitelisted + scrubbed upstream error summary (T-AUD-10).
			rec.UpstreamError = metering.ExtractUpstreamError(fwd.Body)
		}
		fail(appErr)
		return
	}

	// 8. Success: build the usage event, pass the response through.
	actualTokens = fwd.Usage.TotalTokens
	rec.HTTPStatus = http.StatusOK
	rec.Metered = true
	if fwd.Estimated {
		note := fwd.UsageNote
		rec.UsageNote = &note
	}
	rec.TokenSnapshot = &metering.TokenSnapshot{
		InputTokens:  int64(fwd.Usage.PromptTokens),
		OutputTokens: int64(fwd.Usage.CompletionTokens),
		TotalTokens:  int64(fwd.Usage.TotalTokens),
		Estimated:    fwd.Estimated,
	}
	usageEv = &metering.UsageEvent{
		RequestID:         reqID,
		OrgID:             p.OrgID,
		ProjectID:         p.ProjectID,
		APIKeyID:          p.KeyID,
		UserID:            rec.UserID,
		ModelID:           model.ID,
		ModelName:         model.ModelName,
		InputTokens:       int64(fwd.Usage.PromptTokens),
		OutputTokens:      int64(fwd.Usage.CompletionTokens),
		CacheReadTokens:   0,
		TotalTokens:       int64(fwd.Usage.TotalTokens),
		Estimated:         fwd.Estimated,
		Status:            metering.StatusSuccess,
		UpstreamUsage:     fwd.UpstreamUsage,
		PTMultiplierMicro: multiplierSnapshot(model),
		EventTime:         rec.RecordedAt,
	}

	ct := fwd.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(fwd.Body); err != nil {
		logc.Errorw(r.Context(), "gateway: write response failed", logc.Field("error", err))
	}
}

// readBodyLimit reads the request body with the 8MB limit. Oversized bodies
// (including chunked uploads) yield 413 request_too_large.
func readBodyLimit(w http.ResponseWriter, r *http.Request) ([]byte, *apperror.Error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return nil, apperror.NewV1("request_too_large", "")
		}
		return nil, apperror.NewV1("invalid_request", "The request body could not be read.")
	}
	return body, nil
}

// parseModelField extracts the required string "model" field.
func parseModelField(fields map[string]json.RawMessage) (string, *apperror.Error) {
	raw, ok := fields["model"]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return "", apperror.NewV1("invalid_request", "model is required.").WithParam("model")
	}
	var m string
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", apperror.NewV1("invalid_request", "model must be a string.").WithParam("model")
	}
	if m == "" {
		return "", apperror.NewV1("invalid_request", "model is required.").WithParam("model")
	}
	return m, nil
}

// estimateRequest computes the token and personal pt reservations for the
// request using the request-start catalog snapshot's current price and pt
// multiplier (docs/data/quota-and-rate-limit.md §1, §3; ADR-0023):
//   - chat: input estimate + min(max_completion_tokens, model max_output_tokens)
//   - embeddings: input estimate only (no output tokens)
//
// reservePT is ptcalc.ReservePT with the same input estimate/output split; it
// is 0 for a 不扣预算模型 (multiplier 0), a model without a current price, or
// a model without a current price version.
func (s *service) estimateRequest(kind proxy.RequestKind, modelName string, model catalog.Model, body []byte, fields map[string]json.RawMessage) (reserveTokens int, reservePT int64) {
	input := proxy.InputText(kind, body)
	inputTokens := s.est.EstimateInput(modelName, input).Tokens
	maxCompletion := 0
	modelMaxOut := model.MaxOutputTokens
	if kind == proxy.KindEmbeddings {
		// Embeddings have no completion tokens: reserve the input estimate
		// only, for both the token and the pt reservation.
		modelMaxOut = 0
		maxCompletion = 0
		reserveTokens = inputTokens
	} else {
		if raw, ok := fields["max_completion_tokens"]; ok {
			_ = json.Unmarshal(raw, &maxCompletion) // invalid values fall back to the model default
		}
		reserveTokens = estimator.Reserve(inputTokens, maxCompletion, model.MaxOutputTokens)
	}
	var prices ptcalc.UsagePrices
	if model.Price != nil {
		prices = ptcalc.UsagePrices{
			Input:     model.Price.InputPrice,
			Output:    model.Price.OutputPrice,
			CacheRead: model.Price.CacheReadPrice,
		}
	}
	reservePT = ptcalc.ReservePT(prices, int64(inputTokens), int64(maxCompletion), int64(modelMaxOut), model.PTMultiplierMicro)
	return reserveTokens, reservePT
}

// multiplierSnapshot returns the request-start catalog snapshot's pt
// multiplier for the usage event, so the usage_costs ledger records the same
// multiplier the gateway reserved/released with (ADR-0023, ADR-0024) even when
// a delayed event is persisted after an ops multiplier change.
func multiplierSnapshot(model catalog.Model) *int64 {
	m := model.PTMultiplierMicro
	return &m
}

// actualPTMicro computes the actual pt cost of one metered call with the
// request-start snapshot's price and pt multiplier, using the shared
// ptcalc.EventPT rule (identical to the usage_costs ledger snapshot, T-PQ-10).
func actualPTMicro(model catalog.Model, inputTokens, outputTokens, cacheReadTokens int64) int64 {
	if model.PTMultiplierMicro <= 0 || model.Price == nil {
		return 0
	}
	prices := ptcalc.UsagePrices{
		Input:     model.Price.InputPrice,
		Output:    model.Price.OutputPrice,
		CacheRead: model.Price.CacheReadPrice,
	}
	_, pt := ptcalc.EventPT(prices, inputTokens, outputTokens, cacheReadTokens, model.PTMultiplierMicro)
	return pt
}

// enqueueMetering emits the CallRecord/UsageEvent to the metering stream.
// Metering failures are logged and never fail the request (data-plane-gateway
// §6).
func (s *service) enqueueMetering(r *http.Request, rec *metering.CallRecord, usageEv *metering.UsageEvent) {
	if s.metering == nil || rec.HTTPStatus == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
	defer cancel()
	// Span: meter.enqueue (XADD into metering:events).
	mctx, span := otelx.StartSpan(ctx, "meter.enqueue", trace.SpanKindInternal)
	defer span.End()
	ev := metering.Event{CallRecord: *rec, UsageEvent: usageEv}
	if err := s.metering.Enqueue(mctx, ev); err != nil {
		otelx.MarkFailed(mctx, "enqueue_failed")
		logc.Errorw(ctx, "gateway: enqueue metering event failed",
			logc.Field("request_id", rec.RequestID),
			logc.Field("error", err))
	}
}

// parseStreamIncludeUsage extracts stream_options.include_usage (whether the
// client asked for the trailing usage chunk; default false). A malformed
// stream_options object is rejected as 400 invalid_request so the client gets
// a clear error instead of silently missing usage.
func parseStreamIncludeUsage(fields map[string]json.RawMessage) (bool, *apperror.Error) {
	raw, ok := fields["stream_options"]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return false, nil
	}
	var opts map[string]json.RawMessage
	if err := json.Unmarshal(raw, &opts); err != nil {
		return false, apperror.NewV1("invalid_request", "stream_options must be an object.").WithParam("stream_options")
	}
	incRaw, ok := opts["include_usage"]
	if !ok {
		return false, nil
	}
	var inc bool
	if err := json.Unmarshal(incRaw, &inc); err != nil {
		return false, apperror.NewV1("invalid_request", "stream_options.include_usage must be a boolean.").WithParam("stream_options.include_usage")
	}
	return inc, nil
}
