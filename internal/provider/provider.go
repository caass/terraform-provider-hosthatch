// Copyright IBM Corp. 2021, 2026
// SPDX-License-Identifier: MPL-2.0

// Package provider implements the HostHatch provider.
package provider

import (
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

const (
	envAPIKey   = "HOSTHATCH_API_KEY"
	envProject  = "HOSTHATCH_PROJECT"
	envEndpoint = "HOSTHATCH_ENDPOINT"
)

var _ provider.Provider = &hosthatchProvider{}

type hosthatchProvider struct {
	// version is the provider version on release, "dev" when built locally, and
	// "test" in acceptance tests.
	version string
}

type providerModel struct {
	APIKey   types.String `tfsdk:"api_key"`
	Project  types.String `tfsdk:"project"`
	Endpoint types.String `tfsdk:"endpoint"`
}

// providerData is what resources get from the configured provider.
type providerData struct {
	client *hosthatch.Client
	// project is the default project, or empty.
	project string

	mu        sync.Mutex
	catalogue map[string][]hosthatch.Product
}

// products returns a project's catalogue. It is read once for each run of the
// provider, since every server needs it.
func (d *providerData) products(ctx context.Context, project string) ([]hosthatch.Product, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if products, ok := d.catalogue[project]; ok {
		return products, nil
	}
	products, err := d.client.ListProducts(ctx, project)
	if err != nil {
		return nil, err
	}
	if d.catalogue == nil {
		d.catalogue = map[string][]hosthatch.Product{}
	}
	d.catalogue[project] = products
	return products, nil
}

// New returns a constructor for the provider.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &hosthatchProvider{version: version}
	}
}

func (p *hosthatchProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "hosthatch"
	resp.Version = p.version
}

func (p *hosthatchProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage [HostHatch](https://hosthatch.com) resources.",
		Attributes: map[string]schema.Attribute{
			"api_key": schema.StringAttribute{
				MarkdownDescription: "An API key from your [profile page](https://console.hosthatch.com/users/profile/). " +
					"Prefer setting it with the `" + envAPIKey + "` environment variable.",
				Optional:  true,
				Sensitive: true,
			},
			"project": schema.StringAttribute{
				MarkdownDescription: "The slug of the project to manage resources in, unless a resource names another. " +
					"Can also be set with the `" + envProject + "` environment variable.",
				Optional:   true,
				Validators: []validator.String{stringvalidator.RegexMatches(projectSlug, projectSlugMessage)},
			},
			"endpoint": schema.StringAttribute{
				MarkdownDescription: "The base URL of the API. Defaults to `" + hosthatch.DefaultEndpoint + "`. " +
					"Can also be set with the `" + envEndpoint + "` environment variable.",
				Optional: true,
			},
		},
	}
}

func (p *hosthatchProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A value that isn't known yet can't fall back to the environment: that
	// might plan against another project than the one applied to.
	setting := func(name string, value types.String, env string) string {
		if value.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown provider setting",
				fmt.Sprintf("%s depends on a value that is only known after apply. "+
					"Set it to a known value, or use the %s environment variable.", name, env))
			return ""
		}
		if value.IsNull() {
			return os.Getenv(env)
		}
		return value.ValueString()
	}
	apiKey := setting("api_key", config.APIKey, envAPIKey)
	project := setting("project", config.Project, envProject)
	endpoint := setting("endpoint", config.Endpoint, envEndpoint)
	if resp.Diagnostics.HasError() {
		return
	}

	if apiKey == "" {
		resp.Diagnostics.AddAttributeError(path.Root("api_key"), "Missing API key",
			"Set the "+envAPIKey+" environment variable, or the provider's api_key. "+
				"You can create a key at https://console.hosthatch.com/users/profile/.")
		return
	}
	if project != "" && !projectSlug.MatchString(project) {
		resp.Diagnostics.AddAttributeError(path.Root("project"), "Invalid project", "The project "+projectSlugMessage+".")
		return
	}

	client, err := hosthatch.New(hosthatch.Config{
		APIKey:    apiKey,
		Endpoint:  endpoint,
		UserAgent: "terraform-provider-hosthatch/" + p.version,
	})
	if err != nil {
		resp.Diagnostics.AddError("Invalid provider configuration", err.Error())
		return
	}
	data := &providerData{client: client, project: project}
	resp.ResourceData = data
	resp.DataSourceData = data
}

func (p *hosthatchProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newFirewallGroupResource,
		newReverseDNSResource,
		newServerFirewallGroupsResource,
		newServerPrivateNetworkResource,
		newServerResource,
		newSSHKeyResource,
	}
}

func (p *hosthatchProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		newProductDataSource,
	}
}
