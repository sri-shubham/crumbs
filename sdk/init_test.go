package sdk

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sri-shubham/crumbs"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

func TestInitWithoutExporterConfiguresLogging(t *testing.T) {
	restoreTelemetry(t)
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))

	prevTracer := otel.GetTracerProvider()
	prevMeter := otel.GetMeterProvider()
	shutdown, err := Init(context.Background(),
		nil,
		Service("order-service"),
		WithLogger(logger),
	)
	if err != nil {
		t.Fatal(err)
	}
	crumbs.Info(context.Background(), "hello")
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := shutdown(nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(buf.Bytes(), []byte("hello")) {
		t.Fatalf("log = %s", buf.String())
	}
	if otel.GetTracerProvider() != prevTracer || otel.GetMeterProvider() != prevMeter {
		t.Fatal("Init replaced a global provider without an exporter")
	}
}

func TestInitDoesNotShutDownExternalProviders(t *testing.T) {
	restoreTelemetry(t)
	tracer := &shutdownTracer{TracerProvider: sdktrace.NewTracerProvider()}
	reader := sdkmetric.NewManualReader()
	meter := &shutdownMeter{MeterProvider: sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))}

	shutdown, err := Init(context.Background(),
		Service("order-service"),
		WithTracerProvider(tracer),
		WithMeterProvider(meter),
		WithLogger(slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tracer.shut.Load() || meter.shut.Load() {
		t.Fatal("external provider was shut down")
	}

	_, span := tracer.Tracer("test").Start(context.Background(), "still-open")
	span.End()
}

func TestInitEndpointShutdown(t *testing.T) {
	restoreTelemetry(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	shutdown, err := Init(ctx, Service("order-service"), Endpoint("127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), time.Second)
	defer shutdownCancel()

	done := make(chan struct{})
	go func() {
		_ = shutdown(shutdownCtx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not return")
	}
}

func TestInitPreservesApplicationLogger(t *testing.T) {
	restoreTelemetry(t)
	var kept bytes.Buffer
	app := slog.New(slog.NewJSONHandler(&kept, nil)).With("service", "orders")
	crumbs.SetLogger(app)
	before := slog.Default()

	shutdown, err := Init(context.Background(), Service("order-service"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	if slog.Default() != before {
		t.Fatal("Init replaced slog.Default")
	}
	if crumbs.Logger() != app {
		t.Fatal("Init replaced the application logger")
	}
	crumbs.Info(context.Background(), "hello")
	if !bytes.Contains(kept.Bytes(), []byte(`"msg":"hello"`)) || !bytes.Contains(kept.Bytes(), []byte(`"service":"orders"`)) {
		t.Fatalf("log = %s", kept.String())
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}

	var explicit bytes.Buffer
	chosen := slog.New(slog.NewJSONHandler(&explicit, nil))
	shutdown, err = Init(context.Background(), WithLogger(chosen))
	if err != nil {
		t.Fatal(err)
	}
	crumbs.Info(context.Background(), "chosen")
	if !bytes.Contains(explicit.Bytes(), []byte(`"msg":"chosen"`)) || bytes.Contains(kept.Bytes(), []byte("chosen")) {
		t.Fatalf("explicit = %s kept = %s", explicit.String(), kept.String())
	}
}

func TestInitBridgesExistingLoggerOnce(t *testing.T) {
	restoreTelemetry(t)
	var buf bytes.Buffer
	app := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelError})).With("service", "orders")
	crumbs.SetLogger(app)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdown, err := Init(ctx, Endpoint("127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	defer shutdownWithTimeout(t, shutdown)

	crumbs.Info(context.Background(), "hidden")
	if buf.Len() != 0 {
		t.Fatalf("info passed the error-level logger: %s", buf.String())
	}
	crumbs.Error(context.Background(), "visible")
	first := append([]byte(nil), buf.Bytes()...)
	if !bytes.Contains(first, []byte(`"msg":"visible"`)) || !bytes.Contains(first, []byte(`"service":"orders"`)) {
		t.Fatalf("log = %s", first)
	}
	if _, ok := crumbs.Logger().Handler().(fanout); !ok {
		t.Fatalf("handler = %T", crumbs.Logger().Handler())
	}
	if _, err := Init(ctx, Endpoint("127.0.0.1:1")); !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("second Init err = %v", err)
	}
	crumbs.Error(context.Background(), "again")
	if bytes.Count(buf.Bytes(), []byte("\n")) != 2 {
		t.Fatalf("log = %s", buf.String())
	}
}

func TestInitUsesExplicitLoggerWithBridge(t *testing.T) {
	restoreTelemetry(t)
	var buf bytes.Buffer
	explicit := slog.New(slog.NewJSONHandler(&buf, nil)).WithGroup("app")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdown, err := Init(ctx, Endpoint("127.0.0.1:1"), WithLogger(explicit))
	if err != nil {
		t.Fatal(err)
	}
	defer shutdownWithTimeout(t, shutdown)
	crumbs.Info(context.Background(), "grouped", "status", "ok")
	if !bytes.Contains(buf.Bytes(), []byte(`"msg":"grouped"`)) || !bytes.Contains(buf.Bytes(), []byte(`"app"`)) {
		t.Fatalf("log = %s", buf.String())
	}
}

func TestOTLPProtocolConfiguration(t *testing.T) {
	restoreTelemetry(t)
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/protobuf")
	shutdown, err := Init(context.Background(), Service("order-service"))
	if err != nil {
		t.Fatal(err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(context.Background(), Endpoint("127.0.0.1:1")); err == nil {
		t.Fatal("http/protobuf was accepted")
	}

	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "grpc")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_PROTOCOL", "http/json")
	if _, err := Init(context.Background(), Endpoint("127.0.0.1:1")); err == nil {
		t.Fatal("signal protocol did not override grpc")
	}

	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "http/protobuf")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_PROTOCOL", "http/protobuf")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_PROTOCOL", "grpc")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdown, err = Init(ctx,
		Endpoint("127.0.0.1:1"),
		WithTracerProvider(sdktrace.NewTracerProvider()),
		WithMeterProvider(sdkmetric.NewMeterProvider()),
	)
	if err != nil {
		t.Fatal(err)
	}
	shutdownWithTimeout(t, shutdown)
}

func shutdownWithTimeout(t *testing.T, shutdown func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = shutdown(ctx)
}

func TestInitNilContextAndDefaultBridge(t *testing.T) {
	restoreTelemetry(t)
	shutdown, err := Init(nil, Service("order-service")) //nolint:staticcheck // nil context is part of the Init contract
	if err != nil {
		t.Fatal(err)
	}
	if err := shutdown(nil); err != nil {
		t.Fatal(err)
	}

	previous := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdown, err = Init(ctx, Endpoint("127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	defer shutdownWithTimeout(t, shutdown)

	crumbs.Info(context.Background(), "forwarded", "order_id", "o1")
	crumbs.Logger().With("service", "orders").Info("with-attr")
	crumbs.Logger().WithGroup("app").Info("with-group", "status", "ok")
	if !bytes.Contains(buf.Bytes(), []byte(`"msg":"forwarded"`)) || !bytes.Contains(buf.Bytes(), []byte(`"order_id":"o1"`)) {
		t.Fatalf("default log = %s", buf.String())
	}
	if !bytes.Contains(buf.Bytes(), []byte(`"service":"orders"`)) || !bytes.Contains(buf.Bytes(), []byte(`"app"`)) {
		t.Fatalf("derived log = %s", buf.String())
	}

	done, stop := context.WithCancel(context.Background())
	stop()
	if err := shutdown(done); err == nil {
		t.Fatal("shutdown of a cancelled context returned nil")
	}
}

func TestInitUsesEnvironmentEndpoint(t *testing.T) {
	restoreTelemetry(t)
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "127.0.0.1:1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdown, err := Init(ctx, Service("order-service"))
	if err != nil {
		t.Fatal(err)
	}
	shutdownWithTimeout(t, shutdown)
}

func TestInitExporterStartFailure(t *testing.T) {
	restoreTelemetry(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := Init(ctx, Endpoint("%")); err == nil {
		t.Fatal("trace exporter accepted an invalid endpoint")
	}

	if _, err := Init(ctx, Endpoint("%"), WithTracerProvider(sdktrace.NewTracerProvider())); err == nil {
		t.Fatal("metric exporter accepted an invalid endpoint")
	}
	if _, err := Init(ctx, Endpoint("%"), WithTracerProvider(sdktrace.NewTracerProvider()), WithMeterProvider(sdkmetric.NewMeterProvider())); err == nil {
		t.Fatal("log exporter accepted an invalid endpoint")
	}
}

func TestInitResourceFailure(t *testing.T) {
	restoreTelemetry(t)
	original := newSDKResource
	t.Cleanup(func() { newSDKResource = original })

	newSDKResource = func(context.Context, ...resource.Option) (*resource.Resource, error) {
		return nil, errors.New("detect")
	}
	if _, err := Init(context.Background(), Service("order-service")); err == nil {
		t.Fatal("nil resource was accepted")
	}

	newSDKResource = func(context.Context, ...resource.Option) (*resource.Resource, error) {
		return nil, nil
	}
	if _, err := Init(context.Background(), Service("order-service")); err == nil {
		t.Fatal("empty resource was accepted")
	}

	newSDKResource = func(context.Context, ...resource.Option) (*resource.Resource, error) {
		return resource.NewSchemaless(attribute.String("service.name", "order-service")), errors.New("unexpected")
	}
	if _, err := Init(context.Background(), Service("order-service")); err == nil {
		t.Fatal("unexpected resource error was accepted")
	}
}

func TestEndpointAndServiceOptions(t *testing.T) {
	cfg := config{}
	Service("  order-service ").apply(&cfg)
	Endpoint(" localhost:4317 ").apply(&cfg)
	if cfg.service != "order-service" || cfg.endpoint != "localhost:4317" {
		t.Fatalf("config = %+v", cfg)
	}
}

type shutdownTracer struct {
	trace.TracerProvider
	shut atomic.Bool
}

func (s *shutdownTracer) Shutdown(context.Context) error {
	s.shut.Store(true)
	return nil
}

type shutdownMeter struct {
	metric.MeterProvider
	shut atomic.Bool
}

func (s *shutdownMeter) Shutdown(context.Context) error {
	s.shut.Store(true)
	return nil
}

func restoreTelemetry(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT",
		"OTEL_EXPORTER_OTLP_PROTOCOL",
		"OTEL_EXPORTER_OTLP_TRACES_PROTOCOL",
		"OTEL_EXPORTER_OTLP_METRICS_PROTOCOL",
		"OTEL_EXPORTER_OTLP_LOGS_PROTOCOL",
	} {
		t.Setenv(key, "")
	}
	tracer := otel.GetTracerProvider()
	meter := otel.GetMeterProvider()
	propagator := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		if otel.GetTracerProvider() != tracer {
			otel.SetTracerProvider(tracer)
		}
		if otel.GetMeterProvider() != meter {
			otel.SetMeterProvider(meter)
		}
		if otel.GetTextMapPropagator() != propagator {
			otel.SetTextMapPropagator(propagator)
		}
		crumbs.SetLogger(nil)
		crumbs.SetTracerProvider(nil)
		crumbs.SetMeterProvider(nil)
		sessionMu.Lock()
		sessionLive = false
		sessionBase = nil
		installed = nil
		sessionMu.Unlock()
	})
}
