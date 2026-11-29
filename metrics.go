package crumbs

import (
	"context"
	"math"
	"reflect"
	"sync"
	"sync/atomic"
	"unsafe"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	metricOperationCalls    = "crumbs.operation.calls"
	metricOperationDuration = "crumbs.operation.duration"
)

type instrumentKind uint8

const (
	kindCounter instrumentKind = iota
	kindGauge
	kindHistogram
)

type cachedInstrument struct {
	kind instrumentKind
	inst any
}

// absent marks an instrument that could not be created. Later recordings of
// that name and kind are ignored. The first successful definition wins.
type absent struct{}

// meterGeneration is the instrument cache for one meter provider.
// Replacing the provider stores a new generation and drops the previous one.
type meterGeneration struct {
	id    providerIdentity
	meter metric.Meter
	mu    sync.Mutex
	items sync.Map
}

type meterCache struct {
	mu      sync.Mutex
	current atomic.Pointer[meterGeneration]
}

// providerIdentity is the interface header of a MeterProvider.
// Comparing it does not reflect and does not panic on an uncomparable provider.
type providerIdentity struct {
	typ  uintptr
	data uintptr
}

var instruments meterCache

func identityOf(p metric.MeterProvider) providerIdentity {
	if p == nil {
		return providerIdentity{}
	}
	// The two words are the concrete type pointer and the data pointer.
	type iface struct {
		typ  uintptr
		data uintptr
	}
	w := (*iface)(unsafe.Pointer(&p)) //nolint:gosec // interface header, compared and not dereferenced
	return providerIdentity{typ: w.typ, data: w.data}
}

// Count adds value to an integer counter. Only label attributes are recorded:
// labels already on ctx, plus args. Plain pairs in args are labels. Fields are
// not metric dimensions, including request, trace, and user ids carried as
// ordinary context.
//
// Names and label values must be bounded. Only strings, booleans, and numbers
// are accepted as label values; other Go values are omitted. A negative value
// is ignored because a counter is monotonic. An empty name is ignored. The
// first instrument created for a name wins; a later counter, gauge, or
// histogram with that name is ignored.
func Count(ctx context.Context, name string, value int64, args ...any) {
	if name == "" || value < 0 {
		return
	}
	ctx = background(ctx)
	counter, ok := loadCounter(name)
	if !ok || !counter.Enabled(ctx) {
		return
	}
	if kvs := metricKVs(ctx, args); len(kvs) == 0 {
		counter.Add(ctx, value)
	} else {
		counter.Add(ctx, value, metric.WithAttributes(kvs...))
	}
}

// Gauge records an absolute value. Label rules match [Count]. Non-finite
// values are ignored.
func Gauge(ctx context.Context, name string, value float64, args ...any) {
	if name == "" || !finite(value) {
		return
	}
	ctx = background(ctx)
	gauge, ok := loadGauge(name)
	if !ok || !gauge.Enabled(ctx) {
		return
	}
	if kvs := metricKVs(ctx, args); len(kvs) == 0 {
		gauge.Record(ctx, value)
	} else {
		gauge.Record(ctx, value, metric.WithAttributes(kvs...))
	}
}

// Observe records a histogram sample. Label rules match [Count]. Non-finite
// values are ignored. The reserved name crumbs.operation.duration uses
// second-scale buckets and is recorded in seconds.
func Observe(ctx context.Context, name string, value float64, args ...any) {
	recordHistogram(ctx, name, value, args)
}

