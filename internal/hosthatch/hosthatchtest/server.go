// SPDX-License-Identifier: MPL-2.0

// Package hosthatchtest is an in-memory fake of the HostHatch API for tests.
// It follows openapi.json, and covers only what the provider uses.
package hosthatchtest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

// APIKey is the key the fake accepts.
const APIKey = "test-api-key"

// Fault replaces or follows the handling of one request.
type Fault struct {
	// Match limits the fault to the next request that contains it, written like
	// "DELETE /projects/acme/ssh-keys/12/". Empty is any request.
	Match      string
	Status     int
	Code       string
	RetryAfter string
	// Applied lets the request take effect before its answer is replaced, as
	// when the answer is lost.
	Applied bool
}

// Server is a fake HostHatch API.
type Server struct {
	// URL is the endpoint to give a client.
	URL string

	mu       sync.Mutex
	projects map[string]map[int64]*hosthatch.SSHKey
	products []hosthatch.Product
	groups   map[string]map[int64]*hosthatch.FirewallGroup
	servers  map[string]*hosthatch.Server // By "project/id".
	orders   []*Order
	hold     string            // The status new orders stop at, if any.
	ptrs     map[string]string // By "project/id/address".
	plans    map[string]string // Plans that wait for a start, by server id.
	power    []string          // The power actions so far.
	stubborn bool              // Servers ignore being asked to shut down.
	slow     bool              // Cancelled servers aren't deleted.
	replays  map[string]any    // What requests answered, by Idempotency-Key.
	cancels  map[string]string // When servers were cancelled, by "project/id".
	nextID   int64
	faults   []Fault
	requests []string
}

// New starts a fake API with the given projects. It stops when the test ends.
func New(t testing.TB, projects ...string) *Server {
	t.Helper()
	s := &Server{
		projects: map[string]map[int64]*hosthatch.SSHKey{},
		groups:   map[string]map[int64]*hosthatch.FirewallGroup{},
		servers:  map[string]*hosthatch.Server{},
		replays:  map[string]any{},
		cancels:  map[string]string{},
		ptrs:     map[string]string{},
		plans:    map[string]string{},
		nextID:   1000,
	}
	for _, p := range projects {
		s.projects[p] = map[int64]*hosthatch.SSHKey{}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects/{project}/{$}", s.getProject)
	mux.HandleFunc("GET /projects/{project}/products/{$}", s.listProducts)
	mux.HandleFunc("POST /projects/{project}/ssh-keys/{$}", s.createSSHKey)
	mux.HandleFunc("GET /projects/{project}/ssh-keys/{id}/{$}", s.getSSHKey)
	mux.HandleFunc("PATCH /projects/{project}/ssh-keys/{id}/{$}", s.renameSSHKey)
	mux.HandleFunc("DELETE /projects/{project}/ssh-keys/{id}/{$}", s.deleteSSHKey)
	s.firewallRoutes(mux)
	s.serverRoutes(mux)
	s.networkRoutes(mux)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { notFound(w) })

	srv := httptest.NewServer(s.middleware(mux))
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

// Fail makes the next requests that match fail, one for each fault.
func (s *Server) Fail(faults ...Fault) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults = append(s.faults, faults...)
}

// SetProducts replaces the catalogue, which starts empty.
func (s *Server) SetProducts(products ...hosthatch.Product) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.products = products
}

// Requests returns the requests received so far, such as "GET /projects/acme/".
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// SSHKeys returns a project's keys.
func (s *Server) SSHKeys(project string) []hosthatch.SSHKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []hosthatch.SSHKey
	for _, k := range s.projects[project] {
		keys = append(keys, *k)
	}
	return keys
}

// DeleteSSHKeys removes a project's keys, as someone using the console would.
func (s *Server) DeleteSSHKeys(project string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.projects[project])
}

// RevokeAccess removes the API key's access to a project.
// The returned function gives it back.
func (s *Server) RevokeAccess(project string) (restore func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := s.projects[project]
	delete(s.projects, project)
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.projects[project] = keys
	}
}

