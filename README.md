# Crumbs

Crumbs collects context once and reuses it on errors, logs, metrics, and traces.

```go
func CreateOrder(ctx context.Context, order Order) error {
    ctx = crumbs.With(ctx,
        "order_id", order.ID,
        "user_id", order.UserID,
    )

    crumbs.Info(ctx, "Creating order")

    if err := repo.Save(ctx, order); err != nil {
        return crumbs.Wrap(ctx, err, "saving order")
    }

    crumbs.Count(ctx, "orders.created", 1)
    crumbs.Info(ctx, "Order created")

    return nil
}
```

Crumbs is not a telemetry backend. Logging uses `log/slog`. Metrics and traces use the OpenTelemetry API. Nothing in the core module has to be configured before those calls are safe: each log call uses `slog.Default` unless `SetLogger` was called, and metrics and traces are no-ops until a provider exists. `slog.SetDefault` after import is picked up.

## Install

The core module is enough to record context, errors, and logs, and to emit OpenTelemetry metrics and traces through providers the application already owns.

```bash
go get github.com/sri-shubham/crumbs
```

Go 1.25 or newer is required.

## Five minutes

Add attributes to the standard `context.Context`. A child inherits them. The parent does not change.

```go
ctx = crumbs.With(ctx, "request_id", requestID)
ctx = crumbs.With(ctx, "order_id", orderID)

for _, attr := range crumbs.Fields(ctx) {
    fmt.Println(attr.Key(), attr.Value(), attr.Policy())
}
```

Plain pairs are fields. They are copied onto logs, errors, and spans. They are not metric labels. `crumbs.With` keeps the context's cancellation, deadline, and other values.

Duplicate keys use last-write-wins. That includes the policy, so a later `Field` replaces an earlier `Label` on the same key, and the other way around.

## Without a collector

```go
crumbs.SetLogger(slog.New(slog.NewTextHandler(os.Stdout, nil)))
```

`Count`, `Gauge`, `Observe`, `Start`, and `Run` can be called immediately. Until `SetMeterProvider` or `SetTracerProvider` is used, those signals are discarded. See `examples/basic`.

## With an existing OpenTelemetry setup

Pass the providers the process already owns. Crumbs does not replace the global OpenTelemetry providers and does not shut these down.

```go
crumbs.SetLogger(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
crumbs.SetMeterProvider(meterProvider)
crumbs.SetTracerProvider(tracerProvider)
```

To ship logs through the OpenTelemetry slog bridge, wrap that bridge yourself and pass the resulting logger to `SetLogger`.

## With a collector

Managed setup lives in a separate module so the core library does not import the OTLP exporters.

```bash
go get github.com/sri-shubham/crumbs/sdk
```

```go
shutdown, err := sdk.Init(ctx,
    sdk.Service("order-service"),
    sdk.Endpoint("localhost:4317"),
)
if err != nil {
    return err
}
defer shutdown(ctx)
```

`Endpoint` opens an insecure OTLP/gRPC connection, which is what a local collector expects. For TLS, omit `Endpoint` and set the standard `OTEL_EXPORTER_OTLP_*` variables. `Init` also reads those variables, builds a resource from the environment, and installs W3C trace-context and baggage propagation when it creates providers.

The SDK exports OTLP/gRPC only. `OTEL_EXPORTER_OTLP_PROTOCOL` and `OTEL_EXPORTER_OTLP_TRACES_PROTOCOL`, `OTEL_EXPORTER_OTLP_METRICS_PROTOCOL`, and `OTEL_EXPORTER_OTLP_LOGS_PROTOCOL` must be empty or `grpc` for every exporter `Init` creates. A signal-specific value wins over the global one. Any other protocol makes `Init` return an error. Protocols for providers passed with `WithMeterProvider` or `WithTracerProvider` are not checked.

`shutdown` flushes only the providers `Init` created. A provider passed with `sdk.WithMeterProvider` or `sdk.WithTracerProvider` is left alone. Without an endpoint and without exporter environment variables, `Init` leaves the current logger unchanged unless `WithLogger` is set. When `Init` creates a log exporter and `WithLogger` is omitted, it keeps the current logger, or `slog.Default` when none was set, and also forwards records to the exporter. `Init` does not call `slog.SetDefault`.