func recordHistogram(ctx context.Context, name string, value float64, args []any) {
	if name == "" || !finite(value) {
		return
	}
	ctx = background(ctx)
	histogram, ok := loadHistogram(name)
	if !ok || !histogram.Enabled(ctx) {
		return
	}
	if kvs := metricKVs(ctx, args); len(kvs) == 0 {
		histogram.Record(ctx, value)
	} else {
		histogram.Record(ctx, value, metric.WithAttributes(kvs...))
	}
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func metricKVs(ctx context.Context, args []any) []attribute.KeyValue {
	merged := overlay(collect(ctx), parseAttrs(args, PolicyLabel))
	return keyValues(merged, true)
}

func loadCounter(name string) (metric.Int64Counter, bool) {
	inst, ok := instruments.load(kindCounter, name)
	if !ok {
		return nil, false
	}
	counter, ok := inst.(metric.Int64Counter)
	return counter, ok
}

func loadGauge(name string) (metric.Float64Gauge, bool) {
	inst, ok := instruments.load(kindGauge, name)
	if !ok {
		return nil, false
	}
	gauge, ok := inst.(metric.Float64Gauge)
	return gauge, ok
}

func loadHistogram(name string) (metric.Float64Histogram, bool) {
	inst, ok := instruments.load(kindHistogram, name)
	if !ok {
		return nil, false
	}
	histogram, ok := inst.(metric.Float64Histogram)
	return histogram, ok
}

func (c *meterCache) load(kind instrumentKind, name string) (any, bool) {
	provider := meterProvider()
	id := identityOf(provider)
	gen := c.current.Load()
	if gen == nil || gen.id != id {
		gen = c.rotate(provider, id)
	}
	if cached, ok := gen.items.Load(name); ok {
		return instrumentFrom(cached.(cachedInstrument), kind)
	}
	return gen.create(kind, name)
}

func (c *meterCache) rotate(provider metric.MeterProvider, id providerIdentity) *meterGeneration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen := c.current.Load(); gen != nil && gen.id == id {
		return gen
	}
	next := &meterGeneration{
		id:    id,
		meter: provider.Meter(instrumentationName),
	}
	c.current.Store(next)
	return next
}

func (g *meterGeneration) create(kind instrumentKind, name string) (any, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if cached, ok := g.items.Load(name); ok {
		return instrumentFrom(cached.(cachedInstrument), kind)
	}
	inst, err := createInstrument(g.meter, kind, name)
	stored := cachedInstrument{kind: kind, inst: inst}
	if err != nil || inst == nil {
		stored = cachedInstrument{kind: kind, inst: absent{}}
		g.items.Store(name, stored)
		return nil, false
	}
	g.items.Store(name, stored)
	return inst, true
}

func instrumentFrom(cached cachedInstrument, kind instrumentKind) (any, bool) {
	if _, missing := cached.inst.(absent); missing || cached.kind != kind {
		return nil, false
	}
	return cached.inst, true
}

func createInstrument(meter metric.Meter, kind instrumentKind, name string) (any, error) {
	switch kind {
	case kindCounter:
		if name == metricOperationCalls {
			return meter.Int64Counter(name,
				metric.WithUnit("{call}"),
				metric.WithDescription("Number of completed Crumbs operations"),
			)
		}
		return meter.Int64Counter(name, metric.WithUnit("{count}"))
	case kindGauge:
		return meter.Float64Gauge(name, metric.WithUnit("1"))
	case kindHistogram:
		if name == metricOperationDuration {
			return meter.Float64Histogram(name,
				metric.WithUnit("s"),
				metric.WithDescription("Elapsed time of completed Crumbs operations"),
				metric.WithExplicitBucketBoundaries(operationBuckets...),
			)
		}
		return meter.Float64Histogram(name, metric.WithUnit("1"))
	default:
		return nil, errUnknownInstrument
	}
}

func sameProvider(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	va := reflect.ValueOf(a)
	vb := reflect.ValueOf(b)
	if !va.IsValid() || !vb.IsValid() || va.Type() != vb.Type() {
		return false
	}
	switch va.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.UnsafePointer:
		if va.IsNil() || vb.IsNil() {
			return va.IsNil() && vb.IsNil()
		}
		return va.Pointer() == vb.Pointer()
	default:
		if !va.Comparable() || !vb.Comparable() {
			return false
		}
		return a == b
	}
}
