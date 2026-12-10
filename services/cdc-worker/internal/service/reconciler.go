package service

import (
	"context"
	"fmt"
	"log"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"cdcworker/internal/metrics"
	"cdcworker/internal/model"
)

const reconcileInterval = time.Minute

type bucketKey struct {
	dateKey      int
	restaurantID int64
}

// Reconciler checks that OLAP agrees with OLTP: for every (day, restaurant) the order
// count and revenue must match exactly. This is the proof that the pipeline neither
// loses nor double-counts money.
type Reconciler struct {
	source  *pgxpool.Pool
	target  *pgxpool.Pool
	metrics *metrics.Metrics
}

func NewReconciler(source *pgxpool.Pool, target *pgxpool.Pool, m *metrics.Metrics) *Reconciler {
	return &Reconciler{
		source:  source,
		target:  target,
		metrics: m,
	}
}

// Run reconciles periodically and publishes the result as metrics until ctx is cancelled.
func (r *Reconciler) Run(ctx context.Context) {
	ticker := time.NewTicker(reconcileInterval)
	defer ticker.Stop()

	for {
		report, err := r.Reconcile(ctx)
		if err != nil {
			log.Printf("reconciliation failed: %v", err)
		} else if report.Status != "ok" {
			log.Printf("reconciliation %s: %d mismatched buckets, %d pending events",
				report.Status, len(report.Mismatches), report.PendingOutboxEvents)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *Reconciler) Reconcile(ctx context.Context) (*model.ReconciliationReport, error) {
	buckets := make(map[bucketKey]*model.ReconciliationBucket)
	bucket := func(k bucketKey) *model.ReconciliationBucket {
		b, ok := buckets[k]
		if !ok {
			b = &model.ReconciliationBucket{DateKey: k.dateKey, RestaurantID: k.restaurantID}
			buckets[k] = b
		}
		return b
	}

	// date_key is derived exactly as SyncService derives it, so buckets line up.
	oltpQuery := `
        SELECT
            TO_CHAR(o.created_at, 'YYYYMMDD')::INTEGER,
            o.restaurant_id,
            COUNT(DISTINCT o.order_id),
            (COALESCE(SUM(oi.quantity * oi.price), 0) * 100)::BIGINT
        FROM orders o
        LEFT JOIN order_items oi ON oi.order_id = o.order_id
        GROUP BY 1, 2
    `
	err := scanBuckets(ctx, r.source, oltpQuery, func(k bucketKey, orders, revenue int64) {
		b := bucket(k)
		b.OLTPOrders, b.OLTPRevenuePaise = orders, revenue
	})
	if err != nil {
		return nil, fmt.Errorf("oltp aggregate: %w", err)
	}

	olapQuery := `
        SELECT
            date_key,
            restaurant_id,
            COUNT(*),
            (COALESCE(SUM(total_order_amount), 0) * 100)::BIGINT
        FROM fact_order_sales
        GROUP BY 1, 2
    `
	err = scanBuckets(ctx, r.target, olapQuery, func(k bucketKey, orders, revenue int64) {
		b := bucket(k)
		b.OLAPOrders, b.OLAPRevenuePaise = orders, revenue
	})
	if err != nil {
		return nil, fmt.Errorf("olap aggregate: %w", err)
	}

	pending, deadLetter, err := OutboxBacklog(ctx, r.source)
	if err != nil {
		return nil, err
	}

	report := buildReport(buckets, pending, deadLetter, time.Now().UTC())

	if r.metrics != nil {
		r.metrics.ReconciliationMismatches.Set(float64(len(report.Mismatches)))
		r.metrics.ReconciliationLastRun.SetToCurrentTime()
	}
	return report, nil
}

// buildReport is the decision logic of reconciliation, kept free of database
// access so it can be unit-tested with plain data: it totals both sides, lists
// the buckets that disagree (sorted by day, then restaurant) and sets Status.
func buildReport(buckets map[bucketKey]*model.ReconciliationBucket, pending, deadLetter int64, checkedAt time.Time) *model.ReconciliationReport {
	report := &model.ReconciliationReport{
		CheckedAt:           checkedAt,
		BucketsChecked:      len(buckets),
		PendingOutboxEvents: pending,
		DeadLetterEvents:    deadLetter,
		Mismatches:          []model.ReconciliationBucket{},
	}
	for _, b := range buckets {
		report.OLTPOrders += b.OLTPOrders
		report.OLAPOrders += b.OLAPOrders
		report.OLTPRevenuePaise += b.OLTPRevenuePaise
		report.OLAPRevenuePaise += b.OLAPRevenuePaise
		if b.OLTPOrders != b.OLAPOrders || b.OLTPRevenuePaise != b.OLAPRevenuePaise {
			report.Mismatches = append(report.Mismatches, *b)
		}
	}
	sort.Slice(report.Mismatches, func(i, j int) bool {
		a, b := report.Mismatches[i], report.Mismatches[j]
		if a.DateKey != b.DateKey {
			return a.DateKey < b.DateKey
		}
		return a.RestaurantID < b.RestaurantID
	})

	switch {
	case len(report.Mismatches) == 0:
		report.Status = "ok"
	case pending > 0:
		report.Status = "lagging" // expected while the worker is catching up
	default:
		report.Status = "mismatch"
	}
	return report
}

func scanBuckets(ctx context.Context, pool *pgxpool.Pool, query string, fn func(k bucketKey, orders, revenue int64)) error {
	rows, err := pool.Query(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var k bucketKey
		var orders, revenue int64
		if err := rows.Scan(&k.dateKey, &k.restaurantID, &orders, &revenue); err != nil {
			return err
		}
		fn(k, orders, revenue)
	}
	return rows.Err()
}
