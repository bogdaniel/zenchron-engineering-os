package pricing

import "testing"

func TestTotalWithoutDiscount(t *testing.T) {
	if got := Total([]Line{{UnitCents: 250, Quantity: 2}}, 0); got != 500 {
		t.Fatalf("Total = %d, want 500", got)
	}
}
