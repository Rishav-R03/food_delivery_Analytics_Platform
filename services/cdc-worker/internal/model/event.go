package model

import "time"

// OutboxEvent is a row in the OLTP order_outbox table, written by the order trigger
// in the same transaction as the order itself.
type OutboxEvent struct {
	EventID   int64
	OrderID   int64
	Attempts  int
	CreatedAt time.Time
}

// ReconciliationBucket compares one (day, restaurant) slice of OLTP against OLAP.
type ReconciliationBucket struct {
	DateKey          int   `json:"date_key"`
	RestaurantID     int64 `json:"restaurant_id"`
	OLTPOrders       int64 `json:"oltp_orders"`
	OLAPOrders       int64 `json:"olap_orders"`
	OLTPRevenuePaise int64 `json:"oltp_revenue_paise"`
	OLAPRevenuePaise int64 `json:"olap_revenue_paise"`
}

type ReconciliationReport struct {
	CheckedAt time.Time `json:"checked_at"`
	// Status is "ok", "lagging" (mismatches while events are still pending) or "mismatch".
	Status              string                 `json:"status"`
	BucketsChecked      int                    `json:"buckets_checked"`
	OLTPOrders          int64                  `json:"oltp_orders"`
	OLAPOrders          int64                  `json:"olap_orders"`
	OLTPRevenuePaise    int64                  `json:"oltp_revenue_paise"`
	OLAPRevenuePaise    int64                  `json:"olap_revenue_paise"`
	PendingOutboxEvents int64                  `json:"pending_outbox_events"`
	DeadLetterEvents    int64                  `json:"dead_letter_events"`
	Mismatches          []ReconciliationBucket `json:"mismatches"`
}
