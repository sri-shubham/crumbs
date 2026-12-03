package crumbs

import (
	"context"
	"log/slog"
	"reflect"
)

// Breadcrumb is one contextual layer captured while an error was created or
// wrapped. Message is the annotation from that layer. Attrs is a snapshot of
// the attributes visible there, including attributes inherited from context.
type Breadcrumb struct {
	Message string
	Attrs   []Attr
}

// ContextError is an error that retains the context visible where it was
// created or wrapped. It supports errors.Is, errors.As, and errors.Unwrap.
// Wrapping does not log and does not emit telemetry.
type ContextError struct {
	msg   string
	cause error
	attrs []Attr
}

// New returns an error annotated with the attributes on ctx and args.
// args uses the same key-value rules as [With], and plain pairs are fields.
func New(ctx context.Context, message string, args ...any) error {
	return &ContextError{
		msg:   message,
		attrs: snapshot(ctx, args),
	}
}

// Wrap returns an error that annotates err with message and with the
// attributes on ctx and args. The cause is preserved. Wrapping a nil error
// returns nil. The error being wrapped is not modified.
func Wrap(ctx context.Context, err error, message string, args ...any) error {
	if err == nil {
		return nil
	}
	return &ContextError{
		msg:   message,
		cause: err,
		attrs: snapshot(ctx, args),
	}
}

func snapshot(ctx context.Context, args []any) []Attr {
	return overlay(collect(ctx), parseAttrs(args, PolicyField))
}

// Error returns a readable chain of annotations and causes. Attribute values
// are not included.
func (e *ContextError) Error() string {
	if e == nil {
		return ""
	}
	if e.cause == nil {
		return e.msg
	}
	if e.msg == "" {
		return e.cause.Error()
	}
	return e.msg + ": " + e.cause.Error()
}

// Unwrap returns the cause, or nil when this error started the chain.
func (e *ContextError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// Message returns the annotation added at this layer.
func (e *ContextError) Message() string {
	if e == nil {
		return ""
	}
	return e.msg
}

// Attrs returns a copy of the attributes captured at this layer.
func (e *ContextError) Attrs() []Attr {
	if e == nil {
		return nil
	}
	return cloneAttrs(e.attrs)
}

// LogValue reports the error chain to log/slog.
func (e *ContextError) LogValue() slog.Value {
	if e == nil {
		return slog.GroupValue()
	}
	return logValueForError(e)
}

const maxErrorDepth = 64

// Breadcrumbs walks err and returns one breadcrumb per [ContextError],
// outermost first. Joined errors are visited in order. Non-Crumbs wrappers
// are unwrapped but do not add a breadcrumb. A nil error returns nil.
//
// The walk stops on cycles and after 64 errors. Attribute slices in the
// result are copies.
func Breadcrumbs(err error) []Breadcrumb {
	if err == nil {
		return nil
	}
	var out []Breadcrumb
	walkBreadcrumbs(err, map[error]struct{}{}, &out, 0)
	return out
}

func walkBreadcrumbs(err error, seen map[error]struct{}, out *[]Breadcrumb, depth int) {
	if depth > maxErrorDepth || !visit(err, seen) {
		return
	}
	switch e := err.(type) {
	case *ContextError:
		*out = append(*out, Breadcrumb{
			Message: e.msg,
			Attrs:   cloneAttrs(e.attrs),
		})
		walkBreadcrumbs(e.cause, seen, out, depth+1)
	case interface{ Unwrap() []error }:
		for _, u := range e.Unwrap() {
			walkBreadcrumbs(u, seen, out, depth+1)
		}
	case interface{ Unwrap() error }:
		walkBreadcrumbs(e.Unwrap(), seen, out, depth+1)
	}
}

func visit(err error, seen map[error]struct{}) bool {
	if err == nil {
		return false
	}
	// Type.Comparable is true for a struct whose field is an interface, even
	// when that interface holds a slice or map. Value.Comparable follows the
	// dynamic value, so the map insertion below cannot panic.
	if !reflect.ValueOf(err).Comparable() {
		return true
	}
	if _, ok := seen[err]; ok {
		return false
	}
	seen[err] = struct{}{}
	return true
}

// rootCause returns the first error that is outside a Crumbs chain.
// A chain made only of ContextError values returns nil. Join errors are
// returned whole so both branches remain visible to errors.Is.
func rootCause(err error) error {
	seen := map[error]struct{}{}
	for depth := 0; err != nil && depth < maxErrorDepth; depth++ {
		if !visit(err, seen) {
			return nil
		}
		if ce, ok := err.(*ContextError); ok {
			err = ce.cause
			continue
		}
		if _, ok := err.(interface{ Unwrap() []error }); ok {
			return err
		}
		if u, ok := err.(interface{ Unwrap() error }); ok {
			next := u.Unwrap()
			if next == nil {
				return err
			}
			err = next
			continue
		}
		return err
	}
	return nil
}

// Report writes one structured error log containing err and its breadcrumbs.
// A nil error is ignored. Report does not wrap err and does not record a
// metric or a span event.
func Report(ctx context.Context, err error) {
	if err == nil {
		return
	}
	Error(ctx, err.Error(), "error", err)
}
