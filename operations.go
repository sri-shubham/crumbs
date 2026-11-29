package crumbs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// operationBuckets cover a few milliseconds through ten seconds.
var operationBuckets = []float64{
	0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10,
}

var errUnknownInstrument = errors.New("crumbs: unknown instrument")

type panicError struct {
	value any
}

func (p panicError) Error() string {
	return fmt.Sprintf("panic: %v", p.value)
}

func operationName(name string) string {
	if name == "" {
		return "unknown"
	}
	return name
}

// Start begins an operation named name. The returned context carries a child
// span. finish records the operation exactly once:
//
//	crumbs.operation.calls    labels: operation, outcome
//	crumbs.operation.duration labels: operation, outcome
//
// outcome is success when err is nil and failure otherwise. A failure also
// sets the span status and records the error on the span. finish does not
// write a log. Calling finish more than once, including from several
// goroutines, records telemetry only for the first call.
//
// Metric labels and span attributes are taken from ctx as it is when Start is
// called. Later changes to a child context do not change this operation.
// Pass a nil err on success. To capture a named result, call finish from a
// closure:
//
//	ctx, finish := crumbs.Start(ctx, "order.create")
//	var err error
//	defer func() { finish(err) }()
//
// An empty name is recorded as unknown.
func Start(ctx context.Context, name string) (context.Context, func(error)) {
	ctx = background(ctx)
	name = operationName(name)

	attrs := keyValues(collect(ctx), false)
	attrs = append(attrs, attribute.String("operation", name))
	ctx, span := tracer().Start(ctx, name, trace.WithAttributes(attrs...))
	started := time.Now()

	var once sync.Once
	finish := func(err error) {
		once.Do(func() {
			defer span.End()
			outcome := "success"
			if err != nil {
				outcome = "failure"
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
			}
			span.SetAttributes(attribute.String("outcome", outcome))
			Count(ctx, metricOperationCalls, 1, "operation", name, "outcome", outcome)
			recordHistogram(ctx, metricOperationDuration, time.Since(started).Seconds(),
				[]any{"operation", name, "outcome", outcome})
		})
	}
	return ctx, finish
}

// Run executes fn inside an operation. It returns fn's error unchanged.
// A panic is recorded as a failed operation and then re-raised. Run does not
// write an error log. A nil fn returns an error and records a failure.
func Run(ctx context.Context, name string, fn func(context.Context) error) (err error) {
	if fn == nil {
		err = errors.New("crumbs: nil operation")
		_, finish := Start(ctx, name)
		finish(err)
		return err
	}

	ctx, finish := Start(ctx, name)
	defer func() {
		if rec := recover(); rec != nil {
			finish(panicError{value: rec})
			panic(rec)
		}
		finish(err)
	}()
	err = fn(ctx)
	return err
}
