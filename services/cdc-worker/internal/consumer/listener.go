package consumer

import (
	"context"
	"log"
	"time"

	"github.com/lib/pq"
)

// Listen subscribes to order_events and signals wake whenever a notification arrives.
// Notifications carry no data the worker relies on: the outbox table is the source of
// truth, so a missed or coalesced notification only delays processing until the next poll.
func Listen(ctx context.Context, connStr string, wake chan<- struct{}) error {
	listener := pq.NewListener(connStr, 10*time.Second, time.Minute, nil)
	defer listener.Close()

	if err := listener.Listen("order_events"); err != nil {
		return err
	}
	log.Println("Listening on order_events")

	for {
		select {
		case <-ctx.Done():
			return nil
		// A nil notification means the connection was re-established; wake anyway
		// because events may have been written while we were disconnected.
		case <-listener.Notify:
			select {
			case wake <- struct{}{}:
			default: // a wake-up is already queued
			}
		}
	}
}
