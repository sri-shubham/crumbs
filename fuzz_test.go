package crumbs

import (
	"context"
	"errors"
	"testing"
)

func FuzzParseAttrs(f *testing.F) {
	f.Add("order_id", "o1", false)
	f.Add("", "dangling", true)
	f.Fuzz(func(t *testing.T, key, value string, label bool) {
		def := PolicyField
		if label {
			def = PolicyLabel
		}
		args := []any{
			key, value,
			"", value,
			key,
			1,
			Attr{key: key, value: value, policy: def},
			Field(key, value),
			Label(key, value),
		}
		got := parseAttrs(args, def)
		for _, attr := range got {
			if attr.key == "" {
				t.Fatal("empty key survived parsing")
			}
		}
		ctx := With(context.Background(), args...)
		child := With(ctx, "child", value)
		if len(Fields(child)) < len(Fields(ctx)) && value != "" && key != "" {
			t.Fatal("child dropped parent attributes")
		}
	})
}

func FuzzErrorTraversal(f *testing.F) {
	f.Add("saving", "root")
	f.Fuzz(func(t *testing.T, message, root string) {
		base := holderErr{v: []int{len(message)}}
		err := Wrap(context.Background(), base, message, "table", root)
		err = Wrap(context.Background(), err, root)
		joined := errors.Join(err, holderErr{v: map[string]int{root: len(message)}})
		_ = Breadcrumbs(joined)
		_ = joined.Error()
		_ = Breadcrumbs(ifaceCycleErr{v: []int{1}})
	})
}

type holderErr struct{ v any }

func (holderErr) Error() string { return "holder" }

type ifaceCycleErr struct{ v any }

func (ifaceCycleErr) Error() string   { return "cycle" }
func (e ifaceCycleErr) Unwrap() error { return e }
