// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

var (
	_ resource.ResourceWithConfigure   = &serverFirewallGroupsResource{}
	_ resource.ResourceWithModifyPlan  = &serverFirewallGroupsResource{}
	_ resource.ResourceWithImportState = &serverFirewallGroupsResource{}
)

func newServerFirewallGroupsResource() resource.Resource {
	return &serverFirewallGroupsResource{}
}

type serverFirewallGroupsResource struct {
	projectResource
}

type serverFirewallGroupsModel struct {
	Project          types.String `tfsdk:"project"`
	ServerID         types.String `tfsdk:"server_id"`
	FirewallGroupIDs []int64      `tfsdk:"firewall_group_ids"`
}

func (r *serverFirewallGroupsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_server_firewall_groups"
}

func (r *serverFirewallGroupsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The firewall groups attached to a server. Use one of these for each server: it replaces " +
			"whatever groups the server has, including those attached elsewhere.\n\n" +
			"With any group attached, the server refuses new inbound connections that no `ingress` rule allows, " +
			"**SSH included**. Destroying this resource detaches every group, which leaves the server **open to all " +
			"traffic**. HostHatch applies changes in the background, shortly after the apply finishes.",
		Attributes: map[string]schema.Attribute{
			"project": projectAttribute(),
			"server_id": schema.StringAttribute{
				MarkdownDescription: "The server's ID. Always set this. It may only be null for a `hosthatch_server` whose " +
					"order isn't complete, such as one waiting for payment: the groups are then attached by the first " +
					"apply after the server exists. Changing it creates a new resource.",
				// Not required: a reference to such a server would fail every plan,
				// with an error that doesn't say why.
				Optional:   true,
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(
						func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
							resp.RequiresReplace = !req.StateValue.IsNull()
						},
						"Changing the server creates a new resource.", "Changing the server creates a new resource."),
				},
			},
			"firewall_group_ids": schema.SetAttribute{
				MarkdownDescription: "The IDs of every group to attach, from the server's project.",
				ElementType:         types.Int64Type,
				Required:            true,
				Validators:          []validator.Set{setvalidator.SizeAtMost(100)},
			},
		},
	}
}

func (r *serverFirewallGroupsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	r.projectResource.ModifyPlan(ctx, req, resp)
	if req.Plan.Raw.IsNull() {
		return
	}
	var server types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("server_id"), &server)...)
	if server.IsNull() {
		warnNoServer(&resp.Diagnostics)
	}
}

func warnNoServer(diags *diag.Diagnostics) {
	diags.AddAttributeWarning(path.Root("server_id"), "No firewall groups are attached yet",
		"server_id is null, which means that the server doesn't exist yet. If its order is waiting for payment, pay the "+
			"invoice, and apply again once the server is ready. Until then the server has no firewall.")
}

func (r *serverFirewallGroupsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *serverFirewallGroupsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *serverFirewallGroupsResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics) {
	var model serverFirewallGroupsModel
	diags.Append(plan.Get(ctx, &model)...)
	if diags.HasError() {
		return
	}
	if model.ServerID.IsNull() {
		warnNoServer(diags)
		diags.Append(state.Set(ctx, &model)...)
		return
	}
	err := r.data.client.SetServerFirewallGroups(ctx, model.Project.ValueString(), model.ServerID.ValueString(), model.FirewallGroupIDs)
	if err != nil {
		diags.AddError("Could not set the server's firewall groups", err.Error())
		return
	}
	diags.Append(state.Set(ctx, &model)...)
}

func (r *serverFirewallGroupsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model serverFirewallGroupsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if model.ServerID.IsNull() {
		return // Nothing is attached yet.
	}
	project := model.Project.ValueString()
	server, err := r.data.client.GetServer(ctx, project, model.ServerID.ValueString())
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		if err = r.data.confirmGone(ctx, project); err == nil {
			resp.State.RemoveResource(ctx)
			return
		}
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the server's firewall groups", err.Error())
		return
	}
	if server.FirewallGroups == nil {
		// Not the same as having none, so don't plan as if it were.
		resp.Diagnostics.AddError("Could not read the server's firewall groups",
			"HostHatch can't tell which groups the server has just now. Try again shortly.")
		return
	}
	model.FirewallGroupIDs = server.FirewallGroups
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *serverFirewallGroupsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var model serverFirewallGroupsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if model.ServerID.IsNull() {
		return
	}
	project := model.Project.ValueString()
	err := r.data.client.SetServerFirewallGroups(ctx, project, model.ServerID.ValueString(), nil)
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		err = r.data.confirmGone(ctx, project)
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not detach the server's firewall groups", err.Error())
	}
}

func (r *serverFirewallGroupsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	project, id, err := r.data.splitImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project"), project)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("server_id"), id)...)
}
