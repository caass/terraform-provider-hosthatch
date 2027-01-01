// SPDX-License-Identifier: MPL-2.0

package hosthatch_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch/hosthatchtest"
)

const testKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIK6HPrFUki0dT8tIlriQ8qOFxjdeIh6bii6Dgy8hvvMy"

func newClient(t *testing.T, s *hosthatchtest.Server) *hosthatch.Client {
	t.Helper()
	c, err := hosthatch.New(hosthatch.Config{
		APIKey: hosthatchtest.APIKey, Endpoint: s.URL + "/", RetryWait: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSSHKeyLifecycle(t *testing.T) {
	s := hosthatchtest.New(t, "acme")
	c := newClient(t, s)
	ctx := t.Context()

	key, err := c.CreateSSHKey(ctx, "acme", "laptop", testKey+" me@laptop")
	if err != nil {
		t.Fatal(err)
	}
	// The fingerprint openapi.json gives for this key.
	if want := "SHA256:4+TOP9WbPUutgjZim07htat6rokPCOgBtDlvOx91pjg"; key.Fingerprint == nil || *key.Fingerprint != want {
		t.Errorf("fingerprint = %v, want %s", key.Fingerprint, want)
	}
	if key.PublicKey != testKey {
		t.Errorf("public key = %q", key.PublicKey)
	}
	if _, err := c.RenameSSHKey(ctx, "acme", key.ID, "desktop"); err != nil {
		t.Fatal(err)
	}
	if got, err := c.GetSSHKey(ctx, "acme", key.ID); err != nil || got.Name != "desktop" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if err := c.DeleteSSHKey(ctx, "acme", key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetSSHKey(ctx, "acme", key.ID); !hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		t.Fatalf("err = %v, want not_found", err)
	}
}

func TestRetries(t *testing.T) {
	limited := hosthatchtest.Fault{Status: http.StatusTooManyRequests, Code: "rate_limited", RetryAfter: "0"}
	upstream := hosthatchtest.Fault{Status: http.StatusBadGateway, Code: "upstream_error"}

	tests := map[string]struct {
		faults   []hosthatchtest.Fault
		requests int
		code     string
	}{
		"rate limit": {[]hosthatchtest.Fault{limited}, 2, ""},
		"upstream":   {[]hosthatchtest.Fault{upstream, upstream}, 3, ""},
		"gives up":   {[]hosthatchtest.Fault{upstream, upstream, upstream, upstream, upstream}, 5, "upstream_error"},
		"long wait": {[]hosthatchtest.Fault{
			{Status: http.StatusTooManyRequests, Code: "rate_limited", RetryAfter: "600"},
		}, 1, "rate_limited"},
		"not retryable": {[]hosthatchtest.Fault{{Status: http.StatusForbidden, Code: "read_only_key"}}, 1, "read_only_key"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s := hosthatchtest.New(t, "acme")
			s.Fail(tt.faults...)
			_, err := newClient(t, s).GetProject(t.Context(), "acme")
			if tt.code == "" && err != nil {
				t.Errorf("err = %v", err)
			}
			if tt.code != "" && !hosthatch.IsCode(err, tt.code) {
				t.Errorf("err = %v, want %s", err, tt.code)
			}
			if got := len(s.Requests()); got != tt.requests {
				t.Errorf("sent %d requests, want %d", got, tt.requests)
			}
		})
	}
}

func TestCancelWhileWaiting(t *testing.T) {
	s := hosthatchtest.New(t, "acme")
	s.Fail(hosthatchtest.Fault{Status: http.StatusTooManyRequests, Code: "rate_limited", RetryAfter: "60"})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := newClient(t, s).GetProject(ctx, "acme"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateSSHKeyWithLostAnswer(t *testing.T) {
	s := hosthatchtest.New(t, "acme")
	s.Fail(hosthatchtest.Fault{Status: http.StatusBadGateway, Code: "upstream_error", Applied: true})
	key, err := newClient(t, s).CreateSSHKey(t.Context(), "acme", "laptop", testKey)
	if err != nil {
		t.Fatal(err)
	}
	if keys := s.SSHKeys("acme"); len(keys) != 1 || keys[0].ID != key.ID {
		t.Errorf("created %+v, project has %+v", key, keys)
	}
}

func TestCreateSSHKeyDoesNotAdoptOthers(t *testing.T) {
	s := hosthatchtest.New(t, "acme")
	c := newClient(t, s)
	if _, err := c.CreateSSHKey(t.Context(), "acme", "theirs", testKey); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateSSHKey(t.Context(), "acme", "theirs", testKey); !hosthatch.IsCode(err, hosthatch.CodeKeyExists) {
		t.Errorf("without a lost answer: err = %v, want key_exists", err)
	}
	s.Fail(hosthatchtest.Fault{Status: http.StatusBadGateway, Code: "upstream_error"})
	if _, err := c.CreateSSHKey(t.Context(), "acme", "mine", testKey); !hosthatch.IsCode(err, hosthatch.CodeKeyExists) {
		t.Errorf("with another name: err = %v, want key_exists", err)
	}
}

func TestErrorMessages(t *testing.T) {
	s := hosthatchtest.New(t, "acme")
	_, err := newClient(t, s).CreateSSHKey(t.Context(), "acme", "laptop", "nonsense")
	if err == nil || !strings.Contains(err.Error(), "public_key: Not a public key") {
		t.Errorf("err = %v, want the field's message", err)
	}

	// An error page from something in front of the API.
	html := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "<html>", http.StatusForbidden)
	})
	c, err := hosthatch.New(hosthatch.Config{APIKey: "x", Endpoint: serve(t, html)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetProject(t.Context(), "acme"); err == nil || !strings.Contains(err.Error(), "403 Forbidden") {
		t.Errorf("err = %v", err)
	}
}
