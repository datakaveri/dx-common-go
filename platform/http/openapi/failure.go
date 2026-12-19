package openapi

import (
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
)

// Kind says what went wrong with the part of the request a Failure names.
type Kind int

const (
	// KindOther is a failure the other kinds do not describe.
	KindOther Kind = iota
	// KindMissing: a required parameter, or a required body, is absent.
	KindMissing
	// KindEmpty: a parameter was sent with no value (?page=).
	KindEmpty
	// KindMalformed: a parameter's text cannot be read as its declared type
	// (?page=abc for an integer). Failure.Value holds the text.
	KindMalformed
	// KindInvalid: a value breaks a rule of its schema; Failure.Rule says
	// which.
	KindInvalid
	// KindContentType: the body's Content-Type is not one the operation
	// declares. Failure.ContentType holds the one sent.
	KindContentType
	// KindNotJSON: the body is not valid JSON. Failure.Line and Column say
	// where, when known.
	KindNotJSON
)

// Failure describes why a request does not match the document.
type Failure struct {
	// In is where the failure is: "query", "path", "header", "cookie" or
	// "body".
	In string
	// Name is the parameter's name; empty for the body.
	Name string
	// Type is the parameter's declared type ("integer", "string", …); empty
	// for the body or when the document declares none.
	Type string
	// Kind is what went wrong.
	Kind Kind
	// Value is the parameter's raw text, for KindMalformed only. Nothing
	// else in a Failure comes from the request.
	Value string
	// ContentType is the request's Content-Type, for KindContentType; empty
	// when the request sent none.
	ContentType string
	// Line and Column locate a KindNotJSON failure: the 1-based line, and the
	// 1-based column (in characters) of the character the parser stopped at.
	// When EndOfInput is set the body ended too early and Column is just past
	// its last character. Both 0 when the position is not known.
	Line, Column int
	EndOfInput   bool
	// Rule is the broken rule, for KindInvalid.
	Rule Rule
}

// Rule is a schema rule a value broke.
type Rule struct {
	// Keyword is the JSON Schema keyword: "required", "enum", "pattern",
	// "format", "type", "minimum", "maximum", "minLength", "maxLength",
	// "additionalProperties", "oneOf", "anyOf", …; empty when unknown.
	Keyword string
	// Path leads from the body's root to the value that broke the rule (for
	// "required": to the object missing a property), one element per object
	// key or array index ("roles", "0", "role"). Empty for the root and for
	// a parameter.
	Path []string
	// Property is the missing property, for "required", or the one that is
	// not allowed, for "additionalProperties".
	Property string
	// Multiple is set when "oneOf" failed because the value matched more
	// than one of the shapes.
	Multiple bool
	// Types are the types the schema allows, for "type".
	Types []string
	// The schema's limits, for "minimum"/"maximum" (nil when not set),
	// "minLength"/"maxLength", and "minProperties"/"maxProperties".
	Min, Max  *float64
	MinLength uint64
	MaxLength *uint64
	MinProps  uint64
	MaxProps  *uint64
}

// The fixed reasons the checking library gives for a body it could not take.
const (
	reasonBadContentType = "header Content-Type has unexpected value"
	reasonDecodeFailed   = "failed to decode request body"
)

// failureOf describes a request-validation error; ok is false for an error
// that is not one.
func failureOf(err error) (Failure, bool) {
	var re *openapi3filter.RequestError
	if !stderrors.As(err, &re) {
		return Failure{}, false
	}
	switch {
	case re.Parameter != nil:
		f := Failure{In: re.Parameter.In, Name: re.Parameter.Name, Type: paramType(re.Parameter)}
		var pe *openapi3filter.ParseError
		switch {
		case stderrors.Is(re.Err, openapi3filter.ErrInvalidRequired):
			f.Kind = KindMissing
		case stderrors.Is(re.Err, openapi3filter.ErrInvalidEmptyValue):
			f.Kind = KindEmpty
		case stderrors.As(re.Err, &pe) && pe.Kind == openapi3filter.KindInvalidFormat:
			f.Kind, f.Value = KindMalformed, fmt.Sprint(pe.Value)
		default:
			f.Kind, f.Rule = KindInvalid, ruleOf(re.Err)
		}
		return f, true
	case re.RequestBody != nil:
		f := Failure{In: "body"}
		switch {
		case stderrors.Is(re.Err, openapi3filter.ErrInvalidRequired):
			f.Kind = KindMissing
		case strings.HasPrefix(re.Reason, reasonBadContentType):
			f.Kind, f.ContentType = KindContentType, header(re, "Content-Type")
		case re.Reason == reasonDecodeFailed:
			f.Kind = KindNotJSON
			f.Line, f.Column, f.EndOfInput = jsonPosition(re)
		default:
			f.Kind, f.Rule = KindInvalid, ruleOf(re.Err)
		}
		return f, true
	}
	return Failure{Kind: KindOther}, true
}

