package review

// OrderToReview is the event that the table orders sends, as its reshape writes it.
type OrderToReview struct {
	OrderID string `json:"orderId"`
	Country string `json:"country"`
	Total   struct {
		Now float64 `json:"now"`
		Was float64 `json:"was"`
	} `json:"total"`
}
