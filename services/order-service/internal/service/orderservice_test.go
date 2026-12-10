package service

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"orderservice/internal/model"
)

// requestHash decides whether a retried request is "the same request".
// It must be stable for identical input and different when any field differs.
func TestRequestHash(t *testing.T) {
	base := model.CreateOrderRequest{CustomerID: 1, RestaurantID: 2, ItemID: 3, Quantity: 4}

	if requestHash(base) != requestHash(base) {
		t.Fatal("same request produced different hashes")
	}
	if got := len(requestHash(base)); got != 64 {
		t.Errorf("hash length = %d, want 64 hex chars (matches CHAR(64) column)", got)
	}

	changed := map[string]model.CreateOrderRequest{
		"customer":   {CustomerID: 9, RestaurantID: 2, ItemID: 3, Quantity: 4},
		"restaurant": {CustomerID: 1, RestaurantID: 9, ItemID: 3, Quantity: 4},
		"item":       {CustomerID: 1, RestaurantID: 2, ItemID: 9, Quantity: 4},
		"quantity":   {CustomerID: 1, RestaurantID: 2, ItemID: 3, Quantity: 9},
	}
	for field, req := range changed {
		if requestHash(req) == requestHash(base) {
			t.Errorf("changing %s did not change the hash", field)
		}
	}

	// The "|" separator matters: without it, (12, 3) and (1, 23) would both
	// become "123" and collide.
	a := model.CreateOrderRequest{CustomerID: 12, RestaurantID: 3, ItemID: 1, Quantity: 1}
	b := model.CreateOrderRequest{CustomerID: 1, RestaurantID: 23, ItemID: 1, Quantity: 1}
	if requestHash(a) == requestHash(b) {
		t.Error("ambiguous field boundaries produced the same hash")
	}
}

// translateError turns a PostgreSQL foreign-key violation into a domain error
// (so the handler can answer 422) and leaves every other error untouched.
func TestTranslateError(t *testing.T) {
	other := errors.New("connection reset")

	tests := []struct {
		name string
		in   error
		want error
	}{
		{"foreign key violation", &pgconn.PgError{Code: "23503"}, ErrInvalidReference},
		{"other postgres error is unchanged", &pgconn.PgError{Code: "23505"}, nil},
		{"non-postgres error is unchanged", other, other},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := translateError(tc.in)
			want := tc.want
			if want == nil {
				want = tc.in // "unchanged" means the same error comes back
			}
			if !errors.Is(got, want) {
				t.Errorf("translateError() = %v, want %v", got, want)
			}
		})
	}
}
