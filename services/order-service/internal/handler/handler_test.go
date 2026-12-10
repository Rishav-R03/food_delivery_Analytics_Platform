package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"orderservice/internal/metrics"
	"orderservice/internal/model"
	"orderservice/internal/service"
)

// metrics.NewMetrics registers with Prometheus' global registry, which panics
// if the same metric is registered twice, so every test shares one instance.
var testMetrics = metrics.NewMetrics()

// fakeOrderService implements OrderCreator. Each test case decides what it returns.
type fakeOrderService struct {
	resp     *model.CreateOrderResponse
	replayed bool
	err      error
	// waitForDeadline makes the fake block until the request context expires,
	// the way a slow database would.
	waitForDeadline bool

	// Recorded so tests can check what the handler passed in.
	called bool
	gotKey string
	gotReq model.CreateOrderRequest
}

func (f *fakeOrderService) CreateOrder(ctx context.Context, req model.CreateOrderRequest, key string) (*model.CreateOrderResponse, bool, error) {
	f.called, f.gotKey, f.gotReq = true, key, req
	if f.waitForDeadline {
		<-ctx.Done()
		return nil, false, ctx.Err()
	}
	return f.resp, f.replayed, f.err
}

const validBody = `{"customer_id":1,"restaurant_id":1,"item_id":1,"quantity":2}`

var sampleOrder = &model.CreateOrderResponse{OrderID: 42, TotalAmountPaise: 39800, Currency: "INR"}

// TestCreateOrder is table-driven: each row is one scenario, and the loop at
// the bottom runs the same steps for every row.
func TestCreateOrder(t *testing.T) {
	tests := []struct {
		name           string
		body           string
		idempotencyKey string
		fake           *fakeOrderService
		wantStatus     int
		wantReplayHdr  bool
		wantServiceHit bool // false when the handler should reject before calling the service
	}{
		{
			name:           "new order returns 201",
			body:           validBody,
			fake:           &fakeOrderService{resp: sampleOrder},
			wantStatus:     http.StatusCreated,
			wantServiceHit: true,
		},
		{
			name:           "replayed order returns 200 with replay header",
			body:           validBody,
			idempotencyKey: "abc",
			fake:           &fakeOrderService{resp: sampleOrder, replayed: true},
			wantStatus:     http.StatusOK,
			wantReplayHdr:  true,
			wantServiceHit: true,
		},
		{
			name:       "malformed JSON returns 400",
			body:       `{"customer_id":`,
			fake:       &fakeOrderService{},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "zero quantity fails validation",
			body:       `{"customer_id":1,"restaurant_id":1,"item_id":1,"quantity":0}`,
			fake:       &fakeOrderService{},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "quantity above 100 fails validation",
			body:       `{"customer_id":1,"restaurant_id":1,"item_id":1,"quantity":101}`,
			fake:       &fakeOrderService{},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "missing customer_id fails validation",
			body:       `{"restaurant_id":1,"item_id":1,"quantity":1}`,
			fake:       &fakeOrderService{},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:           "idempotency key longer than 255 chars returns 400",
			body:           validBody,
			idempotencyKey: strings.Repeat("k", 256),
			fake:           &fakeOrderService{},
			wantStatus:     http.StatusBadRequest,
		},
		{
			name:           "item not on restaurant menu returns 422",
			body:           validBody,
			fake:           &fakeOrderService{err: service.ErrItemNotFound},
			wantStatus:     http.StatusUnprocessableEntity,
			wantServiceHit: true,
		},
		{
			name:           "unknown customer returns 422",
			body:           validBody,
			fake:           &fakeOrderService{err: service.ErrInvalidReference},
			wantStatus:     http.StatusUnprocessableEntity,
			wantServiceHit: true,
		},
		{
			name:           "key reused with a different body returns 422",
			body:           validBody,
			idempotencyKey: "abc",
			fake:           &fakeOrderService{err: service.ErrIdempotencyConflict},
			wantStatus:     http.StatusUnprocessableEntity,
			wantServiceHit: true,
		},
		{
			name:           "unexpected error returns 500",
			body:           validBody,
			fake:           &fakeOrderService{err: errors.New("connection refused")},
			wantStatus:     http.StatusInternalServerError,
			wantServiceHit: true,
		},
		{
			name:           "transaction deadline exceeded returns 504",
			body:           validBody,
			fake:           &fakeOrderService{waitForDeadline: true},
			wantStatus:     http.StatusGatewayTimeout,
			wantServiceHit: true,
		},
	}

	for _, tc := range tests {
		// t.Run gives each row its own named subtest: `go test -run 'TestCreateOrder/504'`
		// runs just one, and a failure report names the exact scenario.
		t.Run(tc.name, func(t *testing.T) {
			// A short timeout keeps the 504 case fast.
			h := NewOrderHandler(tc.fake, testMetrics, 20*time.Millisecond)

			req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(tc.body))
			if tc.idempotencyKey != "" {
				req.Header.Set("Idempotency-Key", tc.idempotencyKey)
			}
			rec := httptest.NewRecorder() // captures status, headers and body in memory

			h.CreateOrder(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body: %q)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.fake.called != tc.wantServiceHit {
				t.Errorf("service called = %v, want %v", tc.fake.called, tc.wantServiceHit)
			}
			if got := rec.Header().Get("Idempotent-Replayed") == "true"; got != tc.wantReplayHdr {
				t.Errorf("Idempotent-Replayed header present = %v, want %v", got, tc.wantReplayHdr)
			}
			if tc.wantServiceHit && tc.fake.gotKey != tc.idempotencyKey {
				t.Errorf("service got key %q, want %q", tc.fake.gotKey, tc.idempotencyKey)
			}
		})
	}
}

// The success body must be exactly what the service returned, as JSON.
func TestCreateOrderResponseBody(t *testing.T) {
	fake := &fakeOrderService{resp: sampleOrder}
	h := NewOrderHandler(fake, testMetrics, time.Second)

	rec := httptest.NewRecorder()
	h.CreateOrder(rec, httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(validBody)))

	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var got model.CreateOrderResponse
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("response is not valid JSON: %v", err)
	}
	if got != *sampleOrder {
		t.Errorf("response = %+v, want %+v", got, *sampleOrder)
	}
	want := model.CreateOrderRequest{CustomerID: 1, RestaurantID: 1, ItemID: 1, Quantity: 2}
	if fake.gotReq != want {
		t.Errorf("service got request %+v, want %+v", fake.gotReq, want)
	}
}
