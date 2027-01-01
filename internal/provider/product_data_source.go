// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

var _ datasource.DataSourceWithConfigure = &productDataSource{}

func newProductDataSource() datasource.DataSource {
	return &productDataSource{}
}

type productDataSource struct {
	data *providerData
}

type productModel struct {
	Name                    types.String      `tfsdk:"name"`
	Project                 types.String      `tfsdk:"project"`
	ID                      types.Int64       `tfsdk:"id"`
	Category                types.String      `tfsdk:"category"`
	Description             []string          `tfsdk:"description"`
	Currency                types.String      `tfsdk:"currency"`
	Prices                  map[string]string `tfsdk:"prices"`
	SetupFees               map[string]string `tfsdk:"setup_fees"`
	BillingCycles           []string          `tfsdk:"billing_cycles"`
	DefaultBillingCycle     types.String      `tfsdk:"default_billing_cycle"`
	Images                  []string          `tfsdk:"images"`
	InStockLocations        []string          `tfsdk:"in_stock_locations"`
	UpgradeInStockLocations []string          `tfsdk:"upgrade_in_stock_locations"`
}

func (d *productDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_product"
}

func (d *productDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A product a server can be ordered as, looked up by name.\n\n" +
			"A product that is out of stock is still found, so that configurations for servers you already have keep working.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				MarkdownDescription: "The product's name, such as `NVMe 16 GB` or `Storage 4TB`. " +
					"Case and spacing don't matter, but the name must otherwise match in full.",
				Required: true,
			},
			"project": schema.StringAttribute{
				MarkdownDescription: "The slug of the project whose catalogue to look in. Defaults to the provider's project.",
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{stringvalidator.RegexMatches(projectSlug, projectSlugMessage)},
			},
			"id": schema.Int64Attribute{
				MarkdownDescription: "The product's ID.",
				Computed:            true,
			},
			"category": schema.StringAttribute{
				MarkdownDescription: "The group the catalogue lists the product in, such as `Cloud Compute`.",
				Computed:            true,
			},
			"description": schema.ListAttribute{
				MarkdownDescription: "The product's description, a line per item.",
				ElementType:         types.StringType,
				Computed:            true,
			},
			"currency": schema.StringAttribute{
				MarkdownDescription: "The currency of the prices, as an ISO 4217 code.",
				Computed:            true,
			},
			"prices": schema.MapAttribute{
				MarkdownDescription: "The recurring price by billing cycle, as a decimal string.",
				ElementType:         types.StringType,
				Computed:            true,
			},
			"setup_fees": schema.MapAttribute{
				MarkdownDescription: "The one-time setup fee by billing cycle, as a decimal string.",
				ElementType:         types.StringType,
				Computed:            true,
			},
			"billing_cycles": schema.ListAttribute{
				MarkdownDescription: "The billing cycles it is sold with.",
				ElementType:         types.StringType,
				Computed:            true,
			},
			"default_billing_cycle": schema.StringAttribute{
				MarkdownDescription: "The billing cycle of an order that names none.",
				Computed:            true,
			},
			"images": schema.SetAttribute{
				MarkdownDescription: "The names of the images it can be installed with.",
				ElementType:         types.StringType,
				Computed:            true,
			},
			"in_stock_locations": schema.SetAttribute{
				MarkdownDescription: "The codes of the locations where new servers can be ordered now.",
				ElementType:         types.StringType,
				Computed:            true,
			},
			"upgrade_in_stock_locations": schema.SetAttribute{
				MarkdownDescription: "The codes of the locations where existing servers can be upgraded to it now.",
				ElementType:         types.StringType,
				Computed:            true,
			},
		},
	}
}

func (d *productDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return // The provider isn't configured while validating.
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data",
			fmt.Sprintf("Got %T. This is a bug in the provider.", req.ProviderData))
		return
	}
	d.data = data
}

func (d *productDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var model productModel
	// Only the arguments: the computed lists can't hold the config's nulls.
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("name"), &model.Name)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("project"), &model.Project)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if model.Project.IsNull() {
		if d.data.project == "" {
			resp.Diagnostics.AddAttributeError(path.Root("project"), "Missing project", missingProjectMessage)
			return
		}
		model.Project = types.StringValue(d.data.project)
	}

	products, err := d.data.client.ListProducts(ctx, model.Project.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Could not list the products", err.Error())
		return
	}
	product, err := hosthatch.FindProduct(products, model.Name.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Product not found", err.Error())
		return
	}
	model.set(product)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

// set updates the model from the API's answer. The name stays as configured.
func (m *productModel) set(p *hosthatch.Product) {
	m.ID = types.Int64Value(p.ID)
	m.Category = types.StringPointerValue(p.Category)
	m.Description = p.Description
	m.Currency = types.StringValue(p.Currency)
	m.Prices = p.Prices
	m.SetupFees = p.SetupFees
	m.BillingCycles = p.BillingCycles
	m.DefaultBillingCycle = types.StringValue(p.DefaultBillingCycle)
	m.Images = p.Images

	m.InStockLocations = []string{}
	m.UpgradeInStockLocations = []string{}
	for _, l := range p.Locations {
		if l.InStock {
			m.InStockLocations = append(m.InStockLocations, l.Code)
		}
		if l.UpgradeInStock {
			m.UpgradeInStockLocations = append(m.UpgradeInStockLocations, l.Code)
		}
	}
}
