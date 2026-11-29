package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/sri-shubham/crumbs"
)

type Order struct {
	ID     string `json:"id"`
	UserID string `json:"user_id"`
	Item   string `json:"item"`
}

func main() {
	crumbs.SetLogger(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	mux := http.NewServeMux()
	mux.HandleFunc("POST /orders", createOrder)

	server := &http.Server{
		Addr:              ":8080",
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func createOrder(w http.ResponseWriter, r *http.Request) {
	var order Order
	if err := json.NewDecoder(r.Body).Decode(&order); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	ctx := crumbs.With(r.Context(),
		"order_id", order.ID,
		"user_id", order.UserID,
		crumbs.Label("region", "india"),
	)

	err := crumbs.Run(ctx, "order.create", func(ctx context.Context) error {
		crumbs.Info(ctx, "Creating order")
		if err := save(ctx, order); err != nil {
			return crumbs.Wrap(ctx, err, "saving order", "table", "orders")
		}
		crumbs.Count(ctx, "orders.created", 1, "status", "success")
		crumbs.Info(ctx, "Order created")
		return nil
	})
	if err != nil {
		crumbs.Report(ctx, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(order)
}

func save(_ context.Context, order Order) error {
	if order.Item == "" {
		return errors.New("item is required")
	}
	return nil
}
