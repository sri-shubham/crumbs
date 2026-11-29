package sdk

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/sri-shubham/crumbs"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// Init configures Crumbs. It installs W3C trace-context and baggage propagation.
//
// When Endpoint is set, or any OTEL_EXPORTER_OTLP_* endpoint variable is set,
// Init creates OTLP/gRPC exporters and the trace, metric, and log providers
// those exporters need. Those providers are installed as the process globals
// and as the Crumbs providers. Shutdown flushes and closes only those
// providers. A provider supplied with WithMeterProvider or WithTracerProvider
// is used instead, is not installed as a global, and is not shut down.
//
// When no exporter is configured, metrics and traces are left untouched.
// Init changes the Crumbs logger only when WithLogger is passed. An exporter
// adds an OpenTelemetry slog bridge in front of the logger the application
// already configured, or in front of slog.Default when none was configured.
// The process-wide slog default is not replaced.
//
// Exporters created here speak OTLP/gRPC only. OTEL_EXPORTER_OTLP_PROTOCOL and
// the signal-specific OTEL_EXPORTER_OTLP_{TRACES,METRICS,LOGS}_PROTOCOL
// variables are rejected when they select another protocol for an exporter
// this call creates. A signal-specific value wins over the global one.
// Protocols for providers passed in by the caller are not inspected.
//
// Calling the returned function is always safe, including more than once.
// A nil context is treated as context.Background.
func Init(ctx context.Context, opts ...Option) (func(context.Context) error, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := config{}
	for _, opt := range opts {
		if opt != nil {
			opt.apply(&cfg)
		}
	}

	res, err := newResource(ctx, cfg.service)
	if err != nil {
		return nil, err
	}

	var shutdowns []func(context.Context) error
	release := func(shutdownCtx context.Context) error {
		var errs []error
		for i := len(shutdowns) - 1; i >= 0; i-- {
			if err := shutdowns[i](shutdownCtx); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
	fail := func(err error) (func(context.Context) error, error) {
		_ = release(ctx)
		return nil, err
	}

	var ownedTracer *sdktrace.TracerProvider
	var ownedMeter *sdkmetric.MeterProvider
	var ownedLogger *sdklog.LoggerProvider

	if exportConfigured(cfg.endpoint) {
		if err := validateOTLPProtocols(cfg); err != nil {
			return nil, err
		}
		if cfg.tracer == nil {
			provider, err := newTracerProvider(ctx, res, cfg.endpoint)
			if err != nil {
				return fail(err)
			}
			ownedTracer = provider
			shutdowns = append(shutdowns, provider.Shutdown)
		}
		if cfg.meter == nil {
			provider, err := newMeterProvider(ctx, res, cfg.endpoint)
			if err != nil {
				return fail(err)
			}
			ownedMeter = provider
			shutdowns = append(shutdowns, provider.Shutdown)
		}
		provider, err := newLoggerProvider(ctx, res, cfg.endpoint)
		if err != nil {
			return fail(err)
		}
		ownedLogger = provider
		shutdowns = append(shutdowns, provider.Shutdown)
	}

	if ownedTracer != nil {
		otel.SetTracerProvider(ownedTracer)
		crumbs.SetTracerProvider(ownedTracer)
	} else if cfg.tracer != nil {
		crumbs.SetTracerProvider(cfg.tracer)
	}
	if ownedMeter != nil {
		otel.SetMeterProvider(ownedMeter)
		crumbs.SetMeterProvider(ownedMeter)
	} else if cfg.meter != nil {
		crumbs.SetMeterProvider(cfg.meter)
	}

	installLogger(cfg.logger, ownedLogger)

	if ownedTracer != nil || ownedMeter != nil || ownedLogger != nil {
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{},
			propagation.Baggage{},
		))
	}

	var once sync.Once
	var shutdownErr error
	return func(shutdownCtx context.Context) error {
		if shutdownCtx == nil {
			shutdownCtx = context.Background()
		}
		once.Do(func() {
			shutdownErr = release(shutdownCtx)
		})
		return shutdownErr
	}, nil
}

// newSDKResource builds the process resource. Tests replace it to exercise
// creation failures that the real detectors do not produce.
var newSDKResource = resource.New

