// Package clientinfo extracts the client IP and user agent for audit events
// and sessions.
//
// Client IP: the leftmost valid entry of the Higress-forwarded
// X-Forwarded-For header, falling back to the RemoteAddr IP when the header is
// missing or has no valid entry (docs/operations/audit-and-privacy.md §1.2,
// T-AUD-04). Only the cluster ingress chain is trusted; direct pod access is
// blocked by NetworkPolicy.
//
// User agent: truncated to 512 bytes before storage, never splitting a UTF-8
// rune.
package clientinfo

import (
	"net"
	"net/http"
	"strings"
)

// MaxUserAgentBytes is the user_agent storage limit.
const MaxUserAgentBytes = 512

// ClientIP returns the client IP for r: the leftmost valid X-Forwarded-For
// entry, else the IP part of RemoteAddr, else "".
func ClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		for _, part := range strings.Split(xff, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if ip := parseIPEntry(part); ip != "" {
				return ip
			}
		}
	}
	return remoteIP(r.RemoteAddr)
}

// parseIPEntry parses one XFF entry, which may be a bare IP or ip:port / [ip]:port.
func parseIPEntry(entry string) string {
	if ip := net.ParseIP(entry); ip != nil {
		return ip.String()
	}
	// Try host:port (handles IPv6 literal in brackets too).
	if host, _, err := net.SplitHostPort(entry); err == nil {
		if ip := net.ParseIP(host); ip != nil {
			return ip.String()
		}
	}
	// Raw IPv6 with no brackets/port that failed ParseIP is invalid.
	return ""
}

// remoteIP returns the IP portion of RemoteAddr ("ip:port" or bare IP).
func remoteIP(addr string) string {
	if addr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		if ip := net.ParseIP(host); ip != nil {
			return ip.String()
		}
		return ""
	}
	if ip := net.ParseIP(addr); ip != nil {
		return ip.String()
	}
	return ""
}

// TruncateUserAgent shortens ua to at most MaxUserAgentBytes bytes on a UTF-8
// rune boundary.
func TruncateUserAgent(ua string) string {
	if len(ua) <= MaxUserAgentBytes {
		return ua
	}
	cut := MaxUserAgentBytes
	for cut > 0 && !isRuneStart(ua[cut]) {
		cut--
	}
	return ua[:cut]
}

// isRuneStart reports whether b is not a UTF-8 continuation byte.
func isRuneStart(b byte) bool {
	return b&0xC0 != 0x80
}

// FromRequest returns (client IP, truncated user agent) for r.
func FromRequest(r *http.Request) (ip, userAgent string) {
	if r == nil {
		return "", ""
	}
	return ClientIP(r), TruncateUserAgent(r.Header.Get("User-Agent"))
}
