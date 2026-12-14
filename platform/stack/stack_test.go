package stack_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/stack"
)

// mapSource is a Source over a flat map of dotted keys.
type mapSource map[string]any

func (m mapSource) Decode(section string, out any, defaults map[string]any) error {
	p, ok := out.(*map[string]any)
	if !ok {
		return nil
	}
	*p = map[string]any{}
	for k, v := range defaults {
		(*p)[k] = v
	}
	for k, v := range m {
		if rel, ok := strings.CutPrefix(k, section+"."); ok {
			(*p)[rel] = v
		}
	}
	return nil
}

func (m mapSource) Value(key string) any { return m[key] }

func (m mapSource) Keys(section string) []string {
	var out []string
	for k := range m {
		if rel, ok := strings.CutPrefix(k, section+"."); ok {
			first, _, _ := strings.Cut(rel, ".")
			if !slices.Contains(out, first) {
				out = append(out, first)
			}
		}
	}
	slices.Sort(out)
	return out
}

// recorder notes the order of opens and closes.
type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) add(s string) { r.mu.Lock(); r.events = append(r.events, s); r.mu.Unlock() }
func (r *recorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

func driver(rec *recorder, k stack.Kind, name string, needs ...stack.Kind) stack.Driver {
	return stack.Driver{
		Kind: k, Name: name, Needs: needs, Summary: strings.ToUpper(name),
		Open: func(_ context.Context, env *stack.Env) (*stack.Unit, error) {
			for _, n := range needs {
				if env.Use(n) == nil {
					return nil, fmt.Errorf("%s opened before %s", name, n)
				}
			}
			rec.add("open " + name)
			return &stack.Unit{
				Value: name + "-handle",
				Close: func(context.Context) error { rec.add("close " + name); return nil },
			}, nil
		},
	}
}

func failing(k stack.Kind, name string) stack.Driver {
	return stack.Driver{Kind: k, Name: name, Open: func(context.Context, *stack.Env) (*stack.Unit, error) {
		return nil, errors.New("connection refused")
	}}
}

func testProfile(rec *recorder) stack.Profile {
	return stack.NewProfile("test", "for tests").
		With(
			driver(rec, stack.Database, "postgres"),
			driver(rec, stack.Cache, "redis"),
			driver(rec, stack.Cache, "memory"),
			driver(rec, stack.Events, "outbox", stack.Database),
			driver(rec, stack.Storage, "minio"),
		).
		Enable(stack.Database, "postgres")
}

func TestResolveDefaultsAndConfig(t *testing.T) {
	p := testProfile(&recorder{})
	plan, err := stack.Resolve(p, mapSource{"stack.cache": "redis"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range plan.Components {
		got = append(got, c.Name()+" by "+c.From)
	}
	if strings.Join(got, "; ") != "database: postgres by profile; cache: redis by config" {
		t.Errorf("components = %v", got)
	}
	if fmt.Sprint(plan.Off) != "[events storage]" {
		t.Errorf("off = %v", plan.Off)
	}
}

func TestResolveOffAndBlockForm(t *testing.T) {
	p := testProfile(&recorder{})
	plan, err := stack.Resolve(p, mapSource{
		"stack.database": "off",
		"stack.storage":  map[string]any{"use": "minio", "optional": "true"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Running(stack.Database) {
		t.Error("database still running after stack.database: off")
	}
	if len(plan.Components) != 1 || !plan.Components[0].Optional {
		t.Errorf("components = %+v, want storage only, optional", plan.Components)
	}
}

func TestResolveReportsEveryMistakeWithChoices(t *testing.T) {
	p := testProfile(&recorder{})
	_, err := stack.Resolve(p, mapSource{
		"stack.cahce":   "redis", // typo in the kind
		"stack.storage": "s3",    // driver the profile lacks
	})
	if err == nil {
		t.Fatal("bad stack accepted")
	}
	msg := err.Error()
	for _, want := range []string{
		`stack.cahce: profile "test" has no kind "cahce" (kinds: database, cache, events, storage)`,
		`stack.storage: "s3" is not a storage driver in profile "test"; choose one of: minio, or off`,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("error lacks %q:\n%s", want, msg)
		}
	}
}

func TestResolveNeedsAndOrder(t *testing.T) {
	p := testProfile(&recorder{})
	if _, err := stack.Resolve(p, mapSource{"stack.database": "off", "stack.events": "outbox"}); err == nil ||
		!strings.Contains(err.Error(), `driver "outbox" needs database, which is off`) {
		t.Errorf("need on an off kind: err = %v", err)
	}
	plan, err := stack.Resolve(p, mapSource{"stack.events": "outbox", "stack.cache": "memory"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Levels) != 2 || len(plan.Levels[0]) != 2 || plan.Levels[1][0].Kind != stack.Events {
		t.Errorf("levels = %+v, want [database cache] then [events]", plan.Levels)
	}
}

func TestResolveRejectsACycle(t *testing.T) {
	rec := &recorder{}
	p := stack.NewProfile("loop", "").With(
		driver(rec, stack.Cache, "a", stack.Events),
		driver(rec, stack.Events, "b", stack.Cache),
	).Enable(stack.Cache, "a").Enable(stack.Events, "b")
	if _, err := stack.Resolve(p, mapSource{}); err == nil || !strings.Contains(err.Error(), "need each other") {
		t.Errorf("cycle: err = %v", err)
	}
}

func TestStartOrderAndStop(t *testing.T) {
	rec := &recorder{}
	plan, err := stack.Resolve(testProfile(rec), mapSource{"stack.events": "outbox"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := stack.Start(context.Background(), plan, mapSource{}, slog.New(slog.DiscardHandler), "svc")
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := s.Value(stack.Events); !ok || v != "outbox-handle" {
		t.Errorf("events handle = %v, %v", v, ok)
	}
	if _, ok := s.Value(stack.Cache); ok {
		t.Error("cache reported as planned while off")
	}
	s.Stop(context.Background(), slog.New(slog.DiscardHandler))
	if got := strings.Join(rec.list(), ","); got != "open postgres,open outbox,close outbox,close postgres" {
		t.Errorf("events = %s", got)
	}
}

func TestStartRequiredFailureClosesWhatOpened(t *testing.T) {
	rec := &recorder{}
	p := testProfile(rec).With(failing(stack.Storage, "broken"))
	plan, err := stack.Resolve(p, mapSource{"stack.storage": "broken", "stack.events": "outbox"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = stack.Start(context.Background(), plan, mapSource{}, slog.New(slog.DiscardHandler), "svc")
	if err == nil || !strings.Contains(err.Error(), "start storage: broken: connection refused") {
		t.Fatalf("err = %v", err)
	}
	// postgres opened in the first wave and must be closed again; the
	// second wave (outbox) never starts.
	if got := strings.Join(rec.list(), ","); got != "open postgres,close postgres" {
		t.Errorf("events = %s", got)
	}
}

func TestStartOptionalFailureContinues(t *testing.T) {
	rec := &recorder{}
	p := testProfile(rec).With(failing(stack.Storage, "broken"))
	plan, err := stack.Resolve(p, mapSource{"stack.storage": map[string]any{"use": "broken", "optional": true}})
	if err != nil {
		t.Fatal(err)
	}
	s, err := stack.Start(context.Background(), plan, mapSource{}, slog.New(slog.DiscardHandler), "svc")
	if err != nil {
		t.Fatalf("optional failure stopped the start: %v", err)
	}
	if v, ok := s.Value(stack.Storage); !ok || v != nil {
		t.Errorf("storage = %v, %v; want nil handle, planned", v, ok)
	}
}

func TestStartTurnsADriverPanicIntoAnError(t *testing.T) {
	p := stack.NewProfile("p", "").With(stack.Driver{Kind: stack.Cache, Name: "bad",
		Open: func(context.Context, *stack.Env) (*stack.Unit, error) { panic("nil map") }}).
		Enable(stack.Cache, "bad")
	plan, _ := stack.Resolve(p, mapSource{})
	_, err := stack.Start(context.Background(), plan, mapSource{}, slog.New(slog.DiscardHandler), "svc")
	if err == nil || !strings.Contains(err.Error(), "driver cache/bad panicked: nil map") {
		t.Errorf("err = %v", err)
	}
}

func TestStartRunsAWaveInParallel(t *testing.T) {
	slow := func(name string) stack.Driver {
		return stack.Driver{Kind: stack.Kind(name), Name: name, Open: func(context.Context, *stack.Env) (*stack.Unit, error) {
			time.Sleep(200 * time.Millisecond)
			return &stack.Unit{}, nil
		}}
	}
	p := stack.NewProfile("p", "").With(slow("a"), slow("b"), slow("c")).
		Enable("a", "a").Enable("b", "b").Enable("c", "c")
	plan, err := stack.Resolve(p, mapSource{})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := stack.Start(context.Background(), plan, mapSource{}, slog.New(slog.DiscardHandler), "svc"); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 450*time.Millisecond {
		t.Errorf("three independent 200ms components took %s; they should start together", took)
	}
}

func TestDriverReadsItsSectionWithDefaults(t *testing.T) {
	var got map[string]any
	p := stack.NewProfile("p", "").With(stack.Driver{
		Kind: stack.Cache, Name: "redis", Defaults: map[string]any{"addr": "localhost:6379", "db": 0},
		Open: func(_ context.Context, env *stack.Env) (*stack.Unit, error) {
			return &stack.Unit{}, env.Config(&got)
		},
	}).Enable(stack.Cache, "redis")
	src := mapSource{"redis.db": 2}
	plan, _ := stack.Resolve(p, src)
	if _, err := stack.Start(context.Background(), plan, src, slog.New(slog.DiscardHandler), "svc"); err != nil {
		t.Fatal(err)
	}
	if got["addr"] != "localhost:6379" || got["db"] != 2 {
		t.Errorf("section = %v, want the default addr and db 2 from config", got)
	}
}

func TestProfileIsAValue(t *testing.T) {
	rec := &recorder{}
	base := testProfile(rec)
	custom := base.Named("custom").Enable(stack.Cache, "memory").Disable(stack.Database)
	if base.Name() != "test" || base.Default(stack.Cache) != "" || base.Default(stack.Database) != "postgres" {
		t.Error("deriving a profile changed the original")
	}
	if custom.Default(stack.Cache) != "memory" || custom.Default(stack.Database) != "" {
		t.Error("custom profile did not take the changes")
	}
}

func TestPlanString(t *testing.T) {
	plan, err := stack.Resolve(testProfile(&recorder{}), mapSource{"stack.cache": "redis"})
	if err != nil {
		t.Fatal(err)
	}
	out := plan.String()
	for _, want := range []string{"profile test — for tests", "cache", "redis (REDIS)", "config", "memory", "storage", "off", "logging"} {
		if !strings.Contains(out, want) {
			t.Errorf("listing lacks %q:\n%s", want, out)
		}
	}
}

func TestNotEnabledErrorSaysWhatToWrite(t *testing.T) {
	err := &stack.NotEnabledError{Kind: stack.Cache, Profile: "plain", Available: []string{"memory", "redis"}}
	want := "cache is not enabled, but the application uses it. Turn it on in config.yaml:\n\n" +
		"  stack:\n    cache: memory\n\nDrivers in profile \"plain\": memory, redis"
	if err.Error() != want {
		t.Errorf("message =\n%s\nwant\n%s", err.Error(), want)
	}
}

// TestCustomKind: a profile can add a kind the platform does not know, and
// config switches it like a built-in one. The docs promise this for
// application-specific infrastructure (bootstrap.Use reads it).
func TestCustomKind(t *testing.T) {
	const ledger stack.Kind = "ledger"
	rec := &recorder{}
	p := testProfile(rec).With(driver(rec, ledger, "books", stack.Database))
	plan, err := stack.Resolve(p, mapSource{"stack.ledger": "books"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := stack.Start(context.Background(), plan, mapSource{}, slog.New(slog.DiscardHandler), "svc")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop(context.Background(), slog.New(slog.DiscardHandler))
	if v, ok := s.Value(ledger); !ok || v != "books-handle" {
		t.Errorf("ledger handle = %v, %v", v, ok)
	}
	if got := rec.list(); len(got) < 2 || got[0] != "open postgres" || got[1] != "open books" {
		t.Errorf("a custom kind did not start after what it needs: %v", got)
	}
	if _, err := stack.Resolve(p, mapSource{"stack.ledgr": "books"}); err == nil || !strings.Contains(err.Error(), "ledger") {
		t.Errorf("a misspelt custom kind was not reported with the right name: %v", err)
	}
}

// TestSuggest: a suggested driver is listed and explained but not linked;
// With of the real driver replaces the suggestion; deriving a profile leaves
// the original's suggestions alone.
func TestSuggest(t *testing.T) {
	rec := &recorder{}
	base := stack.NewProfile("lean", "").
		With(driver(rec, stack.Database, "postgres")).
		Suggest(stack.Search, "es", "import the es package")

	if got := base.KindsOffered(); len(got) != 2 || got[1] != stack.Search {
		t.Errorf("kinds offered = %v, want database and search (suggested only)", got)
	}
	_, err := stack.Resolve(base, mapSource{"stack.search": "es"})
	if err == nil || !strings.Contains(err.Error(), "does not link in; import the es package") {
		t.Errorf("err = %v", err)
	}
	plan, err := stack.Resolve(base, mapSource{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.String(), "es (opt-in)") {
		t.Errorf("table lacks the suggestion:\n%s", plan)
	}

	linked := base.With(driver(rec, stack.Search, "es")).Enable(stack.Search, "es")
	plan, err = stack.Resolve(linked, mapSource{})
	if err != nil || !plan.Running(stack.Search) || strings.Contains(plan.String(), "opt-in") {
		t.Errorf("after With: err %v, plan:\n%s", err, plan)
	}
	if _, err := stack.Resolve(base, mapSource{"stack.search": "es"}); err == nil {
		t.Error("With on a derived profile linked the driver into the original")
	}
}
