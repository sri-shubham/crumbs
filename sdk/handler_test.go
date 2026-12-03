package sdk

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"
)

func TestFanoutSkipsNilAndDisabledHandlers(t *testing.T) {
	disabled := slog.NewTextHandler(nilWriter{}, &slog.HandlerOptions{Level: slog.LevelError + 1})
	f := fanout{handlers: []slog.Handler{nil, disabled}}
	if f.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("disabled fanout was enabled")
	}
	if err := f.Handle(context.Background(), slog.NewRecord(time.Time{}, slog.LevelInfo, "quiet", 0)); err != nil {
		t.Fatal(err)
	}
	if f.WithAttrs([]slog.Attr{slog.String("k", "v")}) == nil {
		t.Fatal("nil attrs handler")
	}
	if f.WithGroup("app") == nil {
		t.Fatal("nil group handler")
	}
}

func TestFanoutReturnsFirstHandleError(t *testing.T) {
	f := fanout{handlers: []slog.Handler{errHandler{err: errors.New("write")}, errHandler{}}}
	err := f.Handle(context.Background(), slog.NewRecord(time.Time{}, slog.LevelInfo, "hello", 0))
	if err == nil || err.Error() != "write" {
		t.Fatalf("err = %v", err)
	}
}

type nilWriter struct{}

func (nilWriter) Write(p []byte) (int, error) { return len(p), nil }

type errHandler struct{ err error }

func (errHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h errHandler) Handle(context.Context, slog.Record) error {
	return h.err
}
func (h errHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h errHandler) WithGroup(string) slog.Handler      { return h }
