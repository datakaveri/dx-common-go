package openapi

import (
	"sync"

	"github.com/getkin/kin-openapi/openapi3"
)

var formatMu sync.Mutex

// DefineStringFormat makes request checking enforce `format: <name>` on
// string values: a value must match pattern, a Go regular expression. A
// value that does not match fails with a Failure of KindInvalid whose
// Rule.Keyword is "format".
//
// Without a definition a format the OpenAPI standard does not define (such
// as "uuid") is not checked at all, so a document that relies on one needs
// it defined. Formats are process-wide: one definition serves every Document
// in the program, because the checking library keeps them in a single table
// that is read without locking. Define them before serving requests, from an
// init function or at the start of main, never while requests are checked.
// Defining a name again replaces the earlier pattern.
//
// It panics if pattern is not a valid regular expression, like
// regexp.MustCompile: a broken pattern is a programming mistake, found at
// start-up.
func DefineStringFormat(name, pattern string) {
	formatMu.Lock()
	defer formatMu.Unlock()
	openapi3.DefineStringFormatValidator(name, openapi3.NewRegexpFormatValidator(pattern))
}
