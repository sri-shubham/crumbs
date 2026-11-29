package sdk

import (
	"bytes"
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sri-shubham/crumbs"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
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
	})
}
