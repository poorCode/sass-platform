package obslog

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/zeromicro/go-zero/rest/pathvar"
)

var (
	// prefixedIDRe matches platform ULIDs such as org_..., prj_..., key_...,
	// req_..., usr_..., mem_..., inv_..., mdl_..., exp_..., sess_..., opu_....
	prefixedIDRe = regexp.MustCompile(`^[a-z]{2,5}_[A-Za-z0-9]{8,}$`)
	// uuidRe matches canonical UUIDs.
	uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	// digitsRe matches numeric IDs.
	digitsRe = regexp.MustCompile(`^[0-9]+$`)
	// opaqueTokenRe matches long opaque tokens (invite/reset tokens, etc).
	opaqueTokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{20,}$`)
)

// RouteLabelFor returns the route label of an HTTP request: segments bound to
// go-zero path parameters (`:id` etc, available after routing) collapse to
// ":<name>", and remaining identifier-looking segments collapse to ":id".
func RouteLabelFor(r *http.Request) string {
	if r == nil {
		return "/"
	}
	vars := pathvar.Vars(r)
	if len(vars) == 0 {
		return RouteLabel(r.URL.Path)
	}
	parts := strings.Split(r.URL.Path, "/")
	for i, seg := range parts {
		for name, val := range vars {
			if seg == val && seg != "" {
				parts[i] = ":" + name
				break
			}
		}
	}
	out := strings.Join(parts, "/")
	if out == "" {
		return "/"
	}
	return out
}

// RouteLabel normalises a URL path for logs, spans and metric labels so that
// identifier path segments collapse to ":id" (bounded cardinality, and tokens
// such as invite/reset tokens never reach the log). Static paths such as
// /v1/chat/completions are unchanged.
func RouteLabel(path string) string {
	if path == "" {
		return "/"
	}
	parts := strings.Split(path, "/")
	for i, seg := range parts {
		if seg == "" || looksLikeID(seg) {
			if seg != "" {
				parts[i] = ":id"
			}
			continue
		}
	}
	out := strings.Join(parts, "/")
	if out == "" {
		return "/"
	}
	return out
}

func looksLikeID(seg string) bool {
	if digitsRe.MatchString(seg) {
		return true
	}
	if len(seg) < 8 {
		return false
	}
	if uuidRe.MatchString(seg) || prefixedIDRe.MatchString(seg) {
		return true
	}
	// Opaque tokens (invite/reset tokens and the like) are long base62-ish
	// strings; only huge segments qualify so ordinary words stay intact.
	return len(seg) >= 20 && opaqueTokenRe.MatchString(seg)
}
