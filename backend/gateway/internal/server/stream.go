package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/catalog"
	"github.com/poorCode/sass-platform/backend/gateway/internal/proxy"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/estimator"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/otelx"
	"github.com/zeromicro/go-zero/core/logc"
)

// streamRequest bundles the inputs of one SSE streaming request
// (data-plane-gateway §4, T-GW-02..T-GW-04).
type streamRequest struct {
	model     catalog.Model
	modelName string
	reqID     string
	// traceparent is the outgoing W3C traceparent for the upstream call.
	traceparent string
	// body is the client request body (minimally parsed only).
	body []byte
	// rec is the per-request CallRecord filled in place.
	rec *metering.CallRecord
	// usageEvTarget receives the UsageEvent when the request is metered.
	usageEvTarget **metering.UsageEvent
	// clientIncludeUsage is true when the client asked for the usage chunk.
	clientIncludeUsage bool
	// start is the request start time used for ttft_ms.
	start time.Time
	// fwdCtx is the child of the router.forward client span; the per-stream
	// timeout contexts derive from it so the upstream forward and stream
	// children stay linked to the router.forward span.
	fwdCtx context.Context
}

// maxSSEFrameBytes bounds a single buffered SSE frame to protect memory.
const maxSSEFrameBytes = 4 << 20

// lineChunk is one line (including its trailing newline) read from upstream.
type lineChunk struct {
	line []byte
	err  error
}

