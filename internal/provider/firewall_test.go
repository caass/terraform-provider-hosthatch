// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch/hosthatchtest"
)

const (
	groupAddr  = "hosthatch_firewall_group.test"
	attachAddr = "hosthatch_server_firewall_groups.test"
)

func groupConfig(label, name, direction string, rules ...string) string {
	return fmt.Sprintf(`
resource "hosthatch_firewall_group" %q {
  name      = %q
  direction = %q
  rules = [
    %s
  ]
}
`, label, name, direction, strings.Join(rules, ",\n    "))
}

func attachConfig(groups ...string) string {
	return fmt.Sprintf(`
resource "hosthatch_server_firewall_groups" "test" {
  server_id          = "8d41f0"
  firewall_group_ids = [%s]
}
`, strings.Join(groups, ", "))
}

func expect(addr string, action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, action)}}
}

// rulesAre checks the rules of the only group in the fake API.
func rulesAre(s *hosthatchtest.Server, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		groups := s.FirewallGroups("acme")
		if len(groups) != 1 {
			return fmt.Errorf("%d groups", len(groups))
		}
		var got []string
		for _, rule := range groups[0].Rules {
			got = append(got, describeRule(rule))
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			return fmt.Errorf("rules = %q, want %q", got, want)
		}
		return nil
	}
}

func TestAccFirewallGroup_lifecycle(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme")
	p := testProvider(s, "acme")
	ssh := `{ protocol = "tcp", port_min = 22, source_cidr = "192.0.2.7", comment = "SSH" }`
	web := `{ protocol = "tcp", port_min = 443 }`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		CheckDestroy: func(*terraform.State) error {
			if n := len(s.FirewallGroups("acme")); n != 0 {
				return fmt.Errorf("%d groups left", n)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: p + groupConfig("test", "web", "ingress", ssh, web),
				Check:  rulesAre(s, "tcp port 22 from 192.0.2.7/32 (SSH)", "tcp port 443"),
			},
			{
				// Another spelling of the same rules changes nothing in the API.
				Config: p + groupConfig("test", "web", "ingress", web,
					`{ protocol = "tcp", port_min = 22, port_max = 22, source_cidr = "192.0.2.7/32", comment = "SSH" }`),
				Check: resource.ComposeTestCheckFunc(
					rulesAre(s, "tcp port 22 from 192.0.2.7/32 (SSH)", "tcp port 443"),
					func(*terraform.State) error {
						n := 0
						for _, r := range s.Requests() {
							if strings.Contains(r, "/rules/") {
								n++
							}
						}
						if n != 2 {
							return fmt.Errorf("sent %d rule changes, want only the 2 creates", n)
						}
						return nil
					}),
			},
			{
				// Rename, drop a comment, remove a rule and add one.
				Config: p + groupConfig("test", "web 2", "ingress",
					`{ protocol = "tcp", port_min = 22, source_cidr = "192.0.2.7" }`, `{ protocol = "icmp" }`),
				ConfigPlanChecks: expect(groupAddr, plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					rulesAre(s, "tcp port 22 from 192.0.2.7/32", "icmp"),
					func(*terraform.State) error {
						var changes []string
						for _, r := range s.Requests() {
							if strings.Contains(r, "/rules/") {
								changes = append(changes, strings.Fields(r)[0])
							}
						}
						if last := changes[len(changes)-1]; last != "DELETE" {
							return fmt.Errorf("the last change is %s, want adding before removing", last)
						}
						return nil
					}),
			},
			{
				// A rule added in the console is drift, and is removed.
				PreConfig: func() { s.AddFirewallRule("acme", hosthatch.FirewallRule{Protocol: "any"}) },
				Config: p + groupConfig("test", "web 2", "ingress",
					`{ protocol = "tcp", port_min = 22, source_cidr = "192.0.2.7" }`, `{ protocol = "icmp" }`),
				ConfigPlanChecks: expect(groupAddr, plancheck.ResourceActionUpdate),
				Check:            rulesAre(s, "tcp port 22 from 192.0.2.7/32", "icmp"),
			},
			{
				Config:           p + groupConfig("test", "web 2", "ingress"),
				ConfigPlanChecks: expect(groupAddr, plancheck.ResourceActionUpdate),
				Check:            rulesAre(s),
			},
			{
				Config: p + groupConfig("test", "web 2", "ingress",
					`{ protocol = "udp", port_min = 1, port_max = 9, source_cidr = "2001:db8::/32" }`),
			},
			{ResourceName: groupAddr, ImportState: true, ImportStateVerify: true},
			{
				Config:           p + groupConfig("test", "web 2", "egress", `{ protocol = "any", destination_cidr = "::/0" }`),
				ConfigPlanChecks: expect(groupAddr, plancheck.ResourceActionReplace),
			},
		},
	})
}

