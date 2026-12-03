package crumbs_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/sri-shubham/crumbs"
)

func ExampleWith() {
	ctx := crumbs.With(context.Background(),
		"order_id", "o1",
		crumbs.Label("region", "india"),
	)
	for _, attr := range crumbs.Fields(ctx) {
		fmt.Printf("%s=%v %s\n", attr.Key(), attr.Value(), attr.Policy())
	}
	// Output:
	// order_id=o1 field
	// region=india label
}

func ExampleRun() {
	err := crumbs.Run(context.Background(), "order.create", func(context.Context) error {
		return errors.New("db down")
	})
	fmt.Println(err)
	// Output: db down
}
