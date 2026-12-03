// Package sdk optionally owns an OpenTelemetry pipeline for Crumbs.
//
// The core module records metrics and traces through the OpenTelemetry API and
// does not import an exporter. Init builds an OTLP pipeline, installs it for
// Crumbs, and returns a shutdown function for the providers it created.
// Providers passed in by the caller are not shut down.
//
//	shutdown, err := sdk.Init(ctx,
//		sdk.Service("order-service"),
//		sdk.Endpoint("localhost:4317"),
//	)
//	if err != nil {
//		return err
//	}
//	defer shutdown(ctx)
//
// Without an endpoint or an OTEL_EXPORTER_OTLP_* endpoint variable, Init does
// not create providers and does not replace a logger the application already
// set. Metrics and traces stay no-ops, so a process can run with no collector.
//
// Call Init once at startup. A second call before shutdown returns
// ErrAlreadyInitialized. Shutdown is safe to call more than once, and Init
// may be called again after it returns. The next session reuses the previous
// application handler only while the Crumbs logger is still the one Init
// installed. crumbs.SetLogger(nil) makes the next session follow slog.Default.
// Attributes already bound with slog.Logger.With stay on that logger; put
// attributes that must reach every signal on the context with crumbs.With.
//
// Shutdown closes only providers Init created. Those meter and tracer values
// then delegate to a no-op. A later Init with no exporter leaves whatever
// meter and tracer are already installed, including that no-op. A later Init
// that creates exporters installs the new providers. Providers supplied by
// the application are not closed and are not overwritten.
//
// Exporters owned by Init speak OTLP/gRPC only. A global or signal-specific
// OTEL_EXPORTER_OTLP_*_PROTOCOL value other than grpc makes Init return an
// error. The signal-specific variable wins. Protocols for providers supplied
// by the caller are left alone.
package sdk
