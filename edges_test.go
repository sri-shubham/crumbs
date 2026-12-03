package crumbs_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/sri-shubham/crumbs"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestPublicEdgeCases(t *testing.T) {
	if crumbs.Policy(9).String() != "invalid" {
		t.Fatal("invalid policy string")
	}
	if crumbs.Field("order_id", "o1").String() == "" {
		t.Fatal("attr string")
	}

	var ce *crumbs.ContextError
	if ce.Error() != "" || ce.Unwrap() != nil || ce.Message() != "" || ce.Attrs() != nil {
		t.Fatal("nil error accessors")
	}
	if crumbs.Breadcrumbs(nil) != nil {
		t.Fatal("nil breadcrumbs")
	}
	if crumbs.Wrap(context.Background(), errors.New("root"), "").Error() != "root" {
		t.Fatal("empty wrap message")
	}

	buf := logBuffer(t, slogLevelInfo())
	setupTracer(t)
	ctx := crumbs.With(context.Background(), "trace_id", "local", "span_id", "local")
	crumbs.Warn(ctx, "careful")
	spanCtx, finish := crumbs.Start(ctx, "order.create")
	crumbs.Info(spanCtx, "inside")
	finish(nil)
	logs := decodeLogs(t, buf)
	if len(logs) < 2 || logs[0]["msg"] != "careful" {
		t.Fatalf("logs = %v", logs)
	}
	if logs[1]["trace_id"] == "local" {
		t.Fatal("caller trace id replaced the span")
	}

	wrapped := fmt.Errorf("outer: %w", crumbs.New(context.Background(), "inside", "table", "orders"))
	crumbs.Error(context.Background(), "failed", "error", wrapped)
	joined := crumbs.Wrap(context.Background(), errors.Join(errors.New("a"), errors.New("b")), "joining")
	crumbs.Report(context.Background(), joined)

	err := errors.New("root")
	for i := 0; i < 70; i++ {
		err = crumbs.Wrap(context.Background(), err, "layer")
	}
	if n := len(crumbs.Breadcrumbs(err)); n < 60 {
		t.Fatalf("deep breadcrumbs = %d", n)
	}
}

func TestMetricValueTypesAndEmptySeries(t *testing.T) {
	reader := setupMeter(t)
	ctx := context.Background()
	crumbs.Count(nil, "orders.created", 1) //nolint:staticcheck // nil context is part of the Count contract
	crumbs.Count(ctx, "not a valid name", 1)
	crumbs.Count(ctx, "not a valid name", 1)
	crumbs.Gauge(ctx, "queue.depth", 1)
	crumbs.Gauge(ctx, "queue.depth", math.NaN())
	crumbs.Gauge(ctx, "queue.depth", math.Inf(1))
	crumbs.Observe(ctx, "latency", 0.5)
	crumbs.Observe(ctx, "latency", math.NaN())

	crumbs.Count(ctx, "typed.counter", 1,
		"s", "ok",
		"b", true,
		"i", 1,
		"i64", int64(2),
		"u", uint(3),
		"u64", uint64(math.MaxUint64),
		"f", 1.25,
		"skip", []string{"nope"},
	)

	setupTracer(t)
	spanCtx, finish := crumbs.Start(crumbs.With(ctx, "payload", []byte("hi"), "meta", struct{ N int }{1}), "order.create")
	finish(nil)
	if spanCtx == nil {
		t.Fatal("missing span context")
	}

	metrics := collectMetrics(t, reader)
	sum := metricByName(t, metrics, "typed.counter").Data.(metricdata.Sum[int64])
	labels := attrMap(sum.DataPoints[0].Attributes)
	if labels["s"] != "ok" || labels["b"] != "true" || labels["u64"] == "" {
		t.Fatalf("labels = %v", labels)
	}
	if _, ok := labels["skip"]; ok {
		t.Fatal("non-primitive label was recorded")
	}
	gauge := metricByName(t, metrics, "queue.depth").Data.(metricdata.Gauge[float64])
	if gauge.DataPoints[0].Value != 1 {
		t.Fatalf("gauge = %+v", gauge.DataPoints)
	}
}
