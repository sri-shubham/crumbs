# Changelog

## v0.1.0 — 2026-12-03

Ground-up redesign of the public API. There is no compatibility layer. The minimum Go version is 1.25. Logging uses `log/slog`. Metrics and traces use the OpenTelemetry API. OTLP export lives in the optional `github.com/sri-shubham/crumbs/sdk` module and speaks OTLP/gRPC only.

- Contextual attributes are immutable. `With` returns a child context and leaves the parent unchanged.
- Errors carry the attributes visible at the call. `Breadcrumbs` and `Report` read that chain back out.
- Logging goes through `log/slog`. `SetLogger` selects the logger; package functions emit the records.
- Metrics and traces use the OpenTelemetry API and stay no-ops until a provider is installed.
- `Start` and `Run` record one call counter, one duration histogram, and one span per operation.
- `Field` stays off metric dimensions. `Label` is the only attribute policy copied onto metrics.
- The SDK module is optional. It owns an OTLP/gRPC pipeline and shuts down only the providers it created.
- Context, meters, and loggers are safe for concurrent use. Attribute lookup and instrument caching avoid extra allocation on the hot path.
- These changes are intentional and breaking. Call sites written against the previous API have to move.

### Migration

The mapping below is a reference for readers of the previous API. It is not a commitment to keep the old names working.

| Previous API | New API |
|---|---|
| `AddCrumb` | `With` |
| `GetCrumbs` | `Fields` |
| `Crumb` | `Attr` |
| `NewError` | `New` |
| `WrapError` | `Wrap` |
| `Errorf` | `New` with `fmt.Sprintf` |
| `Wrapf` | `Wrap` with `fmt.Sprintf` |
| `FormatError` | `Breadcrumbs` or `Report`, depending on usage |
| `crumbs.Error` type | `crumbs.ContextError` |
| `crumbslog.New` (`integrations/slog`) | `SetLogger` and the package-level logging functions |

`New` and `Wrap` still exist. They return `error` rather than `*Error`. `crumbs.Error` is now the error log function, so code that used it as a type has to name `ContextError` instead.

Removed without a replacement:

- `Error.With`, `Error.Cause`, and `Error.GetCrumbs`. Add context with `Wrap`. Read it back with `Unwrap`, `Attrs`, and `Breadcrumbs`.
- The `logger.Logger` interface and `integrations/slog.Adapter.With`.
- String formatting helpers. Call `fmt.Sprintf` at the call site.
- Stack traces and secret redaction.
