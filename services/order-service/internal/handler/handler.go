package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"orderservice/internal/metrics"
	"orderservice/internal/model"
	"orderservice/internal/service"
	"orderservice/internal/validator"
	"time"
)

const maxIdempotencyKeyLength = 255

// OrderCreator is the one thing the handler needs from the service layer.
// Depending on this interface instead of *service.OrderService lets tests pass
// a fake that returns any result or error, without a database.
// *service.OrderService satisfies it automatically: Go interfaces are implicit.
type OrderCreator interface {
	CreateOrder(ctx context.Context, req model.CreateOrderRequest, idempotencyKey string) (*model.CreateOrderResponse, bool, error)
}

type OrderHandler struct {
	service OrderCreator
	metrics *metrics.Metrics
	timeout time.Duration // deadline for the whole create-order transaction
}

func NewOrderHandler(svc OrderCreator, m *metrics.Metrics, timeout time.Duration) *OrderHandler {
	return &OrderHandler{
		service: svc,
		metrics: m,
		timeout: timeout,
	}
}

func (h *OrderHandler) CreateOrder(w http.ResponseWriter, r *http.Request) {
	idempotencyKey := r.Header.Get("Idempotency-Key")
	if len(idempotencyKey) > maxIdempotencyKeyLength {
		http.Error(w, "Idempotency-Key must be at most 255 characters", http.StatusBadRequest)
		return
	}

	var req model.CreateOrderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := validator.Validate.Struct(req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()

	resp, replayed, err := h.service.CreateOrder(ctx, req, idempotencyKey)
	if err != nil {
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			http.Error(w, "transaction timeout", http.StatusGatewayTimeout)
		case errors.Is(err, service.ErrItemNotFound),
			errors.Is(err, service.ErrInvalidReference),
			errors.Is(err, service.ErrIdempotencyConflict):
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if replayed {
		h.metrics.IdempotentReplaysTotal.Inc()
		w.Header().Set("Idempotent-Replayed", "true")
		w.WriteHeader(http.StatusOK)
	} else {
		h.metrics.OrdersCreatedTotal.Inc()
		w.WriteHeader(http.StatusCreated)
	}
	json.NewEncoder(w).Encode(resp)
}
