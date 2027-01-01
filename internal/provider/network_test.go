// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch/hosthatchtest"
)

const (
	ptrAddr     = "hosthatch_reverse_dns.test"
	privateAddr = "hosthatch_server_private_network.test"
)

func ptrConfig(address, ptr string) string {
	return fmt.Sprintf(`
resource "hosthatch_reverse_dns" "test" {
  server_id = "8d41f0"
  address   = %q
  ptr       = %q
}
`, address, ptr)
}

func TestAccReverseDNS(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme")
	s.AddServer("acme", "8d41f0")
	s.ChangeServer("acme", "8d41f0", func(server *hosthatch.Server) {
		server.Network.IPv6 = []hosthatch.IPv6Subnet{{Subnet: "2001:db8:1:2::/64"}}
	})
	p := testProvider(s, "acme")
	is := func(address, want string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if got := s.ReverseDNS("acme", "8d41f0", address); got != want {
				return fmt.Errorf("%s is %q, want %q", address, got, want)
			}
			return nil
		}
	}
	const v4, v6 = "192.0.2.1", "2001:db8:1:2::1"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		CheckDestroy:             resource.ComposeTestCheckFunc(is(v4, ""), is(v6, "")),
		Steps: []resource.TestStep{
			{Config: p + ptrConfig("192.0.2.99", "a.example.com"), ExpectError: words("is one of its addresses")},
			{Config: p + ptrConfig("192.0.2.1/32", "a.example.com"), ExpectError: words("Invalid address")},
			{Config: p + ptrConfig(v4, "a.example.com."), ExpectError: words("without a dot at the end")},
			{Config: p + ptrConfig(v4, "a.example.com"), Check: is(v4, "a.example.com")},
			{
				ResourceName: ptrAddr, ImportState: true, ImportStateVerify: true,
				ImportStateId: "acme/8d41f0/" + v4, ImportStateVerifyIdentifierAttribute: "address",
			},
			{
				ResourceName: ptrAddr, ImportState: true, ImportStateVerify: true,
				ImportStateId: "8d41f0/" + v4, ImportStateVerifyIdentifierAttribute: "address",
			},
			{
				Config:           p + ptrConfig(v4, "b.example.com"),
				ConfigPlanChecks: expect(ptrAddr, plancheck.ResourceActionUpdate),
				Check:            is(v4, "b.example.com"),
			},
			{
				PreConfig:        func() { s.SetReverseDNS("acme", "8d41f0", v4, "B.Example.com") },
				Config:           p + ptrConfig(v4, "b.example.com"),
				ConfigPlanChecks: expect(ptrAddr, plancheck.ResourceActionNoop),
			},
			{
				PreConfig:        func() { s.SetReverseDNS("acme", "8d41f0", v4, "other.example.com") },
				Config:           p + ptrConfig(v4, "b.example.com"),
				ConfigPlanChecks: expect(ptrAddr, plancheck.ResourceActionUpdate),
				Check:            is(v4, "b.example.com"),
			},
			{
				PreConfig:        func() { s.SetReverseDNS("acme", "8d41f0", v4, "") },
				Config:           p + ptrConfig(v4, "b.example.com"),
				ConfigPlanChecks: expect(ptrAddr, plancheck.ResourceActionCreate),
				Check:            is(v4, "b.example.com"),
			},
			{
				// Spelled in full, and not listed by the API.
				Config:           p + ptrConfig("2001:DB8:1:2:0:0:0:1", "b.example.com"),
				ConfigPlanChecks: expect(ptrAddr, plancheck.ResourceActionReplace),
				Check:            resource.ComposeTestCheckFunc(is(v4, ""), is(v6, "b.example.com")),
			},
		},
	})
}

func TestAccServerPrivateNetwork(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme")
	s.AddServer("acme", "8d41f0")
	s.SetPrivateNetwork("acme", "8d41f0", false, false)
	config := testProvider(s, "acme") + `
resource "hosthatch_server_private_network" "test" {
  server_id = "8d41f0"
}
`
	joined := func(want bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if got := *s.Server("acme", "8d41f0").Network.PrivateNetwork.Enabled; got != want {
				return fmt.Errorf("on the network: %v, want %v", got, want)
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		CheckDestroy:             joined(false),
		Steps: []resource.TestStep{
			{Config: config, PlanOnly: true, ExpectError: words("can't join the private network")},
			{
				PreConfig: func() { s.SetPrivateNetwork("acme", "8d41f0", true, false) },
				Config:    config,
				Check:     joined(true),
			},
			{
				ResourceName: privateAddr, ImportState: true, ImportStateVerify: true,
				ImportStateId: "acme/8d41f0", ImportStateVerifyIdentifierAttribute: "server_id",
			},
			{
				PreConfig:        func() { s.SetPrivateNetwork("acme", "8d41f0", true, false) },
				Config:           config,
				ConfigPlanChecks: expect(privateAddr, plancheck.ResourceActionCreate),
				Check:            joined(true),
			},
			{
				// Not known just now, which isn't the same as off.
				PreConfig: func() {
					s.ChangeServer("acme", "8d41f0", func(server *hosthatch.Server) {
						server.Network.PrivateNetwork = &hosthatch.PrivateNetwork{}
					})
				},
				Config:           config,
				ConfigPlanChecks: expect(privateAddr, plancheck.ResourceActionNoop),
			},
			{
				PreConfig: func() { s.SetPrivateNetwork("acme", "8d41f0", true, true) },
				Config:    config,
			},
		},
	})
}

// Ordered together with a server that has to be paid for first.
func TestAccNetwork_awaitingPayment(t *testing.T) {
	s := newServerAPI(t)
	s.HoldOrders("awaiting_payment")
	config := serverConfig(s) + `
resource "hosthatch_server_private_network" "test" {
  server_id = hosthatch_server.test.id
}
` + strings.NewReplacer(`"8d41f0"`, "hosthatch_server.test.id", `"ADDRESS"`, "hosthatch_server.test.ipv4_address").
		Replace(ptrConfig("ADDRESS", "a.example.com"))
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config, Check: orderCount(s, "server", 1)},
			{Config: config, ConfigPlanChecks: expect(ptrAddr, plancheck.ResourceActionNoop)},
			{
				PreConfig: func() { s.SettleOrders("completed") },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(ptrAddr, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction(privateAddr, plancheck.ResourceActionUpdate),
				}},
				Check: func(*terraform.State) error {
					id := s.ServerIDs("acme")[0]
					if ptr, on := s.ReverseDNS("acme", id, "192.0.2.1"), *s.Server("acme", id).Network.PrivateNetwork.Enabled; ptr != "a.example.com" || !on {
						return fmt.Errorf("ptr %q, private network %v", ptr, on)
					}
					return nil
				},
			},
		},
	})
}
