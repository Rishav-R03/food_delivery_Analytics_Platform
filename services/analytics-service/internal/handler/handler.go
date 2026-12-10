package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"analyticsservice/internal/model"
)

// DashboardProvider is what the handler needs from the service layer. Tests
// pass a fake; *service.AnalyticsService satisfies it in production.
type DashboardProvider interface {
	Dashboard(ctx context.Context, restaurantID int64) (*model.DashboardResponse, error)
}

type AnalyticsHandler struct {
	service DashboardProvider
}

func NewAnalyticsHandler(
	service DashboardProvider,
) *AnalyticsHandler {

	return &AnalyticsHandler{
		service: service,
	}
}

func (h *AnalyticsHandler) Dashboard(
	w http.ResponseWriter,
	r *http.Request,
) {

	idStr :=
		r.URL.Query().
			Get("restaurant_id")

	restaurantID, err :=
		strconv.ParseInt(
			idStr,
			10,
			64,
		)

	if err != nil {
		http.Error(
			w,
			"invalid restaurant_id",
			http.StatusBadRequest,
		)
		return
	}

	resp, err :=
		h.service.Dashboard(
			r.Context(),
			restaurantID,
		)

	if errors.Is(err, model.ErrNotFound) {
		http.Error(
			w,
			"no orders found for restaurant_id",
			http.StatusNotFound,
		)
		return
	}

	if err != nil {
		http.Error(
			w,
			err.Error(),
			http.StatusInternalServerError,
		)
		return
	}

	w.Header().
		Set(
			"Content-Type",
			"application/json",
		)

	json.NewEncoder(w).
		Encode(resp)
}
