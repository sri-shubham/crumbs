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
// Without an endpoint or an OTEL_EXPORTER_OTLP_* variable, Init only configures
// logging. Metrics and traces stay no-ops, so a process can run with no collector.
package sdk
