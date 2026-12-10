package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"analyticsservice/internal/model"
)

// fakeDashboard implements DashboardProvider without a database.
type fakeDashboard struct {
	resp  *model.DashboardResponse
	err   error
	gotID int64
}

func (f *fakeDashboard) Dashboard(ctx context.Context, restaurantID int64) (*model.DashboardResponse, error) {
	f.gotID = restaurantID
	return f.resp, f.err
}

var sampleDashboard = &model.DashboardResponse{
	RestaurantName:     "Burger House",
	TotalOrders:        2,
	TotalRevenuePaise:  49700,
	AvgOrderValuePaise: 24850,
	Currency:           "INR",
}

func TestDashboard(t *testing.T) {
	tests := []struct {
		name       string
		query      string
		fake       *fakeDashboard
		wantStatus int
		wantID     int64 // restaurant_id the service should receive; 0 if it should not be called
	}{
		{"valid restaurant returns 200", "?restaurant_id=1", &fakeDashboard{resp: sampleDashboard}, http.StatusOK, 1},
		{"missing restaurant_id returns 400", "", &fakeDashboard{}, http.StatusBadRequest, 0},
		{"non-numeric restaurant_id returns 400", "?restaurant_id=abc", &fakeDashboard{}, http.StatusBadRequest, 0},
		{"restaurant without orders returns 404", "?restaurant_id=7", &fakeDashboard{err: model.ErrNotFound}, http.StatusNotFound, 7},
		{"database failure returns 500", "?restaurant_id=1", &fakeDashboard{err: errors.New("db down")}, http.StatusInternalServerError, 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := NewAnalyticsHandler(tc.fake)
			rec := httptest.NewRecorder()

			h.Dashboard(rec, httptest.NewRequest(http.MethodGet, "/analytics/dashboard"+tc.query, nil))

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body: %q)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.fake.gotID != tc.wantID {
				t.Errorf("service got restaurant_id %d, want %d", tc.fake.gotID, tc.wantID)
			}
		})
	}
}

func TestDashboardResponseBody(t *testing.T) {
	h := NewAnalyticsHandler(&fakeDashboard{resp: sampleDashboard})
	rec := httptest.NewRecorder()

	h.Dashboard(rec, httptest.NewRequest(http.MethodGet, "/analytics/dashboard?restaurant_id=1", nil))

	var got model.DashboardResponse
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("response is not valid JSON: %v", err)
	}
	if got != *sampleDashboard {
		t.Errorf("response = %+v, want %+v", got, *sampleDashboard)
	}
}
