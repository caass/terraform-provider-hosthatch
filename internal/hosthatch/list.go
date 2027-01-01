// SPDX-License-Identifier: MPL-2.0

package hosthatch

import (
	"context"
	"fmt"
	"net/http"
)

// pageSize is the most the API allows.
const pageSize = 100

// list returns every item of a paginated list.
func list[T any](ctx context.Context, c *Client, path string) ([]T, error) {
	var items []T
	for page := 1; ; page++ {
		var out struct {
			Next    *string `json:"next"`
			Results []T     `json:"results"`
		}
		if _, err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s?page=%d&page_size=%d", path, page, pageSize), nil, &out); err != nil {
			return nil, err
		}
		items = append(items, out.Results...)
		if out.Next == nil || len(out.Results) == 0 {
			return items, nil
		}
	}
}
