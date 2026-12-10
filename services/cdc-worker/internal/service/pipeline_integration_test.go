//go:build integration

// Integration tests for the CDC pipeline: real OLTP and OLAP databases (one
// PostgreSQL container holding both), the project's own migrations, and the
// real OutboxProcessor, SyncService and Reconciler.
//
// They only compile with the "integration" build tag:
//
//	go test -tags integration ./internal/service/
package service

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

// Paths are relative to this package's directory, where `go test` runs.
const (
	oltpMigrations = "../../../../database/oltp/migrations"
	olapMigrations = "../../../../database/olap"
	seedFile       = "../../../../database/oltp/seed/seed.sql"
)

// pipeline holds everything one test needs. Every test gets a fresh container,
// so tests never see each other's data.
type pipeline struct {
	source     *pgxpool.Pool // OLTP "orders" database
	target     *pgxpool.Pool // OLAP "analytics" database
	processor  *OutboxProcessor
	reconciler *Reconciler
}

func newPipeline(t *testing.T) *pipeline {
	t.Helper()
	ctx := context.Background()

	ctr, err := postgres.Run(ctx, "postgres:16",
		postgres.WithDatabase("orders"),
		postgres.WithUsername("postgres"),
		postgres.WithPassword("postgres"),
		postgres.BasicWaitStrategies(),
	)
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatalf("start postgres container: %v", err)
	}
	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}

	source := connect(t, dsn, "orders")
	// The worker only sees two connection URLs, so a second database in the
	// same container is enough to stand in for the separate OLAP server.
	if _, err := source.Exec(ctx, "CREATE DATABASE analytics"); err != nil {
		t.Fatal(err)
	}
	target := connect(t, dsn, "analytics")

	applyMigrations(t, source, oltpMigrations)
	runSQLFile(t, source, seedFile)
	applyMigrations(t, target, olapMigrations)

	// nil metrics: every component checks for nil, and metrics are not under test.
	syncService := NewSyncService(source, target, nil)
	return &pipeline{
		source:     source,
		target:     target,
		processor:  NewOutboxProcessor(source, syncService, nil),
		reconciler: NewReconciler(source, target, nil),
	}
}

// connect opens a pool to the named database on the container's server.
func connect(t *testing.T, dsn, database string) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = database
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func applyMigrations(t *testing.T, pool *pgxpool.Pool, dir string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.up.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations found in %s: %v", dir, err)
	}
	sort.Strings(files)
	for _, f := range files {
		runSQLFile(t, pool, f)
	}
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

