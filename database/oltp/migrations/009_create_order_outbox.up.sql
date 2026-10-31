CREATE TABLE order_outbox (

    event_id BIGSERIAL PRIMARY KEY,

    order_id BIGINT NOT NULL,

    event_type VARCHAR(50) NOT NULL,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    processed_at TIMESTAMPTZ,

    attempts INT NOT NULL DEFAULT 0,

    last_error TEXT,

    CONSTRAINT fk_outbox_order
        FOREIGN KEY (order_id)
        REFERENCES orders(order_id)
        ON DELETE CASCADE
);

-- Keeps the worker's "next unprocessed events" scan small as the table grows.
CREATE INDEX idx_outbox_pending
ON order_outbox(event_id)
WHERE processed_at IS NULL;