// serveStream runs the SSE streaming pipeline: forward to the Router with
// include_usage forced, relay frames verbatim (stripping the usage chunk when
// the client did not ask for it), record ttft_ms, translate mid-stream errors
// / abrupt closes / idle and total timeouts into a platform error frame
// without [DONE], and emit interrupted metering. It returns the actual token
// count for the rate-limit lease release.
func (s *service) serveStream(w http.ResponseWriter, r *http.Request, sr streamRequest) int {
	rec := sr.rec
	ctx := r.Context()
	_, idleTimeout, totalTimeout := s.forwarder.StreamTimeouts()
	obslog.SetStream(ctx)

	// Register the stream with the graceful-shutdown drainer: after SIGTERM
	// new streams are rejected, and in-flight streams still running after
	// Graceful.DrainTimeout are force-cancelled (interrupted metering).
	forceCancel, streamDone, ok := s.drainer.registerStream()
	if !ok {
		e := apperror.NewV1("service_unavailable", "")
		writeV1Error(w, r, e)
		rec.HTTPStatus = e.Status
		rec.ErrorCode = &e.Code
		rec.ErrorMessage = &e.Message
		note := metering.NotePreflightRejected
		rec.UsageNote = &note
		return 0
	}
	defer streamDone()

	// Total request ceiling (30m default) bounds the whole stream including
	// headers; the first-byte timeout (60s default) bounds waiting for the
	// upstream response headers. Base the timeout context on the
	// router.forward span context (when provided) so the upstream forward
	// and any child spans stay linked to router.forward; cancellation of the
	// original request still propagates because fwdCtx derives from it.
	baseCtx := ctx
	if sr.fwdCtx != nil {
		baseCtx = sr.fwdCtx
	}
	streamCtx, cancelTotal := context.WithTimeout(baseCtx, totalTimeout)
	defer cancelTotal()

	res, appErr := s.forwarder.ForwardStream(streamCtx, proxy.StreamInput{
		RequestID:     sr.reqID,
		Traceparent:   sr.traceparent,
		Path:          r.URL.Path,
		Body:          sr.body,
		RouterModelID: sr.model.RouterModelID,
	})
	if res != nil && res.UpstreamRequestID != "" {
		id := res.UpstreamRequestID
		rec.UpstreamRequestID = &id
	}
	if appErr != nil {
		// Nothing was generated yet: pre-generation upstream/platform errors
		// are written as a regular JSON error response, are not metered and
		// produce no UsageEvent (metering-model §2).
		if res != nil && len(res.ErrorBody) > 0 {
			rec.UpstreamError = metering.ExtractUpstreamError(res.ErrorBody)
		}
		writeV1Error(w, r, appErr)
		rec.HTTPStatus = appErr.Status
		rec.ErrorCode = &appErr.Code
		rec.ErrorMessage = &appErr.Message
		return 0
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		// Defensive: ForwardStream maps non-2xx to appErr.
		e := apperror.NewV1("upstream_error", "")
		writeV1Error(w, r, e)
		rec.HTTPStatus = e.Status
		rec.ErrorCode = &e.Code
		rec.ErrorMessage = &e.Message
		return 0
	}

	// 2xx: SSE headers and response status are written once; from here on
	// errors can only be reported as an SSE error frame.
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Del("Content-Length")
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	flush := func() {
		if flusher != nil {
			flusher.Flush()
		} else {
			_ = rc.Flush()
		}
	}
	flush()

	lines := make(chan lineChunk, 16)
	go func() {
		br := bufio.NewReaderSize(res.Body, 32*1024)
		for {
			line, err := br.ReadBytes('\n')
			if len(line) > 0 {
				select {
				case lines <- lineChunk{line: line}:
				case <-streamCtx.Done():
					return
				}
			}
			if err != nil {
				select {
				case lines <- lineChunk{err: err}:
				case <-streamCtx.Done():
				}
				return
			}
		}
	}()

	state := &streamState{
		w:       w,
		flush:   flush,
		ctx:     ctx,
		reqID:   sr.reqID,
		rec:     rec,
		start:   sr.start,
		model:   sr.model,
		est:     s.est,
		reqBody: sr.body,
		usageEv: sr.usageEvTarget,
	}
	idle := time.NewTimer(idleTimeout)
	defer idle.Stop()
	resetIdle := func() {
		if !idle.Stop() {
			select {
			case <-idle.C:
			default:
			}
		}
		idle.Reset(idleTimeout)
	}

	var frame bytes.Buffer
	for {
		select {
		case <-forceCancel:
			// Graceful shutdown drain timeout: force-cancel the stream and
			// record an interrupted metering event (T-GW-11).
			shutdownErr := apperror.NewV1("service_unavailable", "")
			state.sendErrorFrame(shutdownErr)
			state.finishInterrupted(http.StatusOK, shutdownErr, "gateway shutdown drain timeout")
			return state.actualTokens()
		case <-ctx.Done():
			// Client disconnect/cancel: close upstream (deferred
			// res.Body.Close cancels the upstream request context) and
			// meter the received content as interrupted.
			state.finishInterrupted(http.StatusOK, nil, "client cancelled")
			return state.actualTokens()
		case <-streamCtx.Done():
			timeoutErr := apperror.NewV1("upstream_timeout", "")
			state.sendErrorFrame(timeoutErr)
			state.finishInterrupted(http.StatusOK, timeoutErr, "stream total timeout")
			return state.actualTokens()
		case <-idle.C:
			timeoutErr := apperror.NewV1("upstream_timeout", "")
			state.sendErrorFrame(timeoutErr)
			state.finishInterrupted(http.StatusOK, timeoutErr, "stream idle timeout")
			return state.actualTokens()
		case lc := <-lines:
			if lc.err != nil {
				// The read error may be the consequence of our own total
				// timeout or the caller's cancellation rather than an
				// upstream failure: classify those first.
				if ctx.Err() != nil {
					state.finishInterrupted(http.StatusOK, nil, "client cancelled")
					return state.actualTokens()
				}
				if streamCtx.Err() != nil {
					timeoutErr := apperror.NewV1("upstream_timeout", "")
					state.sendErrorFrame(timeoutErr)
					state.finishInterrupted(http.StatusOK, timeoutErr, "stream total timeout")
					return state.actualTokens()
				}
				if frame.Len() > 0 {
					// A final frame without its terminating blank line:
					// flush it as received before classifying the close.
					state.handleFrame(frame.Bytes(), sr.clientIncludeUsage)
					frame.Reset()
				}
				if errors.Is(lc.err, io.EOF) {
					if state.done {
						state.finishSuccess()
						return state.actualTokens()
					}
					// Abrupt close without [DONE].
					abruptErr := apperror.NewV1("upstream_error", "")
					state.sendErrorFrame(abruptErr)
					state.finishInterrupted(http.StatusOK, abruptErr, "upstream closed stream without [DONE]")
					return state.actualTokens()
				}
				// Read error (e.g. connection reset after first byte).
				readErr := apperror.NewV1("upstream_error", "")
				state.sendErrorFrame(readErr)
				state.finishInterrupted(http.StatusOK, readErr, "upstream stream read error")
				return state.actualTokens()
			}
			resetIdle()
			if frame.Len()+len(lc.line) > maxSSEFrameBytes {
				bigErr := apperror.NewV1("upstream_error", "")
				state.sendErrorFrame(bigErr)
				state.finishInterrupted(http.StatusOK, bigErr, "upstream SSE frame too large")
				return state.actualTokens()
			}
			frame.Write(lc.line)
			// A blank line terminates an SSE frame.
			if isBlankLine(lc.line) {
				stop, errCode, upstreamErrFrame := state.handleFrame(frame.Bytes(), sr.clientIncludeUsage)
				frame.Reset()
				if errCode != nil {
					// Upstream sent an error frame: translate to a platform
					// error frame, close without [DONE].
					if len(upstreamErrFrame) > 0 {
						rec.UpstreamError = metering.ExtractUpstreamError(upstreamErrFrame)
					}
					state.sendErrorFrame(errCode)
					state.finishInterrupted(http.StatusOK, errCode, "upstream error frame")
					return state.actualTokens()
				}
				if stop {
					state.finishSuccess()
					return state.actualTokens()
				}
			}
			if state.writeErr != nil {
				// Client went away while writing: stop.
				state.finishInterrupted(http.StatusOK, nil, "client write failed")
				return state.actualTokens()
			}
		}
	}
}

