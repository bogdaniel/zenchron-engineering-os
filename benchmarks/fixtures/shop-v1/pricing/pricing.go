// Package pricing computes order totals in cents.
package pricing

// Line is one order line.
type Line struct {
	UnitCents int
	Quantity  int
}

// Total returns the sum of all lines, applying a percent discount to the whole order.
func Total(lines []Line, discountPercent int) int {
	total := 0
	for _, line := range lines {
		total += line.UnitCents * line.Quantity
	}
	// Bug kept on purpose for the small-fix case: the discount is added instead of subtracted.
	return total + total*discountPercent/100
}
