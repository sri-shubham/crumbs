package crumbs_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/sri-shubham/crumbs"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func BenchmarkWith(b *testing.B) {
	parent := crumbs.With(context.Background(), "request_id", "req", "user_id", "user")
	b.ReportAllocs()
	for b.Loop() {
		_ = crumbs.With(parent, "order_id", "o1")
	}
}

func BenchmarkFields(b *testing.B) {
	ctx := crumbs.With(context.Background(), "request_id", "req", "user_id", "user", "region", "india")
	ctx = crumbs.With(ctx, "order_id", "o1")
	b.ReportAllocs()
	for b.Loop() {
		_ = crumbs.Fields(ctx)
	}
}

func BenchmarkWrap(b *testing.B) {
	ctx := crumbs.With(context.Background(), "request_id", "req", "order_id", "o1")
	err := errors.New("connection reset")
	b.ReportAllocs()
	for b.Loop() {
		_ = crumbs.Wrap(ctx, err, "saving order", "table", "orders")
	}
}

func BenchmarkDebugDisabled(b *testing.B) {
	crumbs.SetLogger(slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
	b.Cleanup(func() { crumbs.SetLogger(nil) })
	ctx := crumbs.With(context.Background(), "request_id", "req", "user_id", "user")
	b.ReportAllocs()
	for b.Loop() {
		crumbs.Debug(ctx, "skipped")
	}
}

func BenchmarkInfo(b *testing.B) {
	crumbs.SetLogger(slog.New(slog.NewJSONHandler(io.Discard, nil)))
	b.Cleanup(func() { crumbs.SetLogger(nil) })
	ctx := crumbs.With(context.Background(), "request_id", "req", "user_id", "user")
	b.ReportAllocs()
	for b.Loop() {
		crumbs.Info(ctx, "Order created", "status", "success")
	}
}

func BenchmarkCount(b *testing.B) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	crumbs.SetMeterProvider(provider)
	b.Cleanup(func() {
		crumbs.SetMeterProvider(nil)
		_ = provider.Shutdown(context.Background())
	})
	ctx := crumbs.With(context.Background(),
		"request_id", "req",
		crumbs.Label("region", "india"),
	)
	b.ReportAllocs()
	for b.Loop() {
		crumbs.Count(ctx, "orders.created", 1, "status", "success")
	}
}

func BenchmarkCountParallelExplicit(b *testing.B) {
	provider := sdkmetric.NewMeterProvider()
	crumbs.SetMeterProvider(provider)
	b.Cleanup(func() {
		crumbs.SetMeterProvider(nil)
		_ = provider.Shutdown(context.Background())
	})
	ctx := context.Background()
	crumbs.Count(ctx, "orders.created", 1)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			crumbs.Count(ctx, "orders.created", 1)
		}
	})
}

func BenchmarkCountParallel(b *testing.B) {
	crumbs.SetMeterProvider(nil)
	ctx := context.Background()
	crumbs.Count(ctx, "orders.created", 1)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			crumbs.Count(ctx, "orders.created", 1)
		}
	})
}

func BenchmarkRun(b *testing.B) {
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	tracer := sdktrace.NewTracerProvider()
	crumbs.SetMeterProvider(meter)
	crumbs.SetTracerProvider(tracer)
	b.Cleanup(func() {
		crumbs.SetMeterProvider(nil)
		crumbs.SetTracerProvider(nil)
		_ = meter.Shutdown(context.Background())
		_ = tracer.Shutdown(context.Background())
	})
	ctx := crumbs.With(context.Background(), "request_id", "req", crumbs.Label("region", "india"))
	b.ReportAllocs()
	for b.Loop() {
		_ = crumbs.Run(ctx, "order.create", func(context.Context) error { return nil })
	}
}
