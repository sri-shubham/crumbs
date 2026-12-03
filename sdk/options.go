package sdk

import (
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// Option configures [Init].
type Option interface {
	apply(*config)
}

type optionFunc func(*config)

func (f optionFunc) apply(cfg *config) { f(cfg) }

type config struct {
	service  string
	endpoint string
	logger   *slog.Logger
	meter    metric.MeterProvider
	tracer   trace.TracerProvider
}

// Service sets the OpenTelemetry service.name resource attribute.
// It overrides a service name taken from the environment.
func Service(name string) Option {
	return optionFunc(func(cfg *config) {
		cfg.service = strings.TrimSpace(name)
	})
}

// Endpoint sends traces, metrics, and logs to an OTLP/gRPC collector.
// The connection is insecure, which matches a local collector such as
// localhost:4317. For TLS, leave Endpoint unset and use the standard
// OTEL_EXPORTER_OTLP_* environment variables instead. An explicit endpoint
// overrides those variables.
//
// Only OTLP/gRPC is supported. http/protobuf and http/json are rejected.
func Endpoint(addr string) Option {
	return optionFunc(func(cfg *config) {
		cfg.endpoint = strings.TrimSpace(addr)
	})
}

// WithLogger sets the slog logger Crumbs writes to. When telemetry is
// exported, Init also forwards those records through the OpenTelemetry slog
// bridge. Attributes already bound on logger stay on its handler and are not
// copied onto the bridge. Without WithLogger, Init leaves an existing Crumbs
// logger in place and, when it creates a log exporter, forwards that logger
// or slog.Default.
func WithLogger(logger *slog.Logger) Option {
	return optionFunc(func(cfg *config) {
		cfg.logger = logger
	})
}

// WithMeterProvider uses an existing meter provider. Init does not replace
// the global meter provider and does not shut this provider down.
func WithMeterProvider(provider metric.MeterProvider) Option {
	return optionFunc(func(cfg *config) {
		cfg.meter = provider
	})
}

// WithTracerProvider uses an existing tracer provider. Init does not replace
// the global tracer provider and does not shut this provider down.
func WithTracerProvider(provider trace.TracerProvider) Option {
	return optionFunc(func(cfg *config) {
		cfg.tracer = provider
	})
}
