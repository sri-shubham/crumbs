package sdk

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"

	"github.com/sri-shubham/crumbs"
	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

func TestRepeatedAndConcurrentInit(t *testing.T) {
	restoreTelemetry(t)

	shutdown, err := Init(context.Background(), Service("order-service"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Init(context.Background(), Service("order-service")); !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("repeat err = %v", err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}

	shutdown, err = Init(context.Background(), Service("order-service"))
	if err != nil {
		t.Fatal(err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var wins int
	var rejected int
	var shutdowns []func(context.Context) error
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			shutdown, err := Init(context.Background(), Service("order-service"))
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				wins++
				shutdowns = append(shutdowns, shutdown)
				return
			}
			if errors.Is(err, ErrAlreadyInitialized) {
				rejected++
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins != 1 || rejected != 7 {
		t.Fatalf("wins = %d rejected = %d", wins, rejected)
	}
	for _, shutdown := range shutdowns {
		if err := shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBridgeExportsRecordAttributesOnce(t *testing.T) {
	restoreTelemetry(t)
	var local bytes.Buffer
	app := slog.New(slog.NewJSONHandler(&local, nil)).With("component", "orders")
	exporter := &memoryExporter{}
	provider := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(exporter)))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	installLogger(app, provider)
	ctx := crumbs.With(context.Background(), "order_id", "o1")
	crumbs.Info(ctx, "created", "status", "ok")

	if !bytes.Contains(local.Bytes(), []byte(`"component":"orders"`)) || !bytes.Contains(local.Bytes(), []byte(`"order_id":"o1"`)) || !bytes.Contains(local.Bytes(), []byte(`"status":"ok"`)) {
		t.Fatalf("local = %s", local.String())
	}
	records := exporter.snapshot()
	if len(records) != 1 {
		t.Fatalf("exported %d records", len(records))
	}
	attrs := attrValues(records[0])
	if attrs["order_id"] != "o1" || attrs["status"] != "ok" {
		t.Fatalf("exported attrs = %v", attrs)
	}
	if _, ok := attrs["component"]; ok {
		t.Fatal("pre-bound logger attribute was copied onto the bridge")
	}

	derived := crumbs.Logger().With("request_id", "r1")
	installLogger(nil, provider)
	crumbs.Info(ctx, "again")
	derived.Info("derived")

	var again, derivedCount int
	for _, record := range exporter.snapshot() {
		switch record.Body().AsString() {
		case "again":
			again++
		case "derived":
			derivedCount++
		}
	}
	if again != 1 {
		t.Fatalf("active logger exported %d records", again)
	}
	if derivedCount != 1 {
		t.Fatalf("derived logger exported %d records", derivedCount)
	}
}

func TestLoggingAfterShutdownKeepsLocalAndStopsExport(t *testing.T) {
	restoreTelemetry(t)
	var local bytes.Buffer
	app := slog.New(slog.NewJSONHandler(&local, nil))
	exporter := &memoryExporter{}
	provider := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(exporter)))
	if err := beginSession(); err != nil {
		t.Fatal(err)
	}
	installLogger(app, provider)
	crumbs.Info(context.Background(), "before")
	if err := provider.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	endSession()
	crumbs.Info(context.Background(), "after")

	if !bytes.Contains(local.Bytes(), []byte(`"msg":"before"`)) || !bytes.Contains(local.Bytes(), []byte(`"msg":"after"`)) {
		t.Fatalf("local = %s", local.String())
	}
	var after int
	for _, record := range exporter.snapshot() {
		if record.Body().AsString() == "after" {
			after++
		}
	}
	if after != 0 {
		t.Fatalf("exported %d records after shutdown", after)
	}
}

type memoryExporter struct {
	mu      sync.Mutex
	records []sdklog.Record
}

func (e *memoryExporter) Export(_ context.Context, records []sdklog.Record) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, record := range records {
		e.records = append(e.records, record.Clone())
	}
	return nil
}

func (e *memoryExporter) Shutdown(context.Context) error   { return nil }
func (e *memoryExporter) ForceFlush(context.Context) error { return nil }

func (e *memoryExporter) snapshot() []sdklog.Record {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]sdklog.Record, len(e.records))
	copy(out, e.records)
	return out
}

func attrValues(record sdklog.Record) map[string]string {
	out := map[string]string{}
	record.WalkAttributes(func(kv attribute.KeyValue) bool {
		out[string(kv.Key)] = kv.Value.AsString()
		return true
	})
	return out
}
