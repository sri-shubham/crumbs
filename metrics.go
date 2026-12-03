package crumbs

import (
	"context"
	"math"
	"reflect"
	"sync"
	"sync/atomic"

	"go.opentelemetry.io/otel"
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

// meterGeneration is the instrument cache for one meter configuration.
// The provider field keeps a strong reference to that provider. Replacing the
// configuration stores a new generation and drops the previous one, so an
// obsolete provider is retained only while a recording that already selected
// it is still running.
//
// A recording uses the generation it observed. A rotation that has not yet
// taken the lock re-reads the configuration and must not publish an older one.
type meterGeneration struct {
	epoch    uint64
	provider metric.MeterProvider
	meter    metric.Meter
	mu       sync.Mutex
	items    sync.Map
}

type meterCache struct {
	mu      sync.Mutex
	current atomic.Pointer[meterGeneration]
}

var instruments meterCache

// beforeRotate, when set, runs before a cache rotation takes its lock.
// Tests use it to overlap a provider change with an in-flight rotation.
var beforeRotate func()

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
	s := loadState()
	gen := c.current.Load()
	if gen == nil || !gen.matches(s) {
		gen = c.rotate()
	}
	if cached, ok := gen.items.Load(name); ok {
		return instrumentFrom(cached.(cachedInstrument), kind)
	}
	return gen.create(kind, name)
}

func (g *meterGeneration) matches(s *runtimeState) bool {
	if g.epoch != s.meterEpoch {
		return false
	}
	if s.meter != nil {
		return true
	}
	return sameGlobalProvider(g.provider, otel.GetMeterProvider())
}

func (c *meterCache) rotate() *meterGeneration {
	if beforeRotate != nil {
		beforeRotate()
	}
	return c.finishRotate()
}

func (c *meterCache) finishRotate() *meterGeneration {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Re-read after the lock. A caller that observed an older provider must
	// not publish that generation once a newer configuration is visible.
	s := loadState()
	if gen := c.current.Load(); gen != nil && gen.matches(s) {
		return gen
	}
	provider := s.meter
	if provider == nil {
		provider = otel.GetMeterProvider()
	}
	next := &meterGeneration{
		epoch:    s.meterEpoch,
		provider: provider,
		meter:    provider.Meter(instrumentationName),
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

// sameGlobalProvider reports whether two global meter providers are the same
// value. Explicit providers are identified by meterEpoch instead, so this is
// not used on that path. A non-comparable provider does not panic; it is
// treated as a different provider and the cache is rebuilt.
func sameGlobalProvider(a, b metric.MeterProvider) bool {
	if a == nil || b == nil {
		return false
	}
	va := reflect.ValueOf(a)
	vb := reflect.ValueOf(b)
	if !va.IsValid() || !vb.IsValid() || va.Type() != vb.Type() {
		return false
	}
	if va.Kind() == reflect.Pointer {
		if va.IsNil() || vb.IsNil() {
			return va.IsNil() && vb.IsNil()
		}
		return va.Pointer() == vb.Pointer()
	}
	if !va.Comparable() || !vb.Comparable() {
		return false
	}
	return any(a) == any(b)
}
