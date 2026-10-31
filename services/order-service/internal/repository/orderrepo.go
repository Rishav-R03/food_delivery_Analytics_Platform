package repository

import (
	"context"
	"orderservice/internal/metrics"
	"orderservice/internal/model"
	"time"

	"github.com/jackc/pgx/v5"
)

// Querier is satisfied by both *pgxpool.Pool and pgx.Tx.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type OrderRepository struct {
	metrics *metrics.Metrics
}

func NewOrderRepository(m *metrics.Metrics) *OrderRepository {
	return &OrderRepository{metrics: m}
}

// GetItemPricePaise returns the menu price of an item, only if it belongs to the restaurant.
// Returns pgx.ErrNoRows otherwise.
func (r *OrderRepository) GetItemPricePaise(ctx context.Context, tx pgx.Tx, itemID int, restaurantID int) (int64, error) {
	defer r.observe("select_item_price", time.Now())

	var pricePaise int64
	err := tx.QueryRow(ctx, `SELECT (price * 100)::BIGINT FROM menu_items WHERE item_id = $1 AND restaurant_id = $2`, itemID, restaurantID).Scan(&pricePaise)
	return pricePaise, err
}

func (r *OrderRepository) CreateOrder(
	ctx context.Context,
	tx pgx.Tx,
	customerID int,
	restaurantID int,
) (int64, error) {
	defer r.observe("insert_order", time.Now())

	var orderID int64
	err := tx.QueryRow(ctx, `INSERT INTO orders (customer_id,restaurant_id,status) VALUES ($1,$2,'PENDING') RETURNING order_id`, customerID, restaurantID).Scan(&orderID)
	return orderID, err
}

func (r *OrderRepository) CreateOrderItem(ctx context.Context, tx pgx.Tx, orderID int64, itemID int, quantity int, pricePaise int64) error {
	defer r.observe("insert_order_item", time.Now())

	_, err := tx.Exec(ctx, `INSERT INTO order_items (order_id,item_id,quantity,price) VALUES ($1,$2,$3,$4::NUMERIC / 100)`, orderID, itemID, quantity, pricePaise)
	return err
}

// GetIdempotencyRecord returns pgx.ErrNoRows if the key has not been used.
func (r *OrderRepository) GetIdempotencyRecord(ctx context.Context, db Querier, key string) (*model.IdempotencyRecord, error) {
	defer r.observe("select_idempotency_key", time.Now())

	var rec model.IdempotencyRecord
	err := db.QueryRow(ctx, `SELECT request_hash, order_id, total_amount_paise FROM idempotency_keys WHERE idempotency_key = $1`, key).Scan(&rec.RequestHash, &rec.OrderID, &rec.TotalAmountPaise)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// SaveIdempotencyKey returns false if another transaction already stored this key.
// When two requests race, the unique index makes the second one wait for the first to commit.
func (r *OrderRepository) SaveIdempotencyKey(ctx context.Context, tx pgx.Tx, key string, requestHash string, orderID int64, totalPaise int64) (bool, error) {
	defer r.observe("insert_idempotency_key", time.Now())

	tag, err := tx.Exec(ctx, `INSERT INTO idempotency_keys (idempotency_key,request_hash,order_id,total_amount_paise) VALUES ($1,$2,$3,$4) ON CONFLICT (idempotency_key) DO NOTHING`, key, requestHash, orderID, totalPaise)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// observe records how long a database operation took, labelled by operation.
func (r *OrderRepository) observe(operation string, start time.Time) {
	if r.metrics != nil {
		r.metrics.DBQueryDurationSeconds.WithLabelValues(operation).Observe(time.Since(start).Seconds())
	}
}
