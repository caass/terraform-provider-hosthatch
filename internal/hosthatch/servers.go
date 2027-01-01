// SPDX-License-Identifier: MPL-2.0

package hosthatch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// When a cancellation takes effect.
const (
	CancelImmediately = "immediate"
	CancelEndOfTerm   = "end_of_term"
)

// ServerStopped is the status of a server that is powered off.
const ServerStopped = "stopped"

// Server is a server in a project. Nil fields couldn't be read just now.
type Server struct {
	ID       string  `json:"id"`
	Hostname *string `json:"hostname"`
	// Status is ServerStopped for a server that is powered off.
	Status string `json:"status"`
	// PendingChanges is whether the server needs a reboot to apply changes, such
	// as a new plan.
	PendingChanges bool           `json:"pending_changes"`
	Location       ServerLocation `json:"location"`
	Image          ServerImage    `json:"image"`
	Plan           ServerPlan     `json:"plan"`
	Network        ServerNetwork  `json:"network"`
	// SSHKeys are the ids of the keys the server was installed with.
	SSHKeys []int64 `json:"ssh_keys"`
	// FirewallGroups is empty, not nil, when there are none.
	FirewallGroups []int64        `json:"firewall_groups"`
	Billing        *ServerBilling `json:"billing"`
}

// ServerLocation is where a server is.
type ServerLocation struct {
	Code *string `json:"code"`
}

// ServerImage is the image a server was installed with.
type ServerImage struct {
	Name *string `json:"name"`
}

// ServerPlan names a server's product. The API doesn't give the product's id.
type ServerPlan struct {
	Name *string `json:"name"`
}

// ServerNetwork has a server's addresses.
type ServerNetwork struct {
	IPv4 []IPv4Address `json:"ipv4"`
	IPv6 []IPv6Subnet  `json:"ipv6"`
	// PrivateNetwork is nil when it couldn't be read.
	PrivateNetwork *PrivateNetwork `json:"private_network"`
}

// PrivateNetwork is whether a server is on its location's private network. Nil
// fields aren't known.
type PrivateNetwork struct {
	Eligible *bool `json:"eligible"`
	Enabled  *bool `json:"enabled"`
}

// IPv4Address is one of a server's addresses.
type IPv4Address struct {
	Address string `json:"address"`
	Primary bool   `json:"primary"`
}

// IPv6Subnet is a subnet routed to a server.
type IPv6Subnet struct {
	Subnet string `json:"subnet"`
}

// ServerBilling is a server's subscription.
type ServerBilling struct {
	BillingCycle *string `json:"billing_cycle"`
	// UpgradeableTo has product ids, never that of the server's own product.
	UpgradeableTo []int64 `json:"upgradeable_to"`
}

// ServerOrder asks for a new server.
type ServerOrder struct {
	Hostname     string  `json:"hostname"`
	ProductID    int64   `json:"product_id"`
	Location     string  `json:"location"`
	Image        string  `json:"image"`
	BillingCycle string  `json:"billing_cycle,omitempty"`
	SSHKeys      []int64 `json:"ssh_keys,omitempty"`
	IPv6         bool    `json:"ipv6"`
}

// OrderServer orders a new server. This spends money. When the order may have
// been placed although the request failed, it returns the order to poll.
func (c *Client) OrderServer(ctx context.Context, project string, in ServerOrder) (*Order, error) {
	return c.placeOrder(ctx, projectPath(project)+"servers/", in)
}

// UpgradeServer orders a larger product for a server. This spends money. Like
// OrderServer, it returns an order that may have been placed.
func (c *Client) UpgradeServer(ctx context.Context, project, id string, product int64, upgradeDisk bool) (*Order, error) {
	in := map[string]any{"product_id": product, "upgrade_disk": upgradeDisk}
	return c.placeOrder(ctx, serverPath(project, id)+"upgrade/", in)
}

// UpgradeOption is a product a server can be upgraded to.
type UpgradeOption struct {
	ProductID int64  `json:"product_id"`
	Name      string `json:"name"`
	InStock   bool   `json:"in_stock"`
}

// ListUpgradeOptions returns the products a server can be upgraded to.
func (c *Client) ListUpgradeOptions(ctx context.Context, project, id string) ([]UpgradeOption, error) {
	return list[UpgradeOption](ctx, c, serverPath(project, id)+"upgrade-options/")
}

