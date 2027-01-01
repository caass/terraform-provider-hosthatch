// SPDX-License-Identifier: MPL-2.0

package hosthatch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
)

// Directions of a firewall group.
const (
	Ingress = "ingress"
	Egress  = "egress"
)

// FirewallGroup is a set of rules, and the servers they apply to.
type FirewallGroup struct {
	ID        int64          `json:"id"`
	Name      string         `json:"name"`
	Direction string         `json:"direction"`
	Servers   []string       `json:"servers"`
	Rules     []FirewallRule `json:"rules"`
	CreatedAt string         `json:"created_at"`
}

// FirewallRule allows the traffic it matches. Nil fields aren't set.
type FirewallRule struct {
	ID              int64   `json:"id,omitempty"`
	Protocol        string  `json:"protocol"`
	PortMin         *int64  `json:"port_min"`
	PortMax         *int64  `json:"port_max"`
	SourceCIDR      *string `json:"source_cidr"`
	DestinationCIDR *string `json:"destination_cidr"`
	Comment         *string `json:"comment"`
}

// RuleKey identifies what a rule allows. The API takes two rules with the same
// key for the same rule, and refuses the second one in a group.
type RuleKey struct {
	Protocol         string
	PortMin, PortMax int64
	Source           netip.Prefix
	Destination      netip.Prefix
}

// Key returns the rule's key, or an error if the rule isn't valid.
func (r FirewallRule) Key() (RuleKey, error) {
	key := RuleKey{Protocol: r.Protocol}

	switch r.Protocol {
	case "tcp", "udp":
		// No ports means every port, and port_min alone is one port.
		key.PortMin, key.PortMax = 1, 65535
		if r.PortMin != nil {
			key.PortMin, key.PortMax = *r.PortMin, *r.PortMin
		} else if r.PortMax != nil {
			return RuleKey{}, errors.New("port_max needs port_min")
		}
		if r.PortMax != nil {
			key.PortMax = *r.PortMax
		}
		if key.PortMax < key.PortMin {
			return RuleKey{}, fmt.Errorf("port_max (%d) is lower than port_min (%d)", key.PortMax, key.PortMin)
		}
	default:
		if r.PortMin != nil || r.PortMax != nil {
			return RuleKey{}, fmt.Errorf("only tcp and udp rules take ports, and this one is for %s", r.Protocol)
		}
	}

	var err error
	if key.Source, err = parseCIDR(r.SourceCIDR); err != nil {
		return RuleKey{}, fmt.Errorf("source_cidr: %w", err)
	}
	if key.Destination, err = parseCIDR(r.DestinationCIDR); err != nil {
		return RuleKey{}, fmt.Errorf("destination_cidr: %w", err)
	}
	return key, nil
}

// parseCIDR parses a network or a single address. Nil is the zero Prefix, which
// stands for any address, IPv4 or IPv6.
func parseCIDR(value *string) (netip.Prefix, error) {
	if value == nil {
		return netip.Prefix{}, nil
	}
	if addr, err := netip.ParseAddr(*value); err == nil && addr.Zone() == "" {
		return netip.PrefixFrom(addr, addr.BitLen()), nil
	}
	prefix, err := netip.ParsePrefix(*value)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q is not a network in CIDR notation, or an address", *value)
	}
	if prefix != prefix.Masked() {
		return netip.Prefix{}, fmt.Errorf("%q has bits set outside of its network: did you mean %s, or the single address %s?",
			*value, prefix.Masked(), prefix.Addr())
	}
	return prefix, nil
}

// CreateFirewallGroup creates an empty group. A name that another group of the
// project has is a CodeNameTaken error.
func (c *Client) CreateFirewallGroup(ctx context.Context, project, name, direction string) (*FirewallGroup, error) {
	in := map[string]string{"name": name, "direction": direction}
	var out FirewallGroup
	uncertain, err := c.do(ctx, http.MethodPost, projectPath(project)+"firewall-groups/", in, &out)
	if err == nil {
		return &out, nil
	}

	// When the answer to an earlier attempt was lost, the group may be the one
	// that attempt created. It would still be unused.
	var apiErr *Error
	if uncertain && errors.As(err, &apiErr) && apiErr.Code == CodeNameTaken && apiErr.GroupID != 0 {
		group, getErr := c.GetFirewallGroup(ctx, project, apiErr.GroupID)
		if getErr == nil && group.Direction == direction && len(group.Rules) == 0 && len(group.Servers) == 0 {
			return group, nil
		}
	}
	return nil, err
}

// GetFirewallGroup returns a group with its rules.
func (c *Client) GetFirewallGroup(ctx context.Context, project string, id int64) (*FirewallGroup, error) {
	var out FirewallGroup
	if _, err := c.do(ctx, http.MethodGet, firewallGroupPath(project, id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RenameFirewallGroup changes a group's name. Its direction can't change.
func (c *Client) RenameFirewallGroup(ctx context.Context, project string, id int64, name string) error {
	_, err := c.do(ctx, http.MethodPatch, firewallGroupPath(project, id), map[string]string{"name": name}, nil)
	return err
}

// DeleteFirewallGroup deletes a group and its rules. One that is attached to
// servers is a CodeGroupInUse error.
func (c *Client) DeleteFirewallGroup(ctx context.Context, project string, id int64) error {
	_, err := c.do(ctx, http.MethodDelete, firewallGroupPath(project, id), nil, nil)
	return err
}

// CreateFirewallRule adds a rule to a group.
func (c *Client) CreateFirewallRule(ctx context.Context, project string, group int64, rule FirewallRule) error {
	uncertain, err := c.do(ctx, http.MethodPost, firewallGroupPath(project, group)+"rules/", rule, nil)
	if uncertain && IsCode(err, CodeRuleExists) {
		return nil // An earlier attempt added it, and its answer was lost.
	}
	return err
}

// SetFirewallRuleComment changes a rule's comment, or removes it if it is nil.
func (c *Client) SetFirewallRuleComment(ctx context.Context, project string, group, rule int64, comment *string) error {
	in := map[string]*string{"comment": comment}
	_, err := c.do(ctx, http.MethodPatch, firewallRulePath(project, group, rule), in, nil)
	return err
}

// DeleteFirewallRule removes a rule from a group.
func (c *Client) DeleteFirewallRule(ctx context.Context, project string, group, rule int64) error {
	_, err := c.do(ctx, http.MethodDelete, firewallRulePath(project, group, rule), nil, nil)
	return err
}

func firewallGroupPath(project string, id int64) string {
	return fmt.Sprintf("%sfirewall-groups/%d/", projectPath(project), id)
}

func firewallRulePath(project string, group, rule int64) string {
	return fmt.Sprintf("%srules/%d/", firewallGroupPath(project, group), rule)
}
