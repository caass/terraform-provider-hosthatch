// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch/hosthatchtest"
)

func productConfig(name string) string {
	return fmt.Sprintf("data \"hosthatch_product\" \"test\" {\n  name = %q\n}\n", name)
}

func TestAccProduct(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme")
	category := "Storage VMs"
	s.SetProducts(
		hosthatch.Product{
			ID: 501, Name: "Storage 4TB", Category: &category, Currency: "USD",
			Description:   []string{"4 TB storage"},
			Prices:        map[string]string{"monthly": "16.00"},
			SetupFees:     map[string]string{"monthly": "0.00"},
			BillingCycles: []string{"monthly"}, DefaultBillingCycle: "monthly",
			Images: []string{"debian13"},
			Locations: []hosthatch.ProductLocation{
				{Code: "CHI", InStock: true, UpgradeInStock: true},
				{Code: "AMS", UpgradeInStock: true},
			},
		},
		hosthatch.Product{ID: 602, Name: "Storage 1TB - APAC", Locations: []hosthatch.ProductLocation{{Code: "SYD"}}},
	)
	const addr = "data.hosthatch_product.test"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				// Spelled as on a server, not as in the catalogue.
				Config: testProvider(s, "acme") + productConfig("Storage 4 TB"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "501"),
					resource.TestCheckResourceAttr(addr, "project", "acme"),
					resource.TestCheckResourceAttr(addr, "category", category),
					resource.TestCheckResourceAttr(addr, "prices.monthly", "16.00"),
					resource.TestCheckResourceAttr(addr, "in_stock_locations.#", "1"),
					resource.TestCheckTypeSetElemAttr(addr, "in_stock_locations.*", "CHI"),
					resource.TestCheckResourceAttr(addr, "upgrade_in_stock_locations.#", "2"),
				),
			},
			{
				// Sold out everywhere, and still found.
				Config: testProvider(s, "acme") + productConfig("Storage 1TB - APAC"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "602"),
					resource.TestCheckResourceAttr(addr, "in_stock_locations.#", "0"),
				),
			},
			{
				Config:      testProvider(s, "acme") + productConfig("Storage 1TB"),
				ExpectError: regexp.MustCompile("no product is named"),
			},
		},
	})
}
