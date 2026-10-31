-- The trigger now writes a durable outbox row in the same transaction as the
-- order, and NOTIFY becomes only a wake-up signal. If the CDC worker is down,
-- the outbox row waits for it instead of the event being lost.
CREATE OR REPLACE FUNCTION notify_order_created()
RETURNS trigger
AS $$
BEGIN

    INSERT INTO order_outbox (order_id, event_type)
    VALUES (NEW.order_id, 'order_created');

    PERFORM pg_notify(
        'order_events',
        NEW.order_id::TEXT
    );

    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Backfill: enqueue every existing order so anything missed before the outbox
-- existed is synced. Safe because the fact-table load is an idempotent upsert.
INSERT INTO order_outbox (order_id, event_type)
SELECT order_id, 'order_backfill'
FROM orders;