// paramType is the parameter's first declared type.
func paramType(p *openapi3.Parameter) string {
	if p.Schema == nil || p.Schema.Value == nil || p.Schema.Value.Type == nil || len(*p.Schema.Value.Type) == 0 {
		return ""
	}
	return (*p.Schema.Value.Type)[0]
}

// ruleOf reads the broken rule from a schema error (an empty Rule for any
// other error).
func ruleOf(err error) Rule {
	var se *openapi3.SchemaError
	if !stderrors.As(err, &se) {
		return Rule{}
	}
	r := Rule{Keyword: se.SchemaField, Path: se.JSONPointer()}
	switch se.SchemaField {
	case "required":
		// The library points at the missing property; Path names its object
		// and Property the property.
		if len(r.Path) > 0 {
			r.Path = r.Path[:len(r.Path)-1]
		}
		r.Property = quoted(se.Reason)
	case "properties":
		// additionalProperties: false is reported under "properties", with
		// the reason `property "x" is unsupported`; name the keyword that
		// was broken.
		if strings.HasSuffix(se.Reason, " is unsupported") {
			r.Keyword, r.Property = "additionalProperties", quoted(se.Reason)
		}
	case "oneOf":
		r.Multiple = strings.Contains(se.Reason, "more than one")
	}
	if s := se.Schema; s != nil {
		if s.Type != nil {
			r.Types = append([]string(nil), (*s.Type)...)
		}
		r.Min, r.Max, r.MinLength, r.MaxLength = s.Min, s.Max, s.MinLength, s.MaxLength
		r.MinProps, r.MaxProps = s.MinProps, s.MaxProps
	}
	if len(r.Path) == 0 {
		r.Path = nil
	}
	return r
}

// quoted is the first "…" in s (`property "ids" is missing`).
func quoted(s string) string {
	_, rest, ok := strings.Cut(s, `"`)
	if !ok {
		return ""
	}
	name, _, ok := strings.Cut(rest, `"`)
	if !ok {
		return ""
	}
	return name
}

// header is a request header; empty when absent or unknown.
func header(re *openapi3filter.RequestError, name string) string {
	if re.Input == nil || re.Input.Request == nil {
		return ""
	}
	return re.Input.Request.Header.Get(name)
}

// jsonPosition locates a JSON syntax error or an early end in the body the
// library put back on the request; zeros when it cannot.
func jsonPosition(re *openapi3filter.RequestError) (line, col int, eoi bool) {
	body := requestBody(re)
	if body == nil {
		return 0, 0, false
	}
	var syn *json.SyntaxError
	switch {
	case stderrors.As(re.Err, &syn):
		// Offset counts the bytes read up to and including the offending one.
		end := min(max(int(syn.Offset)-1, 0), len(body))
		line, start := lineOf(body, end)
		return line, utf8.RuneCount(body[start:end]) + 1, false
	case stderrors.Is(re.Err, io.ErrUnexpectedEOF):
		line, start := lineOf(body, len(body))
		return line, utf8.RuneCount(body[start:]) + 1, true
	}
	return 0, 0, false
}

// lineOf is the 1-based line holding body[end] and the index where it starts.
func lineOf(body []byte, end int) (line, start int) {
	line = 1
	for i := 0; i < end; i++ {
		if body[i] == '\n' {
			line, start = line+1, i+1
		}
	}
	return line, start
}

// requestBody re-reads the body the library put back on the request.
func requestBody(re *openapi3filter.RequestError) []byte {
	var r *http.Request
	if re.Input != nil {
		r = re.Input.Request
	}
	if r == nil || r.GetBody == nil {
		return nil
	}
	rc, err := r.GetBody()
	if err != nil {
		return nil
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		return nil
	}
	return b
}
