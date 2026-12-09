package logging

// Config controls how New builds a logger. The zero value is valid: JSON,
// info level, no service field.
//
// Deprecated: use platform/observability/log.Config.
type Config struct {
	// Level is the minimum log level: "debug", "info", "warn" or "error"
	// (case-insensitive). Empty or unrecognised input means "info": New never
	// fails because of this field.
	Level string

	// ServiceName, if set, is written on every line as "service".
	ServiceName string

	// Development switches to the human-readable text format.
	Development bool
}
