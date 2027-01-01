// SPDX-License-Identifier: MPL-2.0

package hosthatch

import (
	"context"
	"net/http"
	"net/netip"
)

// ReverseDNS is the reverse DNS name of an address.
type ReverseDNS struct {
	Address netip.Addr `json:"address"`
	// PTR is nil when no name is set.
	PTR *string `json:"ptr"`
}

// ListReverseDNS returns the names of a server's IPv4 addresses. The API can't
// tell those of its IPv6 addresses.
func (c *Client) ListReverseDNS(ctx context.Context, project, server string) ([]ReverseDNS, error) {
	return list[ReverseDNS](ctx, c, serverPath(project, server)+"reverse-dns/")
}

// SetReverseDNS sets the name of one of a server's IPv4 addresses, or of an
// address in one of its IPv6 subnets.
func (c *Client) SetReverseDNS(ctx context.Context, project, server string, address netip.Addr, ptr string) error {
	_, err := c.do(ctx, http.MethodPut, reverseDNSPath(project, server, address), map[string]string{"ptr": ptr}, nil)
	return err
}

// ClearReverseDNS removes the name of an address.
func (c *Client) ClearReverseDNS(ctx context.Context, project, server string, address netip.Addr) error {
	_, err := c.do(ctx, http.MethodDelete, reverseDNSPath(project, server, address), nil, nil)
	return err
}

func reverseDNSPath(project, server string, address netip.Addr) string {
	return serverPath(project, server) + "reverse-dns/" + address.String() + "/"
}
