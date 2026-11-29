package crumbs

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/trace"
)

// Debug writes a debug log that includes contextual attributes.
// The call does not read those attributes when debug logging is disabled.
func Debug(ctx context.Context, message string, args ...any) {
	log(ctx, slog.LevelDebug, message, args)
}

// Info writes an info log that includes contextual attributes.
func Info(ctx context.Context, message string, args ...any) {
	log(ctx, slog.LevelInfo, message, args)
}

// Warn writes a warning log that includes contextual attributes.
func Warn(ctx context.Context, message string, args ...any) {
	log(ctx, slog.LevelWarn, message, args)
}

// Error writes an error log that includes contextual attributes.
// An error value that carries Crumbs breadcrumbs is logged as a structured
// group. Plain key-value arguments are fields.
func Error(ctx context.Context, message string, args ...any) {
	log(ctx, slog.LevelError, message, args)
}

func log(ctx context.Context, level slog.Level, message string, args []any) {
	logger := loadState().logger
	if logger == nil {
		logger = slog.Default()
	}
	ctx = background(ctx)
	if !logger.Enabled(ctx, level) {
		return
	}
	logger.LogAttrs(ctx, level, message, logAttrs(ctx, args)...)
}

func logAttrs(ctx context.Context, args []any) []slog.Attr {
	merged := overlay(collect(ctx), parseAttrs(args, PolicyField))
	spanCtx := trace.SpanContextFromContext(ctx)
	correlated := spanCtx.IsValid()

	out := make([]slog.Attr, 0, len(merged)+2)
	for _, a := range merged {
		if correlated && (a.key == "trace_id" || a.key == "span_id") {
			continue
		}
		out = append(out, a.slogAttr())
	}
	if correlated {
		out = append(out,
			slog.String("trace_id", spanCtx.TraceID().String()),
			slog.String("span_id", spanCtx.SpanID().String()),
		)
	}
	return out
}

func (a Attr) slogAttr() slog.Attr {
	return slog.Any(a.key, normalizeLogValue(a.value))
}

func normalizeLogValue(v any) any {
	err, ok := v.(error)
	if !ok || err == nil {
		return v
	}
	if _, ok := err.(slog.LogValuer); ok {
		return err
	}
	if len(Breadcrumbs(err)) > 0 {
		return errorValue{err: err}
	}
	return err
}

type errorValue struct{ err error }

func (e errorValue) LogValue() slog.Value {
	return logValueForError(e.err)
}

func logValueForError(err error) slog.Value {
	if err == nil {
		return slog.GroupValue()
	}
	bcs := Breadcrumbs(err)
	attrs := make([]slog.Attr, 0, 3)
	attrs = append(attrs, slog.String("message", err.Error()))
	if cause := rootCause(err); cause != nil {
		attrs = append(attrs, slog.String("cause", cause.Error()))
	}
	if len(bcs) > 0 {
		attrs = append(attrs, slog.Any("breadcrumbs", breadcrumbsValue(bcs)))
	}
	return slog.GroupValue(attrs...)
}

func breadcrumbsValue(bcs []Breadcrumb) slog.Value {
	groups := make([]slog.Attr, 0, len(bcs))
	for i, bc := range bcs {
		body := make([]slog.Attr, 0, 1+len(bc.Attrs))
		body = append(body, slog.String("message", bc.Message))
		for _, a := range bc.Attrs {
			body = append(body, slog.Any(a.Key(), a.Value()))
		}
		groups = append(groups, slog.Any(itoa(i), slog.GroupValue(body...)))
	}
	return slog.GroupValue(groups...)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [16]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
