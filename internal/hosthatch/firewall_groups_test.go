// SPDX-License-Identifier: MPL-2.0

package hosthatch_test

import (
	"net/http"
	"strings"
	"testing"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch/hosthatchtest"
)

func ptr[T any](v T) *T { return &v }

func TestRuleKeyEquality(t *testing.T) {
	type rule = hosthatch.FirewallRule
	tests := map[string]struct {
		a, b rule
		same bool
	}{
		"every port":     {rule{Protocol: "tcp"}, rule{Protocol: "tcp", PortMin: ptr(int64(1)), PortMax: ptr(int64(65535))}, true},
		"one port":       {rule{Protocol: "tcp", PortMin: ptr(int64(22))}, rule{Protocol: "tcp", PortMin: ptr(int64(22)), PortMax: ptr(int64(22))}, true},
		"single address": {rule{Protocol: "any", SourceCIDR: ptr("192.0.2.7")}, rule{Protocol: "any", SourceCIDR: ptr("192.0.2.7/32")}, true},
		"IPv6 spelling":  {rule{Protocol: "any", SourceCIDR: ptr("2001:DB8:0::/32")}, rule{Protocol: "any", SourceCIDR: ptr("2001:db8::/32")}, true},
		"comment":        {rule{Protocol: "icmp", Comment: ptr("a")}, rule{Protocol: "icmp"}, true},
		"protocol":       {rule{Protocol: "tcp"}, rule{Protocol: "udp"}, false},
		"IPv4 only":      {rule{Protocol: "any", SourceCIDR: ptr("0.0.0.0/0")}, rule{Protocol: "any"}, false},
		"IPv6 only":      {rule{Protocol: "any", SourceCIDR: ptr("::/0")}, rule{Protocol: "any", SourceCIDR: ptr("0.0.0.0/0")}, false},
		"direction":      {rule{Protocol: "any", SourceCIDR: ptr("192.0.2.7")}, rule{Protocol: "any", DestinationCIDR: ptr("192.0.2.7")}, false},
	}
	for name, tt := range tests {
		a, errA := tt.a.Key()
		b, errB := tt.b.Key()
		if errA != nil || errB != nil {
			t.Errorf("%s: %v, %v", name, errA, errB)
		}
		if (a == b) != tt.same {
			t.Errorf("%s: %+v and %+v, want same = %v", name, a, b, tt.same)
		}
	}
}

func TestRuleKeyErrors(t *testing.T) {
	tests := map[string]hosthatch.FirewallRule{
		"only tcp and udp":      {Protocol: "icmp", PortMin: ptr(int64(1))},
		"needs port_min":        {Protocol: "tcp", PortMax: ptr(int64(1))},
		"lower than":            {Protocol: "tcp", PortMin: ptr(int64(9)), PortMax: ptr(int64(1))},
		"did you mean 192.0.2.": {Protocol: "tcp", SourceCIDR: ptr("192.0.2.1/24")},
		"source_cidr":           {Protocol: "tcp", SourceCIDR: ptr("")},
		"destination_cidr":      {Protocol: "tcp", DestinationCIDR: ptr("fe80::1%eth0")},
	}
	for want, rule := range tests {
		if _, err := rule.Key(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: err = %v, want %q", rule, err, want)
		}
	}
}

func TestFirewallCreatesWithLostAnswers(t *testing.T) {
	s := hosthatchtest.New(t, "acme")
	c := newClient(t, s)
	lost := hosthatchtest.Fault{Status: http.StatusBadGateway, Code: "upstream_error", Applied: true}

	s.Fail(lost)
	group, err := c.CreateFirewallGroup(t.Context(), "acme", "web", hosthatch.Ingress)
	if err != nil {
		t.Fatal(err)
	}
	s.Fail(lost)
	if err := c.CreateFirewallRule(t.Context(), "acme", group.ID, hosthatch.FirewallRule{Protocol: "icmp"}); err != nil {
		t.Fatal(err)
	}
	if groups := s.FirewallGroups("acme"); len(groups) != 1 || len(groups[0].Rules) != 1 {
		t.Errorf("groups = %+v", groups)
	}

	// A group that has rules was there before.
	s.Fail(hosthatchtest.Fault{Status: http.StatusBadGateway, Code: "upstream_error"})
	if _, err := c.CreateFirewallGroup(t.Context(), "acme", "web", hosthatch.Ingress); !hosthatch.IsCode(err, hosthatch.CodeNameTaken) {
		t.Errorf("err = %v, want name_taken", err)
	}
}
