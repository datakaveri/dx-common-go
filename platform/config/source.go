package config

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/viper"
)

// Source is a configuration tree read with exactly the rules Load uses:
// defaults, then the optional file, then the environment.
//
// It exists for settings that belong to the platform rather than to the
// service's own struct: the stack's switches (`stack:`) and each component's
// block (`postgres:`, `redis:`, `minio:` …). A service does not declare those
// fields to get them read; the component that needs a block reads it here.
//
// It is safe for concurrent use: the stack starts independent components in
// parallel, and each reads its own block. viper is not safe for concurrent
// use, so every method holds mu.
type Source struct {
	mu sync.Mutex
	v  *viper.Viper
}

// Open reads the configuration with the same discovery and precedence as
// Load. A missing file is not an error.
func Open(opts Options) (*Source, error) {
	v, err := read(opts)
	if err != nil {
		return nil, err
	}
	return &Source{v: v}, nil
}

// Decode fills out (a pointer to a struct) from the block at section.
//
// defaults are keyed relative to the block ({"addr": "localhost:6379"}) and
// apply below the file and the environment. Every field of out can be set
// from the environment as SECTION_FIELD (REDIS_ADDR binds redis.addr), whether
// or not the file mentions it. When out has a Validate() error method it is
// called, and its error names the section.
func (s *Source) Decode(section string, out any, defaults map[string]any) error {
	rv := reflect.ValueOf(out)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("config: Decode(%q) needs a non-nil pointer, got %T", section, out)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prefix := strings.ToLower(section) + "."
	for k, val := range defaults {
		s.v.SetDefault(prefix+strings.ToLower(k), val)
	}
	// The same rescue Load performs: a key that exists only in the
	// environment is invisible to viper until it is bound.
	var keys []string
	appendKeys(rv.Type(), "", map[reflect.Type]bool{}, &keys)
	for _, k := range keys {
		_ = s.v.BindEnv(prefix + k)
	}

	sub := viper.New()
	for _, k := range s.v.AllKeys() {
		if rel, ok := strings.CutPrefix(k, prefix); ok {
			sub.Set(rel, s.v.Get(k))
		}
	}
	if err := sub.Unmarshal(out); err != nil {
		return fmt.Errorf("config: %s: %w", section, err)
	}
	if val, ok := out.(Validator); ok {
		if err := val.Validate(); err != nil {
			return fmt.Errorf("config: %s: %w", section, err)
		}
	}
	return nil
}

// Value returns the setting at key ("stack.cache"), from the file, the
// environment (STACK_CACHE) or a default, or nil when it is set nowhere. A
// block comes back as a map.
func (s *Source) Value(key string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	key = strings.ToLower(key)
	_ = s.v.BindEnv(key)
	return s.v.Get(key)
}

// Keys lists the setting names directly under section ("stack" → "cache",
// "events" …), from the file and defaults, sorted.
func (s *Source) Keys(section string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	prefix := strings.ToLower(section) + "."
	var out []string
	for _, k := range s.v.AllKeys() {
		if rel, ok := strings.CutPrefix(k, prefix); ok {
			first, _, _ := strings.Cut(rel, ".")
			out = append(out, first)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
