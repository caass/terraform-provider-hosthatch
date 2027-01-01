// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"golang.org/x/crypto/ssh"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

// liveClient returns a client for the real API, and the project to test in. It
// skips the test unless live tests are asked for, and fails it when the API key
// could do damage.
func liveClient(t *testing.T) (*hosthatch.Client, string) {
	t.Helper()
	if os.Getenv("HOSTHATCH_LIVE") == "" {
		t.Skip("live tests run with make testlive")
	}
	c, err := hosthatch.New(hosthatch.Config{
		APIKey: os.Getenv(envAPIKey), Endpoint: os.Getenv(envEndpoint),
		UserAgent: "terraform-provider-hosthatch/live-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	projects, err := c.ListProjects(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	project := os.Getenv(envProject)
	if err := checkLiveAccess(projects, project); err != nil {
		t.Fatalf("refusing to run: %v", err)
	}
	return c, project
}

// checkLiveAccess makes sure that a key reaches only the test project, as a
// member, who can't order or cancel servers.
func checkLiveAccess(projects []hosthatch.Project, project string) error {
	if project == "" {
		return errors.New("set " + envProject + " to the test project")
	}
	if len(projects) != 1 {
		return fmt.Errorf("the API key reaches %d projects, and should reach only %s", len(projects), project)
	}
	if projects[0].Slug != project {
		return fmt.Errorf("the API key doesn't belong to a member of %s", project)
	}
	if projects[0].Role != "member" {
		return fmt.Errorf("the API key's user is %q in the project, and should be only a member", projects[0].Role)
	}
	return nil
}

func TestCheckLiveAccess(t *testing.T) {
	test := hosthatch.Project{Slug: "test", Role: "member"}
	tests := map[string]struct {
		projects []hosthatch.Project
		project  string
		ok       bool
	}{
		"member":         {[]hosthatch.Project{test}, "test", true},
		"no project set": {[]hosthatch.Project{test}, "", false},
		"no access":      {nil, "test", false},
		"other project":  {[]hosthatch.Project{test}, "prod", false},
		"more projects":  {[]hosthatch.Project{test, {Slug: "prod", Role: "member"}}, "test", false},
		"owner":          {[]hosthatch.Project{{Slug: "test", Role: "owner"}}, "test", false},
		"admin":          {[]hosthatch.Project{{Slug: "test", Role: "admin"}}, "test", false},
		"unknown role":   {[]hosthatch.Project{{Slug: "test", Role: ""}}, "test", false},
	}
	for name, tt := range tests {
		if err := checkLiveAccess(tt.projects, tt.project); (err == nil) != tt.ok {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// newPublicKey returns a new public key in OpenSSH format, and its fingerprint.
func newPublicKey(t *testing.T) (key, fingerprint string) {
	t.Helper()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))), ssh.FingerprintSHA256(k)
}

func TestLiveSSHKey(t *testing.T) {
	c, project := liveClient(t)
	name := acctest.RandomWithPrefix("tf-live")
	first, firstFingerprint := newPublicKey(t)
	second, secondFingerprint := newPublicKey(t)

	var ids []int64
	record := func(s *terraform.State) error {
		id, err := strconv.ParseInt(s.RootModule().Resources[sshKeyAddr].Primary.ID, 10, 64)
		ids = append(ids, id)
		return err
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		CheckDestroy: func(*terraform.State) error {
			for _, id := range ids {
				if _, err := c.GetSSHKey(t.Context(), project, id); !hosthatch.IsCode(err, hosthatch.CodeNotFound) {
					return fmt.Errorf("key %d is still there: %v", id, err)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: sshKeyConfig(name, first+" me@laptop\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					record,
					resource.TestCheckResourceAttr(sshKeyAddr, "project", project),
					resource.TestCheckResourceAttr(sshKeyAddr, "fingerprint", firstFingerprint),
				),
			},
			{
				Config:           sshKeyConfig(name+" renamed@x", first+" me@laptop\n"),
				ConfigPlanChecks: planned(plancheck.ResourceActionUpdate),
			},
			{
				Config:           sshKeyConfig(name+" renamed@x", first),
				ConfigPlanChecks: planned(plancheck.ResourceActionUpdate),
			},
			{
				ResourceName: sshKeyAddr, ImportState: true, ImportStateVerify: true,
				ImportStateIdPrefix: project + "/",
			},
			{
				// The same key again, under another name.
				Config: sshKeyConfig(name+" renamed@x", first) + fmt.Sprintf(`
resource "hosthatch_ssh_key" "duplicate" {
  name       = %q
  public_key = %q
}
`, name+"-duplicate", first),
				ExpectError: regexp.MustCompile("import it with the ID"),
			},
			{
				Config:           sshKeyConfig(name, second),
				ConfigPlanChecks: planned(plancheck.ResourceActionReplace),
				Check: resource.ComposeAggregateTestCheckFunc(
					record,
					resource.TestCheckResourceAttr(sshKeyAddr, "fingerprint", secondFingerprint),
				),
			},
			{
				// Deleted outside of OpenTofu.
				PreConfig: func() {
					if err := c.DeleteSSHKey(t.Context(), project, ids[len(ids)-1]); err != nil {
						t.Fatal(err)
					}
				},
				Config:           sshKeyConfig(name, second),
				ConfigPlanChecks: planned(plancheck.ResourceActionCreate),
				Check:            record,
			},
		},
	})
}

func TestLiveProduct(t *testing.T) {
	liveClient(t)
	const addr = "data.hosthatch_product.test"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		Steps: []resource.TestStep{{
			Config: productConfig("Storage 4 TB"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet(addr, "id"),
				resource.TestCheckResourceAttrSet(addr, "prices.monthly"),
			),
		}},
	})
}

