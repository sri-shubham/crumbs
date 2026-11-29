package main

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/sri-shubham/crumbs"
)

type Order struct {
	ID     string
	UserID string
}

func main() {
	// No collector and no OpenTelemetry setup. Logs go to stdout.
	// Metrics and traces are safe no-ops until a provider is installed.
	crumbs.SetLogger(slog.New(slog.NewTextHandler(os.Stdout, nil)))

	err := CreateOrder(context.Background(), Order{ID: "o1", UserID: "u1"})
	if err != nil {
		crumbs.Report(context.Background(), err)
		os.Exit(1)
	}
}

func CreateOrder(ctx context.Context, order Order) error {
	ctx = crumbs.With(ctx, "order_id", order.ID, "user_id", order.UserID)

	crumbs.Info(ctx, "Creating order")
	if err := save(ctx, order); err != nil {
		return crumbs.Wrap(ctx, err, "saving order")
	}

	crumbs.Count(ctx, "orders.created", 1)
	crumbs.Info(ctx, "Order created")
	return nil
}

func save(context.Context, Order) error {
	return errors.New("database unavailable")
}
