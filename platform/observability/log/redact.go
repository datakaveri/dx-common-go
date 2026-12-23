package log

import (
	"regexp"
	"strings"
)

// prohibitedKeys are dropped outright, whatever their value and however deeply
// they are nested: the key alone says the content must never reach a
// diagnostic log line (GO-SERVICE-STANDARDS S13.2, OBSERVABILITY.md §10.1).
// Matched case-insensitively, so "Authorization" and "X-DX-Workload" are
// caught too.
//
// This is a small, high-confidence denylist, not a PII filter. A broad
// heuristic either misses real secrets or strips fields nobody asked to
// remove, which gets it switched off. Identity fields (email, user or org
// identity) are a call-site decision: LOGGING standard rule 6.
//
// The OTel collector's transform/redaction processor repeats the
// authorization, workload and bearer rules as a second line of defence.
var prohibitedKeys = map[string]struct{}{
	"authorization":      {},
	"x-dx-workload":      {},
	"x-dx-attestation":   {},
	"cookie":             {},
	"set-cookie":         {},
	"password":           {},
	"secret":             {},
	"secret_key":         {},
	"secret_access_key":  {},
	"private_key":        {},
	"client_secret":      {},
	"workload_secret":    {},
	"token":              {},
	"access_token":       {},
	"refresh_token":      {},
	"session_token":      {},
	"id_token":           {},
	"api_key":            {},
	"apikey":             {},
	"dsn":                {},
}

func prohibited(key string) bool {
	_, ok := prohibitedKeys[strings.ToLower(key)]
	return ok
}

// bearerPattern finds a bearer credential inside a value whose key gives no
// hint: a raw header dump, or an error that echoes a request. Includes full
// RFC 6750 b64token characters (+, /, ~, =) so standard-base64 tokens are not
// partially leaked.
var (
	bearerPattern  = regexp.MustCompile(`(?i)bearer\s+[a-z0-9._~+/=\-]+`)
	basicPattern   = regexp.MustCompile(`(?i)basic\s+[a-z0-9+/=._\-]+`)
	urlCredPattern = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.\-]*://)([^/@\s:]+):([^/@\s]+)@`)
)

const (
	maskedBearer = "bearer ***"
	maskedBasic  = "basic ***"
)

// maskBearer replaces every bearer, basic, or URL userinfo credential in s.
// Quick substring checks keep the regular expressions off the hot path for
// ordinary text.
func maskBearer(s string) string {
	if len(s) >= 6 {
		lower := strings.ToLower(s)
		if strings.Contains(lower, "bearer") {
			s = bearerPattern.ReplaceAllString(s, maskedBearer)
		}
		if strings.Contains(lower, "basic") {
			s = basicPattern.ReplaceAllString(s, maskedBasic)
		}
	}
	if strings.Contains(s, "://") && strings.Contains(s, "@") {
		s = urlCredPattern.ReplaceAllString(s, "${1}***:***@")
	}
	return s
}