// Checks that the real API compares and returns rules the way the provider
// expects: each step fails if its plan isn't empty afterwards.
func TestLiveFirewallGroup(t *testing.T) {
	c, project := liveClient(t)
	name := acctest.RandomWithPrefix("tf-live")
	var id int64
	rulesAre := func(want ...string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			var err error
			if id, err = strconv.ParseInt(s.RootModule().Resources[groupAddr].Primary.ID, 10, 64); err != nil {
				return err
			}
			group, err := c.GetFirewallGroup(t.Context(), project, id)
			if err != nil {
				return err
			}
			var got []string
			for _, rule := range group.Rules {
				got = append(got, describeRule(rule))
			}
			t.Logf("rules: %q", got)
			if len(got) != len(want) {
				return fmt.Errorf("rules = %q, want %q", got, want)
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories,
		CheckDestroy: func(*terraform.State) error {
			if _, err := c.GetFirewallGroup(t.Context(), project, id); !hosthatch.IsCode(err, hosthatch.CodeNotFound) {
				return fmt.Errorf("group %d is still there: %v", id, err)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: groupConfig("test", name, "ingress",
					`{ protocol = "tcp", port_min = 22, source_cidr = "192.0.2.7", comment = "SSH" }`,
					`{ protocol = "tcp", port_min = 443 }`,
					`{ protocol = "udp", port_min = 60000, port_max = 61000 }`,
					`{ protocol = "udp", port_min = 53, source_cidr = "2001:DB8:0::/32" }`,
					`{ protocol = "tcp", source_cidr = "0.0.0.0/0" }`,
					`{ protocol = "icmp" }`),
				Check: rulesAre("ssh", "https", "mosh", "dns", "ipv4", "icmp"),
			},
			{
				Config: groupConfig("test", name+" 2", "ingress",
					`{ protocol = "tcp", port_min = 22, port_max = 22, source_cidr = "192.0.2.7/32" }`,
					`{ protocol = "tcp", port_min = 443, comment = "HTTPS" }`,
					`{ protocol = "any", source_cidr = "2001:db8::1" }`),
				ConfigPlanChecks: expect(groupAddr, plancheck.ResourceActionUpdate),
				Check:            rulesAre("ssh", "https", "any"),
			},
			{
				ResourceName: groupAddr, ImportState: true, ImportStateVerify: true,
				// Imported in the API's spelling, which the config needn't share.
				ImportStateVerifyIgnore: []string{"rules"},
			},
			{
				// Someone else's rule is removed.
				PreConfig: func() {
					if err := c.CreateFirewallRule(t.Context(), project, id, hosthatch.FirewallRule{Protocol: "icmp"}); err != nil {
						t.Fatal(err)
					}
				},
				Config:           groupConfig("test", name+" 2", "ingress", `{ protocol = "tcp", port_min = 443 }`),
				ConfigPlanChecks: expect(groupAddr, plancheck.ResourceActionUpdate),
				Check:            rulesAre("https"),
			},
			{
				Config: groupConfig("test", name+" 2", "egress",
					`{ protocol = "any", destination_cidr = "::/0" }`, `{ protocol = "udp", port_min = 53 }`),
				ConfigPlanChecks: expect(groupAddr, plancheck.ResourceActionReplace),
				Check:            rulesAre("ipv6", "dns"),
			},
			{
				Config: groupConfig("test", name+" 2", "egress"),
				Check:  rulesAre(),
			},
		},
	})
}
