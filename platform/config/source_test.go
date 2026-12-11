package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/config"
)

type redisBlock struct {
	Addr        string        `mapstructure:"addr"`
	DB          int           `mapstructure:"db"`
	DialTimeout time.Duration `mapstructure:"dial_timeout"`
	Hosts       []string      `mapstructure:"hosts"`
}

type checked struct {
	Port int `mapstructure:"port"`
}

func (c checked) Validate() error {
	if c.Port == 0 {
		return errors.New("port is required")
	}
	return nil
}

func sourceConfig(t *testing.T, body string) config.Options {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return config.Options{Paths: []string{dir}}
}

func TestSourceDecodePrecedence(t *testing.T) {
	opts := sourceConfig(t, "redis:\n  addr: file:6379\n  dial_timeout: 2s\n")
	t.Setenv("REDIS_DB", "3")          // env only: must still bind
	t.Setenv("REDIS_HOSTS", "a:1,b:2") // a list from one variable
	src, err := config.Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	var r redisBlock
	if err := src.Decode("redis", &r, map[string]any{"addr": "default:6379", "dial_timeout": "5s"}); err != nil {
		t.Fatal(err)
	}
	if r.Addr != "file:6379" {
		t.Errorf("addr = %q, want the file's value over the default", r.Addr)
	}
	if r.DB != 3 {
		t.Errorf("db = %d, want 3 from REDIS_DB", r.DB)
	}
	if r.DialTimeout != 2*time.Second {
		t.Errorf("dial_timeout = %s", r.DialTimeout)
	}
	if len(r.Hosts) != 2 {
		t.Errorf("hosts = %v, want two from a comma-separated variable", r.Hosts)
	}
}

func TestSourceDecodeDefaultsAndValidate(t *testing.T) {
	src, err := config.Open(sourceConfig(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	var r redisBlock
	if err := src.Decode("redis", &r, map[string]any{"addr": "localhost:6379"}); err != nil {
		t.Fatal(err)
	}
	if r.Addr != "localhost:6379" {
		t.Errorf("addr = %q, want the default", r.Addr)
	}
	var c checked
	err = src.Decode("thing", &c, nil)
	if err == nil || err.Error() != "config: thing: port is required" {
		t.Errorf("Validate error = %v, want it to name the section", err)
	}
}

func TestSourceValueAndKeys(t *testing.T) {
	opts := sourceConfig(t, "stack:\n  cache: redis\n  events:\n    use: rabbitmq\n    optional: true\n")
	t.Setenv("STACK_STORAGE", "memory")
	src, err := config.Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	if v := src.Value("stack.cache"); v != "redis" {
		t.Errorf("stack.cache = %v", v)
	}
	if v := src.Value("stack.storage"); v != "memory" {
		t.Errorf("stack.storage = %v, want memory from STACK_STORAGE", v)
	}
	if m, ok := src.Value("stack.events").(map[string]any); !ok || m["use"] != "rabbitmq" {
		t.Errorf("stack.events = %#v, want a block", src.Value("stack.events"))
	}
	if got := src.Keys("stack"); len(got) < 2 || got[0] != "cache" || got[1] != "events" {
		t.Errorf("Keys(stack) = %v", got)
	}
}

// TestSourceIsSafeForConcurrentUse: the stack decodes component blocks in
// parallel; viper alone races (caught by -race in bootstrap's tests).
func TestSourceIsSafeForConcurrentUse(t *testing.T) {
	src, err := config.Open(sourceConfig(t, "a:\n  addr: x\nb:\n  addr: y\n"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	for _, section := range []string{"a", "b", "c", "d"} {
		go func() {
			defer func() { done <- struct{}{} }()
			var r redisBlock
			_ = src.Decode(section, &r, map[string]any{"db": 1})
			_ = src.Value(section + ".addr")
			_ = src.Keys(section)
		}()
	}
	for range 4 {
		<-done
	}
}
