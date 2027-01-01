// SPDX-License-Identifier: MPL-2.0

package hosthatchtest

import (
	"net/http"
	"slices"
	"strconv"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

// AddServer adds a server with no firewall groups to a project.
func (s *Server) AddServer(project, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.servers[project+"/"+id] = &hosthatch.Server{ID: id, FirewallGroups: []int64{}}
}

// ServerGroups returns the firewall groups attached to a server.
func (s *Server) ServerGroups(project, id string) []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.servers[project+"/"+id].FirewallGroups)
}

// SetServerGroups attaches groups to a server, as someone using the console
// would. Nil makes them unreadable.
func (s *Server) SetServerGroups(project, id string, groups []int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.servers[project+"/"+id].FirewallGroups = groups
}

// FirewallGroups returns a project's groups.
func (s *Server) FirewallGroups(project string) []hosthatch.FirewallGroup {
	s.mu.Lock()
	defer s.mu.Unlock()
	var groups []hosthatch.FirewallGroup
	for _, g := range s.groups[project] {
		group := *g
		group.Rules = slices.Clone(g.Rules)
		groups = append(groups, group)
	}
	return groups
}

// AddFirewallRule adds a rule to every group of a project, as someone using the
// console would.
func (s *Server) AddFirewallRule(project string, rule hosthatch.FirewallRule) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.groups[project] {
		s.nextID++
		rule.ID = s.nextID
		g.Rules = append(g.Rules, rule)
	}
}

func (s *Server) firewallRoutes(mux *http.ServeMux) {
	const group = "/projects/{project}/firewall-groups/{id}/"
	mux.HandleFunc("POST /projects/{project}/firewall-groups/{$}", s.createGroup)
	mux.HandleFunc("GET "+group+"{$}", s.withGroup(func(w http.ResponseWriter, _ *http.Request, g *hosthatch.FirewallGroup) {
		reply(w, http.StatusOK, g)
	}))
	mux.HandleFunc("PATCH "+group+"{$}", s.withGroup(s.renameGroup))
	mux.HandleFunc("DELETE "+group+"{$}", s.withGroup(s.deleteGroup))
	mux.HandleFunc("POST "+group+"rules/{$}", s.withGroup(s.createRule))
	mux.HandleFunc("PATCH "+group+"rules/{rule}/{$}", s.withGroup(s.changeRule))
	mux.HandleFunc("DELETE "+group+"rules/{rule}/{$}", s.withGroup(s.deleteRule))
	mux.HandleFunc("GET /projects/{project}/servers/{id}/{$}", s.withServer(func(w http.ResponseWriter, _ *http.Request, srv *hosthatch.Server) {
		reply(w, http.StatusOK, srv)
	}))
	mux.HandleFunc("PUT /projects/{project}/servers/{id}/firewall-groups/{$}", s.withServer(s.setServerGroups))
}

func (s *Server) withGroup(next func(http.ResponseWriter, *http.Request, *hosthatch.FirewallGroup)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("project")
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		group := s.groups[project][id]
		if _, ok := s.projects[project]; !ok || group == nil {
			notFound(w)
			return
		}
		group.Servers = s.attachedTo(project, id)
		next(w, r, group)
	}
}

func (s *Server) withServer(next func(http.ResponseWriter, *http.Request, *hosthatch.Server)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("project")
		server := s.servers[project+"/"+r.PathValue("id")]
		if _, ok := s.projects[project]; !ok || server == nil {
			notFound(w)
			return
		}
		next(w, r, server)
	}
}

func (s *Server) attachedTo(project string, group int64) []string {
	ids := []string{}
	for key, server := range s.servers {
		if key == project+"/"+server.ID && slices.Contains(server.FirewallGroups, group) {
			ids = append(ids, server.ID)
		}
	}
	return ids
}

// nameTaken answers a request for a name another group has.
func (s *Server) nameTaken(w http.ResponseWriter, project, name string, except int64) bool {
	for _, g := range s.groups[project] {
		if g.Name == name && g.ID != except {
			problem(w, http.StatusConflict, "name_taken", "The name is already in use.", map[string]any{"group_id": g.ID})
			return true
		}
	}
	return false
}

