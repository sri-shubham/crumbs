package crumbs

import "context"

type bagKey struct{}

// bag is an immutable layer of attributes. A child points at its parent and
// never mutates it, so sibling contexts stay isolated without a lock.
type bag struct {
	attrs []Attr
	prev  *bag
}

// With returns a child context that carries attrs in addition to any
// attributes already on ctx. The parent context is not modified.
//
// Arguments follow the same shape as log/slog. A string key consumes the next
// argument and is stored as a [Field]. [Field] and [Label] values are stored
// as themselves. Malformed arguments are skipped.
//
//	ctx = crumbs.With(ctx, "order_id", order.ID, crumbs.Label("region", region))
//
// Duplicate keys use last-write-wins, including when the policies differ.
// The returned context keeps the parent's cancellation, deadline, and other
// context values.
//
// Attribute values are not deep-copied. The caller must not mutate a map,
// slice, or pointed-to value after passing it in. A nil ctx is treated as
// context.Background. With returns ctx unchanged when args adds nothing.
func With(ctx context.Context, args ...any) context.Context {
	attrs := parseAttrs(args, PolicyField)
	if len(attrs) == 0 {
		if ctx == nil {
			return context.Background()
		}
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	parent, _ := ctx.Value(bagKey{}).(*bag)
	return context.WithValue(ctx, bagKey{}, &bag{attrs: attrs, prev: parent})
}

// Fields returns a copy of the attributes stored on ctx. The order is the
// order in which each key was first written. The value and policy are those
// of the last write. The slice is safe to modify; mutating a value that is
// itself a reference still mutates the stored value. A nil or empty context
// returns nil.
func Fields(ctx context.Context) []Attr {
	return cloneAttrs(collect(ctx))
}

func collect(ctx context.Context) []Attr {
	if ctx == nil {
		return nil
	}
	b, _ := ctx.Value(bagKey{}).(*bag)
	if b == nil {
		return nil
	}
	var layers []*bag
	for p := b; p != nil; p = p.prev {
		layers = append(layers, p)
	}
	idx := make(map[string]int)
	var out []Attr
	for i := len(layers) - 1; i >= 0; i-- {
		for _, a := range layers[i].attrs {
			if a.key == "" {
				continue
			}
			if n, ok := idx[a.key]; ok {
				out[n] = a
				continue
			}
			idx[a.key] = len(out)
			out = append(out, a)
		}
	}
	return out
}
