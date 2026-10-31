package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
)

type Metrics struct {
	CDCEventsProcessedTotal  *prometheus.CounterVec
	CDCSyncFailuresTotal     *prometheus.CounterVec
	CDCSyncDurationSeconds   *prometheus.HistogramVec
	CDCSyncRetriesTotal      prometheus.Counter
	CDCReplicationLagSeconds prometheus.Gauge
	CDCOutboxPending         prometheus.Gauge
	CDCOutboxDeadLetter      prometheus.Gauge
	ReconciliationMismatches prometheus.Gauge
	ReconciliationLastRun    prometheus.Gauge
}

func NewMetrics() *Metrics {
	m := &Metrics{
		CDCEventsProcessedTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "cdc_events_processed_total",
				Help: "Total number of CDC events processed by the worker",
			},
			[]string{"event_type"},
		),
		CDCSyncFailuresTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "cdc_sync_failures_total",
				Help: "Total number of failed sync attempts, by reason",
			},
			[]string{"event_type", "reason"},
		),
		CDCSyncDurationSeconds: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "cdc_sync_duration_seconds",
				Help:    "Time taken to process and sync CDC event to OLAP target",
				Buckets: []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5},
			},
			[]string{"event_type"},
		),
		CDCSyncRetriesTotal: prometheus.NewCounter(
			prometheus.CounterOpts{
				Name: "cdc_sync_retries_total",
				Help: "Total number of in-process retries after a failed sync attempt",
			},
		),
		CDCReplicationLagSeconds: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Name: "cdc_replication_lag_seconds",
				Help: "Seconds between an order's outbox event being written and it landing in OLAP, for the most recent event",
			},
		),
		CDCOutboxPending: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Name: "cdc_outbox_pending_events",
				Help: "Outbox events not yet synced to OLAP (backlog)",
			},
		),
		CDCOutboxDeadLetter: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Name: "cdc_outbox_dead_letter_events",
				Help: "Outbox events that exhausted all retry attempts and need manual inspection",
			},
		),
		ReconciliationMismatches: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Name: "reconciliation_mismatches",
				Help: "Number of (day, restaurant) buckets where OLTP and OLAP order count or revenue differ",
			},
		),
		ReconciliationLastRun: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Name: "reconciliation_last_run_timestamp_seconds",
				Help: "Unix time of the last completed reconciliation run",
			},
		),
	}

	prometheus.MustRegister(
		m.CDCEventsProcessedTotal,
		m.CDCSyncFailuresTotal,
		m.CDCSyncDurationSeconds,
		m.CDCSyncRetriesTotal,
		m.CDCReplicationLagSeconds,
		m.CDCOutboxPending,
		m.CDCOutboxDeadLetter,
		m.ReconciliationMismatches,
		m.ReconciliationLastRun,
	)

	return m
}
