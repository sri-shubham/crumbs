package crumbs

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const instrumentationName = "github.com/sri-shubham/crumbs"

// runtimeState is replaced as a whole so readers never observe a half update.
type runtimeState struct {
	logger *slog.Logger
	meter  metric.MeterProvider
	tracer trace.TracerProvider
}

var (
	stateMu sync.Mutex
	state   atomic.Pointer[runtimeState]
)

func init() {
	state.Store(&runtimeState{})
}

func loadState() *runtimeState {
	if s := state.Load(); s != nil {
		return s
	}
	return &runtimeState{}
}

func updateState(fn func(*runtimeState)) {
	stateMu.Lock()
	defer stateMu.Unlock()
	next := *loadState()
	fn(&next)
	state.Store(&next)
}

// SetLogger selects the logger used by Debug, Info, Warn, Error, and Report.
// A nil logger clears that selection. Later log calls then use whatever
// slog.Default returns at the time of the call, including a default installed
// after this package was imported. SetLogger does not change slog's
// process-wide default. Ordinary logging stays safe before SetLogger is called.
func SetLogger(logger *slog.Logger) {
	updateState(func(s *runtimeState) {
		s.logger = logger
	})
}

// Logger returns the logger selected by SetLogger.
// A nil result means each log call resolves slog.Default itself.
func Logger() *slog.Logger {
	return loadState().logger
}

// SetMeterProvider selects the OpenTelemetry meter provider used by Count,
// Gauge, and Observe. A nil provider falls back to the global provider, which
// is a no-op until the application installs one. Crumbs does not shut the
// provider down and does not replace the global provider.
func SetMeterProvider(provider metric.MeterProvider) {
	updateState(func(s *runtimeState) {
		s.meter = provider
	})
}

// SetTracerProvider selects the OpenTelemetry tracer provider used by Start
// and Run. A nil provider falls back to the global provider. Crumbs does not
// shut the provider down and does not replace the global provider.
func SetTracerProvider(provider trace.TracerProvider) {
	updateState(func(s *runtimeState) {
		s.tracer = provider
	})
}

func meterProvider() metric.MeterProvider {
	if p := loadState().meter; p != nil {
		return p
	}
	return otel.GetMeterProvider()
}

func tracer() trace.Tracer {
	p := loadState().tracer
	if p == nil {
		p = otel.GetTracerProvider()
	}
	return p.Tracer(instrumentationName)
}

func background(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}
