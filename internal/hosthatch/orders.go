// SPDX-License-Identifier: MPL-2.0

package hosthatch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// Order types.
const (
	OrderTypeServer  = "server"
	OrderTypeUpgrade = "upgrade"
)

// Order statuses that the provider treats differently.
const (
	OrderUnderReview     = "under_review"
	OrderAwaitingPayment = "awaiting_payment"
	OrderCompleted       = "completed"
	OrderCancelled       = "cancelled"
	OrderFailed          = "failed"
)

// Order is an order for a new server, or for a change to one. It has the new
// server's root password for a while, which is left out on purpose.
type Order struct {
	ID       int64         `json:"id"`
	Type     string        `json:"type"`
	Status   string        `json:"status"`
	ServerID *string       `json:"server_id"`
	Request  OrderRequest  `json:"request"`
	Invoice  *OrderInvoice `json:"invoice"`
}

// OrderRequest is what an order asked for.
type OrderRequest struct {
	ProductID int64 `json:"product_id"`
}

// OrderInvoice is the invoice of an order.
type OrderInvoice struct {
	Total    *string `json:"total"`
	Currency string  `json:"currency"`
	// URL is where the project's owner can pay it.
	URL string `json:"url"`
}

// IsFinal reports whether the order won't change any more.
func (o *Order) IsFinal() bool {
	return o.Status == OrderCompleted || o.Status == OrderCancelled || o.Status == OrderFailed
}

// GetOrder returns an order, brought up to date with billing.
func (c *Client) GetOrder(ctx context.Context, project string, id int64) (*Order, error) {
	var out Order
	if _, err := c.do(ctx, http.MethodGet, fmt.Sprintf("%sorders/%d/", projectPath(project), id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListOrders returns the orders placed in a project through the API, newest
// first, each as it was last seen.
func (c *Client) ListOrders(ctx context.Context, project string) ([]Order, error) {
	return list[Order](ctx, c, projectPath(project)+"orders/")
}

// ErrOrderUncertain is an order that may have been placed, without a way to
// tell which one it is.
var ErrOrderUncertain = errors.New("the order may have been placed, but HostHatch's answer was lost")

func (c *Client) placeOrder(ctx context.Context, path string, in any) (*Order, error) {
	var out Order
	uncertain, err := c.doOnce(ctx, path, in, &out)
	if err == nil {
		return &out, nil
	}
	var apiErr *Error
	isAPIError := errors.As(err, &apiErr)
	if isAPIError && apiErr.Code == CodeUpstream && apiErr.OrderID != 0 {
		return &Order{ID: apiErr.OrderID}, nil
	}
	// An answer that refuses the order settles it, whatever came before: a
	// repeat of a request that had placed one is answered with that order.
	if isAPIError && apiErr.Status < 500 && apiErr.Status != http.StatusTooManyRequests {
		return nil, err
	}
	if uncertain || !isAPIError || apiErr.Status != http.StatusServiceUnavailable && apiErr.Status != http.StatusTooManyRequests {
		return nil, fmt.Errorf("%w: %w", ErrOrderUncertain, err)
	}
	return nil, err
}