func TestAccFirewallGroup_invalid(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme")
	p := testProvider(s, "acme")
	step := func(want, direction string, rules ...string) resource.TestStep {
		return resource.TestStep{
			Config: p + groupConfig("test", "web", direction, rules...), PlanOnly: true,
			ExpectError: regexp.MustCompile(strings.ReplaceAll(want, " ", `\s+`)),
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			step("two rules allow the same traffic", "ingress", `{ protocol = "tcp" }`, `{ protocol = "tcp", port_min = 1, port_max = 65535 }`),
			step("only tcp and udp rules take ports", "ingress", `{ protocol = "icmp", port_min = 1 }`),
			step("did you mean 192.0.2.0/24", "ingress", `{ protocol = "tcp", source_cidr = "192.0.2.1/24" }`),
			step("takes source_cidr, not", "ingress", `{ protocol = "tcp", destination_cidr = "192.0.2.1" }`),
			step("takes destination_cidr, not", "egress", `{ protocol = "tcp", source_cidr = "192.0.2.1" }`),
		},
	})
	if len(s.FirewallGroups("acme")) != 0 {
		t.Error("created a group")
	}
}

func TestAccFirewallGroup_partialFailure(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme")
	p := testProvider(s, "acme")
	denied := hosthatchtest.Fault{Status: http.StatusForbidden, Code: "permission_denied"}
	before := p + groupConfig("test", "web", "ingress", `{ protocol = "tcp" }`)
	after := p + groupConfig("test", "web", "ingress", `{ protocol = "udp" }`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					f := denied
					f.Match = "/rules/"
					s.Fail(f)
				},
				Config:      before,
				ExpectError: regexp.MustCompile("adding tcp"),
			},
			// The empty group is replaced, not left behind.
			{Config: before, Check: rulesAre(s, "tcp")},
			{
				PreConfig: func() {
					f := denied
					f.Match = "DELETE "
					s.Fail(f)
				},
				Config:      after,
				ExpectError: regexp.MustCompile("removing tcp"),
			},
			{
				PreConfig: func() {
					if err := rulesAre(s, "tcp", "udp")(nil); err != nil {
						t.Error(err)
					}
				},
				Config:           after,
				ConfigPlanChecks: expect(groupAddr, plancheck.ResourceActionUpdate),
				Check:            rulesAre(s, "udp"),
			},
		},
	})
}

func TestAccServerFirewallGroups(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme")
	s.AddServer("acme", "8d41f0")
	p := testProvider(s, "acme")
	detachFirst := func(config string) string {
		return strings.TrimSuffix(config, "}\n") + "  lifecycle {\n    create_before_destroy = true\n  }\n}\n"
	}
	a := detachFirst(groupConfig("a", "a", "ingress", `{ protocol = "tcp", port_min = 22 }`))
	b := detachFirst(groupConfig("b", "b", "ingress", `{ protocol = "icmp" }`))
	replaced := detachFirst(groupConfig("a", "a out", "egress", `{ protocol = "icmp" }`))
	both := p + a + b + attachConfig("hosthatch_firewall_group.a.id", "hosthatch_firewall_group.b.id")
	attached := func(want int) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if got := s.ServerGroups("acme", "8d41f0"); len(got) != want {
				return fmt.Errorf("groups = %v, want %d", got, want)
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		// Destroying needs the groups detached before they are deleted.
		CheckDestroy: resource.ComposeTestCheckFunc(attached(0), func(*terraform.State) error {
			if n := len(s.FirewallGroups("acme")); n != 0 {
				return fmt.Errorf("%d groups left", n)
			}
			return nil
		}),
		Steps: []resource.TestStep{
			{Config: both, Check: attached(2)},
			{
				ResourceName: attachAddr, ImportState: true, ImportStateVerify: true,
				ImportStateId: "acme/8d41f0", ImportStateVerifyIdentifierAttribute: "server_id",
			},
			{
				PreConfig:        func() { s.SetServerGroups("acme", "8d41f0", []int64{}) },
				Config:           both,
				ConfigPlanChecks: expect(attachAddr, plancheck.ResourceActionUpdate),
				Check:            attached(2),
			},
			{
				PreConfig:   func() { s.SetServerGroups("acme", "8d41f0", nil) },
				Config:      both,
				ExpectError: regexp.MustCompile("just now"),
			},
			{
				PreConfig: func() { s.SetServerGroups("acme", "8d41f0", []int64{}) },
				Config:    both,
				Check:     attached(2),
			},
			// Detach a group and delete it in one apply.
			{Config: p + a + attachConfig("hosthatch_firewall_group.a.id"), Check: attached(1)},
			{Config: p + replaced + attachConfig("hosthatch_firewall_group.a.id"), Check: attached(1)},
			{Config: p + replaced + attachConfig(), Check: attached(0)},
		},
	})
}

func TestAccFirewallGroup_inUse(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme")
	s.AddServer("acme", "8d41f0")
	p := testProvider(s, "acme")
	group := p + groupConfig("test", "web", "ingress")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: group},
			{
				// Attached in the console, which nothing here will undo.
				PreConfig:   func() { s.SetServerGroups("acme", "8d41f0", []int64{s.FirewallGroups("acme")[0].ID}) },
				Config:      p,
				ExpectError: regexp.MustCompile("8d41f0"),
			},
			{
				PreConfig: func() { s.SetServerGroups("acme", "8d41f0", []int64{}) },
				Config:    p,
			},
		},
	})
}