// middleware serialises requests, so handlers needn't lock.
func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.requests = append(s.requests, r.Method+" "+r.URL.Path)

		if r.Header.Get("Authorization") != "Bearer "+APIKey {
			problem(w, http.StatusUnauthorized, "invalid_api_key", "The API key is unknown or revoked.", nil)
			return
		}
		i := slices.IndexFunc(s.faults, func(f Fault) bool {
			return strings.Contains(r.Method+" "+r.URL.Path, f.Match)
		})
		if i >= 0 {
			f := s.faults[i]
			s.faults = slices.Delete(s.faults, i, i+1)
			if f.Applied {
				next.ServeHTTP(httptest.NewRecorder(), r)
			}
			if f.RetryAfter != "" {
				w.Header().Set("Retry-After", f.RetryAfter)
			}
			problem(w, f.Status, f.Code, "Injected by the test.", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("project")
	if _, ok := s.projects[slug]; !ok {
		notFound(w)
		return
	}
	reply(w, http.StatusOK, map[string]string{"slug": slug, "name": slug})
}

func (s *Server) listProducts(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.projects[r.PathValue("project")]; !ok {
		notFound(w)
		return
	}
	replyPage(w, r, s.products)
}

func (s *Server) createSSHKey(w http.ResponseWriter, r *http.Request) {
	keys, ok := s.projects[r.PathValue("project")]
	if !ok {
		notFound(w)
		return
	}
	var in struct {
		Name      string `json:"name"`
		PublicKey string `json:"public_key"`
	}
	if !decode(w, r, &in) {
		return
	}
	fields := strings.Fields(in.PublicKey)
	if len(fields) < 2 {
		invalid(w, "public_key", "Not a public key in OpenSSH format.")
		return
	}
	blob, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil {
		invalid(w, "public_key", "Not a public key in OpenSSH format.")
		return
	}
	public := fields[0] + " " + fields[1]
	for _, k := range keys {
		if k.PublicKey == public {
			problem(w, http.StatusConflict, "key_exists", "This public key is already in the project.",
				map[string]any{"key_id": k.ID})
			return
		}
	}

	sum := sha256.Sum256(blob)
	fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	s.nextID++
	key := &hosthatch.SSHKey{
		ID: s.nextID, Name: in.Name, PublicKey: public,
		Fingerprint: &fingerprint, CreatedAt: "2026-03-18T00:00:00Z",
	}
	keys[key.ID] = key
	reply(w, http.StatusCreated, key)
}

func (s *Server) getSSHKey(w http.ResponseWriter, r *http.Request) {
	if key := s.sshKey(w, r); key != nil {
		reply(w, http.StatusOK, key)
	}
}

func (s *Server) renameSSHKey(w http.ResponseWriter, r *http.Request) {
	key := s.sshKey(w, r)
	if key == nil {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	key.Name = in.Name
	reply(w, http.StatusOK, key)
}

func (s *Server) deleteSSHKey(w http.ResponseWriter, r *http.Request) {
	if key := s.sshKey(w, r); key != nil {
		delete(s.projects[r.PathValue("project")], key.ID)
		w.WriteHeader(http.StatusNoContent)
	}
}

// sshKey returns the key a request names, or answers it and returns nil.
func (s *Server) sshKey(w http.ResponseWriter, r *http.Request) *hosthatch.SSHKey {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	key := s.projects[r.PathValue("project")][id]
	if err != nil || key == nil {
		notFound(w)
		return nil
	}
	return key
}

func decode(w http.ResponseWriter, r *http.Request, out any) bool {
	if r.Header.Get("Content-Type") != "application/json" {
		problem(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Send JSON.", nil)
		return false
	}
	if err := json.NewDecoder(r.Body).Decode(out); err != nil {
		invalid(w, "", "Invalid JSON.")
		return false
	}
	return true
}

// replyPage answers with the page of items the request asks for.
func replyPage[T any](w http.ResponseWriter, r *http.Request, items []T) {
	number := func(name string, fallback int) int {
		if n, err := strconv.Atoi(r.URL.Query().Get(name)); err == nil && n > 0 {
			return n
		}
		return fallback
	}
	page, size := number("page", 1), min(number("page_size", 50), 100)
	start := min((page-1)*size, len(items))
	end := min(start+size, len(items))

	var next *string
	if end < len(items) {
		u := *r.URL
		q := u.Query()
		q.Set("page", strconv.Itoa(page+1))
		u.RawQuery = q.Encode()
		link := "http://" + r.Host + u.String()
		next = &link
	}
	reply(w, http.StatusOK, map[string]any{
		"count": len(items), "next": next, "previous": nil, "results": append([]T{}, items[start:end]...),
	})
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func notFound(w http.ResponseWriter) {
	problem(w, http.StatusNotFound, "not_found", "Not found.", nil)
}

func invalid(w http.ResponseWriter, field, message string) {
	problem(w, http.StatusBadRequest, "validation_error", "One or more fields are invalid.", map[string]any{
		"errors": []map[string]string{{"field": field, "code": "invalid", "message": message}},
	})
}

func problem(w http.ResponseWriter, status int, code, detail string, extra map[string]any) {
	body := map[string]any{
		"type":  "https://docs.hosthatch.com/api/errors#" + code,
		"title": http.StatusText(status), "status": status, "code": code, "detail": detail,
	}
	for k, v := range extra {
		body[k] = v
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
