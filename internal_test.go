package crumbs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

func TestUnexportedAttributePaths(t *testing.T) {
	if got := Policy(9).String(); got != "invalid" {
		t.Fatalf("policy = %s", got)
	}
	if got := Field("order_id", "o1").String(); got == "" {
		t.Fatal("empty attr string")
	}

	if _, ok := normalizeAttr(Attr{}); ok {
		t.Fatal("empty key was accepted")
	}
	got, ok := normalizeAttr(Attr{key: "k", value: 1, policy: Policy(9)})
	if !ok || got.policy != PolicyField {
		t.Fatalf("invalid policy = %+v ok=%v", got, ok)
	}

	if keyValues(nil, false) != nil {
		t.Fatal("empty attrs produced values")
	}
	attrs := []Attr{
		{key: ""},
		Label("s", "str"),
		Label("b", true),
		Label("i", 1),
		Label("i8", int8(8)),
		Label("i16", int16(16)),
		Label("i32", int32(32)),
		Label("i64", int64(64)),
		Label("u", uint(1)),
		Label("u8", uint8(8)),
		Label("u16", uint16(16)),
		Label("u32", uint32(32)),
		Label("u64", uint64(64)),
		Label("big", uint64(math.MaxUint64)),
		Label("f32", float32(1.5)),
		Label("f64", 2.5),
		Label("skip", map[string]int{"a": 1}),
		Field("bytes", []byte("hi")),
		Field("other", struct{ N int }{3}),
	}
	if len(keyValues(attrs, false)) == 0 || len(keyValues(attrs, true)) == 0 {
		t.Fatal("conversion dropped every attribute")
	}
	if stringify("x") != "x" || stringify([]byte("ab")) != "ab" || stringify(1) != "1" {
		t.Fatal("stringify mismatch")
	}
	if collect(nil) != nil { //nolint:staticcheck // nil context is part of the collect contract
		t.Fatal("nil context produced attributes")
	}
	stored := context.WithValue(context.Background(), bagKey{}, &bag{
		attrs: []Attr{{key: ""}, {key: "a", value: 1}, {key: "a", value: 2}},
	})
	collected := collect(stored)
	if len(collected) != 1 || collected[0].value != 2 {
		t.Fatalf("collect = %+v", collected)
	}

	if n := len(overlay(nil, []Attr{{key: ""}})); n != 0 {
		t.Fatalf("empty key survived overlay: %d", n)
	}
}

func TestSameProviderCases(t *testing.T) {
	if identityOf(nil) != (providerIdentity{}) {
		t.Fatal("nil provider identity")
	}
	if !sameProvider(nil, nil) || sameProvider(nil, "x") || sameProvider("x", nil) {
		t.Fatal("nil comparison")
	}
	if !sameProvider(1, 1) || sameProvider(1, 2) {
		t.Fatal("comparable values")
	}
	if sameProvider("left", 1) {
		t.Fatal("different types compared equal")
	}
	left := &struct{ n int }{1}
	right := &struct{ n int }{1}
	if !sameProvider(left, left) || sameProvider(left, right) {
		t.Fatal("pointer identity")
	}
	var nilPtr *struct{}
	if !sameProvider(nilPtr, nilPtr) || sameProvider(nilPtr, left) {
		t.Fatal("nil pointer comparison")
	}
	if sameProvider(map[string]int{"a": 1}, map[string]int{"a": 1}) {
		t.Fatal("distinct maps compared equal")
	}
	ch := make(chan int)
	if !sameProvider(ch, ch) {
		t.Fatal("channel identity")
	}
	type incomparable struct{ xs []int }
	leftInc := incomparable{xs: []int{1}}
	rightInc := incomparable{xs: []int{1}}
	if len(leftInc.xs) != len(rightInc.xs) || sameProvider(leftInc, rightInc) {
		t.Fatal("incomparable values compared equal")
	}
	type boxed struct{ v any }
	func() {
		defer func() {
			if recover() != nil {
				t.Fatal("sameProvider panicked on an interface holding a slice")
			}
		}()
		if sameProvider(boxed{v: []int{1}}, boxed{v: map[string]int{"a": 1}}) {
			t.Fatal("uncomparable interface values compared equal")
		}
	}()
}

