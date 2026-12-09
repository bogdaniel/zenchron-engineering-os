// Package orders holds orders and their totals.
package orders

import "example.invalid/shop/pricing"

// Order is a customer order.
type Order struct {
	ID    string
	Lines []pricing.Line
}

// TotalCents is the order total without discount.
func (order Order) TotalCents() int { return pricing.Total(order.Lines, 0) }
