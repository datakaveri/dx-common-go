package log

import (
	"io"
	"log/slog"
	"strconv"
	"strings"
)

// newBackend chooses what turns a finished record into bytes.
//
// THIS IS THE SWAP POINT. Everything above it in the pipeline (sampling,
// enrichment, error facts, redaction) is a slog.Handler wrapper that does not
// know what is underneath. Replacing the body of this function — with zap's
// zapslog.NewHandler, OpenTelemetry's otelslog.NewHandler, or anything else
// that implements slog.Handler — changes the output of every service, and no
// service has to change, because none of them can name a type from here.
//
// The golden tests in shape_test.go pin the JSON shape, so a swap that changes
// what dashboards and the collector parse fails the build instead of a
// dashboard.
func newBackend(w io.Writer, console bool, level slog.Leveler) slog.Handler {
	if console {
		return slog.NewTextHandler(w, &slog.HandlerOptions{
			AddSource:   true,
			Level:       level,
			ReplaceAttr: consoleShape,
		})
	}
	return slog.NewJSONHandler(w, &slog.HandlerOptions{
		AddSource:   true,
		Level:       level,
		ReplaceAttr: jsonShape,
	})
}

// isoLayout is the time layout the fleet's JSON has always used (zap's
// ISO8601 encoder): millisecond precision with a numeric zone offset.
const isoLayout = "2006-01-02T15:04:05.000Z0700"

// jsonShape keeps the JSON line identical, key for key, to what the zap
// logger wrote before slog: the OTel collector's json_parser, the
// Elasticsearch template and the dashboards all read these keys
// (OBSERVABILITY-FIELD-DICTIONARY.md §1).
//
//	slog default                 fleet shape
//	time  2026-…T16:44:43.767+05:30   ts     "2026-12-09T16:44:43.767+0530"
//	level "INFO"                       level  "info"
//	source {function,file,line}        caller "bootstrap/main.go:21"
//	a duration as integer nanoseconds  a duration as float seconds
func jsonShape(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 {
		switch a.Key {
		case slog.TimeKey:
			if a.Value.Kind() == slog.KindTime {
				return slog.String("ts", a.Value.Time().Format(isoLayout))
			}
		case slog.LevelKey:
			if lvl, ok := a.Value.Any().(slog.Level); ok {
				return slog.String(slog.LevelKey, levelName(lvl))
			}
		case slog.SourceKey:
			if src, ok := a.Value.Any().(*slog.Source); ok {
				if src == nil || src.File == "" {
					return slog.Attr{}
				}
				return slog.String("caller", shortCaller(src))
			}
		}
	}
	if a.Value.Kind() == slog.KindDuration {
		return slog.Float64(a.Key, a.Value.Duration().Seconds())
	}
	return a
}

// consoleShape is for a person: wall-clock time only (the date is the day they
// are having) and the short caller. Durations stay readable ("1.5s").
func consoleShape(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 {
		switch a.Key {
		case slog.TimeKey:
			if a.Value.Kind() == slog.KindTime {
				return slog.String(slog.TimeKey, a.Value.Time().Format("15:04:05.000"))
			}
		case slog.SourceKey:
			if src, ok := a.Value.Any().(*slog.Source); ok {
				if src == nil || src.File == "" {
					return slog.Attr{}
				}
				return slog.String("caller", shortCaller(src))
			}
		}
	}
	return a
}

// levelName is the lowercase level the fleet writes: debug, info, warn, error.
// slog's in-between levels keep their offset ("info+2").
func levelName(l slog.Level) string {
	return strings.ToLower(l.String())
}

// shortCaller trims a source path to its last directory and file, as zap's
// ShortCallerEncoder did: "bootstrap/bootstrap.go:314".
func shortCaller(src *slog.Source) string {
	file := src.File
	if i := strings.LastIndexByte(file, '/'); i >= 0 {
		if j := strings.LastIndexByte(file[:i], '/'); j >= 0 {
			file = file[j+1:]
		}
	}
	return file + ":" + strconv.Itoa(src.Line)
}
