package crumbs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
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

func TestGlobalProviderIdentity(t *testing.T) {
	previous := otel.GetMeterProvider()
	t.Cleanup(func() {
		otel.SetMeterProvider(previous)
		SetMeterProvider(nil)
	})

	SetMeterProvider(nil)
	state := loadState()
	cached := &meterGeneration{epoch: state.meterEpoch, provider: nil}
	if cached.matches(state) {
		t.Fatal("a nil provider matched the global provider")
	}

	real := sdkmetric.NewMeterProvider()
	t.Cleanup(func() { _ = real.Shutdown(context.Background()) })
	otel.SetMeterProvider(real)
	SetMeterProvider(nil)
	state = loadState()
	cached = &meterGeneration{epoch: state.meterEpoch, provider: real}
	if !cached.matches(state) {
		t.Fatal("the active global provider was treated as a change")
	}
	var nilPointer *sdkmetric.MeterProvider
	otel.SetMeterProvider(nilPointer)
	if cached.matches(state) {
		t.Fatal("a nil pointer matched the previous provider")
	}
	otel.SetMeterProvider(previous)

	type wrapped struct{ metric.MeterProvider }
	first := wrapped{sdkmetric.NewMeterProvider()}
	second := wrapped{sdkmetric.NewMeterProvider()}
	t.Cleanup(func() {
		_ = first.MeterProvider.(*sdkmetric.MeterProvider).Shutdown(context.Background())
		_ = second.MeterProvider.(*sdkmetric.MeterProvider).Shutdown(context.Background())
	})
	otel.SetMeterProvider(first)
	SetMeterProvider(nil)
	Count(context.Background(), "orders.identity", 1)
	otel.SetMeterProvider(second)
	Count(context.Background(), "orders.identity", 1)
	otel.SetMeterProvider(real)
	Count(context.Background(), "orders.identity", 1)
}

func TestStaleRotationKeepsTheNewerProvider(t *testing.T) {
	ctx := context.Background()
	readerA := sdkmetric.NewManualReader()
	providerA := sdkmetric.NewMeterProvider(sdkmetric.WithReader(readerA))
	readerB := sdkmetric.NewManualReader()
	providerB := sdkmetric.NewMeterProvider(sdkmetric.WithReader(readerB))
	t.Cleanup(func() {
		beforeRotate = nil
		SetMeterProvider(nil)
		_ = providerA.Shutdown(context.Background())
		_ = providerB.Shutdown(context.Background())
	})

	SetMeterProvider(providerA)
	instruments.current.Store(nil)

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	beforeRotate = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}

	done := make(chan struct{})
	go func() {
		Count(ctx, "orders.stale", 1)
		close(done)
	}()
	<-entered

	SetMeterProvider(providerB)
	instruments.finishRotate()
	close(release)
	<-done

	if got := instruments.current.Load().provider; got != providerB {
		t.Fatalf("published provider = %T, want the newer provider", got)
	}
	Count(ctx, "orders.stale", 1)

	metricsA := readSum(t, readerA, "orders.stale")
	metricsB := readSum(t, readerB, "orders.stale")
	if metricsA != 0 || metricsB != 2 {
		t.Fatalf("stale generation published: A=%d B=%d", metricsA, metricsB)
	}
}

func readSum(t *testing.T, reader *sdkmetric.ManualReader, name string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	for _, m := range rm.ScopeMetrics {
		for _, metric := range m.Metrics {
			if metric.Name != name {
				continue
			}
			sum := metric.Data.(metricdata.Sum[int64])
			if len(sum.DataPoints) == 0 {
				return 0
			}
			return sum.DataPoints[0].Value
		}
	}
	return 0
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
