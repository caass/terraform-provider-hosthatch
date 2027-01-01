// SPDX-License-Identifier: MPL-2.0

package hosthatchtest

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

// Order is an order the fake took.
type Order struct {
	ID       int64          `json:"id"`
	Type     string         `json:"type"`
	Status   string         `json:"status"`
	ServerID *string        `json:"server_id"`
	Request  map[string]any `json:"request"`
	Invoice  map[string]any `json:"invoice"`

	project string
	deliver func(*Order)
}

// AddServer adds a server to a project, as if it had been ordered elsewhere.
func (s *Server) AddServer(project, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addServer(project, id, hosthatch.ServerOrder{Hostname: id, Location: "CHI", Image: "debian13", BillingCycle: "monthly"}, "Custom")
}

// ChangeServer changes a server, as someone using the console would.
func (s *Server) ChangeServer(project, id string, change func(*hosthatch.Server)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(s.servers[project+"/"+id])
}

// Server returns a server, or nil if there is none.
func (s *Server) Server(project, id string) *hosthatch.Server {
	s.mu.Lock()
	defer s.mu.Unlock()
	if server := s.servers[project+"/"+id]; server != nil {
		found := *server
		return &found
	}
	return nil
}

// ServerIDs returns the ids of a project's servers.
func (s *Server) ServerIDs(project string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for key, server := range s.servers {
		if key == project+"/"+server.ID {
			ids = append(ids, server.ID)
		}
	}
	return ids
}

// Cancellation returns when a server was asked to be cancelled, if it was.
func (s *Server) Cancellation(project, id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cancels[project+"/"+id]
}

// IgnoreShutdowns makes servers ignore being asked to shut down.
func (s *Server) IgnoreShutdowns() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stubborn = true
}

// PowerActions returns the power actions so far, such as "shutdown".
func (s *Server) PowerActions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.power)
}

func (s *Server) changePower(server *hosthatch.Server, action string) {
	s.power = append(s.power, action)
	switch {
	case action == "power-on":
		server.Status = "running"
		server.PendingChanges = false
		if plan, ok := s.plans[server.ID]; ok {
			server.Plan.Name = &plan
			delete(s.plans, server.ID)
		}
	case action == "power-off" || !s.stubborn:
		server.Status = hosthatch.ServerStopped
	}
}

// HoldCancellations accepts cancellations without carrying them out, as the API
// does for a while.
func (s *Server) HoldCancellations() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.slow = true
}

// HoldOrders makes new orders stop at a status, such as awaiting_payment.
// Empty delivers them at once again.
func (s *Server) HoldOrders(status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hold = status
}

// SettleOrders moves every open order to a status, and delivers them if that is
// completed.
func (s *Server) SettleOrders(status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.orders {
		if o.Status == hosthatch.OrderCompleted || o.Status == hosthatch.OrderCancelled || o.Status == hosthatch.OrderFailed {
			continue
		}
		o.Status = status
		if status == hosthatch.OrderCompleted {
			o.deliver(o)
		}
	}
}

// Orders returns the orders of a type, oldest first.
func (s *Server) Orders(kind string) []Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	var orders []Order
	for _, o := range s.orders {
		if o.Type == kind {
			orders = append(orders, *o)
		}
	}
	return orders
}

func (s *Server) serverRoutes(mux *http.ServeMux) {
	const server = "/projects/{project}/servers/{id}/"
	mux.HandleFunc("POST /projects/{project}/servers/{$}", s.orderServer)
	mux.HandleFunc("GET "+server+"{$}", s.withServer(func(w http.ResponseWriter, _ *http.Request, srv *hosthatch.Server) {
		reply(w, http.StatusOK, srv)
	}))
	mux.HandleFunc("PATCH "+server+"{$}", s.withServer(s.renameServer))
	mux.HandleFunc("POST "+server+"cancel/{$}", s.withServer(s.cancelServer))
	mux.HandleFunc("GET "+server+"upgrade-options/{$}", s.withServer(s.upgradeOptions))
	mux.HandleFunc("POST "+server+"upgrade/{$}", s.withServer(s.upgradeServer))
	mux.HandleFunc("POST "+server+"actions/{action}/{$}", s.withServer(s.startAction))
	mux.HandleFunc("GET /projects/{project}/actions/{id}/{$}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		reply(w, http.StatusOK, map[string]any{"id": id, "status": "success", "error": nil})
	})
	mux.HandleFunc("GET /projects/{project}/orders/{$}", func(w http.ResponseWriter, r *http.Request) {
		orders := []*Order{}
		for _, o := range slices.Backward(s.orders) {
			if o.project == r.PathValue("project") {
				orders = append(orders, o)
			}
		}
		replyPage(w, r, orders)
	})
	mux.HandleFunc("GET /projects/{project}/orders/{id}/{$}", func(w http.ResponseWriter, r *http.Request) {
		for _, o := range s.orders {
			if o.project == r.PathValue("project") && strconv.FormatInt(o.ID, 10) == r.PathValue("id") {
				reply(w, http.StatusOK, o)
				return
			}
		}
		notFound(w)
	})
}