func newResource(ctx context.Context, service string) (*resource.Resource, error) {
	options := []resource.Option{
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
		resource.WithHost(),
	}
	if service != "" {
		options = append(options, resource.WithAttributes(attribute.String("service.name", service)))
	}
	res, err := newSDKResource(ctx, options...)
	if res == nil {
		if err == nil {
			err = errors.New("empty resource")
		}
		return nil, fmt.Errorf("crumbs: build resource: %w", err)
	}
	if err != nil && !errors.Is(err, resource.ErrPartialResource) && !errors.Is(err, resource.ErrSchemaURLConflict) {
		return nil, fmt.Errorf("crumbs: build resource: %w", err)
	}
	return res, nil
}

func validateOTLPProtocols(cfg config) error {
	signals := []struct {
		name  string
		owned bool
	}{
		{name: "TRACES", owned: cfg.tracer == nil},
		{name: "METRICS", owned: cfg.meter == nil},
		{name: "LOGS", owned: true},
	}
	for _, signal := range signals {
		if !signal.owned {
			continue
		}
		proto := otlpProtocol(signal.name)
		if proto != "" && proto != "grpc" {
			return fmt.Errorf("crumbs: OTLP %s protocol %q is not supported; sdk exports OTLP/gRPC only", strings.ToLower(signal.name), proto)
		}
	}
	return nil
}

func otlpProtocol(signal string) string {
	if specific := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_" + signal + "_PROTOCOL")); specific != "" {
		return strings.ToLower(specific)
	}
	return strings.ToLower(strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL")))
}

func exportConfigured(endpoint string) bool {
	if endpoint != "" {
		return true
	}
	for _, key := range []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT",
	} {
		if os.Getenv(key) != "" {
			return true
		}
	}
	return false
}

func newTracerProvider(ctx context.Context, res *resource.Resource, endpoint string) (*sdktrace.TracerProvider, error) {
	var options []otlptracegrpc.Option
	if endpoint != "" {
		options = append(options, otlptracegrpc.WithEndpoint(endpoint), otlptracegrpc.WithInsecure())
	}
	exporter, err := otlptracegrpc.New(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("crumbs: create trace exporter: %w", err)
	}
	return sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(res),
	), nil
}

func newMeterProvider(ctx context.Context, res *resource.Resource, endpoint string) (*sdkmetric.MeterProvider, error) {
	var options []otlpmetricgrpc.Option
	if endpoint != "" {
		options = append(options, otlpmetricgrpc.WithEndpoint(endpoint), otlpmetricgrpc.WithInsecure())
	}
	exporter, err := otlpmetricgrpc.New(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("crumbs: create metric exporter: %w", err)
	}
	return sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exporter)),
		sdkmetric.WithResource(res),
	), nil
}

func newLoggerProvider(ctx context.Context, res *resource.Resource, endpoint string) (*sdklog.LoggerProvider, error) {
	var options []otlploggrpc.Option
	if endpoint != "" {
		options = append(options, otlploggrpc.WithEndpoint(endpoint), otlploggrpc.WithInsecure())
	}
	exporter, err := otlploggrpc.New(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("crumbs: create log exporter: %w", err)
	}
	return sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewBatchProcessor(exporter)),
		sdklog.WithResource(res),
	), nil
}

func installLogger(explicit *slog.Logger, provider *sdklog.LoggerProvider) {
	if provider == nil {
		if explicit != nil {
			crumbs.SetLogger(explicit)
		}
		return
	}
	handler := loggerHandler(explicit)
	bridge := otelslog.NewHandler("github.com/sri-shubham/crumbs", otelslog.WithLoggerProvider(provider))
	crumbs.SetLogger(slog.New(bridged{
		fanout: fanout{handlers: []slog.Handler{handler, bridge}},
		base:   handler,
	}))
}

func loggerHandler(explicit *slog.Logger) slog.Handler {
	if explicit != nil {
		return explicit.Handler()
	}
	current := crumbs.Logger()
	if current == nil {
		return dynamicDefault{}
	}
	if existing, ok := current.Handler().(bridged); ok {
		return existing.base
	}
	return current.Handler()
}

// dynamicDefault forwards each record to the process default at call time.
type dynamicDefault struct{}

func (dynamicDefault) Enabled(ctx context.Context, level slog.Level) bool {
	return slog.Default().Enabled(ctx, level)
}

func (dynamicDefault) Handle(ctx context.Context, record slog.Record) error {
	return slog.Default().Handler().Handle(ctx, record)
}

func (dynamicDefault) WithAttrs(attrs []slog.Attr) slog.Handler {
	return slog.Default().Handler().WithAttrs(attrs)
}

func (dynamicDefault) WithGroup(name string) slog.Handler {
	return slog.Default().Handler().WithGroup(name)
}
