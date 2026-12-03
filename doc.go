// Package crumbs is a context-aware observability layer for Go.
//
// Collect attributes once on a context.Context and reuse them on errors,
// logs, metrics, and traces. Crumbs is not a telemetry backend. Logging uses
// log/slog. Metrics and traces use the OpenTelemetry API and are no-ops until
// the process installs a provider.
//
//	ctx = crumbs.With(ctx, "order_id", order.ID)
//	crumbs.Info(ctx, "Creating order")
//	if err := repo.Save(ctx, order); err != nil {
//	    return crumbs.Wrap(ctx, err, "saving order")
//	}
//	crumbs.Count(ctx, "orders.created", 1)
//
// Ordinary key-value pairs are fields: they are recorded on logs, errors, and
// spans, and they are not metric labels. Use [Label] for a bounded metric
// dimension.
//
// Attribute values are stored by reference. Do not mutate a map or slice after
// passing it to Crumbs.
//
// The core module does not import an exporter. Use an existing OpenTelemetry
// setup with [SetLogger], [SetMeterProvider], and [SetTracerProvider], or the
// optional github.com/sri-shubham/crumbs/sdk module to own an OTLP pipeline.
package crumbs