func isBlankLine(line []byte) bool {
	return len(line) > 0 && (bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n")))
}

// streamState accumulates the per-request stream parsing state.
type streamState struct {
	w       http.ResponseWriter
	flush   func()
	ctx     context.Context
	reqID   string
	rec     *metering.CallRecord
	start   time.Time
	model   catalog.Model
	est     *estimator.Estimator
	reqBody []byte
	usageEv **metering.UsageEvent

	done     bool
	writeErr error

	// usage from the upstream usage chunk (if any).
	usage    *proxy.Usage
	usageRaw json.RawMessage
	content  strings.Builder

	// actualTokens is the token count used for lease release.
	tokensUsed int
}

// handleFrame processes one complete SSE frame (lines ending in a blank line)
// and writes it to the client, except for the usage chunk when the client did
// not request usage. It returns stop=true for [DONE], or a non-nil platform
// error when the upstream sent an error frame (the caller translates it into a
// single error frame and closes).
func (st *streamState) handleFrame(frame []byte, clientIncludeUsage bool) (stop bool, errFrame *apperror.Error, rawErr []byte) {
	payload, isData := dataPayload(frame)
	if !isData {
		// Non-data SSE lines (comments, event:, id:, retry:) are relayed
		// verbatim; only data frames carry JSON semantics.
		st.write(frame)
		return false, nil, nil
	}
	if st.rec.TTFTMs == nil {
		ttft := int(time.Since(st.start).Milliseconds())
		st.rec.TTFTMs = &ttft
		otelx.SetSpanAttr(st.ctx, "ttft_ms", ttft)
		obslog.SetTTFT(st.ctx, ttft)
	}
	trimmed := bytes.TrimSpace(payload)
	if bytes.Equal(trimmed, []byte("[DONE]")) {
		st.done = true
		st.write(frame)
		return true, nil, nil
	}
	// Minimal parse: only usage / error / delta content are inspected; the
	// frame bytes are relayed unchanged.
	var probe streamFrameProbe
	if err := json.Unmarshal(trimmed, &probe); err == nil {
		if probe.Error != nil {
			e := proxy.MapStreamErrorFrame(trimmed)
			return false, e, append([]byte(nil), trimmed...)
		}
		if len(probe.Usage) > 0 && string(probe.Usage) != "null" {
			var u proxy.Usage
			if err := json.Unmarshal(probe.Usage, &u); err == nil && u.TotalTokens > 0 {
				st.usage = &u
				st.usageRaw = append(json.RawMessage(nil), probe.Usage...)
			}
			if !clientIncludeUsage && isUsageOnlyChunk(probe.Choices) {
				// Strip the choices: [] usage chunk the client did not ask
				// for (T-GW-02).
				return false, nil, nil
			}
		}
		if probe.Choices != nil {
			var choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			}
			if err := json.Unmarshal(probe.Choices, &choices); err == nil {
				for _, c := range choices {
					st.content.WriteString(c.Delta.Content)
				}
			}
		}
	}
	st.write(frame)
	return false, nil, nil
}

