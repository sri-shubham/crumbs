package crumbs

import "fmt"

// Policy decides which signals an attribute is copied onto.
// Duplicate keys use last-write-wins for both the value and the policy.
type Policy uint8

const (
	// PolicyField includes an attribute on logs, errors, and spans.
	// It is never a metric label. This is the default for plain key-value pairs.
	PolicyField Policy = iota
	// PolicyLabel includes an attribute on logs, errors, spans, and metrics.
	// Use it only for values whose cardinality is bounded.
	PolicyLabel
)

// String returns a stable name for the policy.
func (p Policy) String() string {
	switch p {
	case PolicyField:
		return "field"
	case PolicyLabel:
		return "label"
	default:
		return "invalid"
	}
}

// Attr is one contextual attribute.
// Construct attributes with [Field] or [Label].
type Attr struct {
	key    string
	value  any
	policy Policy
}

// Key returns the attribute key. An empty key is ignored by [With].
func (a Attr) Key() string { return a.key }

// Value returns the stored value.
func (a Attr) Value() any { return a.value }

// Policy returns the attribute policy.
func (a Attr) Policy() Policy { return a.policy }

// String returns a debug representation.
func (a Attr) String() string {
	return fmt.Sprintf("%s=%v (%s)", a.key, a.value, a.policy)
}

// Field returns an attribute recorded on logs, errors, and spans.
func Field(key string, value any) Attr {
	return Attr{key: key, value: value, policy: PolicyField}
}

// Label returns an attribute that may also be used as a metric dimension.
// The caller is responsible for keeping both the key and the value bounded.
func Label(key string, value any) Attr {
	return Attr{key: key, value: value, policy: PolicyLabel}
}

// parseAttrs interprets the variadic argument convention shared by With,
// logging, errors, and metrics.
//
// An [Attr] is taken as one argument. A string consumes the next argument as
// its value and uses def as the policy. A dangling string, an empty key, or
// any other lone value is skipped. Nothing here panics.
func parseAttrs(args []any, def Policy) []Attr {
	if len(args) == 0 {
		return nil
	}
	out := make([]Attr, 0, (len(args)+1)/2)
	for i := 0; i < len(args); i++ {
		switch v := args[i].(type) {
		case Attr:
			if a, ok := normalizeAttr(v); ok {
				out = append(out, a)
			}
		case string:
			if i+1 >= len(args) {
				continue
			}
			i++
			if a, ok := normalizeAttr(Attr{key: v, value: args[i], policy: def}); ok {
				out = append(out, a)
			}
		}
	}
	return out
}

func normalizeAttr(a Attr) (Attr, bool) {
	if a.key == "" {
		return Attr{}, false
	}
	switch a.policy {
	case PolicyField, PolicyLabel:
	default:
		a.policy = PolicyField
	}
	return a, true
}

// overlay applies extra on top of base. The first key keeps its position and
// the last write supplies the value and policy.
func overlay(base, extra []Attr) []Attr {
	if len(extra) == 0 {
		return cloneAttrs(base)
	}
	idx := make(map[string]int, len(base)+len(extra))
	out := make([]Attr, 0, len(base)+len(extra))
	add := func(a Attr) {
		if a.key == "" {
			return
		}
		if i, ok := idx[a.key]; ok {
			out[i] = a
			return
		}
		idx[a.key] = len(out)
		out = append(out, a)
	}
	for _, a := range base {
		add(a)
	}
	for _, a := range extra {
		add(a)
	}
	return out
}

func cloneAttrs(in []Attr) []Attr {
	if len(in) == 0 {
		return nil
	}
	out := make([]Attr, len(in))
	copy(out, in)
	return out
}
