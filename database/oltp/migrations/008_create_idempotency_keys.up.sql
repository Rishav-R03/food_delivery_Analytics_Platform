CREATE TABLE idempotency_keys (

    idempotency_key VARCHAR(255) PRIMARY KEY,

    request_hash CHAR(64) NOT NULL,

    order_id BIGINT NOT NULL,

    total_amount_paise BIGINT NOT NULL,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT fk_idempotency_order
        FOREIGN KEY (order_id)
        REFERENCES orders(order_id)
        ON DELETE CASCADE
);
