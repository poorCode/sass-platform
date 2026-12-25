package auth

import (
	"context"
	"net/http"
)

// CookieJar collects Set-Cookie headers a logic layer wants written after the
// handler returns. It lives in the request context (per request, no shared
// state) because go-zero's generated handler owns the http.ResponseWriter.
type CookieJar struct {
	cookies []*http.Cookie
}

// WithCookieJar returns a context carrying a fresh CookieJar.
func WithCookieJar(ctx context.Context) (context.Context, *CookieJar) {
	jar := &CookieJar{}
	return context.WithValue(ctx, cookieJarKey{}, jar), jar
}

// CookieJarFromContext returns the request's CookieJar, or a fresh throwaway
// one when absent (tests calling logic directly).
func CookieJarFromContext(ctx context.Context) *CookieJar {
	if jar, ok := ctx.Value(cookieJarKey{}).(*CookieJar); ok && jar != nil {
		return jar
	}
	return &CookieJar{}
}

// Add queues a cookie for writing on the response.
func (j *CookieJar) Add(c *http.Cookie) { j.cookies = append(j.cookies, c) }

// Write sends every queued Set-Cookie header to w.
func (j *CookieJar) Write(w http.ResponseWriter) {
	for _, c := range j.cookies {
		http.SetCookie(w, c)
	}
}

type cookieJarKey struct{}

// CookieJarMiddleware puts a fresh CookieJar in the request context so logic
// layers can queue Set-Cookie headers (global middleware in server.New).
func CookieJarMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, _ := WithCookieJar(r.Context())
		next(w, r.WithContext(ctx))
	}
}

// WriteCookies flushes the request's queued Set-Cookie headers to w. Handlers
// that may issue/clear a session call it before writing the response body.
func WriteCookies(w http.ResponseWriter, r *http.Request) {
	CookieJarFromContext(r.Context()).Write(w)
}

type rawSessionKey struct{}

// WithRawSessionCookie stores the request's raw session cookie value in ctx
// (for public endpoints that also accept an existing session, e.g.
// accept-invite for an existing account).
func WithRawSessionCookie(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, rawSessionKey{}, token)
}

// RawSessionCookieFromContext returns the raw session cookie stored in ctx, or "".
func RawSessionCookieFromContext(ctx context.Context) string {
	v, _ := ctx.Value(rawSessionKey{}).(string)
	return v
}