// streamFrameProbe holds the minimal fields read from a chunk frame.
type streamFrameProbe struct {
	Choices json.RawMessage `json:"choices"`
	Usage   json.RawMessage `json:"usage"`
	Error   json.RawMessage `json:"error"`
}

// isUsageOnlyChunk reports whether choices is an empty array (the usage chunk
// shape: choices: [], usage: {...}).
func isUsageOnlyChunk(choices json.RawMessage) bool {
	var arr []json.RawMessage
	if len(choices) == 0 || json.Unmarshal(choices, &arr) != nil {
		return false
	}
	return len(arr) == 0
}

// dataPayload returns the value after a "data:" SSE field prefix (one optional
// leading space stripped), and whether the frame carries a data field.
func dataPayload(frame []byte) ([]byte, bool) {
	line := frame
	if i := bytes.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	line = bytes.TrimSuffix(line, []byte("\r"))
	if !bytes.HasPrefix(line, []byte("data:")) {
		return nil, false
	}
	v := line[len("data:"):]
	if len(v) > 0 && v[0] == ' ' {
		v = v[1:]
	}
	return v, true
}

func (st *streamState) write(b []byte) {
	if st.writeErr != nil {
		return
	}
	if _, err := st.w.Write(b); err != nil {
		st.writeErr = err
		return
	}
	st.flush()
}

// sendErrorFrame writes one platform error data frame (envelope incl.
// request_id) and flushes; no [DONE] is sent afterwards
// (data-plane-gateway §4, T-GW-03).
func (st *streamState) sendErrorFrame(e *apperror.Error) {
	id := st.reqID
	body := struct {
		Error struct {
			Message   string  `json:"message"`
			Type      string  `json:"type"`
			Param     *string `json:"param"`
			Code      string  `json:"code"`
			RequestID *string `json:"request_id"`
		} `json:"error"`
	}{}
	body.Error.Message = e.Message
	body.Error.Type = e.Type
	body.Error.Param = e.Param
	body.Error.Code = e.Code
	body.Error.RequestID = &id
	raw, err := json.Marshal(body)
	if err != nil {
		return
	}
	st.write(append(append([]byte("data: "), raw...), '\n', '\n'))
}

// finishSuccess records a normally completed stream ([DONE] received).
func (st *streamState) finishSuccess() {
	usage, estimated, note, upstreamUsage := st.resolveUsage()
	st.setMetering(http.StatusOK, nil, usage, estimated, note, upstreamUsage, metering.StatusSuccess)
}

