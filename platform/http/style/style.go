// Package style describes the shape of an API's JSON responses: what a
// successful result looks like on the wire, and what an error looks like.
//
// An application does not write response JSON itself. It returns a value (or
// an error) from its handler, and the router renders it in the application's
// style. The style is chosen by configuration:
//
//	stack:
//	  api: plain        # or dx, or envelope
//
// Three formats are built in:
//
//   - dx: the DX platform's envelope, {type, title, result, paginationInfo},
//     and errors as {type: "urn:dx:…", title, detail}. Today's behaviour.
//
//   - plain: the result itself as the body, and errors as RFC 9457 problem
//     details ({type, title, status, detail, code}, application/problem+json).
//
//   - envelope: fixed fields of your choosing around the result, and errors
//     with your own key names, configured entirely in config.yaml.
//
// An envelope configuration:
//
//	stack:
//	  api: envelope
//	api:
//	  success:
//	    fields: {status: SUCCESS}   # added to every successful response
//	  error:
//	    fields: {status: FAILED}
//	    code: error                 # {"error": "CONTRACT_NOT_FOUND", …}
//	    message: message            # {"message": "no contract with that id"}
//
// This package is data only (standard library); platform/http does the
// rendering.
package style

import (
	"fmt"
	"maps"
	"strings"
)

// Format is one of the built-in response formats.
type Format string

// The formats.
const (
	DX       Format = "dx"
	Plain    Format = "plain"
	Envelope Format = "envelope"
)

// Style is a resolved response style. Build one with ForDX, ForPlain or
// Config.Build; the zero value is not valid.
type Style struct {
	Format  Format
	Success Success
	Error   Error
}

// Success shapes a successful response (envelope format only).
type Success struct {
	// Fields are added to every successful body, e.g. {status: SUCCESS}.
	Fields map[string]any `mapstructure:"fields"`
	// Result is the key the result goes under. Empty means: when the result
	// is a JSON object, its fields sit beside Fields at the top level
	// ({"status":"SUCCESS","id":7}); any other result (a list, a number) goes
	// under "result".
	Result string `mapstructure:"result"`
	// Items and Pagination are the keys of a paginated result. Default
	// "items" and "pagination".
	Items      string `mapstructure:"items"`
	Pagination string `mapstructure:"pagination"`
}

// Error shapes an error response (envelope format only).
type Error struct {
	// Fields are added to every error body, e.g. {status: FAILED}.
	Fields map[string]any `mapstructure:"fields"`
	// Code, Message and Details name the keys for the error code
	// ("ERR_NOT_FOUND" or an application's own), the human message, and the
	// list of field-level details. Defaults "code", "message", "details".
	// Details is left out of a body when there are none.
	Code    string `mapstructure:"code"`
	Message string `mapstructure:"message"`
	Details string `mapstructure:"details"`
	// Status, when set, is the key for the numeric HTTP status in the body.
	// Empty leaves the status out of the body (it is always on the response).
	Status string `mapstructure:"status"`
}

// Config is the `api:` block of the configuration.
type Config struct {
	// Format is dx, plain or envelope. The stack sets it from `stack: api:`.
	Format  Format  `mapstructure:"format"`
	Success Success `mapstructure:"success"`
	Error   Error   `mapstructure:"error"`
}

// ForDX returns the DX style.
func ForDX() *Style { return &Style{Format: DX} }

// ForPlain returns the plain style.
func ForPlain() *Style { return &Style{Format: Plain} }

// Build validates c and fills defaults.
func (c Config) Build() (*Style, error) {
	switch c.Format {
	case DX:
		return ForDX(), nil
	case Plain:
		return ForPlain(), nil
	case Envelope:
	default:
		return nil, fmt.Errorf("api: unknown format %q (want dx, plain or envelope)", c.Format)
	}
	s := &Style{Format: Envelope, Success: c.Success, Error: c.Error}
	s.Success.Fields = maps.Clone(s.Success.Fields)
	s.Error.Fields = maps.Clone(s.Error.Fields)
	def := func(p *string, v string) {
		if strings.TrimSpace(*p) == "" {
			*p = v
		}
	}
	def(&s.Success.Items, "items")
	def(&s.Success.Pagination, "pagination")
	def(&s.Error.Code, "code")
	def(&s.Error.Message, "message")
	def(&s.Error.Details, "details")

	// A fixed field that reuses a key the style writes itself would be
	// silently overwritten on every response; refuse it at boot instead.
	for _, k := range []string{s.Error.Code, s.Error.Message, s.Error.Details, s.Error.Status} {
		if _, clash := s.Error.Fields[k]; clash && k != "" {
			return nil, fmt.Errorf("api.error: fields.%s clashes with the key the error %s is written under", k, k)
		}
	}
	if s.Success.Result != "" {
		if _, clash := s.Success.Fields[s.Success.Result]; clash {
			return nil, fmt.Errorf("api.success: fields.%s clashes with the result key", s.Success.Result)
		}
	}
	return s, nil
}
