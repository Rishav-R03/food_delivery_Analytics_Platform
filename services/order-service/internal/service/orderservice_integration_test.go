//go:build integration

// Integration tests run the real OrderService against a real PostgreSQL
// started in Docker by testcontainers-go, with the project's own migrations.
// They prove what unit tests cannot: the transaction, the foreign keys, the
// outbox trigger, and the unique-index race on idempotency keys.
//
// They only compile with the "integration" build tag, so `go test ./...`
// stays fast and Docker-free:
//
//	go test -tags integration ./internal/service/
package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"orderservice/internal/model"
	"orderservice/internal/repository"
)

// Paths are relative to this package's directory, where `go test` runs.
const (
	migrationsDir = "../../../../database/oltp/migrations"
	seedFile      = "../../../../database/oltp/seed/seed.sql"
)

// newTestDB starts a fresh PostgreSQL container, applies every OLTP migration
// and the seed data, and returns a connection pool. The container is removed
// when the test ends, so every test starts from the same known state.
func newTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()

	ctr, err := postgres.Run(ctx, "postgres:16",
		postgres.WithDatabase("orders"),
		postgres.WithUsername("postgres"),
		postgres.WithPassword("postgres"),
		postgres.BasicWaitStrategies(), // wait until PostgreSQL accepts connections
	)
	testcontainers.CleanupContainer(t, ctr) // registered before the error check, so a half-started container is removed too
	if err != nil {
		t.Fatalf("start postgres container: %v", err)
	}

	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	upFiles, err := filepath.Glob(filepath.Join(migrationsDir, "*.up.sql"))
	if err != nil || len(upFiles) == 0 {
		t.Fatalf("no migrations found in %s: %v", migrationsDir, err)
	}
	sort.Strings(upFiles) // 001_, 002_, ... apply in numeric order
	for _, f := range append(upFiles, seedFile) {
		runSQLFile(t, pool, f)
	}
	return pool
}

// runSQLFile executes a whole .sql file. With no query arguments, pgx uses
// PostgreSQL's simple protocol, which accepts several statements at once.
func runSQLFile(t *testing.T, pool *pgxpool.Pool, path string) {
	t.Helper()
	sql, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), string(sql)); err != nil {
		t.Fatalf("apply %s: %v", filepath.Base(path), err)
	}
}

func countRows(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func newService(pool *pgxpool.Pool) *OrderService {
	return NewOrderService(pool, repository.NewOrderRepository(nil)) // nil metrics: not under test
}

// Seed data: item 1 is a ₹199 Cheese Burger at restaurant 1; item 3 belongs to restaurant 2.
var burgerX2 = model.CreateOrderRequest{CustomerID: 1, RestaurantID: 1, ItemID: 1, Quantity: 2}

func TestCreateOrderWritesOrderItemAndOutboxEvent(t *testing.T) {
	pool := newTestDB(t)
	ctx := context.Background()

	resp, replayed, err := newService(pool).CreateOrder(ctx, burgerX2, "")
	if err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}
	if replayed {
		t.Error("first request was reported as a replay")
	}
	if resp.TotalAmountPaise != 39800 {
		t.Errorf("total = %d paise, want 39800 (2 x ₹199 menu price)", resp.TotalAmountPaise)
	}

	// The order and its line item were written with the server-side price.
	var status string
	var qty int
	var price string
	err = pool.QueryRow(ctx, `
        SELECT o.status, oi.quantity, oi.price::TEXT
        FROM orders o JOIN order_items oi ON oi.order_id = o.order_id
        WHERE o.order_id = $1`, resp.OrderID).Scan(&status, &qty, &price)
	if err != nil {
		t.Fatalf("read order back: %v", err)
	}
	if status != "PENDING" || qty != 2 || price != "199.00" {
		t.Errorf("stored order = (%s, qty %d, price %s), want (PENDING, qty 2, price 199.00)", status, qty, price)
	}

	// The trigger wrote exactly one outbox event, in the same transaction.
	if n := countRows(t, pool, `SELECT COUNT(*) FROM order_outbox WHERE order_id = $1 AND event_type = 'order_created' AND processed_at IS NULL`, resp.OrderID); n != 1 {
		t.Errorf("outbox events for order = %d, want 1", n)
	}
}

// The core idempotency guarantee: many simultaneous retries of one request
// produce exactly one order, and every caller gets that same order back.
func TestConcurrentRequestsWithSameKeyCreateOneOrder(t *testing.T) {
	pool := newTestDB(t)
	svc := newService(pool)
	const requests = 10

	type result struct {
		resp     *model.CreateOrderResponse
		replayed bool
		err      error
	}
	results := make([]result, requests)

	// start is closed once every goroutine is ready, so they hit the database
	// at the same moment instead of one after another.
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range requests {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			resp, replayed, err := svc.CreateOrder(context.Background(), burgerX2, "same-key")
			results[i] = result{resp, replayed, err} // each goroutine writes only its own slot: no data race
		}()
	}
	close(start)
	wg.Wait()

	created := 0
	for i, r := range results {
		if r.err != nil {
			t.Fatalf("request %d failed: %v", i, r.err)
		}
		if r.resp.OrderID != results[0].resp.OrderID {
			t.Errorf("request %d got order %d, request 0 got %d", i, r.resp.OrderID, results[0].resp.OrderID)
		}
		if !r.replayed {
			created++
		}
	}
	if created != 1 {
		t.Errorf("%d requests reported creating an order, want exactly 1", created)
	}
	if n := countRows(t, pool, `SELECT COUNT(*) FROM orders`); n != 1 {
		t.Errorf("orders in database = %d, want 1", n)
	}
	if n := countRows(t, pool, `SELECT COUNT(*) FROM order_outbox`); n != 1 {
		t.Errorf("outbox events = %d, want 1 (losing racers must roll back their event too)", n)
	}
}

func TestKeyReusedWithDifferentBodyIsRejected(t *testing.T) {
	pool := newTestDB(t)
	svc := newService(pool)
	ctx := context.Background()

	if _, _, err := svc.CreateOrder(ctx, burgerX2, "key-1"); err != nil {
		t.Fatalf("first request: %v", err)
	}

	different := burgerX2
	different.Quantity = 3
	_, _, err := svc.CreateOrder(ctx, different, "key-1")
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("err = %v, want ErrIdempotencyConflict", err)
	}
	if n := countRows(t, pool, `SELECT COUNT(*) FROM orders`); n != 1 {
		t.Errorf("orders in database = %d, want 1", n)
	}
}

// A failed order must leave nothing behind: no order, no line item, no event.
func TestInvalidOrdersWriteNothing(t *testing.T) {
	pool := newTestDB(t)
	svc := newService(pool)
	ctx := context.Background()

	tests := []struct {
		name string
		req  model.CreateOrderRequest
		want error
	}{
		{"item from another restaurant", model.CreateOrderRequest{CustomerID: 1, RestaurantID: 1, ItemID: 3, Quantity: 1}, ErrItemNotFound},
		{"unknown customer", model.CreateOrderRequest{CustomerID: 999, RestaurantID: 1, ItemID: 1, Quantity: 1}, ErrInvalidReference},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := svc.CreateOrder(ctx, tc.req, ""); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}

	for _, table := range []string{"orders", "order_items", "order_outbox", "idempotency_keys"} {
		if n := countRows(t, pool, "SELECT COUNT(*) FROM "+table); n != 0 {
			t.Errorf("%s has %d rows after failed orders, want 0", table, n)
		}
	}
}
