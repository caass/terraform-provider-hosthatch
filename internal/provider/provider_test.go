// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch/hosthatchtest"
)

var testFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"hosthatch": providerserver.NewProtocol6WithError(New("test")()),
}

// clearEnv keeps the developer's own settings, and real API key, out of tests.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{envAPIKey, envProject, envEndpoint} {
		t.Setenv(name, "")
	}
}

// testProvider configures the provider to use a fake API.
func testProvider(s *hosthatchtest.Server, project string) string {
	return fmt.Sprintf(`
provider "hosthatch" {
  endpoint = %q
  api_key  = %q
  project  = %q
}
`, s.URL, hosthatchtest.APIKey, project)
}

func TestAccProvider_environment(t *testing.T) {
	s := hosthatchtest.New(t, "acme")
	t.Setenv(envAPIKey, hosthatchtest.APIKey)
	t.Setenv(envProject, "acme")
	t.Setenv(envEndpoint, s.URL)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config: sshKeyConfig("laptop", testKey),
			Check:  resource.TestCheckResourceAttr(sshKeyAddr, "project", "acme"),
		}},
	})
}

func TestAccProvider_missingSettings(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{
				Config:      sshKeyConfig("laptop", testKey),
				ExpectError: regexp.MustCompile("Missing API key"),
			},
			{
				Config: fmt.Sprintf("provider \"hosthatch\" {\n endpoint = %q\n api_key = %q\n}\n", s.URL, hosthatchtest.APIKey) +
					sshKeyConfig("laptop", testKey),
				ExpectError: regexp.MustCompile("Missing project"),
			},
		},
	})
}
