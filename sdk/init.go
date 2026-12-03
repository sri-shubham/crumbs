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
	"go.opentelemetry.io/otel/metric"
	metricembedded "go.opentelemetry.io/otel/metric/embedded"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	traceembedded "go.opentelemetry.io/otel/trace/embedded"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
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
// Init is one managed session at a time. A second call while that session is
// active returns [ErrAlreadyInitialized] and does not create another exporter
// or wrap the logger again. Shutdown is idempotent. After it returns, Init may
// be called again. A new session that creates exporters installs those new
// providers. A new session with no exporter leaves the meter and tracer as
// they are.
//
// The logger follows what is selected when the new session starts. The handler
// saved from the previous session is reused only when the Crumbs logger is
// still the one that session installed, and the new bridge is attached once.
// crumbs.SetLogger(nil) selects slog.Default for the next session. A logger
// derived with With or WithGroup before shutdown keeps the handler it already
// has and is not updated.
//
// Attributes and groups already bound on the application logger stay on that
// logger's handler. They are not copied onto the OpenTelemetry bridge, because
// a slog.Handler does not reveal them. Attributes from crumbs.With and from
// the logging call itself are on the record and reach both handlers. The two
// handlers can also disagree about which levels are enabled.
//
// After shutdown, local logging still uses the application handler. Export
// stops because the owned providers are closed. Meter and tracer values this
// session installed then delegate to a no-op, so later recordings are
// discarded instead of using the closed providers. A provider the application
// installed after Init, or passed to WithMeterProvider or WithTracerProvider,
// is left in place and is not shut down. Crumbs does not change slog.Default.
// A nil context is treated as context.Background.
func Init(ctx context.Context, opts ...Option) (func(context.Context) error, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := beginSession(); err != nil {
		return nil, err
	}
	succeeded := false
	defer func() {
		if !succeeded {
			endSession()
		}
	}()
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

	var ownedTracer *tracerGate
	var ownedMeter *meterGate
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
			gate := &tracerGate{provider: provider}
			ownedTracer = gate
			shutdowns = append(shutdowns, func(shutdownCtx context.Context) error {
				err := provider.Shutdown(shutdownCtx)
				gate.retire()
				return err
			})
		}
		if cfg.meter == nil {
			provider, err := newMeterProvider(ctx, res, cfg.endpoint)
			if err != nil {
				return fail(err)
			}
			gate := &meterGate{provider: provider}
			ownedMeter = gate
			shutdowns = append(shutdowns, func(shutdownCtx context.Context) error {
				err := provider.Shutdown(shutdownCtx)
				gate.retire()
				return err
			})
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

	succeeded = true
	var once sync.Once
	var shutdownErr error
	return func(shutdownCtx context.Context) error {
		if shutdownCtx == nil {
			shutdownCtx = context.Background()
		}
		once.Do(func() {
			shutdownErr = release(shutdownCtx)
			endSession()
		})
		return shutdownErr
	}, nil
}

// ErrAlreadyInitialized is returned when Init is called while a previous
// managed session is still active. Shut that session down before calling Init
// again.
var ErrAlreadyInitialized = errors.New("crumbs: sdk already initialized")

var (
	sessionMu   sync.Mutex
	sessionLive bool
	sessionBase slog.Handler
	installed   *slog.Logger
)

func beginSession() error {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	if sessionLive {
		return ErrAlreadyInitialized
	}
	sessionLive = true
	return nil
}

func endSession() {
	sessionMu.Lock()
	sessionLive = false
	sessionMu.Unlock()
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
	handler := applicationHandler(explicit)
	var logger *slog.Logger
	if provider != nil {
		bridge := otelslog.NewHandler("github.com/sri-shubham/crumbs", otelslog.WithLoggerProvider(provider))
		logger = slog.New(fanout{handlers: []slog.Handler{handler, bridge}})
	} else if explicit != nil {
		logger = explicit
	}
	sessionMu.Lock()
	sessionBase = handler
	if logger != nil {
		installed = logger
	}
	sessionMu.Unlock()
	if logger != nil {
		crumbs.SetLogger(logger)
	}
}

func applicationHandler(explicit *slog.Logger) slog.Handler {
	if explicit != nil {
		return explicit.Handler()
	}
	sessionMu.Lock()
	base := sessionBase
	currentInstalled := installed
	sessionMu.Unlock()
	current := crumbs.Logger()
	if current == nil {
		return dynamicDefault{}
	}
	if current == currentInstalled && base != nil {
		return base
	}
	return current.Handler()
}

// meterGate is the meter provider a managed session installs. Shutdown closes
// the owned SDK provider and points later calls at a no-op. The gate value
// stays in place, so an application provider installed later is not replaced.
type meterGate struct {
	metricembedded.MeterProvider
	mu       sync.RWMutex
	provider metric.MeterProvider
}

func (g *meterGate) Meter(name string, opts ...metric.MeterOption) metric.Meter {
	g.mu.RLock()
	provider := g.provider
	g.mu.RUnlock()
	return provider.Meter(name, opts...)
}

func (g *meterGate) retire() {
	g.mu.Lock()
	g.provider = metricnoop.NewMeterProvider()
	g.mu.Unlock()
}

// tracerGate is the tracer equivalent of [meterGate].
type tracerGate struct {
	traceembedded.TracerProvider
	mu       sync.RWMutex
	provider trace.TracerProvider
}

func (g *tracerGate) Tracer(name string, opts ...trace.TracerOption) trace.Tracer {
	g.mu.RLock()
	provider := g.provider
	g.mu.RUnlock()
	return provider.Tracer(name, opts...)
}

func (g *tracerGate) retire() {
	g.mu.Lock()
	g.provider = tracenoop.NewTracerProvider()
	g.mu.Unlock()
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