// GetServer returns a server.
func (c *Client) GetServer(ctx context.Context, project, id string) (*Server, error) {
	var out Server
	if _, err := c.do(ctx, http.MethodGet, serverPath(project, id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RenameServer changes a server's hostname.
func (c *Client) RenameServer(ctx context.Context, project, id, hostname string) error {
	_, err := c.do(ctx, http.MethodPatch, serverPath(project, id), map[string]string{"hostname": hostname}, nil)
	return err
}

// CancelServer asks for a server to be cancelled: CancelImmediately deletes it.
func (c *Client) CancelServer(ctx context.Context, project, id, when, reason string) error {
	in := map[string]string{"when": when, "reason": reason}
	_, err := c.do(ctx, http.MethodPost, serverPath(project, id)+"cancel/", in, nil)
	return err
}

// ReinstallServer erases a server's disk and installs an image. Nil sshKeys
// keeps the server's keys.
func (c *Client) ReinstallServer(ctx context.Context, project, id, image string, sshKeys []int64) (*Action, error) {
	in := map[string]any{"image": image}
	if sshKeys != nil {
		in["ssh_keys"] = sshKeys
	}
	return c.startAction(ctx, project, id, "reinstall", in)
}

// PowerOnServer starts a server, which applies its pending changes.
func (c *Client) PowerOnServer(ctx context.Context, project, id string) (*Action, error) {
	return c.startAction(ctx, project, id, "power-on", nil)
}

// ShutDownServer asks a server's system to shut down, which it may ignore. The
// action succeeds without waiting for it.
func (c *Client) ShutDownServer(ctx context.Context, project, id string) (*Action, error) {
	return c.startAction(ctx, project, id, "shutdown", nil)
}

// PowerOffServer cuts a server's power, without shutting its system down.
func (c *Client) PowerOffServer(ctx context.Context, project, id string) (*Action, error) {
	return c.startAction(ctx, project, id, "power-off", nil)
}

// EnableIPv6 routes an IPv6 subnet to a server. This can't be undone.
func (c *Client) EnableIPv6(ctx context.Context, project, id string) (*Action, error) {
	return c.startAction(ctx, project, id, "enable-ipv6", nil)
}

// EnablePrivateNetwork attaches a server to its location's private network, as
// of its next reboot. One that is attached is a CodeAlreadyEnabled error.
func (c *Client) EnablePrivateNetwork(ctx context.Context, project, id string) (*Action, error) {
	return c.startAction(ctx, project, id, "enable-private-network", nil)
}

// DisablePrivateNetwork takes a server off its location's private network.
func (c *Client) DisablePrivateNetwork(ctx context.Context, project, id string) (*Action, error) {
	return c.startAction(ctx, project, id, "disable-private-network", nil)
}

// SetServerFirewallGroups replaces the groups attached to a server.
func (c *Client) SetServerFirewallGroups(ctx context.Context, project, id string, groups []int64) error {
	if groups == nil {
		groups = []int64{} // Null isn't a list to the API.
	}
	in := map[string][]int64{"firewall_groups": groups}
	_, err := c.do(ctx, http.MethodPut, serverPath(project, id)+"firewall-groups/", in, nil)
	return err
}

func serverPath(project, id string) string {
	return projectPath(project) + "servers/" + url.PathEscape(id) + "/"
}

// Action is an operation on a server that takes time.
type Action struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Final statuses of an action. An action with any other status isn't done.
const (
	ActionSuccess = "success"
	ActionError   = "error"
)

// GetAction returns an action, brought up to date.
func (c *Client) GetAction(ctx context.Context, project string, id int64) (*Action, error) {
	var out Action
	if _, err := c.do(ctx, http.MethodGet, fmt.Sprintf("%sactions/%d/", projectPath(project), id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) startAction(ctx context.Context, project, server, name string, in any) (*Action, error) {
	var out Action
	_, err := c.doOnce(ctx, serverPath(project, server)+"actions/"+name+"/", in, &out)
	var apiErr *Error
	if errors.As(err, &apiErr) && apiErr.Code == CodeUpstream && apiErr.ActionID != 0 {
		return &Action{ID: apiErr.ActionID}, nil // It may have started.
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}
