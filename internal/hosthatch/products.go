// SPDX-License-Identifier: MPL-2.0

package hosthatch

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

// Product is something the catalogue sells as a server.
type Product struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	Category    *string  `json:"category"`
	Description []string `json:"description"`
	// Prices and SetupFees are decimal strings by billing cycle.
	Prices              map[string]string `json:"prices"`
	SetupFees           map[string]string `json:"setup_fees"`
	Currency            string            `json:"currency"`
	BillingCycles       []string          `json:"billing_cycles"`
	DefaultBillingCycle string            `json:"default_billing_cycle"`
	Locations           []ProductLocation `json:"locations"`
	Images              []string          `json:"images"`
}

// ProductLocation is a location a product is sold in.
type ProductLocation struct {
	Code string `json:"code"`
	// InStock is whether new servers can be ordered there.
	InStock bool `json:"in_stock"`
	// UpgradeInStock is whether servers there can be upgraded to the product.
	UpgradeInStock bool `json:"upgrade_in_stock"`
}

// ListProducts returns the catalogue, as a project's owner is offered it.
func (c *Client) ListProducts(ctx context.Context, project string) ([]Product, error) {
	return list[Product](ctx, c, projectPath(project)+"products/")
}

// FindProduct returns the product with the given name, ignoring case and
// spacing: the API calls the same product "Storage 4TB" in the catalogue and
// "Storage 4 TB" on a server. It never settles for a near match, since a wrong
// product is a wrong purchase.
func FindProduct(products []Product, name string) (*Product, error) {
	var found []*Product
	for i := range products {
		if productKey(products[i].Name) == productKey(name) {
			found = append(found, &products[i])
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		names := make([]string, len(products))
		for i, p := range products {
			names[i] = p.Name
		}
		return nil, fmt.Errorf("no product is named %q. The catalogue has: %s", name, strings.Join(names, ", "))
	default:
		ids := make([]string, len(found))
		for i, p := range found {
			ids[i] = fmt.Sprintf("%q (%d)", p.Name, p.ID)
		}
		return nil, fmt.Errorf("more than one product is named %q: %s", name, strings.Join(ids, ", "))
	}
}

func productKey(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, name)
}
