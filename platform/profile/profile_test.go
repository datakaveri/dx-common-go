package profile_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/cache"
	"github.com/datakaveri/dx-common-go/platform/config"
	"github.com/datakaveri/dx-common-go/platform/events"
	"github.com/datakaveri/dx-common-go/platform/http/style"
	"github.com/datakaveri/dx-common-go/platform/profile"
	"github.com/datakaveri/dx-common-go/platform/search"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
	"github.com/datakaveri/dx-common-go/platform/stack"
	"github.com/datakaveri/dx-common-go/platform/storage"
)

func source(t *testing.T, yaml string) *config.Source {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	src, err := config.Open(config.Options{Paths: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestBuiltInDefaults(t *testing.T) {
	for _, c := range []struct {
		p    stack.Profile
		want map[stack.Kind]string
	}{
		{profile.Plain(), map[stack.Kind]string{stack.Database: "postgres", stack.API: "plain", stack.Identity: "", stack.Cache: ""}},
		{profile.DX(), map[stack.Kind]string{stack.Database: "postgres", stack.API: "dx", stack.Identity: "dx", stack.Cache: ""}},
	} {
		for k, want := range c.want {
			if got := c.p.Default(k); got != want {
				t.Errorf("%s: default %s = %q, want %q", c.p.Name(), k, got, want)
			}
		}
	}
	if got := strings.Join(profile.Plain().DriverNames(stack.Storage), ","); got != "memory" {
		t.Errorf("plain storage drivers = %s, want only memory linked", got)
	}
	if _, ok := profile.Plain().Driver(stack.Identity, "dx"); ok {
		t.Error("the plain profile offers DX identity; it must carry no DX conventions")
	}
}

// TestMemoryStackStarts: every memory driver opens and hands out the kind's
// interface.
func TestMemoryStackStarts(t *testing.T) {
	src := source(t, `
stack:
  database: off
  cache: memory
  events: memory
  storage: memory
  search: memory
  api: envelope
api:
  success:
    fields: {status: SUCCESS}
  error:
    fields: {status: FAILED}
    code: error
`)
	plan, err := stack.Resolve(profile.Plain(), src)
	if err != nil {
		t.Fatal(err)
	}
	s, err := stack.Start(context.Background(), plan, src, slog.New(slog.DiscardHandler), "svc")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop(context.Background(), slog.New(slog.DiscardHandler))

	checks := map[stack.Kind]func(any) bool{
		stack.Cache:   func(v any) bool { _, ok := v.(cache.Cache); return ok },
		stack.Events:  func(v any) bool { _, ok := v.(events.Bus); return ok },
		stack.Storage: func(v any) bool { _, ok := v.(storage.Store); return ok },
		stack.Search:  func(v any) bool { _, ok := v.(search.Engine); return ok },
		stack.API:     func(v any) bool { _, ok := v.(*style.Style); return ok },
	}
	for k, ok := range checks {
		v, _ := s.Value(k)
		if !ok(v) {
			t.Errorf("%s handle is a %T", k, v)
		}
	}
	v, _ := s.Value(stack.API)
	st := v.(*style.Style)
	if st.Format != style.Envelope || st.Error.Code != "error" || st.Success.Fields["status"] != "SUCCESS" {
		t.Errorf("envelope style from config = %+v", st)
	}
}

func TestIdentityNeedsItsSettings(t *testing.T) {
	plan, err := stack.Resolve(profile.Plain(), source(t, "stack:\n  database: off\n  identity: keycloak\n"))
	if err != nil {
		t.Fatal(err)
	}
	err = plan.CheckConfig(source(t, ""))
	if err == nil || !strings.Contains(err.Error(), "identity: keycloak") || !strings.Contains(err.Error(), "jwks_url is required") {
		t.Errorf("err = %v", err)
	}
	ok := source(t, "keycloak:\n  jwks_url: http://kc/certs\n  issuer: http://kc/realms/r\n  audience: api\n")
	if err := plan.CheckConfig(ok); err != nil {
		t.Errorf("a complete keycloak block failed: %v", err)
	}
}

// TestCustomProfileInAFewLines is the documented way a project builds its
// own profile.
func TestCustomProfileInAFewLines(t *testing.T) {
	p3dx := profile.Plain().Named("p3dx").Describe("P3DX governance services").
		Enable(stack.API, "envelope").
		Enable(stack.Identity, "keycloak").
		Enable(stack.Events, "rabbitmq")
	if p3dx.Name() != "p3dx" || p3dx.Default(stack.Events) != "rabbitmq" || p3dx.Default(stack.API) != "envelope" {
		t.Errorf("custom profile = %s %s %s", p3dx.Name(), p3dx.Default(stack.Events), p3dx.Default(stack.API))
	}
	if profile.Plain().Default(stack.Events) != "" {
		t.Error("building a custom profile changed the built-in one")
	}
}

// TestBlocksAreValidated: each infrastructure driver refuses an incomplete
// settings block before anything is opened, and says what to set. (Moved here
// from bootstrap's tests, which use light test drivers. The opt-in drivers
// are tested in their own packages, so this package's tests link none of
// their libraries.)
func TestBlocksAreValidated(t *testing.T) {
	plan, err := stack.Resolve(profile.DX(), source(t, "stack:\n  events: rabbitmq\n"))
	if err != nil {
		t.Fatal(err)
	}
	err = plan.CheckConfig(source(t, "workload_verifier:\n  enforcement: \"off\"\n"))
	if err == nil {
		t.Fatal("an empty postgres and rabbitmq configuration passed")
	}
	for _, want := range []string{
		"database: postgres", "dsn is required", "database: off", // the hint for the 8 services without one
		"events: rabbitmq", "url is required",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%s", want, err)
		}
	}
}

// startDXIdentity starts the dx profile with only its identity component.
func startDXIdentity(t *testing.T, yaml string) (*stack.Started, error) {
	t.Helper()
	src := source(t, "stack:\n  database: off\n  api: off\n"+yaml)
	plan, err := stack.Resolve(profile.DX(), src)
	if err != nil {
		t.Fatal(err)
	}
	return stack.Start(context.Background(), plan, src, slog.New(slog.DiscardHandler), "svc")
}

// TestDXIdentityNeedsEnforcementStated: an unset workload_verifier
// enforcement stops the start, as it does for a service that builds its
// verifier itself; it must never mean "verification off" (ROADMAP P0-17).
func TestDXIdentityNeedsEnforcementStated(t *testing.T) {
	_, err := startDXIdentity(t, "")
	if err == nil || !strings.Contains(err.Error(), "workload_verifier") || !strings.Contains(err.Error(), "enforcement") {
		t.Fatalf("err = %v, want the unset enforcement named", err)
	}
}

// TestDXIdentityHandle: the handle gives the router its check and the
// service its verifier (nil when enforcement is off).
func TestDXIdentityHandle(t *testing.T) {
	s, err := startDXIdentity(t, "workload_verifier:\n  enforcement: \"off\"\n")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop(context.Background(), slog.New(slog.DiscardHandler))
	v, _ := s.Value(stack.Identity)
	auth, ok := v.(*profile.DXAuth)
	if !ok {
		t.Fatalf("identity handle is %T, want *profile.DXAuth", v)
	}
	if auth.Authenticator() == nil {
		t.Error("no HTTP check")
	}
	if auth.Workload() != nil {
		t.Error("a verifier with enforcement off")
	}
	if _, ok := v.(stack.AuthenticatorProvider); !ok {
		t.Error("the handle does not offer the router its check")
	}
	var none *profile.DXAuth // optional identity that failed to start
	if none.Authenticator() != nil || none.OptionalAuthenticator() != nil || none.Workload() != nil {
		t.Error("nil handle methods returned values")
	}
}

// TestDXIdentityOptionalCheck: the optional check lets a request with no
// credential through with no caller, where the required one refuses it, and
// still refuses a credential that is present but cannot be trusted (subject
// headers without a verified workload).
func TestDXIdentityOptionalCheck(t *testing.T) {
	s, err := startDXIdentity(t, "workload_verifier:\n  enforcement: \"off\"\n")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop(context.Background(), slog.New(slog.DiscardHandler))
	v, _ := s.Value(stack.Identity)
	auth := v.(*profile.DXAuth)

	serve := func(check stack.Authenticator, subjectHeader bool) (int, bool) {
		var reached, hasCaller bool
		h := check(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reached = true
			_, hasCaller = identity.From(r.Context())
			w.WriteHeader(http.StatusNoContent)
		}))
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if subjectHeader {
			r.Header.Set("X-Subject-Id", "u-1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if reached && hasCaller {
			t.Error("a caller was put on a request that named none")
		}
		return w.Code, reached
	}

	if code, reached := serve(auth.Authenticator(), false); reached || code != http.StatusUnauthorized {
		t.Errorf("required check, no credential: status %d, reached %t; want 401", code, reached)
	}
	if code, reached := serve(auth.OptionalAuthenticator(), false); !reached || code != http.StatusNoContent {
		t.Errorf("optional check, no credential: status %d, reached %t; want the handler", code, reached)
	}
	if code, reached := serve(auth.OptionalAuthenticator(), true); reached || code != http.StatusUnauthorized {
		t.Errorf("optional check, untrusted subject headers: status %d, reached %t; want 401", code, reached)
	}
}

// TestOptInDriverAskedForWithoutImport: config.yaml turning on a driver the
// service did not add stops the boot with the package to import, rather
// than "not a driver"; Enable in code panics with the same advice.
func TestOptInDriverAskedForWithoutImport(t *testing.T) {
	for _, c := range []struct{ yaml, pkg string }{
		{"stack:\n  cache: redis\n", "platform/profile/redisdriver"},
		{"stack:\n  storage: minio\n", "platform/profile/s3driver"},
		{"stack:\n  storage: s3\n", "platform/profile/s3driver"},
		{"stack:\n  search: elasticsearch\n", "platform/profile/elasticdriver"},
	} {
		_, err := stack.Resolve(profile.DX(), source(t, c.yaml))
		if err == nil || !strings.Contains(err.Error(), "does not link in") || !strings.Contains(err.Error(), c.pkg) {
			t.Errorf("%q: err = %v, want the import of %s", c.yaml, err, c.pkg)
		}
	}
	plan, err := stack.Resolve(profile.DX(), source(t, "stack:\n  database: off\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"redis (opt-in)", "minio (opt-in)", "s3 (opt-in)", "elasticsearch (opt-in)"} {
		if !strings.Contains(plan.String(), want) {
			t.Errorf("table lacks %q:\n%s", want, plan)
		}
	}
	defer func() {
		if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), "s3driver") {
			t.Errorf("Enable of an opt-in driver not added: recover = %v", r)
		}
	}()
	profile.Plain().Enable(stack.Storage, "minio")
}

