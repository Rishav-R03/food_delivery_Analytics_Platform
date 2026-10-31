package model

import "errors"

// ErrNotFound is returned when no analytics data exists for the requested entity.
var ErrNotFound = errors.New("not found")

// Money is reported as integer paise (1 INR = 100 paise) to avoid floating-point rounding.
type DashboardResponse struct {
	RestaurantName     string `json:"restaurant_name"`
	TotalOrders        int64  `json:"total_orders"`
	TotalRevenuePaise  int64  `json:"total_revenue_paise"`
	AvgOrderValuePaise int64  `json:"avg_order_value_paise"`
	Currency           string `json:"currency"`
}

type RevenueResponse struct {
	RestaurantID int64 `json:"restaurant_id"`
	RevenuePaise int64 `json:"revenue_paise"`
}

type OrdersResponse struct {
	RestaurantID int64 `json:"restaurant_id"`
	Orders       int64 `json:"orders"`
}
