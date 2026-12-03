package crumbs

import (
	"fmt"
	"math"
	"strconv"

	"go.opentelemetry.io/otel/attribute"
)

func keyValues(attrs []Attr, labelsOnly bool) []attribute.KeyValue {
	if len(attrs) == 0 {
		return nil
	}
	out := make([]attribute.KeyValue, 0, len(attrs))
	for _, a := range attrs {
		if a.key == "" {
			continue
		}
		if labelsOnly && a.policy != PolicyLabel {
			continue
		}
		if labelsOnly {
			kv, ok := primitiveKV(a)
			if ok {
				out = append(out, kv)
			}
			continue
		}
		out = append(out, spanKV(a))
	}
	return out
}

func primitiveKV(a Attr) (attribute.KeyValue, bool) {
	switch v := a.value.(type) {
	case string:
		return attribute.String(a.key, v), true
	case bool:
		return attribute.Bool(a.key, v), true
	case int:
		return attribute.Int64(a.key, int64(v)), true
	case int8:
		return attribute.Int64(a.key, int64(v)), true
	case int16:
		return attribute.Int64(a.key, int64(v)), true
	case int32:
		return attribute.Int64(a.key, int64(v)), true
	case int64:
		return attribute.Int64(a.key, v), true
	case uint:
		return uintKV(a.key, uint64(v))
	case uint8:
		return uintKV(a.key, uint64(v))
	case uint16:
		return uintKV(a.key, uint64(v))
	case uint32:
		return uintKV(a.key, uint64(v))
	case uint64:
		return uintKV(a.key, v)
	case float32:
		return attribute.Float64(a.key, float64(v)), true
	case float64:
		return attribute.Float64(a.key, v), true
	default:
		return attribute.KeyValue{}, false
	}
}

func uintKV(key string, v uint64) (attribute.KeyValue, bool) {
	if v > math.MaxInt64 {
		return attribute.String(key, strconv.FormatUint(v, 10)), true
	}
	return attribute.Int64(key, int64(v)), true
}

func spanKV(a Attr) attribute.KeyValue {
	if kv, ok := primitiveKV(a); ok {
		return kv
	}
	return attribute.String(a.key, stringify(a.value))
}

func stringify(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	default:
		return fmt.Sprint(v)
	}
}
