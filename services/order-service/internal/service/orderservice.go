package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"orderservice/internal/model"
	"orderservice/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const currency = "INR"

var (
	ErrItemNotFound        = errors.New("item_id does not exist for this restaurant_id")
	ErrInvalidReference    = errors.New("customer_id or restaurant_id does not exist")
	ErrIdempotencyConflict = errors.New("Idempotency-Key was already used with a different request body")
)

type OrderService struct {
	pool *pgxpool.Pool
	repo *repository.OrderRepository
}

func NewOrderService(pool *pgxpool.Pool, repo *repository.OrderRepository) *OrderService {
	return &OrderService{
		pool: pool,
		repo: repo,
	}
}

// CreateOrder places an order. If idempotencyKey is non-empty and was used before with the
// same request, the original order is returned and replayed is true; no new order is created.
func (s *OrderService) CreateOrder(ctx context.Context, req model.CreateOrderRequest, idempotencyKey string) (resp *model.CreateOrderResponse, replayed bool, err error) {
	hash := requestHash(req)

	// Fast path for client retries: return the stored result without opening a transaction.
	if idempotencyKey != "" {
		resp, err := s.findPrevious(ctx, idempotencyKey, hash)
		if err != nil || resp != nil {
			return resp, resp != nil, err
		}
	}

	resp, committed, err := s.createInTx(ctx, req, idempotencyKey, hash)
	if err != nil {
		return nil, false, err
	}
	if !committed {
		// A concurrent request with the same key committed first; our order was rolled back.
		resp, err = s.findPrevious(ctx, idempotencyKey, hash)
		if err == nil && resp == nil {
			err = errors.New("idempotency record missing after conflict")
		}
		return resp, true, err
	}
	return resp, false, nil
}

// createInTx returns committed=false only when idempotencyKey lost a race to another request.
func (s *OrderService) createInTx(ctx context.Context, req model.CreateOrderRequest, idempotencyKey string, hash string) (*model.CreateOrderResponse, bool, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback(ctx)

	pricePaise, err := s.repo.GetItemPricePaise(ctx, tx, req.ItemID, req.RestaurantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, ErrItemNotFound
	}
	if err != nil {
		return nil, false, err
	}

	orderID, err := s.repo.CreateOrder(ctx, tx, req.CustomerID, req.RestaurantID)
	if err != nil {
		return nil, false, translateError(err)
	}

	totalPaise := pricePaise * int64(req.Quantity)
	err = s.repo.CreateOrderItem(ctx, tx, orderID, req.ItemID, req.Quantity, pricePaise)
	if err != nil {
		return nil, false, translateError(err)
	}

	if idempotencyKey != "" {
		saved, err := s.repo.SaveIdempotencyKey(ctx, tx, idempotencyKey, hash, orderID, totalPaise)
		if err != nil {
			return nil, false, err
		}
		if !saved {
			return nil, false, nil
		}
	}

	err = tx.Commit(ctx)
	if err != nil {
		return nil, false, err
	}
	return &model.CreateOrderResponse{OrderID: orderID, TotalAmountPaise: totalPaise, Currency: currency}, true, nil
}

// findPrevious returns (nil, nil) if the key has not been used yet.
func (s *OrderService) findPrevious(ctx context.Context, key string, hash string) (*model.CreateOrderResponse, error) {
	rec, err := s.repo.GetIdempotencyRecord(ctx, s.pool, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if rec.RequestHash != hash {
		return nil, ErrIdempotencyConflict
	}
	return &model.CreateOrderResponse{OrderID: rec.OrderID, TotalAmountPaise: rec.TotalAmountPaise, Currency: currency}, nil
}

func requestHash(req model.CreateOrderRequest) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%d|%d|%d|%d", req.CustomerID, req.RestaurantID, req.ItemID, req.Quantity))
	return hex.EncodeToString(sum[:])
}

func translateError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" { // foreign_key_violation
		return ErrInvalidReference
	}
	return err
}
