package crumbs_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/sri-shubham/crumbs"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func TestRunSuccessFailureAndPanic(t *testing.T) {
	setupMeter(t)
	setupTracer(t)
	buf := logBuffer(t, slogLevelInfo())

	ctx := crumbs.With(context.Background(),
		"request_id", "req-1",
		crumbs.Label("region", "india"),
	)

	if err := crumbs.Run(ctx, "order.create", func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	want := errors.New("db down")
	if err := crumbs.Run(ctx, "order.create", func(context.Context) error { return want }); !errors.Is(err, want) {
		t.Fatalf("err = %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("operation logged %s", buf.String())
	}

	defer func() {
		rec := recover()
		if rec != "boom" {
			t.Fatalf("panic = %v", rec)
		}
	}()
	_ = crumbs.Run(ctx, "order.create", func(context.Context) error {
		panic("boom")
	})
	t.Fatal("panic was swallowed")
}

func TestRunTelemetry(t *testing.T) {
	reader := setupMeter(t)
	recorder := setupTracer(t)
	buf := logBuffer(t, slogLevelInfo())
	ctx := crumbs.With(context.Background(),
		"request_id", "req-1",
		crumbs.Label("region", "india"),
	)

	_ = crumbs.Run(ctx, "order.create", func(ctx context.Context) error {
		child := crumbs.With(ctx, crumbs.Label("late", "no"))
		if len(crumbs.Fields(child)) == 0 {
			return errors.New("missing child fields")
		}
		return nil
	})
	_ = crumbs.Run(ctx, "order.create", func(context.Context) error {
		return errors.New("db down")
	})
	func() {
		defer func() { _ = recover() }()
		_ = crumbs.Run(ctx, "order.create", func(context.Context) error { panic("boom") })
	}()

	if buf.Len() != 0 {
		t.Fatalf("operation logged an error: %s", buf.String())
	}

	spans := recorder.Ended()
	if len(spans) != 3 {
		t.Fatalf("spans = %d", len(spans))
	}
	if spans[0].Status().Code != codes.Unset {
		t.Fatalf("success status = %v", spans[0].Status())
	}
	if spans[1].Status().Code != codes.Error || len(spans[1].Events()) == 0 {
		t.Fatalf("failure span = status %v events %d", spans[1].Status(), len(spans[1].Events()))
	}
	if spans[2].Status().Code != codes.Error {
		t.Fatalf("panic status = %v", spans[2].Status())
	}
	for _, span := range spans {
		attrs := spanAttributes(span)
		if attrs["request_id"] != "req-1" || attrs["region"] != "india" {
			t.Fatalf("span attrs = %v", attrs)
		}
		if _, ok := attrs["late"]; ok {
			t.Fatal("child context updated the operation span")
		}
	}

	metrics := collectMetrics(t, reader)
	calls := metricByName(t, metrics, "crumbs.operation.calls").Data.(metricdata.Sum[int64])
	var success, failure int64
	for _, dp := range calls.DataPoints {
		labels := attrMap(dp.Attributes)
		if labels["region"] != "india" {
			t.Fatalf("missing bounded label: %v", labels)
		}
		if _, ok := labels["request_id"]; ok {
			t.Fatalf("request id used as a metric label: %v", labels)
		}
		if _, ok := labels["late"]; ok {
			t.Fatal("label added after start was recorded")
		}
		switch labels["outcome"] {
		case "success":
			success += dp.Value
		case "failure":
			failure += dp.Value
		default:
			t.Fatalf("outcome = %v", labels)
		}
	}
	if success != 1 || failure != 2 {
		t.Fatalf("success=%d failure=%d", success, failure)
	}

	duration := metricByName(t, metrics, "crumbs.operation.duration").Data.(metricdata.Histogram[float64])
	var samples uint64
	wantBounds := []float64{0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10}
	for _, dp := range duration.DataPoints {
		samples += dp.Count
		if !reflect.DeepEqual(dp.Bounds, wantBounds) {
			t.Fatalf("bounds = %v", dp.Bounds)
		}
	}
	if samples != 3 {
		t.Fatalf("duration samples = %d", samples)
	}
}

func TestNestedOperations(t *testing.T) {
	reader := setupMeter(t)
	recorder := setupTracer(t)

	err := crumbs.Run(context.Background(), "order.create", func(ctx context.Context) error {
		return crumbs.Run(ctx, "order.save", func(context.Context) error {
			return errors.New("db down")
		})
	})
	if err == nil || err.Error() != "db down" {
		t.Fatalf("err = %v", err)
	}

	spans := recorder.Ended()
	if len(spans) != 2 {
		t.Fatalf("spans = %d", len(spans))
	}
	child, parent := spans[0], spans[1]
	if child.Name() != "order.save" || parent.Name() != "order.create" {
		t.Fatalf("names = %s %s", child.Name(), parent.Name())
	}
	if child.Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Fatal("child span is not parented to the outer operation")
	}

	calls := metricByName(t, collectMetrics(t, reader), "crumbs.operation.calls").Data.(metricdata.Sum[int64])
	if len(calls.DataPoints) != 2 {
		t.Fatalf("data points = %+v", calls.DataPoints)
	}
}

func TestManualFinishIsIdempotentAndConcurrent(t *testing.T) {
	reader := setupMeter(t)
	setupTracer(t)
	ctx, finish := crumbs.Start(crumbs.With(context.Background(), crumbs.Label("region", "india")), "order.create")

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			finish(errors.New("db down"))
		}()
	}
	wg.Wait()
	finish(nil)

	calls := metricByName(t, collectMetrics(t, reader), "crumbs.operation.calls").Data.(metricdata.Sum[int64])
	if len(calls.DataPoints) != 1 || calls.DataPoints[0].Value != 1 {
		t.Fatalf("calls = %+v", calls.DataPoints)
	}
	if attrMap(calls.DataPoints[0].Attributes)["outcome"] != "failure" {
		t.Fatalf("attrs = %v", attrMap(calls.DataPoints[0].Attributes))
	}
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
}

func TestNilOperation(t *testing.T) {
	reader := setupMeter(t)
	err := crumbs.Run(context.Background(), "", nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	calls := metricByName(t, collectMetrics(t, reader), "crumbs.operation.calls").Data.(metricdata.Sum[int64])
	if attrMap(calls.DataPoints[0].Attributes)["operation"] != "unknown" {
		t.Fatalf("attrs = %v", attrMap(calls.DataPoints[0].Attributes))
	}
}

func spanAttributes(span sdktrace.ReadOnlySpan) map[string]string {
	return attrMap(attribute.NewSet(span.Attributes()...))
}
