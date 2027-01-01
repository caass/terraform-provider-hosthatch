// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch/hosthatchtest"
)

const serverAddr = "hosthatch_server.test"

func TestMain(m *testing.M) {
	waits.poll = 5 * time.Millisecond
	waits.payment = 20 * time.Millisecond
	waits.order, waits.action, waits.cancel = time.Second, time.Second, 100*time.Millisecond
	waits.shutdown = 50 * time.Millisecond
	os.Exit(m.Run())
}

// newServerAPI returns a fake API with products 1 to 3. They are in stock in
// CHI, 1 is also sold in AMS but out of stock there, and 3 can't be upgraded to.
func newServerAPI(t *testing.T) *hosthatchtest.Server {
	t.Helper()
	clearEnv(t)
	s := hosthatchtest.New(t, "acme", "other")
	product := func(id int64, name string, upgrade bool) hosthatch.Product {
		return hosthatch.Product{
			ID: id, Name: name, BillingCycles: []string{"monthly", "annually"}, DefaultBillingCycle: "monthly",
			Images: []string{"debian13", "ubuntu26"},
			Locations: []hosthatch.ProductLocation{
				{Code: "CHI", InStock: true, UpgradeInStock: upgrade}, {Code: "AMS"}, {Code: "NYC", InStock: true},
			},
		}
	}
	s.SetProducts(product(1, "Storage 1TB", true), product(2, "Storage 2TB", true), product(3, "Storage 3TB", false))
	return s
}

// serverConfig is a server with product 1 in CHI, with arguments added or
// replaced.
func serverConfig(s *hosthatchtest.Server, args ...string) string {
	all := map[string]string{
		"hostname": `"web-01"`, "product_id": "1", "location": `"CHI"`, "image": `"debian13"`, "ssh_key_ids": "[7]",
	}
	for _, arg := range args {
		name, value, _ := strings.Cut(arg, "=")
		all[strings.TrimSpace(name)] = value
	}
	var b strings.Builder
	for name, value := range all {
		fmt.Fprintf(&b, "  %s = %s\n", name, value)
	}
	return testProvider(s, "acme") + "resource \"hosthatch_server\" \"test\" {\n" + b.String() + "}\n"
}

func orderCount(s *hosthatchtest.Server, kind string, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if n := len(s.Orders(kind)); n != want {
			return fmt.Errorf("%d %s orders, want %d", n, kind, want)
		}
		return nil
	}
}

func words(s string) *regexp.Regexp {
	return regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(s), " ", `[\s│]+`))
}

// reboot applies a server's pending changes.
func reboot(s *hosthatchtest.Server, plan string) {
	s.ChangeServer("acme", s.ServerIDs("acme")[0], func(server *hosthatch.Server) {
		server.PendingChanges = false
		server.Plan.Name = &plan
	})
}

