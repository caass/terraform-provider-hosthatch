// SPDX-License-Identifier: MPL-2.0

package hosthatchtest

import (
	"net/http"
	"net/netip"
	"slices"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

// ReverseDNS returns the name of an address of a server, or an empty string.
func (s *Server) ReverseDNS(project, id, address string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ptrs[project+"/"+id+"/"+address]
}

// SetReverseDNS sets the name of an address, as someone using the console
// would. Empty clears it.
func (s *Server) SetReverseDNS(project, id, address, ptr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ptr == "" {
		delete(s.ptrs, project+"/"+id+"/"+address)
		return
	}
	s.ptrs[project+"/"+id+"/"+address] = ptr
}

// SetPrivateNetwork changes whether a server can be, and is, on the private
// network.
func (s *Server) SetPrivateNetwork(project, id string, eligible, enabled bool) {
	s.ChangeServer(project, id, func(server *hosthatch.Server) {
		server.Network.PrivateNetwork = privateNetwork(eligible, enabled)
	})
}

func privateNetwork(eligible, enabled bool) *hosthatch.PrivateNetwork {
	return &hosthatch.PrivateNetwork{Eligible: &eligible, Enabled: &enabled}
}

// changePrivateNetwork answers a request that can't be carried out, and returns
// false.
func changePrivateNetwork(w http.ResponseWriter, server *hosthatch.Server, enable bool) bool {
	network := server.Network.PrivateNetwork
	switch {
	case enable && !*network.Eligible:
		problem(w, http.StatusConflict, "not_eligible", "The server can't join the private network.", nil)
		return false
	case enable && *network.Enabled:
		problem(w, http.StatusConflict, "already_enabled", "The server is on the private network.", nil)
		return false
	case !enable && !*network.Enabled:
		problem(w, http.StatusConflict, "conflict", "The server isn't on the private network.", nil)
		return false
	}
	server.Network.PrivateNetwork = privateNetwork(*network.Eligible, enable)
	return true
}

func (s *Server) networkRoutes(mux *http.ServeMux) {
	const names = "/projects/{project}/servers/{id}/reverse-dns/"
	mux.HandleFunc("GET "+names+"{$}", s.withServer(func(w http.ResponseWriter, r *http.Request, server *hosthatch.Server) {
		// Only IPv4, like the API.
		list := []map[string]any{}
		for _, ip := range server.Network.IPv4 {
			item := map[string]any{"address": ip.Address, "ptr": nil}
			if ptr, ok := s.ptrs[r.PathValue("project")+"/"+server.ID+"/"+ip.Address]; ok {
				item["ptr"] = ptr
			}
			list = append(list, item)
		}
		replyPage(w, r, list)
	}))
	mux.HandleFunc("PUT "+names+"{address}/{$}", s.withAddress(func(w http.ResponseWriter, r *http.Request, key, address string) {
		var in struct{ PTR string }
		if decode(w, r, &in) {
			s.ptrs[key] = in.PTR
			reply(w, http.StatusOK, map[string]string{"address": address, "ptr": in.PTR})
		}
	}))
	mux.HandleFunc("DELETE "+names+"{address}/{$}", s.withAddress(func(w http.ResponseWriter, _ *http.Request, key, _ string) {
		delete(s.ptrs, key)
		w.WriteHeader(http.StatusNoContent)
	}))
}

func (s *Server) withAddress(next func(w http.ResponseWriter, r *http.Request, key, address string)) http.HandlerFunc {
	return s.withServer(func(w http.ResponseWriter, r *http.Request, server *hosthatch.Server) {
		address, err := netip.ParseAddr(r.PathValue("address"))
		isIPv4 := slices.ContainsFunc(server.Network.IPv4, func(ip hosthatch.IPv4Address) bool { return ip.Address == address.String() })
		isIPv6 := slices.ContainsFunc(server.Network.IPv6, func(s hosthatch.IPv6Subnet) bool {
			return netip.MustParsePrefix(s.Subnet).Contains(address)
		})
		if err != nil || !isIPv4 && !isIPv6 {
			notFound(w)
			return
		}
		next(w, r, r.PathValue("project")+"/"+server.ID+"/"+address.String(), address.String())
	})
}