// finishInterrupted records an interrupted stream: if the upstream usage chunk
// had arrived that usage is used; otherwise it is estimated from the request
// and the deltas received so far (estimated=true + usage_note,
// metering-model §2-§3).
func (st *streamState) finishInterrupted(status int, errFrame *apperror.Error, reason string) {
	usage, estimated, note, upstreamUsage := st.resolveUsage()
	var code string
	if errFrame != nil {
		code = errFrame.Code
		st.rec.ErrorCode = &code
		msg := errFrame.Message
		st.rec.ErrorMessage = &msg
	}
	logc.Infow(context.Background(), "gateway: stream interrupted",
		logc.Field("request_id", st.reqID), logc.Field("reason", reason), logc.Field("error_code", code))
	obslog.MarkStreamInterrupted(st.ctx)
	if code != "" {
		obslog.SetErrorCode(st.ctx, code)
		otelx.SetSpanAttr(st.ctx, "error_code", code)
		otelx.MarkFailed(st.ctx, code)
	}
	st.setMetering(status, nil, usage, estimated, note, upstreamUsage, metering.StatusInterrupted)
}

// resolveUsage returns upstream usage when the stream supplied it, otherwise
// an estimate from the request body and the deltas received.
func (st *streamState) resolveUsage() (usage proxy.Usage, estimated bool, note string, upstreamUsage json.RawMessage) {
	if st.usage != nil {
		return *st.usage, false, "", st.usageRaw
	}
	est := st.est.EstimateUsage(st.recModelName(), st.reqBody, []byte(st.content.String()))
	return proxy.Usage{
		PromptTokens:     est.InputTokens,
		CompletionTokens: est.OutputTokens,
		TotalTokens:      est.TotalTokens,
	}, true, metering.NoteUsageMissingInterrupted, nil
}

func (st *streamState) recModelName() string {
	if st.rec.Model != nil {
		return *st.rec.Model
	}
	return st.model.ModelName
}

// setMetering fills the CallRecord and creates the UsageEvent. The response
// status recorded on 2xx streams is 200 (headers were sent); errors after
// headers are captured via error_code.
func (st *streamState) setMetering(status int, errCode *string, usage proxy.Usage, estimated bool, note string, upstreamUsage json.RawMessage, usageStatus string) {
	st.rec.HTTPStatus = status
	st.rec.Metered = true
	if estimated {
		n := note
		st.rec.UsageNote = &n
	}
	st.rec.TokenSnapshot = &metering.TokenSnapshot{
		InputTokens:  int64(usage.PromptTokens),
		OutputTokens: int64(usage.CompletionTokens),
		TotalTokens:  int64(usage.TotalTokens),
		Estimated:    estimated,
	}
	st.tokensUsed = usage.TotalTokens
	*st.usageEv = &metering.UsageEvent{
		RequestID:         st.reqID,
		OrgID:             st.rec.OrgID,
		ProjectID:         st.rec.ProjectID,
		APIKeyID:          st.rec.APIKeyID,
		UserID:            st.rec.UserID,
		ModelID:           st.model.ID,
		ModelName:         st.model.ModelName,
		InputTokens:       int64(usage.PromptTokens),
		OutputTokens:      int64(usage.CompletionTokens),
		CacheReadTokens:   0,
		TotalTokens:       int64(usage.TotalTokens),
		Estimated:         estimated,
		Status:            usageStatus,
		UpstreamUsage:     upstreamUsage,
		PTMultiplierMicro: multiplierSnapshot(st.model),
		EventTime:         st.rec.RecordedAt,
	}
}

// actualTokens returns the token amount to reconcile on the rate-limit lease.
func (st *streamState) actualTokens() int {
	if st.tokensUsed > 0 {
		return st.tokensUsed
	}
	// Interrupted before any frame: release the full reservation so the
	// reservation is not leaked (concurrency → RPM → TPM: tokens unused).
	return 0
}
