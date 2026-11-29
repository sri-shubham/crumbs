package crumbs_test

import (
	"bytes"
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

func TestInfoFollowsSlogSetDefault(t *testing.T) {
	previous := slog.Default()
	t.Cleanup(func() {
		slog.SetDefault(previous)
		crumbs.SetLogger(nil)
	})
	crumbs.SetLogger(nil)

	var first bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&first, nil)))
	ctx := crumbs.With(context.Background(), "order_id", "o1")
	crumbs.Info(ctx, "hello", "k", "v")

	var second bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&second, nil)))
	crumbs.Info(ctx, "again", "k", "v")

	logs := decodeLogs(t, &first)
	if len(logs) != 1 || logs[0]["msg"] != "hello" || logs[0]["order_id"] != "o1" || logs[0]["k"] != "v" {
		t.Fatalf("attributes were not logged as structured fields: %s", first.String())
	}
	if bytes.Contains(first.Bytes(), []byte("order_id=o1")) {
		t.Fatalf("attributes were flattened into the message: %s", first.String())
	}
	again := decodeLogs(t, &second)
	if len(again) != 1 || again[0]["msg"] != "again" || again[0]["order_id"] != "o1" {
		t.Fatalf("second default = %s", second.String())
	}
	if bytes.Contains(first.Bytes(), []byte(`"msg":"again"`)) {
		t.Fatal("later default did not replace the first logger")
	}
}

func TestExplicitLoggerOutranksDefault(t *testing.T) {
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	var explicit bytes.Buffer
	installLogger(t, slog.New(slog.NewJSONHandler(&explicit, nil)))
	var fallback bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&fallback, nil)))

	crumbs.SetMeterProvider(nil)
	crumbs.SetTracerProvider(nil)
	if crumbs.Logger() == nil {
		t.Fatal("provider updates cleared the explicit logger")
	}
	crumbs.Info(context.Background(), "kept", "order_id", "o1")
	if !bytes.Contains(explicit.Bytes(), []byte(`"msg":"kept"`)) || !bytes.Contains(explicit.Bytes(), []byte(`"order_id":"o1"`)) {
		t.Fatalf("explicit = %s", explicit.String())
	}
	if fallback.Len() != 0 {
		t.Fatalf("default logger received the record: %s", fallback.String())
	}

	crumbs.SetLogger(nil)
	crumbs.Info(context.Background(), "reset", "order_id", "o1")
	reset := decodeLogs(t, &fallback)
	if len(reset) != 1 || reset[0]["msg"] != "reset" || reset[0]["order_id"] != "o1" {
		t.Fatalf("reset = %s", fallback.String())
	}
	if bytes.Contains(explicit.Bytes(), []byte(`"msg":"reset"`)) {
		t.Fatal("reset logger still wrote to the explicit handler")
	}
}
