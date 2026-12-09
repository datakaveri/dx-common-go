package log

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// Output formats, selected by the log_format config key.
const (
	// FormatAuto writes text when stderr is a terminal and JSON when it is
	// not, so a developer running the binary reads a plain stream and a
	// container writes the parseable one without anyone setting anything.
	FormatAuto = "auto"
	// FormatJSON writes one JSON object per line: the aggregated format.
	FormatJSON = "json"
	// FormatConsole writes slog's key=value text, for a person at a terminal.
	FormatConsole = "console"
)

// Config selects how New builds the logger. The zero value is valid: info
// level, auto format, stderr, no service name.
type Config struct {
	// Level is the minimum level written: "debug", "info", "warn" or "error",
	// case-insensitive. Empty means info. Any other value is an error, because
	// an operator who set log_level asked for something specific and a silent
	// fallback would hide that it never took effect. "warning" is accepted as
	// warn; "dpanic", "panic" and "fatal" (zap's extra levels) as error.
	Level string

	// Format is FormatAuto, FormatJSON or FormatConsole. Empty or unknown means
	// auto: the format is how an operator would see a boot failure, so
	// refusing to start over it would hide the very line that explains why.
	Format string

	// Service and Version are written on every JSON line, so a line in an
	// aggregated stream is attributable without a deployment lookup. The text
	// format leaves them out: its reader started the process and knows.
	// Version is omitted when empty.
	Service string
	Version string

	// Output is where lines go. Nil means os.Stderr.
	Output io.Writer

	// Sampling overrides the default: on for JSON, off for text (at a
	// terminal the dropped line is the one being debugged). Tests turn it off
	// to count lines exactly.
	Sampling *bool
}

// parseLevel maps a configured level name to a slog level.
func parseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug, nil
	case "", "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error", "dpanic", "panic", "fatal":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("log: unknown level %q (want debug, info, warn or error)", s)
	}
}
