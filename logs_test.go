package crumbs_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/sri-shubham/crumbs"
	"go.opentelemetry.io/otel/trace"
)

func slogLevelInfo() slog.Level { return slog.LevelInfo }

func TestLogsIncludeContextAndEventAttributes(t *testing.T) {
	buf := logBuffer(t, slog.LevelDebug)
	ctx := crumbs.With(context.Background(),
		"order_id", "o1",
		crumbs.Label("region", "india"),
	)
	crumbs.Info(ctx, "Order created", "status", "success", "order_id", "override")

	logs := decodeLogs(t, buf)
	if len(logs) != 1 {
		t.Fatalf("logs = %v", logs)
	}
	rec := logs[0]
	if rec["msg"] != "Order created" || rec["region"] != "india" || rec["status"] != "success" {
		t.Fatalf("record = %v", rec)
	}
	if rec["order_id"] != "override" {
		t.Fatalf("event attribute did not win: %v", rec["order_id"])
	}
}

func TestDisabledLogSkipsWork(t *testing.T) {
	handler := &countingHandler{}
	installLogger(t, slog.New(handler))
	ctx := crumbs.With(context.Background(), "order_id", "o1")
	crumbs.Debug(ctx, "quiet", "status", "skipped")
	if handler.calls != 0 {
		t.Fatalf("handler calls = %d", handler.calls)
	}

	allocs := testing.AllocsPerRun(200, func() {
		crumbs.Debug(ctx, "quiet")
	})
	if allocs != 0 {
		t.Fatalf("disabled Debug allocated %v times", allocs)
	}
}

func TestLogCorrelatesTrace(t *testing.T) {
	buf := logBuffer(t, slog.LevelInfo)
	recorder := setupTracer(t)
	ctx, finish := crumbs.Start(context.Background(), "order.create")
	crumbs.Info(ctx, "inside")
	finish(nil)

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("spans = %d", len(spans))
	}
	sc := spans[0].SpanContext()
	logs := decodeLogs(t, buf)
	if len(logs) != 1 {
		t.Fatalf("logs = %v", logs)
	}
	if logs[0]["trace_id"] != sc.TraceID().String() || logs[0]["span_id"] != sc.SpanID().String() {
		t.Fatalf("correlation = %v, span = %s %s", logs[0], sc.TraceID(), sc.SpanID())
	}
}

func TestReportIncludesBreadcrumbsOnce(t *testing.T) {
	buf := logBuffer(t, slog.LevelInfo)
	ctx := crumbs.With(context.Background(), "order_id", "o1")
	err := crumbs.Wrap(ctx, errors.New("connection reset"), "creating order", "table", "orders")
	crumbs.Report(ctx, err)
	crumbs.Report(ctx, nil)

	logs := decodeLogs(t, buf)
	if len(logs) != 1 {
		t.Fatalf("logs = %d %s", len(logs), buf.String())
	}
	group, _ := logs[0]["error"].(map[string]any)
	if group["cause"] != "connection reset" {
		t.Fatalf("error group = %v", group)
	}
	bcs, _ := group["breadcrumbs"].(map[string]any)
	first, _ := bcs["0"].(map[string]any)
	if first["message"] != "creating order" || first["table"] != "orders" || first["order_id"] != "o1" {
		t.Fatalf("breadcrumb = %v", first)
	}
}

func TestPlainErrorLogValue(t *testing.T) {
	buf := logBuffer(t, slog.LevelError)
	crumbs.Error(context.Background(), "failed", "error", errors.New("db"))
	logs := decodeLogs(t, buf)
	if len(logs) != 1 || logs[0]["error"] != "db" {
		t.Fatalf("logs = %v", logs)
	}
}

func TestTraceIDsDoNotAppearWithoutSpan(t *testing.T) {
	buf := logBuffer(t, slog.LevelInfo)
	crumbs.Info(context.Background(), "plain")
	logs := decodeLogs(t, buf)
	if _, ok := logs[0]["trace_id"]; ok {
		t.Fatalf("unexpected trace id %v", logs[0]["trace_id"])
	}
	if trace.SpanContextFromContext(context.Background()).IsValid() {
		t.Fatal("background context has a span")
	}
}