// placeOrder writes an order the way order-service does: order and line item in
// one transaction, priced from the menu. The trigger adds the outbox event.
func (p *pipeline) placeOrder(t *testing.T, customerID, restaurantID, itemID, quantity int) int64 {
	t.Helper()
	ctx := context.Background()
	tx, err := p.source.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	var orderID int64
	err = tx.QueryRow(ctx, `INSERT INTO orders (customer_id, restaurant_id, status) VALUES ($1, $2, 'PENDING') RETURNING order_id`,
		customerID, restaurantID).Scan(&orderID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO order_items (order_id, item_id, quantity, price) SELECT $1, item_id, $3, price FROM menu_items WHERE item_id = $2`,
		orderID, itemID, quantity)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return orderID
}

func count(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// Seed data: item 1 = ₹199 Cheese Burger (restaurant 1, Bangalore),
// item 3 = ₹499 Farmhouse Pizza (restaurant 2); customer 1 = John Doe.

// The happy path end to end, including catch-up: orders written while no worker
// is running wait in the outbox, then one drain syncs them all.
func TestPipelineSyncsOrdersAndReconciles(t *testing.T) {
	p := newPipeline(t)
	ctx := context.Background()

	burgerOrder := p.placeOrder(t, 1, 1, 1, 2) // 2 x ₹199 = ₹398
	p.placeOrder(t, 2, 2, 3, 1)                // 1 x ₹499

	// Before the worker runs, OLAP is behind but events are pending: "lagging".
	report, err := p.reconciler.Reconcile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "lagging" || report.PendingOutboxEvents != 2 {
		t.Fatalf("before sync: status %q with %d pending, want lagging with 2", report.Status, report.PendingOutboxEvents)
	}

	p.processor.drain(ctx)

	// The fact row is denormalized: names and city copied in, totals computed.
	var restaurant, city, customer, amount, status string
	var items, dateKey int
	err = p.target.QueryRow(ctx, `
        SELECT restaurant_name, restaurant_city, customer_name, total_item_count,
               total_order_amount::TEXT, order_status, date_key
        FROM fact_order_sales WHERE order_id = $1`, burgerOrder).
		Scan(&restaurant, &city, &customer, &items, &amount, &status, &dateKey)
	if err != nil {
		t.Fatalf("fact row for order %d: %v", burgerOrder, err)
	}
	if restaurant != "Burger House" || city != "Bangalore" || customer != "John Doe" || items != 2 || amount != "398.00" || status != "PENDING" {
		t.Errorf("fact row = (%s, %s, %s, %d items, %s, %s), want (Burger House, Bangalore, John Doe, 2 items, 398.00, PENDING)",
			restaurant, city, customer, items, amount, status)
	}
	wantDateKey := count(t, p.source, `SELECT TO_CHAR(created_at, 'YYYYMMDD')::INT FROM orders WHERE order_id = $1`, burgerOrder)
	if dateKey != wantDateKey {
		t.Errorf("date_key = %d, want %d", dateKey, wantDateKey)
	}

	if n := count(t, p.source, `SELECT COUNT(*) FROM order_outbox WHERE processed_at IS NULL`); n != 0 {
		t.Errorf("%d outbox events still unprocessed, want 0", n)
	}

	report, err = p.reconciler.Reconcile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "ok" || report.OLAPOrders != 2 || report.OLAPRevenuePaise != 89700 || report.OLTPRevenuePaise != 89700 {
		t.Errorf("after sync: status %q, OLAP %d orders, revenue OLTP %d / OLAP %d paise; want ok, 2 orders, 89700 / 89700",
			report.Status, report.OLAPOrders, report.OLTPRevenuePaise, report.OLAPRevenuePaise)
	}
}

// At-least-once delivery means an event can arrive twice, for example if the
// worker crashes after writing to OLAP but before marking the event processed.
// The upsert on order_id must make the second delivery harmless.
func TestRedeliveredEventIsNotDoubleCounted(t *testing.T) {
	p := newPipeline(t)
	ctx := context.Background()

	orderID := p.placeOrder(t, 1, 1, 1, 2)
	p.processor.drain(ctx)

	// Simulate the crash: the event looks unprocessed again.
	if _, err := p.source.Exec(ctx, `UPDATE order_outbox SET processed_at = NULL WHERE order_id = $1`, orderID); err != nil {
		t.Fatal(err)
	}
	p.processor.drain(ctx)

	if n := count(t, p.target, `SELECT COUNT(*) FROM fact_order_sales WHERE order_id = $1`, orderID); n != 1 {
		t.Fatalf("fact rows for order = %d, want 1", n)
	}
	report, err := p.reconciler.Reconcile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "ok" || report.OLAPRevenuePaise != 39800 {
		t.Errorf("status %q with OLAP revenue %d paise, want ok with 39800", report.Status, report.OLAPRevenuePaise)
	}
}

// When OLAP keeps failing, each drain counts one failed attempt; after
// maxAttempts the event is dead-lettered: kept for inspection, no longer retried,
// and reported by reconciliation as a real mismatch.
func TestFailingEventIsRetriedThenDeadLettered(t *testing.T) {
	p := newPipeline(t)
	ctx := context.Background()

	orderID := p.placeOrder(t, 1, 1, 1, 1)

	// Break the OLAP side: the upsert's table no longer exists.
	if _, err := p.target.Exec(ctx, `ALTER TABLE fact_order_sales RENAME TO fact_order_sales_broken`); err != nil {
		t.Fatal(err)
	}
	for range maxAttempts {
		p.processor.drain(ctx)
	}

	var attempts int
	var lastError *string
	err := p.source.QueryRow(ctx, `SELECT attempts, last_error FROM order_outbox WHERE order_id = $1`, orderID).Scan(&attempts, &lastError)
	if err != nil {
		t.Fatal(err)
	}
	if attempts != maxAttempts || lastError == nil {
		t.Fatalf("attempts = %d, last_error set = %v; want %d and true", attempts, lastError != nil, maxAttempts)
	}

	// Repair OLAP. A dead-lettered event stays put until someone intervenes.
	if _, err := p.target.Exec(ctx, `ALTER TABLE fact_order_sales_broken RENAME TO fact_order_sales`); err != nil {
		t.Fatal(err)
	}
	p.processor.drain(ctx)
	if n := count(t, p.target, `SELECT COUNT(*) FROM fact_order_sales`); n != 0 {
		t.Errorf("dead-lettered event was synced anyway: %d fact rows", n)
	}

	report, err := p.reconciler.Reconcile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "mismatch" || report.DeadLetterEvents != 1 || report.PendingOutboxEvents != 0 {
		t.Errorf("status %q, dead-letter %d, pending %d; want mismatch, 1, 0",
			report.Status, report.DeadLetterEvents, report.PendingOutboxEvents)
	}
}