func (s *Server) addServer(project, id string, in hosthatch.ServerOrder, plan string) {
	n := len(s.servers) + 1
	server := &hosthatch.Server{
		ID: id, Hostname: &in.Hostname, Status: "running", SSHKeys: append([]int64{}, in.SSHKeys...), FirewallGroups: []int64{},
		Location: hosthatch.ServerLocation{Code: &in.Location},
		Image:    hosthatch.ServerImage{Name: &in.Image},
		Plan:     hosthatch.ServerPlan{Name: &plan},
		Network: hosthatch.ServerNetwork{
			IPv4:           []hosthatch.IPv4Address{{Address: fmt.Sprintf("192.0.2.%d", n), Primary: true}},
			PrivateNetwork: privateNetwork(true, false),
		},
		Billing: &hosthatch.ServerBilling{BillingCycle: &in.BillingCycle, UpgradeableTo: s.upgradesFrom(in.ProductID)},
	}
	if in.IPv6 {
		enableIPv6(server)
	}
	s.servers[project+"/"+id] = server
}

func enableIPv6(server *hosthatch.Server) {
	server.Network.IPv6 = []hosthatch.IPv6Subnet{{Subnet: "2001:db8:1:2::/64"}}
}

// upgradesFrom returns the products after the given one in the catalogue.
func (s *Server) upgradesFrom(product int64) []int64 {
	ids := []int64{}
	i := slices.IndexFunc(s.products, func(p hosthatch.Product) bool { return p.ID == product })
	if i < 0 {
		return ids
	}
	for _, p := range s.products[i+1:] {
		ids = append(ids, p.ID)
	}
	return ids
}

func (s *Server) product(id int64) *hosthatch.Product {
	for i := range s.products {
		if s.products[i].ID == id {
			return &s.products[i]
		}
	}
	return nil
}

// replayed answers a request whose Idempotency-Key was used before.
func (s *Server) replayed(w http.ResponseWriter, r *http.Request) bool {
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		invalid(w, "Idempotency-Key", "The fake insists on one.")
		return true
	}
	if earlier, ok := s.replays[key]; ok {
		w.Header().Set("Idempotent-Replayed", "true")
		reply(w, http.StatusOK, earlier)
		return true
	}
	return false
}

func (s *Server) placeOrder(w http.ResponseWriter, r *http.Request, o *Order) {
	s.nextID++
	o.ID = s.nextID
	o.project = r.PathValue("project")
	o.Status = s.hold
	o.Invoice = map[string]any{"id": 715020, "total": "12.00", "currency": "USD", "url": "https://console.example/invoices/715020/"}
	if o.Status == "" {
		o.Status = hosthatch.OrderCompleted
		o.deliver(o)
	}
	s.orders = append(s.orders, o)
	s.replays[r.Header.Get("Idempotency-Key")] = o
	reply(w, http.StatusCreated, o)
}

