package crumbs_test

import (
	"context"
	"sync"
	"testing"

	"github.com/sri-shubham/crumbs"
)

func TestWithInheritsAndIsolates(t *testing.T) {
	type ctxKey struct{}
	parent, cancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "kept"))
	parent = crumbs.With(parent, "request_id", "req-1", crumbs.Label("region", "india"))

	childA := crumbs.With(parent, "order_id", "a")
	childB := crumbs.With(parent, "order_id", "b")

	if got := fieldMap(t, crumbs.Fields(parent)); len(got) != 2 || got["request_id"].Value() != "req-1" {
		t.Fatalf("parent fields = %#v", crumbs.Fields(parent))
	}
	if fieldMap(t, crumbs.Fields(childA))["order_id"].Value() != "a" {
		t.Fatal("child A missing its own attribute")
	}
	if fieldMap(t, crumbs.Fields(childB))["order_id"].Value() != "b" {
		t.Fatal("child B saw child A")
	}
	if _, ok := fieldMap(t, crumbs.Fields(parent))["order_id"]; ok {
		t.Fatal("parent changed")
	}
	if childA.Value(ctxKey{}) != "kept" {
		t.Fatal("context value dropped")
	}
	cancel()
	if childA.Err() != context.Canceled || childB.Err() != context.Canceled {
		t.Fatal("cancellation did not propagate")
	}
}

func TestWithLastWriteWinsAndMalformed(t *testing.T) {
	ctx := crumbs.With(nil, "a", 1, "b", 2) //nolint:staticcheck // nil context is part of the With contract
	ctx = crumbs.With(ctx, "a", 3, 42, "c", 4, "dangling")
	ctx = crumbs.With(ctx, crumbs.Label("a", "label"), "")

	got := crumbs.Fields(ctx)
	if len(got) != 3 {
		t.Fatalf("fields = %+v", got)
	}
	if got[0].Key() != "a" || got[0].Value() != "label" || got[0].Policy() != crumbs.PolicyLabel {
		t.Fatalf("a = %+v", got[0])
	}
	if got[1].Key() != "b" || got[1].Value() != 2 || got[1].Policy() != crumbs.PolicyField {
		t.Fatalf("b = %+v", got[1])
	}
	if got[2].Key() != "c" || got[2].Value() != 4 {
		t.Fatalf("c = %+v", got[2])
	}

	same := context.Background()
	if crumbs.With(same) != same {
		t.Fatal("empty With changed the context")
	}
	if crumbs.With(nil) == nil { //nolint:staticcheck // nil context is part of the With contract
		t.Fatal("nil context was returned")
	}
	if crumbs.Fields(context.Background()) != nil {
		t.Fatal("expected no fields")
	}
}

func TestFieldReplacesLabel(t *testing.T) {
	ctx := crumbs.With(context.Background(), crumbs.Label("region", "india"))
	ctx = crumbs.With(ctx, "region", "us")
	got := fieldMap(t, crumbs.Fields(ctx))["region"]
	if got.Value() != "us" || got.Policy() != crumbs.PolicyField {
		t.Fatalf("region = %+v", got)
	}
}

func TestFieldsDoNotAliasStorage(t *testing.T) {
	ctx := crumbs.With(context.Background(), "a", 1)
	first := crumbs.Fields(ctx)
	first[0] = crumbs.Field("a", 99)
	if crumbs.Fields(ctx)[0].Value() != 1 {
		t.Fatal("returned slice aliased internal storage")
	}

	shared := map[string]string{"k": "v"}
	ctx = crumbs.With(context.Background(), "meta", shared)
	shared["k"] = "changed"
	got := crumbs.Fields(ctx)[0].Value().(map[string]string)
	if got["k"] != "changed" {
		t.Fatal("expected reference semantics for mutable values")
	}
}

func TestConcurrentContextEnrichment(t *testing.T) {
	parent := crumbs.With(context.Background(), "request_id", "req")
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			child := crumbs.With(parent, "i", i)
			got := fieldMap(t, crumbs.Fields(child))
			if got["request_id"].Value() != "req" || got["i"].Value() != i {
				t.Errorf("child %d fields = %+v", i, got)
			}
			if len(crumbs.Fields(parent)) != 1 {
				t.Errorf("parent changed while child %d ran", i)
			}
		}(i)
	}
	close(start)
	wg.Wait()
}

func fieldMap(t *testing.T, attrs []crumbs.Attr) map[string]crumbs.Attr {
	t.Helper()
	out := make(map[string]crumbs.Attr, len(attrs))
	var order []string
	for _, a := range attrs {
		if _, ok := out[a.Key()]; ok {
			t.Fatalf("duplicate key %s", a.Key())
		}
		out[a.Key()] = a
		order = append(order, a.Key())
	}
	if len(order) != len(attrs) {
		t.Fatalf("order = %v", order)
	}
	return out
}
