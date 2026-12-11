package httpx

import (
	"context"
	"net/http"
)

// ProblemWriter renders an error Problem in a service's own wire shape. It is
// for a service whose contract is not the platform's — dx-dataplane-rs-go
// answers as the Java dataplane does ({type, title, detail, instance}, F58-u).
// It gets the request because such a shape may carry request facts (Java puts
// the Host in "instance"). Nil (the default) keeps the platform shape.
type ProblemWriter func(w http.ResponseWriter, r *http.Request, p Problem)

type problemWriterKey struct{}

// withProblemWriter installs pw on every request of the router. It runs
// before panic recovery so a recovered panic renders through it as well; it
// only stores a value on the context and cannot panic itself.
func withProblemWriter(pw ProblemWriter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := context.WithValue(r.Context(), problemWriterKey{}, pw)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// respondProblem writes p through the router's ProblemWriter when the service
// set one, else in the router's style (the DX shape by default).
func respondProblem(w http.ResponseWriter, r *http.Request, p Problem) {
	if pw, ok := r.Context().Value(problemWriterKey{}).(ProblemWriter); ok && pw != nil {
		pw(w, r, p)
		return
	}
	if s := styleOf(r); s != nil {
		writeStyledProblem(w, s, p)
		return
	}
	RespondProblem(w, p)
}

type noRouteKey struct{}

// markNoRoute tags a request the router answers itself because no route
// matched its path or method.
func markNoRoute(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), noRouteKey{}, true))
}

// IsNoRoute reports, inside a ProblemWriter, that the Problem is the router's
// own no-route (404) or wrong-method (405) answer rather than a handler's
// error. Java answers those with Vert.x's plain 404 page, not its error JSON.
func IsNoRoute(r *http.Request) bool {
	v, _ := r.Context().Value(noRouteKey{}).(bool)
	return v
}
