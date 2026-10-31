package service

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cdcworker/internal/metrics"
	"cdcworker/internal/model"
)

const (
	batchSize    = 100
	maxAttempts  = 5 // after this many failed batches an event is dead-lettered
	syncRetries  = 3 // in-process retries per batch, with exponential backoff
	baseBackoff  = 100 * time.Millisecond
	syncTimeout  = 5 * time.Second
	pollInterval = 5 * time.Second // safety net in case a notification is missed
)

// OutboxProcessor delivers order_outbox events to OLAP at least once.
// Combined with the idempotent upsert in SyncService, each order is counted exactly once.
type OutboxProcessor struct {
	source  *pgxpool.Pool
	sync    *SyncService
	metrics *metrics.Metrics
}

func NewOutboxProcessor(source *pgxpool.Pool, sync *SyncService, m *metrics.Metrics) *OutboxProcessor {
	return &OutboxProcessor{
		source:  source,
		sync:    sync,
		metrics: m,
	}
}

// Run drains the outbox on startup (catching up on anything written while the worker
// was down), then again on every wake-up signal or poll tick until ctx is cancelled.
func (p *OutboxProcessor) Run(ctx context.Context, wake <-chan struct{}) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		p.drain(ctx)

		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
		}
	}
}

func (p *OutboxProcessor) drain(ctx context.Context) {
	for ctx.Err() == nil {
		fetched, succeeded, err := p.processBatch(ctx)
		if err != nil {
			log.Printf("outbox batch failed: %v", err)
			break
		}
		// Stop when the backlog is empty, or when nothing succeeded so failing
		// events are not retried in a tight loop.
		if fetched < batchSize || succeeded == 0 {
			break
		}
	}
	p.updateBacklogGauges(ctx)
}

// processBatch locks a batch of pending events with FOR UPDATE SKIP LOCKED, so several
// worker replicas can run safely without processing the same event concurrently.
// If the worker crashes before commit, the events are simply picked up again.
func (p *OutboxProcessor) processBatch(ctx context.Context) (fetched int, succeeded int, err error) {
	tx, err := p.source.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
        SELECT event_id, order_id, attempts, created_at
        FROM order_outbox
        WHERE processed_at IS NULL AND attempts < $1
        ORDER BY event_id
        LIMIT $2
        FOR UPDATE SKIP LOCKED
    `, maxAttempts, batchSize)
	if err != nil {
		return 0, 0, err
	}
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[model.OutboxEvent])
	if err != nil {
		return 0, 0, err
	}

	for _, e := range events {
		if syncErr := p.syncWithRetry(ctx, e.OrderID); syncErr != nil {
			_, err = tx.Exec(ctx, `UPDATE order_outbox SET attempts = attempts + 1, last_error = $2 WHERE event_id = $1`, e.EventID, syncErr.Error())
			if err != nil {
				return 0, 0, err
			}
			if e.Attempts+1 >= maxAttempts {
				log.Printf("dead-lettered outbox event %d (order %d): %v", e.EventID, e.OrderID, syncErr)
			}
			continue
		}

		_, err = tx.Exec(ctx, `UPDATE order_outbox SET processed_at = NOW() WHERE event_id = $1`, e.EventID)
		if err != nil {
			return 0, 0, err
		}
		if p.metrics != nil {
			p.metrics.CDCReplicationLagSeconds.Set(time.Since(e.CreatedAt).Seconds())
		}
		log.Printf("synced order %d", e.OrderID)
		succeeded++
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, 0, err
	}
	return len(events), succeeded, nil
}

func (p *OutboxProcessor) syncWithRetry(ctx context.Context, orderID int64) error {
	for attempt := 0; ; attempt++ {
		// Bound each attempt so a hung connection cannot stall the whole batch.
		attemptCtx, cancel := context.WithTimeout(ctx, syncTimeout)
		err := p.sync.SyncOrder(attemptCtx, orderID)
		cancel()
		if err == nil || attempt == syncRetries-1 {
			return err
		}
		if p.metrics != nil {
			p.metrics.CDCSyncRetriesTotal.Inc()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(baseBackoff << attempt):
		}
	}
}

func (p *OutboxProcessor) updateBacklogGauges(ctx context.Context) {
	pending, deadLetter, err := OutboxBacklog(ctx, p.source)
	if err != nil {
		log.Printf("failed to read outbox backlog: %v", err)
		return
	}
	if p.metrics != nil {
		p.metrics.CDCOutboxPending.Set(float64(pending))
		p.metrics.CDCOutboxDeadLetter.Set(float64(deadLetter))
	}
}

// OutboxBacklog returns how many events are still waiting to be synced, and how many
// have exhausted their retries (dead-lettered).
func OutboxBacklog(ctx context.Context, source *pgxpool.Pool) (pending int64, deadLetter int64, err error) {
	err = source.QueryRow(ctx, `
        SELECT
            COUNT(*) FILTER (WHERE attempts < $1),
            COUNT(*) FILTER (WHERE attempts >= $1)
        FROM order_outbox
        WHERE processed_at IS NULL
    `, maxAttempts).Scan(&pending, &deadLetter)
	if err != nil {
		return 0, 0, fmt.Errorf("outbox backlog query: %w", err)
	}
	return pending, deadLetter, nil
}