func TestAccServer_lifecycle(t *testing.T) {
	s := newServerAPI(t)
	var id string
	same := func(state *terraform.State) error {
		got := state.RootModule().Resources[serverAddr].Primary.ID
		if id == "" {
			id = got
		}
		if got != id || s.Server("acme", id) == nil {
			return fmt.Errorf("server %q, want %q", got, id)
		}
		return nil
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		CheckDestroy: func(*terraform.State) error {
			if when := s.Cancellation("acme", id); when != "immediate" || len(s.ServerIDs("acme")) != 0 {
				return fmt.Errorf("cancelled %q, left %v", when, s.ServerIDs("acme"))
			}
			return orderCount(s, "server", 1)(nil)
		},
		Steps: []resource.TestStep{
			{
				Config: serverConfig(s),
				Check: resource.ComposeAggregateTestCheckFunc(
					same, orderCount(s, "server", 1),
					resource.TestCheckResourceAttr(serverAddr, "ipv4_address", "192.0.2.1"),
					resource.TestCheckResourceAttr(serverAddr, "billing_cycle", "monthly"),
					resource.TestCheckResourceAttr(serverAddr, "ipv6", "false"),
					resource.TestCheckNoResourceAttr(serverAddr, "ipv6_subnet"),
				),
			},
			{
				ResourceName: serverAddr, ImportState: true, ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"order_id"},
			},
			{
				Config:           serverConfig(s, `hostname = "web-02"`, "ipv6 = true"),
				ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(same,
					resource.TestCheckResourceAttr(serverAddr, "ipv6_subnet", "2001:db8:1:2::/64")),
			},
			{
				Config:           serverConfig(s, `hostname = "web-02"`, "product_id = 2"),
				ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionUpdate),
				Check:            resource.ComposeAggregateTestCheckFunc(same, orderCount(s, "upgrade", 1)),
			},
			{
				PreConfig:        func() { reboot(s, "Storage 2 TB") },
				Config:           serverConfig(s, `hostname = "web-02"`, "product_id = 2"),
				ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionNoop),
			},
			{
				Config:      serverConfig(s, `hostname = "web-02"`, "product_id = 2", `image = "ubuntu26"`),
				PlanOnly:    true, // Applying has a check of its own.
				ExpectError: words("This would erase the server's disk"),
			},
			{
				Config: serverConfig(s, `hostname = "web-02"`, "product_id = 2", `image = "ubuntu26"`,
					"allow_reinstall = true", "ssh_key_ids = [8]"),
				ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(same, func(*terraform.State) error {
					if server := s.Server("acme", id); *server.Image.Name != "ubuntu26" || server.SSHKeys[0] != 8 {
						return fmt.Errorf("server = %+v", server)
					}
					return nil
				}),
			},
			{
				// Other keys alone don't reinstall it, even where that is allowed.
				Config: serverConfig(s, `hostname = "web-02"`, "product_id = 2", `image = "ubuntu26"`,
					"allow_reinstall = true", "ssh_key_ids = [9]"),
				Check: resource.ComposeAggregateTestCheckFunc(same, func(*terraform.State) error {
					if got := s.Server("acme", id).SSHKeys[0]; got != 8 {
						return fmt.Errorf("installed with key %d", got)
					}
					return nil
				}),
			},
		},
	})
}

func TestAccServer_refusedPlans(t *testing.T) {
	s := newServerAPI(t)
	refused := func(want string, args ...string) resource.TestStep {
		return resource.TestStep{Config: serverConfig(s, args...), ExpectError: words(want)}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			refused("is not in stock in AMS", `location = "AMS"`),
			refused("there is no product 99", "product_id = 99"),
			refused("has no image", `image = "windows"`),
			refused("isn't billed weekly", `billing_cycle = "weekly"`),
			{Config: serverConfig(s, "ipv6 = true", "product_id = 2"), Check: orderCount(s, "server", 1)},
			// The old server must not be cancelled for one that can't be ordered.
			refused("is not in stock in AMS", "ipv6 = true", "product_id = 2", `location = "AMS"`),
			refused("can't be turned off", "ipv6 = false", "product_id = 2"),
			refused("can't be changed", "ipv6 = true", "product_id = 2", `billing_cycle = "annually"`),
			refused("can't be upgraded to 1", "ipv6 = true", "product_id = 1"),
			refused("not in stock for upgrades", "ipv6 = true", "product_id = 3"),
			refused("can't change project", "ipv6 = true", "product_id = 2", `project = "other"`),
			{
				Config:           serverConfig(s, "ipv6 = true", "product_id = 2"),
				ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionNoop),
				Check:            resource.ComposeTestCheckFunc(orderCount(s, "server", 1), orderCount(s, "upgrade", 0)),
			},
			{
				Config:           serverConfig(s, "ipv6 = true", "product_id = 2", `location = "NYC"`),
				ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionReplace),
				Check:            orderCount(s, "server", 2),
			},
		},
	})
}

