// Package catalog lists products.
package catalog

// Product is one catalog item.
type Product struct {
	SKU   string
	Name  string
	Cents int
}

// Products returns the catalog.
func Products() []Product {
	return []Product{{SKU: "mug", Name: "Mug", Cents: 1200}, {SKU: "bowl", Name: "Bowl", Cents: 1800}}
}
