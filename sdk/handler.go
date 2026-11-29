package sdk

import (
	"context"
	"log/slog"
)

// fanout delivers one record to several slog handlers. Each handler receives
// its own clone.
type fanout struct {
	handlers []slog.Handler
}

// bridged is the logger installed when Init owns a log exporter.
// base is the application handler, kept so a later Init does not wrap the
// bridge a second time.
type bridged struct {
	fanout
	base slog.Handler
}

func (f fanout) Enabled(ctx context.Context, level slog.Level) bool {
	for _, handler := range f.handlers {
		if handler != nil && handler.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (f fanout) Handle(ctx context.Context, record slog.Record) error {
	var err error
	for _, handler := range f.handlers {
		if handler == nil || !handler.Enabled(ctx, record.Level) {
			continue
		}
		if handleErr := handler.Handle(ctx, record.Clone()); handleErr != nil && err == nil {
			err = handleErr
		}
	}
	return err
}

func (f fanout) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := make([]slog.Handler, len(f.handlers))
	for i, handler := range f.handlers {
		if handler != nil {
			next[i] = handler.WithAttrs(attrs)
		}
	}
	return fanout{handlers: next}
}

func (f fanout) WithGroup(name string) slog.Handler {
	next := make([]slog.Handler, len(f.handlers))
	for i, handler := range f.handlers {
		if handler != nil {
			next[i] = handler.WithGroup(name)
		}
	}
	return fanout{handlers: next}
}
