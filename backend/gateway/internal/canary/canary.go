// Package canary implements the gateway's per-Project canary hop
// (docs/operations/deployment.md §6.2, ADR-0021):
//
//   - The stable gateway runs with Canary.Endpoints pointing at the internal
//     gateway-canary Service. After API-key auth has identified the Project,
//     if the Project is a member of the Redis Set canary:projects
//     (SISMEMBER), the stable gateway forwards the ORIGINAL request (method,
//     path, headers, body) to the canary with X-Canary-Hop: 1 and writes the
//     canary response back to the client (streaming responses are flushed as
//     they arrive).
//   - The gateway-canary Deployment runs with CANARY_MODE=true and an empty
//     endpoint list; it never forwards. Requests carrying X-Canary-Hop are
//     never forwarded either, so a misconfiguration cannot create a loop.
//   - A Redis lookup failure fails closed (the request is handled locally by
//     the stable gateway) so a Redis outage never turns into a canary outage.
//   - A canary transport failure before any response byte arrives falls back
//     to the stable gateway's own pipeline with the buffered request body
//     restored, so clearing the rollout set is not the only rollback path.
//
// The canary runs the full pipeline itself (auth, quota, forward, metering),
// so the stable gateway does not meter forwarded requests: it only relays.
package canary

import (
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
	"github.com/zeromicro/go-zero/core/logc"
)

const (
	// SetKey is the Redis Set holding the canary project IDs
	// (deployment.md §6.2).
	SetKey = "canary:projects"
	// HopHeader marks a request already forwarded to the canary; it prevents
	// forwarding loops on both sides.
	HopHeader = "X-Canary-Hop"
	// HeaderRequestID carries the stable gateway's request ID to the canary so
	// logs and CallRecords on both sides share one request_id.
	HeaderRequestID = "X-Request-Id"
	// maxBufferedBody caps the request body buffered for the hop (matches the
	// gateway's 8MB limit, data-plane-gateway §1). Larger bodies are left to
	// the local pipeline (which answers 413 request_too_large).
	maxBufferedBody = 8 << 20
)

// SetMembership is the Redis Set lookup used by the canary hop. *redis.Redis
// satisfies it; tests inject a fake for error paths.
type SetMembership interface {
	SismemberCtx(ctx context.Context, key string, value any) (bool, error)
}

// Forwarder routes selected Projects to a gateway-canary instance.
type Forwarder struct {
	cfg       config.CanaryConf
	enabled   bool
	endpoints []string
	next      atomic.Uint64
	set       SetMembership
	client    *http.Client
}

// New builds a Forwarder from the Canary config section. It is disabled when
// the deployment is the canary itself (Mode=true), when no endpoints are
// configured, or when there is no Redis handle.
func New(cfg config.CanaryConf, sets SetMembership) *Forwarder {
	if cfg.SetKey == "" {
		cfg.SetKey = SetKey
	}
	f := &Forwarder{
		cfg:       cfg,
		endpoints: append([]string(nil), cfg.Endpoints...),
		set:       sets,
	}
	f.enabled = !cfg.Mode && len(f.endpoints) > 0 && sets != nil
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 100,
		IdleConnTimeout:     90 * time.Second,
		ForceAttemptHTTP2:   false,
		// HTTP/1.1 only, like the Router pool: multiplexing interferes with
		// long SSE streams.
		TLSNextProto:       map[string]func(string, *tls.Conn) http.RoundTripper{},
		DisableCompression: true,
		// ResponseHeaderTimeout 0: the canary's own pipeline bounds streams
		// (first byte 60s, total 30m).
	}
	f.client = &http.Client{Transport: tr}
	return f
}

// Enabled reports whether this deployment forwards to a canary at all.
func (f *Forwarder) Enabled() bool { return f != nil && f.enabled }

