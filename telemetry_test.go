package crumbs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/sri-shubham/crumbs"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/exemplar"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func installLogger(t *testing.T, logger *slog.Logger) {
	t.Helper()
	crumbs.SetLogger(logger)
	t.Cleanup(func() { crumbs.SetLogger(nil) })
}

func logBuffer(t *testing.T, level slog.Level) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	installLogger(t, slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: level})))
	return &buf
}

func decodeLogs(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	raw := bytes.TrimSpace(buf.Bytes())
	if len(raw) == 0 {
		return nil
	}
	var out []map[string]any
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var rec map[string]any
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatalf("decode log %s: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

type countingHandler struct {
	calls int
}

func (h *countingHandler) Enabled(context.Context, slog.Level) bool { return false }
func (h *countingHandler) Handle(context.Context, slog.Record) error {
	h.calls++
	return nil
}
func (h *countingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *countingHandler) WithGroup(string) slog.Handler      { return h }

func setupMeter(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(reader),
		sdkmetric.WithExemplarFilter(exemplar.AlwaysOnFilter),
	)
	crumbs.SetMeterProvider(provider)
	t.Cleanup(func() {
		crumbs.SetMeterProvider(nil)
		_ = provider.Shutdown(context.Background())
	})
	return reader
}

func setupTracer(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(recorder),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	crumbs.SetTracerProvider(provider)
	t.Cleanup(func() {
		crumbs.SetTracerProvider(nil)
		_ = provider.Shutdown(context.Background())
	})
	return recorder
}

func collectMetrics(t *testing.T, reader *sdkmetric.ManualReader) []metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var out []metricdata.Metrics
	for _, sm := range rm.ScopeMetrics {
		if sm.Scope.Name != "github.com/sri-shubham/crumbs" && len(sm.Metrics) > 0 {
			t.Fatalf("scope = %s", sm.Scope.Name)
		}
		out = append(out, sm.Metrics...)
	}
	return out
}

func metricByName(t *testing.T, metrics []metricdata.Metrics, name string) metricdata.Metrics {
	t.Helper()
	for _, m := range metrics {
		if m.Name == name {
			return m
		}
	}
	t.Fatalf("metric %q not found", name)
	return metricdata.Metrics{}
}

func attrMap(set attribute.Set) map[string]string {
	out := make(map[string]string, set.Len())
	for _, kv := range set.ToSlice() {
		out[string(kv.Key)] = kv.Value.String()
	}
	return out
}