// TestProfileLinksNoHeavyLibrary keeps the reason for the opt-in packages
// true: package profile must not pull in the Redis, AWS or Elasticsearch
// clients (together about 33 MB of every service binary), and neither may
// its tests: go mod tidy records checksums for a dependency's test imports,
// so they would land in every service's go.sum.
func TestProfileLinksNoHeavyLibrary(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go list")
	}
	out, err := exec.Command("go", "list", "-deps", "-test", "github.com/datakaveri/dx-common-go/platform/profile").CombinedOutput()
	if err != nil {
		t.Skipf("go list unavailable: %v\n%s", err, out)
	}
	for _, heavy := range []string{"github.com/redis/", "github.com/aws/", "github.com/elastic/"} {
		if strings.Contains(string(out), heavy) {
			t.Errorf("package profile depends on %s…; move the driver that needs it to its own package", heavy)
		}
	}
}

// An optional RabbitMQ that is down at start-up gives a working bus that
// keeps connecting (owner decision 2026-12-14), where a required one stops the
// boot with the host named. Port 1 on loopback refuses at once.
func TestOptionalRabbitMQConnectsInTheBackground(t *testing.T) {
	for _, c := range []struct {
		name, yaml string
		optional   bool
	}{
		{"required", "stack:\n  database: off\n  events: rabbitmq\n", false},
		{"optional", "stack:\n  database: off\n  events:\n    use: rabbitmq\n    optional: true\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := source(t, c.yaml+"rabbitmq:\n  url: amqp://guest:guest@127.0.0.1:1/\n  exchange_name: authz\n")
			plan, err := stack.Resolve(profile.Plain(), src)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			log := slog.New(slog.DiscardHandler)
			s, err := stack.Start(ctx, plan, src, log, "svc")
			if !c.optional {
				if err == nil || !strings.Contains(err.Error(), "127.0.0.1:1") {
					t.Fatalf("required broker down: err = %v, want one naming the host", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("optional broker down stopped the start: %v", err)
			}
			defer s.Stop(context.Background(), log)
			v, _ := s.Value(stack.Events)
			bus, ok := v.(events.Bus)
			if !ok || bus == nil {
				t.Fatalf("optional events handle = %T, want a bus that keeps connecting", v)
			}
			if err := bus.Publish(context.Background(), "t", events.Event{ID: "x", Type: "t", Payload: []byte(`{}`)}); err == nil {
				t.Error("publish with no broker reported success")
			}
		})
	}
}
