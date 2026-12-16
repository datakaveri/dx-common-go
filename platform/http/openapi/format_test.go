package openapi_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/http/openapi"
)

// formatSpec has one path parameter with a format the test defines and one
// with a format nobody defines. The names are unique to this file because
// formats are process-wide.
const formatSpec = `
openapi: 3.0.0
info: {title: test, version: "1.0"}
paths:
  /codes/{code}/{other}:
    get:
      parameters:
        - {name: code, in: path, required: true, schema: {type: string, format: test-hex4}}
        - {name: other, in: path, required: true, schema: {type: string, format: test-never-defined}}
      responses:
        "200": {description: ok}
`

func init() {
	// Defined before Load, as the doc says: the table is read without locking.
	openapi.DefineStringFormat("test-hex4", `^[0-9a-f]{4}$`)
}

// checkFormat calls the checker and returns the status and the Failure the
// Detail hook saw (zero when the request passed).
func checkFormat(t *testing.T, path string) (int, openapi.Failure) {
	t.Helper()
	doc, err := openapi.Load([]byte(formatSpec))
	if err != nil {
		t.Fatal(err)
	}
	var got openapi.Failure
	o := openapi.Options{ValidateRequests: true, Detail: func(f openapi.Failure) string {
		got = f
		return "refused"
	}}
	rec := httptest.NewRecorder()
	doc.Validator(o, writeErr)(ok).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code, got
}

func TestDefineStringFormatIsEnforced(t *testing.T) {
	if code, f := checkFormat(t, "/codes/beef/anything"); code != http.StatusOK {
		t.Fatalf("matching value: status %d, failure %+v; want 200", code, f)
	}
	code, f := checkFormat(t, "/codes/BEEF/anything")
	if code != http.StatusBadRequest {
		t.Fatalf("non-matching value: status %d; want 400", code)
	}
	if f.In != "path" || f.Name != "code" || f.Kind != openapi.KindInvalid || f.Rule.Keyword != "format" {
		t.Errorf("failure = %+v; want path parameter code, KindInvalid, keyword format", f)
	}
}

// A format nobody defined is not checked: this is why a document that relies
// on one (such as "uuid") needs DefineStringFormat.
func TestUndefinedFormatIsNotChecked(t *testing.T) {
	if code, f := checkFormat(t, "/codes/beef/not-checked-at-all"); code != http.StatusOK {
		t.Fatalf("status %d, failure %+v; want 200", code, f)
	}
}

func TestDefineStringFormatPanicsOnABadPattern(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("no panic for an invalid pattern")
		}
	}()
	openapi.DefineStringFormat("test-broken", `^[`)
}

// A service whose document says `format: uuid` defines the format once,
// before it loads the document.
func ExampleDefineStringFormat() {
	openapi.DefineStringFormat("example-uuid",
		`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

	doc, err := openapi.Load([]byte(`
openapi: 3.0.0
info: {title: example, version: "1.0"}
paths:
  /items/{id}:
    get:
      parameters:
        - {name: id, in: path, required: true, schema: {type: string, format: example-uuid}}
      responses:
        "200": {description: ok}
`))
	if err != nil {
		panic(err)
	}
	check := doc.Validator(openapi.Options{ValidateRequests: true},
		func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadRequest) })
	h := check(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))

	for _, path := range []string{"/items/a946b5ef-d20e-414c-81a4-02dbd9f45547", "/items/x"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		fmt.Println(path, rec.Code)
	}
	// Output:
	// /items/a946b5ef-d20e-414c-81a4-02dbd9f45547 200
	// /items/x 400
}
