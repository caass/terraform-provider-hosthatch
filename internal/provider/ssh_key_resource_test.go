// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch/hosthatchtest"
)

const (
	sshKeyAddr = "hosthatch_ssh_key.test"
	testKey    = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIK6HPrFUki0dT8tIlriQ8qOFxjdeIh6bii6Dgy8hvvMy"
	otherKey   = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
)

func sshKeyConfig(name, publicKey string) string {
	return fmt.Sprintf(`
resource "hosthatch_ssh_key" "test" {
  name       = %q
  public_key = %q
}
`, name, publicKey)
}

func planned(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(sshKeyAddr, action)},
	}
}

func TestAccSSHKey_lifecycle(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme", "other")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		CheckDestroy: func(*terraform.State) error {
			if n := len(s.SSHKeys("acme")) + len(s.SSHKeys("other")); n != 0 {
				return fmt.Errorf("%d keys left", n)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				// As read from a file, with a comment and a newline.
				Config: testProvider(s, "acme") + sshKeyConfig("laptop", testKey+" me@laptop\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(sshKeyAddr, "id"),
					resource.TestCheckResourceAttr(sshKeyAddr, "project", "acme"),
					resource.TestCheckResourceAttr(sshKeyAddr, "public_key", testKey+" me@laptop\n"),
					resource.TestCheckResourceAttr(sshKeyAddr, "fingerprint",
						"SHA256:4+TOP9WbPUutgjZim07htat6rokPCOgBtDlvOx91pjg"),
				),
			},
			{
				Config:           testProvider(s, "acme") + sshKeyConfig("desktop", testKey+" me@laptop\n"),
				ConfigPlanChecks: planned(plancheck.ResourceActionUpdate),
			},
			{
				// A new comment is not a new key.
				Config:           testProvider(s, "acme") + sshKeyConfig("desktop", testKey),
				ConfigPlanChecks: planned(plancheck.ResourceActionUpdate),
			},
			{
				ResourceName: sshKeyAddr, ImportState: true, ImportStateVerify: true,
			},
			{
				ResourceName: sshKeyAddr, ImportState: true, ImportStateVerify: true,
				ImportStateIdPrefix: "acme/",
			},
			{
				Config:           testProvider(s, "acme") + sshKeyConfig("desktop", otherKey),
				ConfigPlanChecks: planned(plancheck.ResourceActionReplace),
			},
			{
				// The resource follows the provider to another project.
				Config:           testProvider(s, "other") + sshKeyConfig("desktop", otherKey),
				ConfigPlanChecks: planned(plancheck.ResourceActionReplace),
				Check:            resource.TestCheckResourceAttr(sshKeyAddr, "project", "other"),
			},
		},
	})
}

func TestAccSSHKey_deletedElsewhere(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme")
	config := testProvider(s, "acme") + sshKeyConfig("laptop", testKey)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:        func() { s.DeleteSSHKeys("acme") },
				Config:           config,
				ConfigPlanChecks: planned(plancheck.ResourceActionCreate),
			},
		},
	})
}

// Losing access to the project looks like everything in it being deleted.
func TestAccSSHKey_lostAccess(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme")
	config := testProvider(s, "acme") + sshKeyConfig("laptop", testKey)
	var restore func()
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { restore = s.RevokeAccess("acme") },
				Config:      config,
				ExpectError: regexp.MustCompile("isn't a member"),
			},
			{
				PreConfig:        func() { restore() },
				Config:           config,
				ConfigPlanChecks: planned(plancheck.ResourceActionNoop),
			},
		},
	})
}

func TestAccSSHKey_exists(t *testing.T) {
	clearEnv(t)
	s := hosthatchtest.New(t, "acme")
	c, err := hosthatch.New(hosthatch.Config{APIKey: hosthatchtest.APIKey, Endpoint: s.URL})
	if err != nil {
		t.Fatal(err)
	}
	key, err := c.CreateSSHKey(t.Context(), "acme", "laptop", testKey)
	if err != nil {
		t.Fatal(err)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config:      testProvider(s, "acme") + sshKeyConfig("laptop", testKey),
			ExpectError: regexp.MustCompile(fmt.Sprintf(`acme/%d`, key.ID)),
		}},
	})
}

func TestPublicKeyValidator(t *testing.T) {
	private := "-----BEGIN OPENSSH PRIVATE KEY-----\nc2VjcmV0\n-----END OPENSSH PRIVATE KEY-----\n"
	tests := map[string]bool{
		testKey:                         true,
		testKey + " me@laptop (work)\n": true,
		testKey + "\r\n":                true,
		testKey + "\n" + otherKey:       false,
		"ssh-dss AAAA":                  false,
		"":                              false,
		private:                         false,
	}
	for value, valid := range tests {
		var resp validator.StringResponse
		publicKeyValidator{}.ValidateString(context.Background(),
			validator.StringRequest{ConfigValue: types.StringValue(value)}, &resp)
		if resp.Diagnostics.HasError() == valid {
			t.Errorf("%q: valid = %v, want %v", value, !valid, valid)
		}
		for _, d := range resp.Diagnostics {
			if strings.Contains(d.Detail(), "c2VjcmV0") {
				t.Error("the error prints the key")
			}
		}
	}
}

func TestParseImportID(t *testing.T) {
	tests := []struct {
		def, value, project string
		id                  int64
	}{
		{"acme", "12", "acme", 12},
		{"acme", "other/12", "other", 12},
		{"", "other/12", "other", 12},
		{"", "12", "", 0},
		{"acme", "/12", "", 0},
		{"acme", "a/b/12", "", 0},
		{"acme", "laptop", "", 0},
	}
	for _, tt := range tests {
		project, id, err := (&providerData{project: tt.def}).parseImportID(tt.value)
		if project != tt.project || id != tt.id || (err == nil) != (tt.id != 0) {
			t.Errorf("parseImportID(%q) with %q = %q, %d, %v", tt.value, tt.def, project, id, err)
		}
	}
}