`Init` is one managed session at a time. Calling it again before shutdown returns an error and does not open a second exporter. Shutdown may be called more than once. After it returns, `Init` can run again. Local logging continues after shutdown; export stops because the providers `Init` created are closed. The meter and tracer from that session then discard recordings. A provider the application installed after `Init`, or passed to `WithMeterProvider` or `WithTracerProvider`, stays in place and is not closed. `Init` with no endpoint and no exporter environment variables does not replace the meter or tracer. The next `Init` that creates exporters installs those new providers.

The logger for a new session is the one selected at that call. `crumbs.SetLogger(nil)` makes it follow `slog.Default`, including a default installed between the two sessions. A different logger passed to `SetLogger` or `WithLogger` is used as it is. Leaving the logger `Init` installed reuses that session's application handler and attaches one bridge. A logger value produced with `With` or `WithGroup` keeps the handler it already has.

Attributes bound on the slog logger before `Init`, such as `logger.With("component", "orders")`, stay on that logger's handler. They are not copied onto the OpenTelemetry bridge. Attributes from `crumbs.With` and from the logging call are part of the record, so both the local handler and the bridge receive them. Use `crumbs.With` for context that should appear on logs, errors, and spans. The two handlers can enable different levels.

## Errors

`New` and `Wrap` capture the attributes visible at that call. They do not log. Wrapping `nil` returns `nil`. The cause is unchanged, and `errors.Is`, `errors.As`, and `errors.Unwrap` work, including with joined errors.

```go
err := crumbs.New(ctx, "order not found")
err = crumbs.Wrap(ctx, err, "fetching order", "table", "orders")

var ce *crumbs.ContextError
if errors.As(err, &ce) {
    fmt.Println(ce.Message())
}

for _, bc := range crumbs.Breadcrumbs(err) {
    fmt.Println(bc.Message, bc.Attrs)
}
```

`Error()` stays a readable chain (`fetching order: order not found`) and does not dump attribute values. Report once, at the boundary:

```go
crumbs.Report(ctx, err)
```

`Report` writes one error log containing the breadcrumbs. It does not record a metric or a span event.

## Attribute policies

```go
ctx = crumbs.With(ctx,
    crumbs.Field("request_id", requestID),
    crumbs.Label("region", "india"),
)
```

| Attribute | Logs | Errors | Metrics | Traces |
| --- | --- | --- | --- | --- |
| Field | yes | yes | no | yes |
| Label | yes | yes | yes | yes |

Values are stored by reference. Do not mutate a map or slice after passing it to Crumbs.

A malformed argument list is skipped rather than panicking. An `Attr` is one argument. A string key consumes the next argument. A dangling key, an empty key, or a lone non-attribute value is ignored.

## Logging

```go
crumbs.Debug(ctx, "Loading configuration")
crumbs.Info(ctx, "Order created")
crumbs.Warn(ctx, "Retrying operation")
crumbs.Error(ctx, "Operation failed", "error", err)
```

Each call adds the context attributes, then the event attributes. Event attributes win on a duplicate key. A Crumbs error is logged as a structured group with its breadcrumbs. When a span is active, the record gains `trace_id` and `span_id` from that span.

If the level is disabled, the call returns before it reads the context. The variadic slice at the call site is still allocated by Go when extra arguments are passed.

## Metrics

```go
crumbs.Count(ctx, "orders.created", 1, "status", "success")
crumbs.Gauge(ctx, "queue.depth", 42)
crumbs.Observe(ctx, "order.duration", 0.25)
```

Only labels are metric dimensions: labels already on the context, plus arguments to the call. Plain pairs on a metric call are labels. Fields are not promoted, so a request id, trace id, or user id carried as a field cannot explode cardinality by accident. Label values still have to be bounded. Crumbs does not hash or drop high-cardinality strings.

Label values must be strings, booleans, or numbers. Other types are omitted from the metric and remain available to logs and traces.

