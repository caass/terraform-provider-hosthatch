// SPDX-License-Identifier: MPL-2.0

package hosthatch

import (
	"context"
	"net/http"
	"net/url"
)

// Server is a server in a project.
type Server struct {
	ID string `json:"id"`
	// FirewallGroups is nil when the API couldn't read them just now, and empty
	// when there are none.
	FirewallGroups []int64 `json:"firewall_groups"`
}

// GetServer returns a server.
func (c *Client) GetServer(ctx context.Context, project, id string) (*Server, error) {
	var out Server
	if _, err := c.do(ctx, http.MethodGet, serverPath(project, id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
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
