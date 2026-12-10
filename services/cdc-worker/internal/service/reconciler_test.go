package service

import (
	"testing"
	"time"

	"cdcworker/internal/model"
)

// bucket builds one (day, restaurant) comparison row for test input.
func bucket(day int, restaurant int64, oltpOrders, olapOrders, oltpPaise, olapPaise int64) *model.ReconciliationBucket {
	return &model.ReconciliationBucket{
		DateKey: day, RestaurantID: restaurant,
		OLTPOrders: oltpOrders, OLAPOrders: olapOrders,
		OLTPRevenuePaise: oltpPaise, OLAPRevenuePaise: olapPaise,
	}
}

func buckets(bs ...*model.ReconciliationBucket) map[bucketKey]*model.ReconciliationBucket {
	m := make(map[bucketKey]*model.ReconciliationBucket)
	for _, b := range bs {
		m[bucketKey{dateKey: b.DateKey, restaurantID: b.RestaurantID}] = b
	}
	return m
}

func TestBuildReportStatus(t *testing.T) {
	tests := []struct {
		name           string
		buckets        map[bucketKey]*model.ReconciliationBucket
		pending        int64
		wantStatus     string
		wantMismatches int
	}{
		{
			name:       "no data at all is ok",
			buckets:    buckets(),
			wantStatus: "ok",
		},
		{
			name: "both sides agree",
			buckets: buckets(
				bucket(20261210, 1, 3, 3, 59700, 59700),
				bucket(20261210, 2, 1, 1, 49900, 49900),
			),
			wantStatus: "ok",
		},
		{
			name:           "OLAP behind while events are pending is lagging",
			buckets:        buckets(bucket(20261210, 1, 3, 2, 59700, 39800)),
			pending:        1,
			wantStatus:     "lagging",
			wantMismatches: 1,
		},
		{
			name:           "difference with nothing pending is a real mismatch",
			buckets:        buckets(bucket(20261210, 1, 3, 2, 59700, 39800)),
			pending:        0,
			wantStatus:     "mismatch",
			wantMismatches: 1,
		},
		{
			// Same order count but different money: still a mismatch.
			name:           "revenue differs even though counts match",
			buckets:        buckets(bucket(20261210, 1, 2, 2, 39800, 39700)),
			wantStatus:     "mismatch",
			wantMismatches: 1,
		},
		{
			// An order only OLAP knows about: OLTP side is zero.
			name:           "order present only in OLAP",
			buckets:        buckets(bucket(20261210, 1, 0, 1, 0, 19900)),
			wantStatus:     "mismatch",
			wantMismatches: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			report := buildReport(tc.buckets, tc.pending, 0, time.Now())

			if report.Status != tc.wantStatus {
				t.Errorf("Status = %q, want %q", report.Status, tc.wantStatus)
			}
			if len(report.Mismatches) != tc.wantMismatches {
				t.Errorf("got %d mismatches, want %d", len(report.Mismatches), tc.wantMismatches)
			}
			if report.Mismatches == nil {
				// nil would encode as JSON null; the API promises an array.
				t.Error("Mismatches is nil, want an empty slice")
			}
		})
	}
}

func TestBuildReportTotalsAndOrdering(t *testing.T) {
	report := buildReport(buckets(
		bucket(20261211, 1, 1, 0, 100, 0), // mismatch, later day
		bucket(20261210, 2, 1, 0, 200, 0), // mismatch, earlier day, restaurant 2
		bucket(20261210, 1, 2, 0, 300, 0), // mismatch, earlier day, restaurant 1
		bucket(20261209, 1, 5, 5, 500, 500),
	), 0, 2, time.Now())

	if report.BucketsChecked != 4 {
		t.Errorf("BucketsChecked = %d, want 4", report.BucketsChecked)
	}
	if report.OLTPOrders != 9 || report.OLAPOrders != 5 {
		t.Errorf("order totals = %d/%d, want 9/5", report.OLTPOrders, report.OLAPOrders)
	}
	if report.OLTPRevenuePaise != 1100 || report.OLAPRevenuePaise != 500 {
		t.Errorf("revenue totals = %d/%d, want 1100/500", report.OLTPRevenuePaise, report.OLAPRevenuePaise)
	}
	if report.DeadLetterEvents != 2 {
		t.Errorf("DeadLetterEvents = %d, want 2", report.DeadLetterEvents)
	}

	// Map iteration order in Go is random, so the report must sort explicitly.
	want := []bucketKey{{20261210, 1}, {20261210, 2}, {20261211, 1}}
	if len(report.Mismatches) != len(want) {
		t.Fatalf("got %d mismatches, want %d", len(report.Mismatches), len(want))
	}
	for i, m := range report.Mismatches {
		got := bucketKey{dateKey: m.DateKey, restaurantID: m.RestaurantID}
		if got != want[i] {
			t.Errorf("mismatch[%d] = %+v, want %+v", i, got, want[i])
		}
	}
}
