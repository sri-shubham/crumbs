package sdk

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/sri-shubham/crumbs"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

func TestRepeatedAndConcurrentInit(t *testing.T) {
	restoreTelemetry(t)

	shutdown, err := Init(context.Background(), Service("order-service"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Init(context.Background(), Service("order-service")); !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("repeat err = %v", err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}

	shutdown, err = Init(context.Background(), Service("order-service"))
	if err != nil {
		t.Fatal(err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var wins int
	var rejected int
	var shutdowns []func(context.Context) error
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			shutdown, err := Init(context.Background(), Service("order-service"))
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				wins++
				shutdowns = append(shutdowns, shutdown)
				return
			}
			if errors.Is(err, ErrAlreadyInitialized) {
				rejected++
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins != 1 || rejected != 7 {
		t.Fatalf("wins = %d rejected = %d", wins, rejected)
	}
	for _, shutdown := range shutdowns {
		if err := shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBridgeExportsRecordAttributesOnce(t *testing.T) {
	restoreTelemetry(t)
	var local bytes.Buffer
	app := slog.New(slog.NewJSONHandler(&local, nil)).With("component", "orders")
	exporter := &memoryExporter{}
	provider := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(exporter)))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	installLogger(app, provider)
	ctx := crumbs.With(context.Background(), "order_id", "o1")
	crumbs.Info(ctx, "created", "status", "ok")

	if !bytes.Contains(local.Bytes(), []byte(`"component":"orders"`)) || !bytes.Contains(local.Bytes(), []byte(`"order_id":"o1"`)) || !bytes.Contains(local.Bytes(), []byte(`"status":"ok"`)) {
		t.Fatalf("local = %s", local.String())
	}
	records := exporter.snapshot()
	if len(records) != 1 {
		t.Fatalf("exported %d records", len(records))
	}
	attrs := attrValues(records[0])
	if attrs["order_id"] != "o1" || attrs["status"] != "ok" {
		t.Fatalf("exported attrs = %v", attrs)
	}
	if _, ok := attrs["component"]; ok {
		t.Fatal("pre-bound logger attribute was copied onto the bridge")
	}

	derived := crumbs.Logger().With("request_id", "r1")
	installLogger(nil, provider)
	crumbs.Info(ctx, "again")
	derived.Info("derived")

	var again, derivedCount int
	for _, record := range exporter.snapshot() {
		switch record.Body().AsString() {
		case "again":
			again++
		case "derived":
			derivedCount++
		}
	}
	if again != 1 {
		t.Fatalf("active logger exported %d records", again)
	}
	if derivedCount != 1 {
		t.Fatalf("derived logger exported %d records", derivedCount)
	}
}

func TestLoggingAfterShutdownKeepsLocalAndStopsExport(t *testing.T) {
	restoreTelemetry(t)
	var local bytes.Buffer
	app := slog.New(slog.NewJSONHandler(&local, nil))
	exporter := &memoryExporter{}
	provider := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(exporter)))
	if err := beginSession(); err != nil {
		t.Fatal(err)
	}
	installLogger(app, provider)
	crumbs.Info(context.Background(), "before")
	if err := provider.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	endSession()
	crumbs.Info(context.Background(), "after")

	if !bytes.Contains(local.Bytes(), []byte(`"msg":"before"`)) || !bytes.Contains(local.Bytes(), []byte(`"msg":"after"`)) {
		t.Fatalf("local = %s", local.String())
	}
	var after int
	for _, record := range exporter.snapshot() {
		if record.Body().AsString() == "after" {
			after++
		}
	}
	if after != 0 {
		t.Fatalf("exported %d records after shutdown", after)
	}
}

type memoryExporter struct {
	mu      sync.Mutex
	records []sdklog.Record
}

func TestLoggerResetBetweenSessions(t *testing.T) {
	restoreTelemetry(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var custom bytes.Buffer
	customLogger := slog.New(slog.NewJSONHandler(&custom, nil)).With("component", "orders")
	crumbs.SetLogger(customLogger)

	shutdown, err := Init(ctx, Endpoint("127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	crumbs.Info(crumbs.With(context.Background(), "order_id", "o1"), "first", "status", "ok")
	shutdownWithTimeout(t, shutdown)
	if !bytes.Contains(custom.Bytes(), []byte(`"component":"orders"`)) || !bytes.Contains(custom.Bytes(), []byte(`"order_id":"o1"`)) || !bytes.Contains(custom.Bytes(), []byte(`"status":"ok"`)) {
		t.Fatalf("first log = %s", custom.String())
	}

	crumbs.SetLogger(nil)
	var fallback bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&fallback, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	shutdown, err = Init(ctx, Endpoint("127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	crumbs.Info(crumbs.With(context.Background(), "order_id", "o2"), "second")
	shutdownWithTimeout(t, shutdown)
	if bytes.Contains(custom.Bytes(), []byte(`"msg":"second"`)) {
		t.Fatalf("reset logger kept the previous handler: %s", custom.String())
	}
	if !bytes.Contains(fallback.Bytes(), []byte(`"msg":"second"`)) || !bytes.Contains(fallback.Bytes(), []byte(`"order_id":"o2"`)) {
		t.Fatalf("default log = %s", fallback.String())
	}
	if bytes.Count(fallback.Bytes(), []byte("\n")) != 1 {
		t.Fatalf("default log lines = %s", fallback.String())
	}

	var replacement bytes.Buffer
	crumbs.SetLogger(slog.New(slog.NewJSONHandler(&replacement, nil)))
	shutdown, err = Init(ctx, Endpoint("127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	crumbs.Info(context.Background(), "third")
	shutdownWithTimeout(t, shutdown)
	if bytes.Contains(fallback.Bytes(), []byte(`"msg":"third"`)) || !bytes.Contains(replacement.Bytes(), []byte(`"msg":"third"`)) {
		t.Fatalf("fallback = %s replacement = %s", fallback.String(), replacement.String())
	}

	shutdown, err = Init(ctx, Endpoint("127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	crumbs.Info(crumbs.With(context.Background(), "order_id", "o4"), "fourth")
	shutdownWithTimeout(t, shutdown)
	if bytes.Count(replacement.Bytes(), []byte("\n")) != 2 || !bytes.Contains(replacement.Bytes(), []byte(`"order_id":"o4"`)) {
		t.Fatalf("reinitialized log = %s", replacement.String())
	}
}

func TestShutdownRetiresOwnedProviders(t *testing.T) {
	restoreTelemetry(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	shutdown, err := Init(ctx, Endpoint("127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	meter := otel.GetMeterProvider()
	tracer := otel.GetTracerProvider()
	if _, ok := meter.(*meterGate); !ok {
		t.Fatalf("meter = %T", meter)
	}
	if _, ok := tracer.(*tracerGate); !ok {
		t.Fatalf("tracer = %T", tracer)
	}
	shutdownWithTimeout(t, shutdown)
	shutdownWithTimeout(t, shutdown)

	meterGate := meter.(*meterGate)
	meterGate.mu.RLock()
	_, meterStillOwned := meterGate.provider.(*sdkmetric.MeterProvider)
	meterGate.mu.RUnlock()
	if meterStillOwned {
		t.Fatal("shutdown left the closed meter provider installed")
	}
	tracerGate := tracer.(*tracerGate)
	tracerGate.mu.RLock()
	_, tracerStillOwned := tracerGate.provider.(*sdktrace.TracerProvider)
	tracerGate.mu.RUnlock()
	if tracerStillOwned {
		t.Fatal("shutdown left the closed tracer provider installed")
	}
	crumbs.Count(context.Background(), "orders.retired", 1)
	retired, finish := crumbs.Start(context.Background(), "retired")
	finish(nil)
	if trace.SpanFromContext(retired).SpanContext().IsValid() {
		t.Fatal("shutdown left the closed tracer recording")
	}

	again, err := Init(context.Background(), Service("order-service"))
	if err != nil {
		t.Fatal(err)
	}
	if otel.GetMeterProvider() != meter || otel.GetTracerProvider() != tracer {
		t.Fatal("Init without exporters replaced the installed providers")
	}
	if err := again(context.Background()); err != nil {
		t.Fatal(err)
	}

	next, err := Init(ctx, Endpoint("127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	if otel.GetMeterProvider() == meter || otel.GetTracerProvider() == tracer {
		t.Fatal("new session kept the previous providers")
	}
	shutdownWithTimeout(t, next)
}

func TestShutdownLeavesApplicationProviders(t *testing.T) {
	restoreTelemetry(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	shutdown, err := Init(ctx, Endpoint("127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}

	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = meter.Shutdown(context.Background()) })
	tracer := sdktrace.NewTracerProvider()
	t.Cleanup(func() { _ = tracer.Shutdown(context.Background()) })
	crumbs.SetMeterProvider(meter)
	otel.SetMeterProvider(meter)
	crumbs.SetTracerProvider(tracer)
	otel.SetTracerProvider(tracer)

	shutdownWithTimeout(t, shutdown)
	if otel.GetMeterProvider() != meter || otel.GetTracerProvider() != tracer {
		t.Fatal("shutdown replaced providers installed by the application")
	}
	crumbs.Count(context.Background(), "orders.kept", 1)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	if got := sumByName(rm, "orders.kept"); got != 1 {
		t.Fatalf("counter = %d", got)
	}
	kept, finish := crumbs.Start(context.Background(), "kept")
	finish(nil)
	if !trace.SpanFromContext(kept).SpanContext().IsValid() {
		t.Fatal("application tracer was not used")
	}
}

func sumByName(rm metricdata.ResourceMetrics, name string) int64 {
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != name {
				continue
			}
			sum := metric.Data.(metricdata.Sum[int64])
			if len(sum.DataPoints) == 0 {
				return 0
			}
			return sum.DataPoints[0].Value
		}
	}
	return 0
}

func (e *memoryExporter) Export(_ context.Context, records []sdklog.Record) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, record := range records {
		e.records = append(e.records, record.Clone())
	}
	return nil
}

func (e *memoryExporter) Shutdown(context.Context) error   { return nil }
func (e *memoryExporter) ForceFlush(context.Context) error { return nil }

func (e *memoryExporter) snapshot() []sdklog.Record {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]sdklog.Record, len(e.records))
	copy(out, e.records)
	return out
}

func attrValues(record sdklog.Record) map[string]string {
	out := map[string]string{}
	record.WalkAttributes(func(kv attribute.KeyValue) bool {
		out[string(kv.Key)] = kv.Value.AsString()
		return true
	})
	return out
}