func TestErrorWalkEdges(t *testing.T) {
	var ce *ContextError
	if ce.Error() != "" || ce.Unwrap() != nil || ce.Message() != "" || ce.Attrs() != nil {
		t.Fatal("nil ContextError accessors")
	}
	if ce.LogValue().Kind().String() == "" {
		t.Fatal("nil LogValue")
	}
	if (errorValue{}).LogValue().Kind().String() == "" {
		t.Fatal("nil error value")
	}

	if Breadcrumbs(nil) != nil {
		t.Fatal("nil breadcrumbs")
	}
	empty := &ContextError{cause: errors.New("root")}
	if empty.Error() != "root" {
		t.Fatalf("empty message = %q", empty.Error())
	}

	joined := errors.Join(errors.New("a"), errors.New("b"))
	if rootCause(joined) == nil || rootCause(joined).Error() == "" {
		t.Fatal("join cause was dropped")
	}
	if rootCause(&ContextError{}) != nil {
		t.Fatal("error with no cause returned a root")
	}
	if rootCause(stopErr{}) != (stopErr{}) {
		t.Fatal("terminal unwrap was not returned")
	}
	if rootCause(cycleErr{}) != nil {
		t.Fatal("comparable cycle did not stop")
	}

	err := error(loopNC{})
	for i := 0; i < maxErrorDepth+2; i++ {
		err = &ContextError{msg: "layer", cause: err}
	}
	if n := len(Breadcrumbs(err)); n != maxErrorDepth+1 {
		t.Fatalf("breadcrumbs = %d", n)
	}
	if rootCause(err) != nil {
		t.Fatal("deep chain should stop before the incomparable cycle")
	}
	if rootCause(loopNC{}) != nil {
		t.Fatal("incomparable cycle did not stop")
	}

	if itoa(0) != "0" || itoa(12) != "12" {
		t.Fatal("itoa")
	}
}

type cycleErr struct{}

func (cycleErr) Error() string   { return "cycle" }
func (c cycleErr) Unwrap() error { return c }

type stopErr struct{}

func (stopErr) Error() string { return "stop" }
func (stopErr) Unwrap() error { return nil }

type loopNC struct{ xs []int }

func (loopNC) Error() string { return "loop" }
func (e loopNC) Unwrap() error {
	_ = e.xs
	return e
}

func TestStateAndInstrumentEdges(t *testing.T) {
	if background(nil) == nil { //nolint:staticcheck // nil context is part of the background contract
		t.Fatal("nil context was not replaced")
	}

	stateMu.Lock()
	previous := state.Load()
	state.Store(nil)
	if loaded := loadState(); loaded == nil || loaded.logger != nil {
		state.Store(previous)
		stateMu.Unlock()
		t.Fatal("nil state resolved to a captured logger")
	}
	state.Store(&runtimeState{})
	stateMu.Unlock()
	previousDefault := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(previousDefault) })
	Info(context.Background(), "fallback logger")

	updateState(func(s *runtimeState) { s.logger = nil })
	if loadState().logger != nil {
		t.Fatal("nil logger was replaced with a snapshot")
	}
	SetMeterProvider(nil)
	if loadState().logger != nil {
		t.Fatal("meter update captured the default logger")
	}
	SetLogger(nil)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	SetMeterProvider(provider)
	t.Cleanup(func() {
		SetMeterProvider(nil)
		_ = provider.Shutdown(context.Background())
	})

	if _, err := createInstrument(provider.Meter("test"), instrumentKind(99), "nope"); err == nil {
		t.Fatal("unknown instrument kind was accepted")
	}

	ctx := context.Background()
	Count(ctx, "not a valid name", 1)
	Count(ctx, "not a valid name", 1)
	Gauge(ctx, "", 1)
	Gauge(ctx, "queue.depth", math.NaN())
	Gauge(ctx, "queue.depth", math.Inf(1))
	Gauge(nil, "queue.depth", 1) //nolint:staticcheck // nil context is part of the Gauge contract
	Observe(ctx, "", 1)
	Observe(ctx, "order.duration.custom", math.NaN())
	Observe(nil, "order.duration.custom", 1) //nolint:staticcheck // nil context is part of the Observe contract
	Observe(ctx, "not a valid name", 1)
	Observe(ctx, "not a valid name", 1)
}