// ShouldForward reports whether the request for projectID must be forwarded
// to the canary: this deployment is the stable gateway, the request has not
// already been hopped, and projectID is in the canary set. Redis errors fail
// closed (handle locally).
func (f *Forwarder) ShouldForward(ctx context.Context, r *http.Request, projectID string) bool {
	if !f.Enabled() || projectID == "" {
		return false
	}
	if f.cfg.Mode || r != nil && r.Header.Get(HopHeader) != "" {
		return false
	}
	ok, err := f.set.SismemberCtx(ctx, f.cfg.SetKey, projectID)
	if err != nil {
		logc.Errorw(ctx, "gateway: canary set lookup failed; handling request locally",
			logc.Field("error", err))
		return false
	}
	return ok
}

// Forward sends the original request to a gateway-canary endpoint with
// X-Canary-Hop: 1 and relays the canary's response (status, headers, body,
// flushed as it streams) to w.
//
// It returns true when the response was relayed. It returns false without
// writing to w when the request must be handled locally: the body exceeded the
// 8MB buffer, no endpoint could be reached, or reading the request body
// failed. On the unreachable-canary path r.Body is restored from the buffer
// so the caller can run its normal pipeline.
func (f *Forwarder) Forward(w http.ResponseWriter, r *http.Request) bool {
	ctx := r.Context()

	// Buffer the request body so a transport failure can fall back to the
	// local pipeline. Bodies larger than the gateway's 8MB limit are not
	// forwarded: the local pipeline answers 413.
	var body []byte
	if r.Body != nil {
		buf, err := io.ReadAll(io.LimitReader(r.Body, maxBufferedBody+1))
		_ = r.Body.Close()
		if err != nil {
			restoreBody(r, buf)
			logc.Errorw(ctx, "gateway: canary read request body failed", logc.Field("error", err))
			return false
		}
		if len(buf) > maxBufferedBody {
			restoreBody(r, buf)
			return false
		}
		body = buf
	}

	target := strings.TrimRight(f.endpoints[int(f.next.Add(1)-1)%len(f.endpoints)], "/") + r.URL.RequestURI()
	req, err := http.NewRequestWithContext(ctx, r.Method, target, bytes.NewReader(body))
	if err != nil {
		restoreBody(r, body)
		logc.Errorw(ctx, "gateway: canary build request failed", logc.Field("error", err))
		return false
	}
	copyRequestHeaders(req.Header, r.Header)
	req.Header.Set(HopHeader, "1")
	if id := reqid.FromContext(ctx); id != "" {
		req.Header.Set(HeaderRequestID, id)
	}

	resp, err := f.client.Do(req)
	if err != nil {
		restoreBody(r, body)
		logc.Errorw(ctx, "gateway: canary forward failed; handling request locally",
			logc.Field("error", err))
		return false
	}
	defer resp.Body.Close()

	copyResponseHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	flushStream(w, resp.Body)
	return true
}

// restoreBody puts the buffered prefix back on r.Body so the local pipeline
// sees the original request. r.Body was closed after buffering, so the
// restored body is the buffer itself.
func restoreBody(r *http.Request, prefix []byte) {
	r.Body = io.NopCloser(bytes.NewReader(prefix))
}

// copyRequestHeaders copies the end-to-end request headers to the hopped
// request (skipping hop-by-hop headers and the Host header, which net/http
// derives from the target URL).
func copyRequestHeaders(dst, src http.Header) {
	for k, vs := range src {
		if isHopByHop(k) || strings.EqualFold(k, "Host") || strings.EqualFold(k, "Content-Length") {
			continue
		}
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}

// copyResponseHeaders copies the canary's response headers to the client,
// skipping hop-by-hop headers. x-request-id is preserved (the canary echoes
// the propagated stable request id).
func copyResponseHeaders(dst, src http.Header) {
	for k, vs := range src {
		if isHopByHop(k) || strings.EqualFold(k, "Content-Length") {
			continue
		}
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}

func isHopByHop(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
		"Te", "Trailer", "Transfer-Encoding", "Upgrade":
		return true
	}
	return false
}

// flushStream copies src to w, flushing after every write so SSE frames reach
// the client without buffering (deployment.md §2.2).
func flushStream(w http.ResponseWriter, src io.Reader) {
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}
