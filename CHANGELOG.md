# Changelog

## Unreleased

This is a ground-up redesign of the public API. There is no compatibility layer. The minimum Go version is 1.25. Logging uses `log/slog`. Metrics and traces use the OpenTelemetry API. OTLP export lives in the optional `github.com/sri-shubham/crumbs/sdk` module and speaks OTLP/gRPC only.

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

No release is tagged for this redesign yet. Until one is, consumers should use a commit pseudo-version rather than `v0.0.0`.