func TestAccServer_awaitingPayment(t *testing.T) {
	s := newServerAPI(t)
	s.HoldOrders("awaiting_payment")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config: serverConfig(s),
				Check: resource.ComposeAggregateTestCheckFunc(
					orderCount(s, "server", 1),
					resource.TestCheckResourceAttrSet(serverAddr, "order_id"),
					resource.TestCheckNoResourceAttr(serverAddr, "ipv4_address"),
				),
			},
			{
				Config:           serverConfig(s),
				ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionNoop),
			},
			{Config: serverConfig(s, `hostname = "web-02"`), ExpectError: words("isn't ready yet")},
			{Config: testProvider(s, "acme"), ExpectError: words("can't be withdrawn")},
			{
				PreConfig:        func() { s.SettleOrders("completed") },
				Config:           serverConfig(s),
				ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionNoop),
				Check: resource.ComposeAggregateTestCheckFunc(
					orderCount(s, "server", 1),
					resource.TestCheckResourceAttrSet(serverAddr, "id"),
					resource.TestCheckResourceAttr(serverAddr, "ipv4_address", "192.0.2.1"),
				),
			},
		},
	})
}

// One apply orders a server and attaches groups to it. Until the order is paid
// that mustn't fail, nor get in the way of other changes.
func TestAccServer_awaitingPaymentWithDependents(t *testing.T) {
	s := newServerAPI(t)
	s.HoldOrders("awaiting_payment")
	config := func(group string) string {
		return serverConfig(s) + groupConfig("test", group, "ingress", `{ protocol = "icmp" }`) +
			strings.Replace(attachConfig("hosthatch_firewall_group.test.id"), `"8d41f0"`, "hosthatch_server.test.id", 1)
	}
	groups := func(want int) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if got := s.ServerGroups("acme", s.ServerIDs("acme")[0]); len(got) != want {
				return fmt.Errorf("groups = %v, want %d", got, want)
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config("web"), Check: orderCount(s, "server", 1)},
			{
				Config:           config("renamed"),
				ConfigPlanChecks: expect(groupAddr, plancheck.ResourceActionUpdate),
				Check:            orderCount(s, "server", 1),
			},
			{
				PreConfig:        func() { s.SettleOrders("completed") },
				Config:           config("renamed"),
				ConfigPlanChecks: expect(attachAddr, plancheck.ResourceActionUpdate),
				Check:            resource.ComposeTestCheckFunc(orderCount(s, "server", 1), groups(1)),
			},
			{
				PreConfig:        func() { s.HoldOrders("") },
				Config:           strings.Replace(config("renamed"), `"CHI"`, `"NYC"`, 1),
				ConfigPlanChecks: expect(attachAddr, plancheck.ResourceActionReplace),
				Check:            groups(1),
			},
		},
	})
}

// HostHatch may take longer to delete a server than a destroy waits for it.
func TestAccServer_slowCancellation(t *testing.T) {
	s := newServerAPI(t)
	s.HoldCancellations()
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		CheckDestroy: func(*terraform.State) error {
			id := s.ServerIDs("acme")[0]
			if when, status := s.Cancellation("acme", id), s.Server("acme", id).Status; when != "immediate" || status != "stopped" {
				return fmt.Errorf("cancelled %q, and it is %s", when, status)
			}
			return nil
		},
		Steps: []resource.TestStep{{Config: serverConfig(s)}},
	})
}

func TestAccServer_orderCancelled(t *testing.T) {
	s := newServerAPI(t)
	s.HoldOrders("awaiting_payment")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: serverConfig(s)},
			{
				PreConfig:        func() { s.SettleOrders("cancelled"); s.HoldOrders("failed") },
				Config:           serverConfig(s),
				ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionCreate),
				ExpectError:      words("didn't go through"),
			},
			{
				PreConfig:        func() { s.HoldOrders("") },
				Config:           serverConfig(s),
				ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionCreate),
			},
		},
	})
}

