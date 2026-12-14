package profile_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/cache"
	"github.com/datakaveri/dx-common-go/platform/config"
	"github.com/datakaveri/dx-common-go/platform/events"
	"github.com/datakaveri/dx-common-go/platform/http/style"
	"github.com/datakaveri/dx-common-go/platform/profile"
	"github.com/datakaveri/dx-common-go/platform/search"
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
	if got := strings.Join(profile.Plain().DriverNames(stack.Storage), ","); got != "memory,minio,s3" {
		t.Errorf("plain storage drivers = %s", got)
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
		Enable(stack.Storage, "minio")
	if p3dx.Name() != "p3dx" || p3dx.Default(stack.Storage) != "minio" || p3dx.Default(stack.API) != "envelope" {
		t.Errorf("custom profile = %s %s %s", p3dx.Name(), p3dx.Default(stack.Storage), p3dx.Default(stack.API))
	}
	if profile.Plain().Default(stack.Storage) != "" {
		t.Error("building a custom profile changed the built-in one")
	}
}

// TestBlocksAreValidated: each infrastructure driver refuses an incomplete
// settings block before anything is opened, and says what to set. (Moved here
// from bootstrap's tests, which use light test drivers.)
func TestBlocksAreValidated(t *testing.T) {
	plan, err := stack.Resolve(profile.DX(), source(t, "stack:\n  storage: minio\n  events: rabbitmq\n"))
	if err != nil {
		t.Fatal(err)
	}
	err = plan.CheckConfig(source(t, "workload_verifier:\n  enforcement: \"off\"\n"))
	if err == nil {
		t.Fatal("an empty postgres, minio and rabbitmq configuration passed")
	}
	for _, want := range []string{
		"database: postgres", "dsn is required", "database: off", // the hint for the 8 services without one
		"storage: minio", "bucket is required",
		"events: rabbitmq", "url is required",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%s", want, err)
		}
	}
}

// TestUnreachableRedisNamesTheAddress: a required driver that cannot connect
// fails its start with the address, so the boot error points at the setting.
func TestUnreachableRedisNamesTheAddress(t *testing.T) {
	src := source(t, "stack:\n  database: off\n  cache: redis\nredis:\n  addr: 127.0.0.1:1\n  dial_timeout: 200ms\n")
	plan, err := stack.Resolve(profile.Plain(), src)
	if err != nil {
		t.Fatal(err)
	}
	_, err = stack.Start(context.Background(), plan, src, slog.New(slog.DiscardHandler), "svc")
	if err == nil || !strings.Contains(err.Error(), "redis at 127.0.0.1:1") {
		t.Fatalf("err = %v", err)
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
	if none.Authenticator() != nil || none.Workload() != nil {
		t.Error("nil handle methods returned values")
	}
}
