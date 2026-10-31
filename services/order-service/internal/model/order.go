package model

// CreateOrderRequest deliberately has no price field: the server looks the
// price up from menu_items, so a client can never choose what it pays.
type CreateOrderRequest struct {
	CustomerID   int `json:"customer_id" validate:"required,gt=0"`
	RestaurantID int `json:"restaurant_id" validate:"required,gt=0"`
	ItemID       int `json:"item_id" validate:"required,gt=0"`
	Quantity     int `json:"quantity" validate:"required,gt=0,lte=100"`
}

// Money is carried as integer paise (1 INR = 100 paise) to avoid floating-point rounding.
type CreateOrderResponse struct {
	OrderID          int64  `json:"order_id"`
	TotalAmountPaise int64  `json:"total_amount_paise"`
	Currency         string `json:"currency"`
}

type IdempotencyRecord struct {
	RequestHash      string
	OrderID          int64
	TotalAmountPaise int64
}
