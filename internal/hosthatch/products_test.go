// SPDX-License-Identifier: MPL-2.0

package hosthatch_test

import (
	"fmt"
	"strings"
	"testing"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch/hosthatchtest"
)

func TestListProductsReadsEveryPage(t *testing.T) {
	s := hosthatchtest.New(t, "acme")
	var products []hosthatch.Product
	for i := range 250 {
		products = append(products, hosthatch.Product{ID: int64(i + 1), Name: fmt.Sprintf("Product %d", i+1)})
	}
	s.SetProducts(products...)

	got, err := newClient(t, s).ListProducts(t.Context(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 250 || got[0].ID != 1 || got[249].ID != 250 {
		t.Errorf("got %d products", len(got))
	}
	if n := len(s.Requests()); n != 3 {
		t.Errorf("sent %d requests, want 3", n)
	}
}

func TestFindProduct(t *testing.T) {
	products := []hosthatch.Product{
		{ID: 501, Name: "Storage 4TB"},
		{ID: 680, Name: "HFC - 12 GB - APAC"},
		{ID: 679, Name: "HFC - 12 GB"},
		{ID: 1, Name: "Twin 1GB"},
		{ID: 2, Name: "Twin 1 GB"},
	}
	tests := map[string]struct {
		id  int64
		err string
	}{
		"Storage 4TB":  {id: 501},
		"Storage 4 TB": {id: 501},
		"storage 4tb":  {id: 501},
		"HFC - 12 GB":  {id: 679},
		"Storage 4":    {err: "no product"},
		"HFC":          {err: "no product"},
		"":             {err: "no product"},
		"Twin 1GB":     {err: "more than one product"},
	}
	for name, tt := range tests {
		p, err := hosthatch.FindProduct(products, name)
		switch {
		case tt.err != "":
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Errorf("%q: got %v, %v, want error %q", name, p, err, tt.err)
			}
		case err != nil:
			t.Errorf("%q: %v", name, err)
		case p.ID != tt.id:
			t.Errorf("%q: got %d, want %d", name, p.ID, tt.id)
		}
	}
}
