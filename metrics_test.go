package crumbs_test

import (
	"bytes"
	"context"
	"sync"
	"testing"

	"github.com/sri-shubham/crumbs"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func TestMetricsUseOnlyLabels(t *testing.T) {
	reader := setupMeter(t)
	ctx := crumbs.With(context.Background(),
		"request_id", "req-1",
		"user_id", "user-1",
		"trace_id", "should-not-be-a-label",
		crumbs.Label("region", "india"),
		crumbs.Label("payload", map[string]string{"raw": "x"}),
	)

	crumbs.Count(ctx, "orders.created", 1, "status", "success", crumbs.Field("ignored", "no"))
	crumbs.Count(ctx, "orders.created", 2, "status", "success")
	crumbs.Count(ctx, "orders.created", -1, "status", "success")
	crumbs.Count(ctx, "", 1)
	crumbs.Gauge(ctx, "queue.depth", 42, crumbs.Label("region", "india"))
	crumbs.Observe(ctx, "order.duration", 0.25, "status", "success")
	crumbs.Observe(ctx, "order.duration", 0)

	metrics := collectMetrics(t, reader)
	orders := metricByName(t, metrics, "orders.created")
	sum := orders.Data.(metricdata.Sum[int64])
	if len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 3 {
		t.Fatalf("counter = %+v", sum.DataPoints)
	}
	got := attrMap(sum.DataPoints[0].Attributes)
	if got["status"] != "success" || got["region"] != "india" {
		t.Fatalf("labels = %v", got)
	}
	for _, forbidden := range []string{"request_id", "user_id", "trace_id", "payload", "ignored"} {
		if _, ok := got[forbidden]; ok {
			t.Fatalf("label %s leaked into %v", forbidden, got)
		}
	}

	depth := metricByName(t, metrics, "queue.depth").Data.(metricdata.Gauge[float64])
	if depth.DataPoints[0].Value != 42 || attrMap(depth.DataPoints[0].Attributes)["region"] != "india" {
		t.Fatalf("gauge = %+v", depth.DataPoints)
	}
	hist := metricByName(t, metrics, "order.duration").Data.(metricdata.Histogram[float64])
	var samples uint64
	for _, dp := range hist.DataPoints {
		samples += dp.Count
		if _, ok := attrMap(dp.Attributes)["request_id"]; ok {
			t.Fatal("request id used as a histogram label")
		}
	}
	if samples != 2 {
		t.Fatalf("histogram samples = %d", samples)
	}
}

func TestMetricInstrumentConflictAndReuse(t *testing.T) {
	reader := setupMeter(t)
	ctx := context.Background()
	crumbs.Count(ctx, "shared.name", 1)
	crumbs.Gauge(ctx, "shared.name", 5)
	crumbs.Count(ctx, "shared.name", 1)

	metrics := collectMetrics(t, reader)
	if len(metrics) != 1 || metrics[0].Name != "shared.name" {
		t.Fatalf("metrics = %+v", metrics)
	}
	sum := metrics[0].Data.(metricdata.Sum[int64])
	if sum.DataPoints[0].Value != 2 {
		t.Fatalf("counter = %+v", sum.DataPoints)
	}
}

func TestMetricExemplarUsesSpan(t *testing.T) {
	reader := setupMeter(t)
	provider := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	ctx, span := provider.Tracer("test").Start(context.Background(), "request")
	crumbs.Count(ctx, "orders.created", 1, "status", "success")
	span.End()

	metrics := collectMetrics(t, reader)
	sum := metricByName(t, metrics, "orders.created").Data.(metricdata.Sum[int64])
	exemplars := sum.DataPoints[0].Exemplars
	if len(exemplars) == 0 {
		t.Fatal("expected an exemplar")
	}
	sc := span.SpanContext()
	traceID := sc.TraceID()
	if !bytes.Equal(exemplars[0].TraceID, traceID[:]) {
		t.Fatalf("trace id = %x, want %x", exemplars[0].TraceID, traceID)
	}
}

func TestConcurrentMetricRecordingAndProviderSwap(t *testing.T) {
	first := setupMeter(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 50; n++ {
				crumbs.Count(ctx, "orders.created", 1, "status", "success")
				crumbs.Gauge(ctx, "orders.created", 1)
			}
		}()
	}
	wg.Wait()

	secondReader := sdkmetric.NewManualReader()
	second := sdkmetric.NewMeterProvider(sdkmetric.WithReader(secondReader))
	crumbs.SetMeterProvider(second)
	t.Cleanup(func() { _ = second.Shutdown(context.Background()) })
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 25; n++ {
				crumbs.Count(ctx, "orders.created", 1, "status", "success")
			}
		}()
	}
	wg.Wait()

	before := metricByName(t, collectMetrics(t, first), "orders.created").Data.(metricdata.Sum[int64])
	if before.DataPoints[0].Value != 400 {
		t.Fatalf("first provider = %+v", before.DataPoints)
	}
	after := metricByName(t, collectMetrics(t, secondReader), "orders.created").Data.(metricdata.Sum[int64])
	if after.DataPoints[0].Value != 200 {
		t.Fatalf("second provider = %+v", after.DataPoints)
	}
}

func TestUncomparableMeterProviderDoesNotPanic(t *testing.T) {
	provider := struct {
		*sdkmetric.MeterProvider
		labels []string
	}{
		MeterProvider: sdkmetric.NewMeterProvider(),
		labels:        []string{"a"},
	}
	crumbs.SetMeterProvider(provider)
	t.Cleanup(func() {
		crumbs.SetMeterProvider(nil)
		_ = provider.Shutdown(context.Background())
	})
	crumbs.Count(context.Background(), "orders.created", 1)
	crumbs.Count(context.Background(), "orders.created", 1)
}

func TestMetricsBeforeSetupDoNotPanic(t *testing.T) {
	crumbs.SetMeterProvider(nil)
	crumbs.Count(context.Background(), "orders.created", 1)
	crumbs.Gauge(context.Background(), "queue.depth", 1)
	crumbs.Observe(context.Background(), "order.duration", 0.1)
}

func TestNoopProvidersStayQuiet(t *testing.T) {
	crumbs.SetMeterProvider(nil)
	crumbs.SetTracerProvider(nil)
	err := crumbs.Run(context.Background(), "order.create", func(context.Context) error {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