// Nothing that fails after the order is placed may have it placed again.
func TestAccServer_failuresAfterOrdering(t *testing.T) {
	failed := hosthatchtest.Fault{Status: http.StatusInternalServerError, Code: "internal_error"}
	for name, match := range map[string]string{"order": "GET /projects/acme/orders/", "server": "GET /projects/acme/servers/"} {
		t.Run(name, func(t *testing.T) {
			s := newServerAPI(t)
			fault := failed
			fault.Match = match
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testFactories,
				Steps: []resource.TestStep{
					{PreConfig: func() { s.Fail(fault) }, Config: serverConfig(s), Check: orderCount(s, "server", 1)},
					{
						Config:           serverConfig(s),
						ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionNoop),
						Check: resource.ComposeAggregateTestCheckFunc(orderCount(s, "server", 1),
							resource.TestCheckResourceAttr(serverAddr, "ipv4_address", "192.0.2.1")),
					},
				},
			})
		})
	}
}

func TestAccServer_upgradeAwaitingPayment(t *testing.T) {
	s := newServerAPI(t)
	upgraded := serverConfig(s, "product_id = 2")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: serverConfig(s)},
			{
				PreConfig:   func() { s.HoldOrders("awaiting_payment") },
				Config:      upgraded,
				ExpectError: words("is waiting for payment"),
			},
			{Config: upgraded, ExpectError: words("is waiting for payment")},
			{
				PreConfig:        func() { s.SettleOrders("completed") },
				Config:           upgraded,
				ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionNoop),
				Check:            orderCount(s, "upgrade", 1),
			},
			{
				PreConfig:        func() { reboot(s, "Storage 2TB") },
				Config:           upgraded,
				ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionNoop),
				Check:            resource.ComposeTestCheckFunc(orderCount(s, "upgrade", 1), orderCount(s, "server", 1)),
			},
		},
	})
}

// A server whose plan isn't in the catalogue, such as an old or custom one.
func TestAccServer_importUnknownProduct(t *testing.T) {
	s := newServerAPI(t)
	s.AddServer("acme", "8d41f0")
	s.ChangeServer("acme", "8d41f0", func(server *hosthatch.Server) { server.Billing.UpgradeableTo = []int64{2} })
	config := func(product string) string {
		return serverConfig(s, `hostname = "8d41f0"`, "ssh_key_ids = null", "product_id = "+product) + `
import {
  to = hosthatch_server.test
  id = "8d41f0"
}
`
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config("2"), ExpectError: words("the server's current product isn't known")},
			{
				Config: config("1"),
				Check: resource.ComposeTestCheckFunc(orderCount(s, "upgrade", 0), orderCount(s, "server", 0),
					resource.TestCheckResourceAttr(serverAddr, "product_id", "1")),
			},
			{Config: config("1"), ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionNoop)},
		},
	})
}

func TestAccServer_endOfTerm(t *testing.T) {
	s := newServerAPI(t)
	var id string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		CheckDestroy: func(*terraform.State) error {
			if when := s.Cancellation("acme", id); when != "end_of_term" || s.Server("acme", id).Status != "running" {
				return fmt.Errorf("cancelled %q", when)
			}
			return nil
		},
		Steps: []resource.TestStep{{
			Config: serverConfig(s, `cancellation = "end_of_term"`),
			Check: func(state *terraform.State) error {
				id = state.RootModule().Resources[serverAddr].Primary.ID
				return nil
			},
		}},
	})
}

func TestHostnamePattern(t *testing.T) {
	for name, want := range map[string]bool{
		"web-01": true, "web-01.example.com": true, "-web": false, "web-": false, "a..b": false, "a_b": false, "web.": false,
	} {
		if got := hostnamePattern.MatchString(name); got != want {
			t.Errorf("%q: %v, want %v", name, got, want)
		}
	}
}