Counters ignore a negative increment. Gauges and histograms ignore NaN and infinity. An empty name is ignored. The first instrument created for a name wins; recording the same name as a different kind later does nothing. Instruments are cached per meter provider.

`crumbs.operation.calls` and `crumbs.operation.duration` are reserved for operations. The duration histogram is in seconds.

Exemplars use the active span when the meter provider records them.

## Operations

```go
err := crumbs.Run(ctx, "order.create", func(ctx context.Context) error {
    return repo.Save(ctx, order)
})
```

`Run` returns the callback error unchanged. A panic is recorded as a failure and then re-raised. The operation does not write an error log.

Each completed operation records, exactly once:

- `crumbs.operation.calls` with `operation` and `outcome` (`success` or `failure`)
- `crumbs.operation.duration` in seconds, with the same labels
- a child span named after the operation
- span status and an error event on failure

Labels and span attributes come from the context passed to `Run` or `Start`. Attributes added later on a child context belong to that child, not to the operation that already started. Nested operations become nested spans.

For work that does not fit a callback:

```go
ctx, finish := crumbs.Start(ctx, "order.create")
var err error
defer func() { finish(err) }()

err = repo.Save(ctx, order)
return err
```

`defer finish(err)` is wrong: Go evaluates `err` immediately, while it is still nil. Call `finish` from a closure. `finish` is idempotent and safe to call from several goroutines. The first call records the telemetry.

An empty operation name is recorded as `unknown`.

## HTTP service

```go
func createOrder(w http.ResponseWriter, r *http.Request) {
    var order Order
    if err := json.NewDecoder(r.Body).Decode(&order); err != nil {
        http.Error(w, "bad request", http.StatusBadRequest)
        return
    }

    ctx := crumbs.With(r.Context(),
        "order_id", order.ID,
        "user_id", order.UserID,
        crumbs.Label("region", "india"),
    )

    err := crumbs.Run(ctx, "order.create", func(ctx context.Context) error {
        crumbs.Info(ctx, "Creating order")
        if err := save(ctx, order); err != nil {
            return crumbs.Wrap(ctx, err, "saving order", "table", "orders")
        }
        crumbs.Count(ctx, "orders.created", 1, "status", "success")
        crumbs.Info(ctx, "Order created")
        return nil
    })
    if err != nil {
        crumbs.Report(ctx, err)
        http.Error(w, "internal error", http.StatusInternalServerError)
        return
    }

    w.WriteHeader(http.StatusCreated)
}
```

The full program is `examples/http/main.go`.

## Migration

This module replaces the previous public API. There is no compatibility layer. The old names and the replacements are listed in [CHANGELOG.md](CHANGELOG.md).

## Trade-offs

- One context bag, four signals. Crumbs does not define its own logger, meter, or tracer interfaces.
- The OTLP SDK and exporters are a separate module. Everyday use of the core module does not import them.
- Last-write-wins is the only duplicate-key rule, and it replaces the policy as well as the value.
- Mutable attribute values are not deep-copied.
- Metric cardinality is protected by keeping ordinary fields off metrics, not by inspecting label values. Bounded names and label values are a caller requirement.
- Stack traces are not captured.
- Operation metrics use the attributes present when the operation starts.
- The first instrument definition for a metric name is kept.
- A handler that also injects `trace_id` and `span_id`, including the OpenTelemetry slog bridge, can show those ids twice. The bridge additionally stores them on the log record's trace fields, which is what correlates an exported log with a span.

## Layout

```text
crumbs/
├── attributes.go
├── context.go
├── errors.go
├── logs.go
├── metrics.go
├── operations.go
├── config.go
├── examples/
├── sdk/          # optional OTLP module
├── go.mod
└── README.md
```

## Development

```bash
go test ./...
go test -race ./...
go vet ./...
go test -bench=. -benchmem ./...
```

Run the same commands in `sdk` for the exporter module. A `go.work` file ties the two modules together locally. `GOWORK=off go test ./...` in each module checks that the published requirements resolve on their own.
