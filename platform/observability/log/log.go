package log

import (
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/datakaveri/dx-common-go/internal/logx"
)

// init hands the zap bridge a way to put a foreign zap logger behind this
// pipeline, so a service that still passes its own zap logger to the SDK gets
// the same correlation, error facts and redaction. See internal/logx.
func init() {
	logx.Wrap = func(h slog.Handler) slog.Handler { return newPipeline(h, nil, false, nil) }
	logx.Unwrap = func(h slog.Handler) slog.Handler {
		if p, ok := h.(*pipeline); ok && p.level == nil && len(p.pre) == 0 {
			return p.next
		}
		return h
	}
}

// New builds the service logger. It is the only constructor: bootstrap calls
// it once, after config is loaded, and hands the result to the service as
// App.Logger. A binary that does not run under bootstrap (a worker, a one-off
// tool) calls it the same way.
//
// The only error is an unknown Config.Level.
func New(cfg Config) (*slog.Logger, error) {
	level, err := parseLevel(cfg.Level)
	if err != nil {
		return nil, err
	}
	out := cfg.Output
	if out == nil {
		out = os.Stderr
	}
	console := useConsole(cfg.Format, out)

	sampling := !console
	if cfg.Sampling != nil {
		sampling = *cfg.Sampling
	}

	var static []slog.Attr
	if !console {
		if cfg.Service != "" {
			static = append(static, slog.String("service", cfg.Service))
		}
		if cfg.Version != "" {
			static = append(static, slog.String("version", cfg.Version))
		}
	}
	return slog.New(newPipeline(newBackend(out, console, level), level, sampling, static)), nil
}

// useConsole resolves the configured format against the destination.
func useConsole(format string, out io.Writer) bool {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case FormatJSON:
		return false
	case FormatConsole:
		return true
	default: // auto, empty, anything unrecognised
		f, ok := out.(*os.File)
		return ok && isTerminal(f)
	}
}

// isTerminal reports whether f is a character device: a terminal, as opposed
// to the pipe or file a container's stderr is. Stat rather than an x/term
// dependency, because this is the only place the platform needs to know.
func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}
