package openapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
)

// Document is a parsed and checked OpenAPI 3 document.
type Document struct {
	doc    *openapi3.T
	router routers.Router
	json   []byte
}

// Load parses an OpenAPI 3 document (YAML or JSON) and checks that it is a
// valid one.
func Load(data []byte) (*Document, error) {
	loader := openapi3.NewLoader()
	doc, err := loader.LoadFromData(data)
	if err != nil {
		return nil, fmt.Errorf("parsing OpenAPI document: %w", err)
	}
	if err := doc.Validate(loader.Context); err != nil {
		return nil, fmt.Errorf("validating OpenAPI document: %w", err)
	}
	// The route matcher is built here, once, so a document that the matcher
	// cannot use fails at start-up rather than on the first request.
	router, err := gorillamux.NewRouter(doc)
	if err != nil {
		return nil, fmt.Errorf("building routes from OpenAPI document: %w", err)
	}
	js, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("encoding OpenAPI document: %w", err)
	}
	return &Document{doc: doc, router: router, json: js}, nil
}

// LoadFile is Load for a document in a file.
func LoadFile(path string) (*Document, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading OpenAPI document %q: %w", path, err)
	}
	return Load(data)
}

// JSON is the document as JSON, as /openapi.json serves it.
func (d *Document) JSON() []byte { return d.json }

// swaggerUIHTML is a self-contained Swagger UI page that loads the document
// from the openapi.json served beside it.
const swaggerUIHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <title>API Documentation</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css">
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
  <script>
    SwaggerUIBundle({
      url: window.location.pathname.replace(/\/?$/, '') + '/openapi.json',
      dom_id: '#swagger-ui',
      presets: [SwaggerUIBundle.presets.apis, SwaggerUIBundle.SwaggerUIStandalonePreset],
      layout: 'BaseLayout',
      deepLinking: true,
    });
  </script>
</body>
</html>`

// Docs serves the document at /openapi.json and, when ui is set, the
// Swagger UI page at /. Paths are relative to where it is mounted (the router
// strips its prefix); the page finds openapi.json from its own address, so it
// works under any prefix.
func (d *Document) Docs(ui bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch strings.TrimSuffix(r.URL.Path, "/") {
		case "/openapi.json":
			w.Header().Set("Content-Type", "application/json")
			// A trailing newline, as json.Encoder wrote it before.
			_, _ = w.Write(append(append([]byte(nil), d.json...), '\n'))
		case "":
			if !ui {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(swaggerUIHTML))
		default:
			http.NotFound(w, r)
		}
	})
}

// Mount is a Document with the Options a router applies it with; it is what
// httpx.RouterSpec.OpenAPI takes.
type Mount struct {
	doc  *Document
	opts Options
}

// Mount pairs d with o for a router:
//
//	OpenAPI: doc.Mount(openapi.FromConfig(cfg.OpenAPI)),
func (d *Document) Mount(o Options) *Mount { return &Mount{doc: d, opts: o} }

// Docs is the document's Docs, with the Swagger UI page when the options ask
// for it.
func (m *Mount) Docs() http.Handler { return m.doc.Docs(m.opts.SwaggerUI) }

// Validator is the document's Validator with these options.
func (m *Mount) Validator(fail func(http.ResponseWriter, *http.Request, error)) func(http.Handler) http.Handler {
	return m.doc.Validator(m.opts, fail)
}
