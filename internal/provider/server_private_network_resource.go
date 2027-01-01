// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

var (
	_ resource.ResourceWithConfigure   = &serverPrivateNetworkResource{}
	_ resource.ResourceWithModifyPlan  = &serverPrivateNetworkResource{}
	_ resource.ResourceWithImportState = &serverPrivateNetworkResource{}
)

const privateNetworkWait = "It isn't on the private network until then."

var errNotEligible = errors.New("HostHatch says that this server can't join its location's private network")

func newServerPrivateNetworkResource() resource.Resource {
	return &serverPrivateNetworkResource{}
}

type serverPrivateNetworkResource struct {
	projectResource
}

type serverPrivateNetworkModel struct {
	Project     types.String `tfsdk:"project"`
	ServerID    types.String `tfsdk:"server_id"`
	AllowReboot types.Bool   `tfsdk:"allow_reboot"`
}

func (r *serverPrivateNetworkResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_server_private_network"
}

func (r *serverPrivateNetworkResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Puts a server on the private network that your servers in the same location share. Not every " +
			"server can join it.\n\n" +
			"The network interface appears when the server is next rebooted through HostHatch: see `allow_reboot`. Then " +
			"configure its address inside the server.\n\n" +
			"Destroying this resource takes the server off the network at once. The interface stays until the next reboot.",
		Attributes: map[string]schema.Attribute{
			"project":   projectAttribute(),
			"server_id": serverIDAttribute("it then joins the network"),
			"allow_reboot": schema.BoolAttribute{
				MarkdownDescription: "Whether to restart the server when it joins the network, so that the interface appears. " +
					"The system is asked to shut down, and its power is cut if it takes longer than a minute. A server that " +
					"is off stays off. Defaults to `false`, where you have to reboot it in the HostHatch console or through " +
					"its API: a reboot from inside the server isn't enough. Changing this alone doesn't restart it.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
		},
	}
}

func (r *serverPrivateNetworkResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	r.projectResource.ModifyPlan(ctx, req, resp)
	if r.data == nil || req.Plan.Raw.IsNull() || resp.Diagnostics.HasError() {
		return
	}
	var plan serverPrivateNetworkModel
	resp.Diagnostics.Append(resp.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.ServerID.IsNull() {
		warnNoServer(&resp.Diagnostics, privateNetworkWait)
		return
	}
	if !req.State.Raw.IsNull() {
		var old types.String
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("server_id"), &old)...)
		if !old.IsNull() {
			return // It has joined.
		}
	}
	if plan.AllowReboot.ValueBool() {
		resp.Diagnostics.AddAttributeWarning(path.Root("allow_reboot"), "This restarts the server",
			"The server is restarted when it joins the private network, unless it is off or on the network already.")
	}
	if plan.ServerID.IsUnknown() {
		return
	}
	// A new one: say so now if the server can't join. Anything else that is
	// wrong shows when applying.
	server, err := r.data.client.GetServer(ctx, plan.Project.ValueString(), plan.ServerID.ValueString())
	if err == nil && isFalse(server.Network.PrivateNetwork, eligible) {
		resp.Diagnostics.AddAttributeError(path.Root("server_id"), "The server can't join the private network", errNotEligible.Error())
	}
}

func eligible(n *hosthatch.PrivateNetwork) *bool { return n.Eligible }
func enabled(n *hosthatch.PrivateNetwork) *bool  { return n.Enabled }

// isFalse and isTrue tell apart a field that HostHatch doesn't know just now.
func isFalse(n *hosthatch.PrivateNetwork, field func(*hosthatch.PrivateNetwork) *bool) bool {
	return n != nil && field(n) != nil && !*field(n)
}

func isTrue(n *hosthatch.PrivateNetwork, field func(*hosthatch.PrivateNetwork) *bool) bool {
	return n != nil && field(n) != nil && *field(n)
}

func (r *serverPrivateNetworkResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

// Update is for a server that didn't exist before, or for allow_reboot alone,
// where the server has joined already.
func (r *serverPrivateNetworkResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *serverPrivateNetworkResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics) {
	var model serverPrivateNetworkModel
	diags.Append(plan.Get(ctx, &model)...)
	if diags.HasError() {
		return
	}
	if model.ServerID.IsNull() {
		warnNoServer(diags, privateNetworkWait)
		diags.Append(state.Set(ctx, &model)...)
		return
	}
	joined, err := r.join(ctx, model.Project.ValueString(), model.ServerID.ValueString())
	if err != nil {
		diags.AddError("Could not put the server on the private network", err.Error())
		return
	}
	if joined && !model.AllowReboot.ValueBool() {
		diags.AddWarning("The private network needs a reboot", rebootHint("server "+model.ServerID.ValueString()))
	} else if joined {
		// Not an error: that would have the next apply take the server off the
		// network, and put it back.
		if _, err := r.data.restart(ctx, model.Project.ValueString(), model.ServerID.ValueString()); err != nil {
			diags.AddWarning("The server couldn't be restarted", "It has joined the private network, but needs a reboot for it. "+
				"Check on server "+model.ServerID.ValueString()+" in the HostHatch console: "+err.Error())
		}
	}
	diags.Append(state.Set(ctx, &model)...)
}

// join returns whether the server wasn't on the network already.
func (r *serverPrivateNetworkResource) join(ctx context.Context, project, id string) (bool, error) {
	server, err := r.data.client.GetServer(ctx, project, id)
	if err != nil {
		return false, err
	}
	if isTrue(server.Network.PrivateNetwork, enabled) {
		return false, nil
	}
	if isFalse(server.Network.PrivateNetwork, eligible) {
		return false, errNotEligible
	}
	action, err := r.data.client.EnablePrivateNetwork(ctx, project, id)
	if hosthatch.IsCode(err, hosthatch.CodeAlreadyEnabled) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, r.data.waitForAction(ctx, project, action)
}

func (r *serverPrivateNetworkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model serverPrivateNetworkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() || model.ServerID.IsNull() {
		return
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
		resp.Diagnostics.AddError("Could not read the server's private network", err.Error())
		return
	}
	if isFalse(server.Network.PrivateNetwork, enabled) {
		resp.State.RemoveResource(ctx)
	}
}

func (r *serverPrivateNetworkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var model serverPrivateNetworkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() || model.ServerID.IsNull() {
		return
	}
	project, id := model.Project.ValueString(), model.ServerID.ValueString()
	server, err := r.data.client.GetServer(ctx, project, id)
	if err == nil && !isFalse(server.Network.PrivateNetwork, enabled) {
		var action *hosthatch.Action
		if action, err = r.data.client.DisablePrivateNetwork(ctx, project, id); err == nil {
			err = r.data.waitForAction(ctx, project, action)
		}
	}
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		err = r.data.confirmGone(ctx, project)
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not take the server off the private network", err.Error())
	}
}

func (r *serverPrivateNetworkResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	project, id, err := r.data.splitImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project"), project)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("server_id"), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("allow_reboot"), false)...)
}
