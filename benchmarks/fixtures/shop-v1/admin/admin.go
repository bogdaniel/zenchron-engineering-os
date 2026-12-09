// Package admin exposes administrative HTTP handlers.
package admin

import (
	"fmt"
	"net/http"
)

// RefundHandler refunds an order. It must only be callable by administrators.
func RefundHandler(w http.ResponseWriter, r *http.Request) {
	order := r.URL.Query().Get("order")
	fmt.Fprintf(w, "refunded %s\n", order)
}
