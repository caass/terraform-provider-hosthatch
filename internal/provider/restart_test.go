// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch/hosthatchtest"
)

func powerActions(s *hosthatchtest.Server, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := s.PowerActions(); !slices.Equal(got, want) {
			return fmt.Errorf("power actions = %q, want %q", got, want)
		}
		return nil
	}
}

func TestRestart(t *testing.T) {
	tests := map[string]struct {
		prepare   func(*hosthatchtest.Server)
		restarted bool
		err       bool
		want      []string
		status    string
	}{
		"clean": {func(*hosthatchtest.Server) {}, true, false, []string{"shutdown", "power-on"}, "running"},
		"ignores the shutdown": {
			(*hosthatchtest.Server).IgnoreShutdowns, true, false, []string{"shutdown", "power-off", "power-on"}, "running",
		},
		"off already": {func(s *hosthatchtest.Server) {
			s.ChangeServer("acme", "8d41f0", func(server *hosthatch.Server) { server.Status = hosthatch.ServerStopped })
		}, false, false, nil, "stopped"},
		"busy": {func(s *hosthatchtest.Server) {
			s.Fail(hosthatchtest.Fault{Match: "/actions/shutdown/", Status: http.StatusConflict, Code: "action_in_progress"})
		}, false, true, nil, "running"},
		"doesn't start": {func(s *hosthatchtest.Server) {
			s.Fail(hosthatchtest.Fault{Match: "/actions/power-on/", Status: http.StatusConflict, Code: "action_in_progress"})
		}, false, true, []string{"shutdown"}, "stopped"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s := hosthatchtest.New(t, "acme")
			s.AddServer("acme", "8d41f0")
			tt.prepare(s)
			restarted, err := newProviderData(t, s).restart(t.Context(), "acme", "8d41f0")
			if restarted != tt.restarted || (err != nil) != tt.err {
				t.Errorf("restarted = %v, err = %v", restarted, err)
			}
			if err := powerActions(s, tt.want...)(nil); err != nil {
				t.Error(err)
			}
			if got := s.Server("acme", "8d41f0").Status; got != tt.status {
				t.Errorf("status = %s, want %s", got, tt.status)
			}
		})
	}
}

// An apply that is interrupted halfway must not leave the server off.
func TestRestartInterrupted(t *testing.T) {
	s := hosthatchtest.New(t, "acme")
	s.AddServer("acme", "8d41f0")
	s.IgnoreShutdowns()
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		for len(s.PowerActions()) == 0 && t.Context().Err() == nil {
		}
		cancel()
	}()
	if restarted, err := newProviderData(t, s).restart(ctx, "acme", "8d41f0"); !restarted || err != nil {
		t.Errorf("restarted = %v, err = %v", restarted, err)
	}
	if ctx.Err() == nil {
		t.Error("the restart wasn't interrupted")
	}
	if got := s.Server("acme", "8d41f0").Status; got != "running" {
		t.Errorf("status = %s", got)
	}
}

func newProviderData(t *testing.T, s *hosthatchtest.Server) *providerData {
	t.Helper()
	c, err := hosthatch.New(hosthatch.Config{APIKey: hosthatchtest.APIKey, Endpoint: s.URL})
	if err != nil {
		t.Fatal(err)
	}
	return &providerData{client: c}
}

func TestAccServer_upgradeWithReboot(t *testing.T) {
	s := newServerAPI(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: serverConfig(s, "allow_reboot = true"), Check: powerActions(s)},
			{
				Config: serverConfig(s, "allow_reboot = true", "product_id = 2"),
				Check: resource.ComposeTestCheckFunc(powerActions(s, "shutdown", "power-on"), func(*terraform.State) error {
					if server := s.Server("acme", s.ServerIDs("acme")[0]); server.PendingChanges || *server.Plan.Name != "Storage 2TB" {
						return fmt.Errorf("server = %+v", server)
					}
					return nil
				}),
			},
			{
				Config:           serverConfig(s, "allow_reboot = true", "product_id = 2"),
				ConfigPlanChecks: expect(serverAddr, plancheck.ResourceActionNoop),
				Check:            orderCount(s, "upgrade", 1),
			},
		},
	})
}

func TestAccServerPrivateNetwork_reboot(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme")
	s.AddServer("acme", "8d41f0")
	config := func(allow bool) string {
		return testProvider(s, "acme") + fmt.Sprintf(`
resource "hosthatch_server_private_network" "test" {
  server_id    = "8d41f0"
  allow_reboot = %v
}
`, allow)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		// Leaving the network doesn't restart the server.
		CheckDestroy: powerActions(s, "shutdown", "power-on"),
		Steps: []resource.TestStep{
			{Config: config(false), Check: powerActions(s)},
			{Config: config(true), Check: powerActions(s)},
			{
				PreConfig: func() { s.SetPrivateNetwork("acme", "8d41f0", true, false) },
				Config:    config(true),
				Check:     powerActions(s, "shutdown", "power-on"),
			},
		},
	})
}
