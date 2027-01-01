// SPDX-License-Identifier: MPL-2.0

package hosthatch_test

import (
	"errors"
	"net/http"
	"testing"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch/hosthatchtest"
)

func TestOrderServerWithLostAnswers(t *testing.T) {
	lost := hosthatchtest.Fault{Status: http.StatusBadGateway, Code: "upstream_error", Applied: true}
	order := hosthatch.ServerOrder{Hostname: "web", ProductID: 1, Location: "CHI", Image: "debian13"}
	newServer := func(t *testing.T) *hosthatchtest.Server {
		s := hosthatchtest.New(t, "acme")
		s.SetProducts(hosthatch.Product{ID: 1, Name: "Small", Locations: []hosthatch.ProductLocation{{Code: "CHI", InStock: true}}})
		return s
	}

	t.Run("recovers", func(t *testing.T) {
		s := newServer(t)
		s.Fail(lost, lost)
		got, err := newClient(t, s).OrderServer(t.Context(), "acme", order)
		if err != nil {
			t.Fatal(err)
		}
		if orders := s.Orders("server"); len(orders) != 1 || orders[0].ID != got.ID {
			t.Errorf("got order %d, placed %+v", got.ID, orders)
		}
	})
	t.Run("gives up", func(t *testing.T) {
		s := newServer(t)
		s.Fail(lost, lost, lost, lost, lost)
		if _, err := newClient(t, s).OrderServer(t.Context(), "acme", order); !errors.Is(err, hosthatch.ErrOrderUncertain) {
			t.Errorf("err = %v, want ErrOrderUncertain", err)
		}
		if n := len(s.Orders("server")); n != 1 {
			t.Errorf("placed %d orders", n)
		}
	})
	t.Run("refused", func(t *testing.T) {
		s := newServer(t)
		s.Fail(hosthatchtest.Fault{Status: http.StatusForbidden, Code: "insufficient_role"})
		_, err := newClient(t, s).OrderServer(t.Context(), "acme", order)
		if !hosthatch.IsCode(err, "insufficient_role") || errors.Is(err, hosthatch.ErrOrderUncertain) {
			t.Errorf("err = %v", err)
		}
	})
}
