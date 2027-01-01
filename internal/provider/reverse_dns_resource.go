// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

var (
	_ resource.ResourceWithConfigure   = &reverseDNSResource{}
	_ resource.ResourceWithModifyPlan  = &reverseDNSResource{}
	_ resource.ResourceWithImportState = &reverseDNSResource{}
)

var ptrPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)+$`)

const reverseDNSWait = "No reverse DNS name is set until then."

func newReverseDNSResource() resource.Resource {
	return &reverseDNSResource{}
}

type reverseDNSResource struct {
	projectResource
}

type reverseDNSModel struct {
	Project  types.String `tfsdk:"project"`
	ServerID types.String `tfsdk:"server_id"`
	Address  types.String `tfsdk:"address"`
	PTR      types.String `tfsdk:"ptr"`
}

// isPending is whether the server didn't exist when this was applied.
func (m *reverseDNSModel) isPending() bool {
	return m.ServerID.IsNull() || m.Address.IsNull()
}

func (r *reverseDNSResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_reverse_dns"
}

func (r *reverseDNSResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The reverse DNS (PTR) name of one of a server's addresses. It replaces any name the address " +
			"has.\n\n" +
			"~> HostHatch can't tell the names of IPv6 addresses. For those, OpenTofu doesn't notice when a name is changed " +
			"or removed elsewhere.",
		Attributes: map[string]schema.Attribute{
			"project":   projectAttribute(),
			"server_id": serverIDAttribute("the name is then set"),
			"address": schema.StringAttribute{
				MarkdownDescription: "One of the server's IPv4 addresses, or an address in its IPv6 subnet. Always set this. " +
					"Like `server_id`, it may only be null while the server's order isn't complete. Changing it creates a " +
					"new resource.",
				Optional:      true,
				Validators:    []validator.String{addressValidator{}},
				PlanModifiers: []planmodifier.String{replaceUnlessNull()},
			},
			"ptr": schema.StringAttribute{
				MarkdownDescription: "The name, such as `web-01.example.com`, without a dot at the end.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtMost(255),
					stringvalidator.RegexMatches(ptrPattern, "must be a domain name, without a dot at the end"),
				},
			},
		},
	}
}

func (r *reverseDNSResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	r.projectResource.ModifyPlan(ctx, req, resp)
	if req.Plan.Raw.IsNull() {
		return
	}
	if isNull(ctx, req.Plan, "server_id", &resp.Diagnostics) || isNull(ctx, req.Plan, "address", &resp.Diagnostics) {
		warnNoServer(&resp.Diagnostics, reverseDNSWait)
	}
}

func (r *reverseDNSResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *reverseDNSResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *reverseDNSResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics) {
	var model reverseDNSModel
	diags.Append(plan.Get(ctx, &model)...)
	if diags.HasError() {
		return
	}
	if model.isPending() {
		warnNoServer(diags, reverseDNSWait)
		diags.Append(state.Set(ctx, &model)...)
		return
	}
	address, err := netip.ParseAddr(model.Address.ValueString())
	if err != nil {
		diags.AddAttributeError(path.Root("address"), "Invalid address", err.Error())
		return
	}
	err = r.data.client.SetReverseDNS(ctx, model.Project.ValueString(), model.ServerID.ValueString(), address, model.PTR.ValueString())
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		err = fmt.Errorf("%w\n\nCheck that server %s exists, and that %s is one of its addresses", err, model.ServerID.ValueString(), address)
	}
	if err != nil {
		diags.AddError("Could not set the reverse DNS name", err.Error())
		return
	}
	diags.Append(state.Set(ctx, &model)...)
}

func (r *reverseDNSResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model reverseDNSModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() || model.isPending() {
		return
	}
	address, err := netip.ParseAddr(model.Address.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("address"), "Invalid address", err.Error())
		return
	}

	project := model.Project.ValueString()
	// For an IPv6 address, which isn't listed, this still tells whether the
	// server exists.
	names, err := r.data.client.ListReverseDNS(ctx, project, model.ServerID.ValueString())
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		if err = r.data.confirmGone(ctx, project); err == nil {
			resp.State.RemoveResource(ctx)
			return
		}
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the reverse DNS name", err.Error())
		return
	}
	if address.Is6() {
		return
	}

	i := slices.IndexFunc(names, func(n hosthatch.ReverseDNS) bool { return n.Address == address })
	if i < 0 || names[i].PTR == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	// Names don't depend on case, so keep it as configured.
	if !strings.EqualFold(model.PTR.ValueString(), *names[i].PTR) {
		model.PTR = types.StringValue(*names[i].PTR)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *reverseDNSResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var model reverseDNSModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() || model.isPending() {
		return
	}
	address, err := netip.ParseAddr(model.Address.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("address"), "Invalid address", err.Error())
		return
	}
	project := model.Project.ValueString()
	err = r.data.client.ClearReverseDNS(ctx, project, model.ServerID.ValueString(), address)
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		err = r.data.confirmGone(ctx, project) // The server is gone, or has lost the address.
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not clear the reverse DNS name", err.Error())
	}
}

func (r *reverseDNSResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	i := strings.LastIndex(req.ID, "/")
	if i < 0 {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("%q is not an import ID: use <project>/<server id>/<address>, "+
			"or <server id>/<address> for the provider's project", req.ID))
		return
	}
	address, err := netip.ParseAddr(req.ID[i+1:])
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	project, server, err := r.data.splitImportID(req.ID[:i])
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	if address.Is6() {
		resp.Diagnostics.AddWarning("The name isn't known",
			"HostHatch can't tell the names of IPv6 addresses, so the next apply sets this one again.")
	}
	for name, value := range map[string]string{"project": project, "server_id": server, "address": address.String()} {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(name), value)...)
	}
}

type addressValidator struct{}

func (addressValidator) Description(context.Context) string { return "must be an IPv4 or IPv6 address" }

func (v addressValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v addressValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	address, err := netip.ParseAddr(req.ConfigValue.ValueString())
	if err != nil || address.Zone() != "" || address.Is4In6() {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid address",
			fmt.Sprintf("%q %s, without a prefix length.", req.ConfigValue.ValueString(), v.Description(ctx)))
	}
}