func (s *Server) orderServer(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if _, ok := s.projects[project]; !ok {
		notFound(w)
		return
	}
	if s.replayed(w, r) {
		return
	}
	var in hosthatch.ServerOrder
	if !decode(w, r, &in) {
		return
	}
	product := s.product(in.ProductID)
	if product == nil || !slices.ContainsFunc(product.Locations, func(l hosthatch.ProductLocation) bool {
		return l.Code == in.Location && l.InStock
	}) {
		invalid(w, "location", "This product can't be ordered in this location now.")
		return
	}
	s.placeOrder(w, r, &Order{
		Type:    hosthatch.OrderTypeServer,
		Request: map[string]any{"product_id": in.ProductID, "hostname": in.Hostname},
		deliver: func(o *Order) {
			id := fmt.Sprintf("srv%d", o.ID)
			o.ServerID = &id
			s.addServer(project, id, in, product.Name)
		},
	})
}

func (s *Server) renameServer(w http.ResponseWriter, r *http.Request, server *hosthatch.Server) {
	var in struct{ Hostname string }
	if decode(w, r, &in) {
		server.Hostname = &in.Hostname
		reply(w, http.StatusOK, server)
	}
}

func (s *Server) cancelServer(w http.ResponseWriter, r *http.Request, server *hosthatch.Server) {
	var in struct{ When, Reason string }
	if !decode(w, r, &in) {
		return
	}
	if in.When == hosthatch.CancelEndOfTerm && in.Reason == "" {
		invalid(w, "reason", "Required for end_of_term.")
		return
	}
	key := r.PathValue("project") + "/" + server.ID
	s.cancels[key] = in.When
	if in.When == hosthatch.CancelImmediately && !s.slow {
		delete(s.servers, key)
	}
	reply(w, http.StatusOK, map[string]string{"status": "cancellation_requested", "when": in.When})
}

func (s *Server) upgradeOptions(w http.ResponseWriter, r *http.Request, server *hosthatch.Server) {
	options := []hosthatch.UpgradeOption{}
	for _, id := range server.Billing.UpgradeableTo {
		p := s.product(id)
		options = append(options, hosthatch.UpgradeOption{
			ProductID: id, Name: p.Name,
			InStock: slices.ContainsFunc(p.Locations, func(l hosthatch.ProductLocation) bool {
				return l.Code == *server.Location.Code && l.UpgradeInStock
			}),
		})
	}
	replyPage(w, r, options)
}

// upgradeServer shows the new plan only after a reboot, as the API may.
func (s *Server) upgradeServer(w http.ResponseWriter, r *http.Request, server *hosthatch.Server) {
	if s.replayed(w, r) {
		return
	}
	var in struct {
		ProductID   int64 `json:"product_id"`
		UpgradeDisk bool  `json:"upgrade_disk"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !slices.Contains(server.Billing.UpgradeableTo, in.ProductID) {
		invalid(w, "product_id", "Not one of the server's upgrade options.")
		return
	}
	s.placeOrder(w, r, &Order{
		Type: hosthatch.OrderTypeUpgrade, ServerID: &server.ID,
		Request: map[string]any{"product_id": in.ProductID, "upgrade_disk": in.UpgradeDisk},
		deliver: func(*Order) {
			server.PendingChanges = true
			s.plans[server.ID] = s.product(in.ProductID).Name
			server.Billing.UpgradeableTo = s.upgradesFrom(in.ProductID)
		},
	})
}

func (s *Server) startAction(w http.ResponseWriter, r *http.Request, server *hosthatch.Server) {
	if s.replayed(w, r) {
		return
	}
	switch r.PathValue("action") {
	case "reinstall":
		var in struct {
			Image   string
			SSHKeys []int64 `json:"ssh_keys"`
		}
		if !decode(w, r, &in) {
			return
		}
		server.Image.Name = &in.Image
		if in.SSHKeys != nil {
			server.SSHKeys = in.SSHKeys
		}
	case "power-off", "shutdown", "power-on":
		s.changePower(server, r.PathValue("action"))
	case "enable-private-network", "disable-private-network":
		if !changePrivateNetwork(w, server, r.PathValue("action") == "enable-private-network") {
			return
		}
	case "enable-ipv6":
		if len(server.Network.IPv6) > 0 {
			problem(w, http.StatusConflict, "already_enabled", "The server has IPv6.", nil)
			return
		}
		enableIPv6(server)
	default:
		notFound(w)
		return
	}
	s.nextID++
	action := map[string]any{"id": s.nextID, "status": "running", "error": nil}
	s.replays[r.Header.Get("Idempotency-Key")] = action
	reply(w, http.StatusAccepted, action)
}
