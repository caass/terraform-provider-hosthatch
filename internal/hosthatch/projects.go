// SPDX-License-Identifier: MPL-2.0

package hosthatch

import (
	"context"
	"net/http"
)

// Project is a project the API key's user belongs to.
type Project struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// GetProject returns a project.
func (c *Client) GetProject(ctx context.Context, project string) (*Project, error) {
	var out Project
	if _, err := c.do(ctx, http.MethodGet, projectPath(project), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
