package logging

import (
	"go.uber.org/zap"

	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// New builds a *zap.Logger that writes through the platform's slog pipeline
// (platform/observability/log.New): the fleet JSON shape, redaction and
// sampling.
//
// Unlike dxlog.New it never fails on an unknown level; it falls back to info,
// as it always has, so a service that relies on that keeps booting.
//
// One visible change from the zap-only version: the time key is "ts", the
// key bootstrap services already write, so the fleet has one shape
// (OBSERVABILITY-FIELD-DICTIONARY.md §1).
//
// Deprecated: under bootstrap use App.Logger. Outside it use
// platform/observability/log.New, which returns a *slog.Logger.
func New(cfg Config) (*zap.Logger, error) {
	format := dxlog.FormatJSON
	if cfg.Development {
		format = dxlog.FormatConsole
	}
	dc := dxlog.Config{Level: cfg.Level, Format: format, Service: cfg.ServiceName}
	l, err := dxlog.New(dc)
	if err != nil {
		dc.Level = "info"
		if l, err = dxlog.New(dc); err != nil {
			return nil, err
		}
	}
	return ToZap(l), nil
}
