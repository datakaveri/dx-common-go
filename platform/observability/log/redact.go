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
	"authorization":   {},
	"x-dx-workload":   {},
	"cookie":          {},
	"set-cookie":      {},
	"password":        {},
	"secret":          {},
	"client_secret":   {},
	"workload_secret": {},
	"token":           {},
	"access_token":    {},
	"refresh_token":   {},
	"id_token":        {},
	"api_key":         {},
	"apikey":          {},
}

func prohibited(key string) bool {
	_, ok := prohibitedKeys[strings.ToLower(key)]
	return ok
}

// bearerPattern finds a bearer credential inside a value whose key gives no
// hint: a raw header dump, or an error that echoes a request.
var bearerPattern = regexp.MustCompile(`(?i)bearer\s+[a-z0-9._\-]+`)

const maskedBearer = "bearer ***"

// maskBearer replaces every bearer credential in s. The quick substring check
// keeps the regular expression off the hot path for ordinary text.
func maskBearer(s string) string {
	if len(s) < 7 || !strings.Contains(strings.ToLower(s), "bearer") {
		return s
	}
	return bearerPattern.ReplaceAllString(s, maskedBearer)
}
