package crumbs_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/sri-shubham/crumbs"
)

func TestErrorChain(t *testing.T) {
	ctx := crumbs.With(context.Background(), "request_id", "req-1")
	base := errors.New("connection reset")
	repo := crumbs.Wrap(ctx, base, "inserting record", "table", "orders")
	service := crumbs.Wrap(ctx, repo, "creating order")

	if !errors.Is(service, base) {
		t.Fatal("errors.Is lost the cause")
	}
	var ce *crumbs.ContextError
	if !errors.As(service, &ce) || ce.Message() != "creating order" {
		t.Fatalf("errors.As = %v", ce)
	}
	if errors.Unwrap(service) != repo {
		t.Fatal("unwrap did not return the wrapped error")
	}
	if service.Error() != "creating order: inserting record: connection reset" {
		t.Fatalf("Error() = %q", service.Error())
	}
	if crumbs.Wrap(ctx, nil, "ignored") != nil {
		t.Fatal("wrapping nil did not return nil")
	}

	bcs := crumbs.Breadcrumbs(fmt.Errorf("boundary: %w", service))
	if len(bcs) != 2 {
		t.Fatalf("breadcrumbs = %+v", bcs)
	}
	if bcs[0].Message != "creating order" || bcs[1].Message != "inserting record" {
		t.Fatalf("messages = %q %q", bcs[0].Message, bcs[1].Message)
	}
	if attr(t, bcs[1].Attrs, "table") != "orders" || attr(t, bcs[1].Attrs, "request_id") != "req-1" {
		t.Fatalf("inner attrs = %+v", bcs[1].Attrs)
	}

	_ = crumbs.With(ctx, "after", "1")
	if _, ok := field(bcs[0].Attrs, "after"); ok {
		t.Fatal("later context mutated the error")
	}

	bcs[1].Attrs[0] = crumbs.Field("table", "mutated")
	again := crumbs.Breadcrumbs(service)
	if attr(t, again[1].Attrs, "table") != "orders" {
		t.Fatal("breadcrumb attrs aliased the error")
	}
}

func TestJoinedErrors(t *testing.T) {
	a := errors.New("a")
	b := errors.New("b")
	err := crumbs.Wrap(context.Background(), errors.Join(a, b), "joining")
	if !errors.Is(err, a) || !errors.Is(err, b) {
		t.Fatal("joined causes were not preserved")
	}
	bcs := crumbs.Breadcrumbs(err)
	if len(bcs) != 1 || bcs[0].Message != "joining" {
		t.Fatalf("breadcrumbs = %+v", bcs)
	}
}

func TestWrapDoesNotMutateOrLog(t *testing.T) {
	buf := logBuffer(t, slogLevelInfo())
	ctx := crumbs.With(context.Background(), "k", "original")
	base := crumbs.New(ctx, "base")
	wrapped := crumbs.Wrap(ctx, base, "wrap", "k", "local")
	if buf.Len() != 0 {
		t.Fatalf("wrap logged %s", buf.String())
	}
	var original *crumbs.ContextError
	if !errors.As(base, &original) || attr(t, original.Attrs(), "k") != "original" {
		t.Fatal("original error changed")
	}
	var top *crumbs.ContextError
	if !errors.As(wrapped, &top) || attr(t, top.Attrs(), "k") != "local" {
		t.Fatalf("local attribute = %+v", top.Attrs())
	}
}

func TestBreadcrumbsStopOnCycles(t *testing.T) {
	err := cycleError{}
	if crumbs.Breadcrumbs(err) != nil {
		t.Fatal("non-crumbs cycle produced breadcrumbs")
	}
}

func TestBreadcrumbsUnhashableError(t *testing.T) {
	buf := logBuffer(t, slog.LevelInfo)
	ctx := context.Background()
	sliceErr := holder{v: []int{1, 2}}
	mapErr := holder{v: map[string]int{"a": 1}}
	wrapped := crumbs.Wrap(ctx, sliceErr, "saving", "table", "orders")
	joined := errors.Join(wrapped, mapErr)

	bcs := crumbs.Breadcrumbs(joined)
	if len(bcs) != 1 || bcs[0].Message != "saving" {
		t.Fatalf("breadcrumbs = %+v", bcs)
	}
	crumbs.Report(ctx, joined)
	logs := decodeLogs(t, buf)
	if len(logs) != 1 {
		t.Fatalf("logs = %v", logs)
	}

	cycle := ifaceCycle{v: []int{1}}
	if n := len(crumbs.Breadcrumbs(cycle)); n != 0 {
		t.Fatalf("cycle breadcrumbs = %d", n)
	}
}

type holder struct{ v any }

func (holder) Error() string { return "holder" }

type ifaceCycle struct{ v any }

func (ifaceCycle) Error() string   { return "cycle" }
func (e ifaceCycle) Unwrap() error { return e }

type cycleError struct{}

func (cycleError) Error() string   { return "cycle" }
func (e cycleError) Unwrap() error { return e }

func attr(t *testing.T, attrs []crumbs.Attr, key string) any {
	t.Helper()
	v, ok := field(attrs, key)
	if !ok {
		t.Fatalf("missing %s in %+v", key, attrs)
	}
	return v
}

func field(attrs []crumbs.Attr, key string) (any, bool) {
	for _, a := range attrs {
		if a.Key() == key {
			return a.Value(), true
		}
	}
	return nil, false
}