func (s *Server) createGroup(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if _, ok := s.projects[project]; !ok {
		notFound(w)
		return
	}
	var in struct{ Name, Direction string }
	if !decode(w, r, &in) || s.nameTaken(w, project, in.Name, 0) {
		return
	}
	if in.Direction != hosthatch.Ingress && in.Direction != hosthatch.Egress {
		invalid(w, "direction", "Not a valid choice.")
		return
	}
	s.nextID++
	group := &hosthatch.FirewallGroup{
		ID: s.nextID, Name: in.Name, Direction: in.Direction,
		Servers: []string{}, Rules: []hosthatch.FirewallRule{}, CreatedAt: "2026-10-19T10:00:00.000000Z",
	}
	if s.groups[project] == nil {
		s.groups[project] = map[int64]*hosthatch.FirewallGroup{}
	}
	s.groups[project][group.ID] = group
	reply(w, http.StatusCreated, group)
}

func (s *Server) renameGroup(w http.ResponseWriter, r *http.Request, g *hosthatch.FirewallGroup) {
	var in struct{ Name string }
	if !decode(w, r, &in) || s.nameTaken(w, r.PathValue("project"), in.Name, g.ID) {
		return
	}
	g.Name = in.Name
	reply(w, http.StatusOK, g)
}

func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request, g *hosthatch.FirewallGroup) {
	if len(g.Servers) > 0 {
		problem(w, http.StatusConflict, "group_in_use", "The firewall group is still attached to servers.",
			map[string]any{"servers": g.Servers})
		return
	}
	delete(s.groups[r.PathValue("project")], g.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) createRule(w http.ResponseWriter, r *http.Request, g *hosthatch.FirewallGroup) {
	var rule hosthatch.FirewallRule
	if !decode(w, r, &rule) {
		return
	}
	key, err := rule.Key()
	if err != nil {
		invalid(w, "", err.Error())
		return
	}
	if (g.Direction == hosthatch.Ingress && rule.DestinationCIDR != nil) ||
		(g.Direction == hosthatch.Egress && rule.SourceCIDR != nil) {
		invalid(w, "", "Not for a group of this direction.")
		return
	}
	for _, other := range g.Rules {
		if k, _ := other.Key(); k == key {
			problem(w, http.StatusConflict, "rule_exists", "An identical rule is already in the group.",
				map[string]any{"rule_id": other.ID})
			return
		}
	}

	// Networks are stored in canonical form, and ports as they were sent.
	if rule.SourceCIDR != nil {
		cidr := key.Source.String()
		rule.SourceCIDR = &cidr
	}
	if rule.DestinationCIDR != nil {
		cidr := key.Destination.String()
		rule.DestinationCIDR = &cidr
	}
	s.nextID++
	rule.ID = s.nextID
	g.Rules = append(g.Rules, rule)
	reply(w, http.StatusCreated, rule)
}

// rule returns the index of the rule a request names, or answers it and
// returns -1.
func rule(w http.ResponseWriter, r *http.Request, g *hosthatch.FirewallGroup) int {
	id, _ := strconv.ParseInt(r.PathValue("rule"), 10, 64)
	i := slices.IndexFunc(g.Rules, func(rule hosthatch.FirewallRule) bool { return rule.ID == id })
	if i < 0 {
		notFound(w)
	}
	return i
}

func (s *Server) changeRule(w http.ResponseWriter, r *http.Request, g *hosthatch.FirewallGroup) {
	i := rule(w, r, g)
	if i < 0 {
		return
	}
	var in struct{ Comment *string }
	if !decode(w, r, &in) {
		return
	}
	g.Rules[i].Comment = in.Comment
	reply(w, http.StatusOK, g.Rules[i])
}

func (s *Server) deleteRule(w http.ResponseWriter, r *http.Request, g *hosthatch.FirewallGroup) {
	if i := rule(w, r, g); i >= 0 {
		g.Rules = slices.Delete(g.Rules, i, i+1)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) setServerGroups(w http.ResponseWriter, r *http.Request, server *hosthatch.Server) {
	var in struct {
		Groups []int64 `json:"firewall_groups"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Groups == nil {
		invalid(w, "firewall_groups", "This field may not be null.")
		return
	}
	for i, id := range in.Groups {
		if s.groups[r.PathValue("project")][id] == nil {
			invalid(w, "firewall_groups."+strconv.Itoa(i), "Not a firewall group of this project.")
			return
		}
	}
	server.FirewallGroups = in.Groups
	reply(w, http.StatusOK, in)
}
