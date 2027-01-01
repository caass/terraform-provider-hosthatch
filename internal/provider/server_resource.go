// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

var (
	_ resource.ResourceWithConfigure   = &serverResource{}
	_ resource.ResourceWithModifyPlan  = &serverResource{}
	_ resource.ResourceWithImportState = &serverResource{}
)

var hostnamePattern = regexp.MustCompile(
	`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)

func newServerResource() resource.Resource {
	return &serverResource{}
}

// serverResource orders and manages servers.
//
// An error after an order is placed would make OpenTofu mark the server as
// tainted, and so cancel it and order another one. Create therefore only
// returns errors while there is no order, and warnings from then on. A server
// whose order isn't complete has an order_id and no id, and Read picks it up
// once it is.
type serverResource struct {
	projectResource
}

type serverModel struct {
	ID             types.String `tfsdk:"id"`
	Project        types.String `tfsdk:"project"`
	Hostname       types.String `tfsdk:"hostname"`
	ProductID      types.Int64  `tfsdk:"product_id"`
	Location       types.String `tfsdk:"location"`
	Image          types.String `tfsdk:"image"`
	SSHKeyIDs      types.Set    `tfsdk:"ssh_key_ids"`
	BillingCycle   types.String `tfsdk:"billing_cycle"`
	IPv6           types.Bool   `tfsdk:"ipv6"`
	UpgradeDisk    types.Bool   `tfsdk:"upgrade_disk"`
	AllowReinstall types.Bool   `tfsdk:"allow_reinstall"`
	AllowReboot    types.Bool   `tfsdk:"allow_reboot"`
	Cancellation   types.String `tfsdk:"cancellation"`
	OrderID        types.Int64  `tfsdk:"order_id"`
	IPv4Address    types.String `tfsdk:"ipv4_address"`
	IPv6Subnet     types.String `tfsdk:"ipv6_subnet"`
}

// setAddresses updates what only the API decides.
func (m *serverModel) setAddresses(s *hosthatch.Server) {
	m.IPv4Address = types.StringNull()
	for _, ip := range s.Network.IPv4 {
		if ip.Primary {
			m.IPv4Address = types.StringValue(ip.Address)
		}
	}
	m.IPv6Subnet = types.StringNull()
	if len(s.Network.IPv6) > 0 {
		m.IPv6Subnet = types.StringValue(s.Network.IPv6[0].Subnet)
	}
}

// unknownToNull settles values that a server without an id doesn't have yet.
func (m *serverModel) unknownToNull() {
	if m.ID.IsUnknown() {
		m.ID = types.StringNull()
	}
	if m.IPv4Address.IsUnknown() {
		m.IPv4Address = types.StringNull()
	}
	if m.IPv6Subnet.IsUnknown() {
		m.IPv6Subnet = types.StringNull()
	}
	if m.BillingCycle.IsUnknown() {
		m.BillingCycle = types.StringNull()
	}
	if m.IPv6.IsUnknown() {
		m.IPv6 = types.BoolValue(false)
	}
}

func (m *serverModel) sshKeys(ctx context.Context) []int64 {
	if m.SSHKeyIDs.IsNull() || m.SSHKeyIDs.IsUnknown() {
		return nil
	}
	ids := []int64{}
	m.SSHKeyIDs.ElementsAs(ctx, &ids, false)
	return ids
}

func (r *serverResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_server"
}

func (r *serverResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A server.\n\n" +
			"~> **Creating this resource places an order**, which is charged to the billing account of the project's " +
			"owner. Changing `product_id` orders an upgrade. Destroying it cancels the server, which by default " +
			"deletes it and everything on it.\n\n" +
			"Only the project owner's API key can order and upgrade servers. An admin's can cancel them, and a member's " +
			"can do the rest.\n\n" +
			"An order is paid from account credit when that covers the invoice. Otherwise the apply finishes with a " +
			"warning that links to the invoice, and the server has an `order_id` but no `id` yet. Pay the invoice, and " +
			"apply again to finish whatever depends on the server.\n\n" +
			"A new server isn't protected by firewall groups until `hosthatch_server_firewall_groups` has attached " +
			"them, shortly after it starts.\n\n" +
			"The root password is never stored in the state. Set `ssh_key_ids`, or reset the password in the console.\n\n" +
			"A new customer's first server has to be ordered in the console. It can then be imported.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The server's ID. Null until its order is complete.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"project": schema.StringAttribute{
				MarkdownDescription: "The slug of the project it belongs to. Defaults to the provider's project. " +
					"It can't be changed here: move the server in the console, and import it again.",
				Optional:   true,
				Computed:   true,
				Validators: []validator.String{stringvalidator.RegexMatches(projectSlug, projectSlugMessage)},
			},
			"hostname": schema.StringAttribute{
				MarkdownDescription: "The hostname, such as `web-01.example.com` or `web-01`. Changing it renames the " +
					"server at HostHatch. The system on the server keeps its old hostname until it is reinstalled, or " +
					"changed there too.",
				Required: true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(2, 64),
					stringvalidator.RegexMatches(hostnamePattern, "must be labels of letters, digits and hyphens joined by dots"),
				},
			},
			"product_id": schema.Int64Attribute{
				MarkdownDescription: "The product's ID, from the `hosthatch_product` data source. Changing it orders an " +
					"upgrade, which takes effect when the server is next rebooted through HostHatch: see `allow_reboot`. " +
					"Servers can't be downgraded.",
				Required: true,
			},
			"location": schema.StringAttribute{
				MarkdownDescription: "The location's code, such as `AMS`. Changing it **cancels the server and orders a new one**.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"image": schema.StringAttribute{
				MarkdownDescription: "The image to install, such as `debian13`. Changing it erases the server's disk, and " +
					"needs `allow_reinstall`.",
				Required: true,
			},
			"ssh_key_ids": schema.SetAttribute{
				MarkdownDescription: "The IDs of the SSH keys to install the server with. Changing them has no effect on " +
					"the server until it is next reinstalled.",
				ElementType: types.Int64Type,
				Optional:    true,
				Validators:  []validator.Set{setvalidator.SizeAtMost(100)},
			},
			"billing_cycle": schema.StringAttribute{
				MarkdownDescription: "`monthly`, `quarterly`, `semiannually`, `annually`, `biennially` or `triennially`, " +
					"if the product has it. Defaults to the product's default. It can't be changed later.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"ipv6": schema.BoolAttribute{
				MarkdownDescription: "Whether to route an IPv6 /64 to the server. Defaults to `false` for a new server. " +
					"It can be turned on later, but not off.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"upgrade_disk": schema.BoolAttribute{
				MarkdownDescription: "Whether an upgrade also grows the disk to the new product's size. Defaults to `true`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"allow_reinstall": schema.BoolAttribute{
				MarkdownDescription: "Whether changing `image` may reinstall the server, which **erases its disk**. " +
					"Defaults to `false`, where such a change fails the plan.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"allow_reboot": schema.BoolAttribute{
				MarkdownDescription: "Whether to restart the server after an upgrade, so that it takes effect. The system is " +
					"asked to shut down, and its power is cut if it takes longer than a minute. A server that is off stays " +
					"off. Defaults to `false`, where you have to reboot it in the HostHatch console or through its API: a " +
					"reboot from inside the server isn't enough.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"cancellation": schema.StringAttribute{
				MarkdownDescription: "What destroying this resource does. `immediate`, the default, powers the server " +
					"off, and deletes it as soon as HostHatch gets to it, which can take hours. `end_of_term` lets it run until the end of the paid term, **without its firewall groups** if they were destroyed too. Apply a change to this before destroying.",
				Optional:   true,
				Computed:   true,
				Default:    stringdefault.StaticString(hosthatch.CancelImmediately),
				Validators: []validator.String{stringvalidator.OneOf(hosthatch.CancelImmediately, hosthatch.CancelEndOfTerm)},
			},
			"order_id": schema.Int64Attribute{
				MarkdownDescription: "The ID of the order the server came from. Null for an imported server.",
				Computed:            true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"ipv4_address": schema.StringAttribute{
				MarkdownDescription: "The primary IPv4 address.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"ipv6_subnet": schema.StringAttribute{
				MarkdownDescription: "The IPv6 subnet routed to the server, in CIDR notation.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *serverResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.data == nil || req.Plan.Raw.IsNull() {
		return
	}
	r.data.planProject(ctx, req, resp)
	if resp.Diagnostics.HasError() {
		return
	}
	var plan serverModel
	resp.Diagnostics.Append(resp.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A new server. OpenTofu also plans a replacement this way, so an order that
	// can't succeed fails the plan before the old server is cancelled.
	if req.State.Raw.IsNull() {
		if _, err := r.checkOrder(ctx, &plan); err != nil {
			resp.Diagnostics.AddError("This server can't be ordered", err.Error())
		}
		if !plan.SSHKeyIDs.IsUnknown() && len(plan.SSHKeyIDs.Elements()) == 0 {
			resp.Diagnostics.AddAttributeWarning(path.Root("ssh_key_ids"), "No SSH keys",
				"The server will only have a root password, which isn't stored. You would have to reset it in the console to log in.")
		}
		return
	}

	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.Project.Equal(state.Project) {
		resp.Diagnostics.AddAttributeError(path.Root("project"), "A server can't change project",
			fmt.Sprintf("This would cancel the server in %s and order a new one in %s. Move it in the HostHatch console "+
				"instead, remove it from the state, and import it from its new project.",
				state.Project.ValueString(), plan.Project.ValueString()))
		return
	}
	if !plan.Location.Equal(state.Location) {
		return // Replaced, and planned again as a new server.
	}
	r.planChanges(ctx, &plan, &state, resp)
}

// planChanges checks the changes to an existing server.
func (r *serverResource) planChanges(ctx context.Context, plan, state *serverModel, resp *resource.ModifyPlanResponse) {
	diags := &resp.Diagnostics
	if !plan.BillingCycle.IsUnknown() && !state.BillingCycle.IsNull() && !plan.BillingCycle.Equal(state.BillingCycle) {
		diags.AddAttributeError(path.Root("billing_cycle"), "The billing cycle can't be changed",
			fmt.Sprintf("The server is billed %s. HostHatch can't change that through its API.", state.BillingCycle.ValueString()))
	}
	if !plan.IPv6.Equal(state.IPv6) {
		if state.IPv6.ValueBool() && !plan.IPv6.IsUnknown() {
			diags.AddAttributeError(path.Root("ipv6"), "IPv6 can't be turned off", "HostHatch can't take the subnet away again.")
		}
		diags.Append(resp.Plan.SetAttribute(ctx, path.Root("ipv6_subnet"), types.StringUnknown())...)
	}

	if !plan.Image.Equal(state.Image) {
		change := fmt.Sprintf("Changing the image from %s to %s", state.Image.ValueString(), plan.Image.ValueString())
		if plan.AllowReinstall.ValueBool() {
			diags.AddAttributeWarning(path.Root("image"), "This erases the server's disk",
				change+" reinstalls the server. Everything on it is lost.")
		} else {
			diags.AddAttributeError(path.Root("image"), "This would erase the server's disk",
				change+" reinstalls the server. Set allow_reinstall = true if that is what you want.")
		}
	} else if !plan.SSHKeyIDs.Equal(state.SSHKeyIDs) {
		diags.AddAttributeWarning(path.Root("ssh_key_ids"), "The server's SSH keys stay as they are",
			"Keys are only installed along with an image. To add or remove one now, edit authorized_keys on the server.")
	}

	if !plan.ProductID.IsUnknown() && !plan.ProductID.Equal(state.ProductID) && !state.ID.IsNull() {
		if err := r.checkProductChange(ctx, plan, state); err != nil {
			diags.AddAttributeError(path.Root("product_id"), "The server can't change to this product", err.Error())
		} else if state.ProductID.IsNull() {
			diags.AddAttributeWarning(path.Root("product_id"), "The server's product couldn't be checked",
				"HostHatch doesn't say which product it is, and its plan isn't in the catalogue. "+
					"The product_id is taken as given, and nothing is ordered.")
		} else {
			detail := "HostHatch charges the project's owner for the rest of the current term, and the recurring price changes."
			if plan.AllowReboot.ValueBool() {
				detail += " The server is restarted once the upgrade is paid."
			}
			diags.AddAttributeWarning(path.Root("product_id"), "This orders an upgrade", detail)
		}
	}
}

// checkOrder makes sure that an order can be placed, as far as its values are
// known. It returns the product, or nil if that isn't known.
func (r *serverResource) checkOrder(ctx context.Context, plan *serverModel) (*hosthatch.Product, error) {
	if plan.ProductID.IsUnknown() {
		return nil, nil //nolint:nilnil // Documented.
	}
	products, err := r.data.products(ctx, plan.Project.ValueString())
	if err != nil {
		return nil, fmt.Errorf("could not list the products: %w", err)
	}
	i := slices.IndexFunc(products, func(p hosthatch.Product) bool { return p.ID == plan.ProductID.ValueInt64() })
	if i < 0 {
		return nil, fmt.Errorf("there is no product %d", plan.ProductID.ValueInt64())
	}
	product := &products[i]

	if !plan.Location.IsUnknown() {
		var inStock []string
		for _, l := range product.Locations {
			if l.InStock {
				inStock = append(inStock, l.Code)
			}
		}
		if code := plan.Location.ValueString(); !slices.Contains(inStock, code) {
			where := "It is out of stock everywhere."
			if len(inStock) > 0 {
				where = "It is in stock in: " + strings.Join(inStock, ", ") + "."
			}
			return nil, fmt.Errorf("%s is not in stock in %s. %s", product.Name, code, where)
		}
	}
	if !plan.Image.IsUnknown() && !slices.Contains(product.Images, plan.Image.ValueString()) {
		return nil, fmt.Errorf("%s has no image %q. It has: %s", product.Name, plan.Image.ValueString(), strings.Join(product.Images, ", "))
	}
	if cycle := plan.BillingCycle; !cycle.IsUnknown() && !cycle.IsNull() && !slices.Contains(product.BillingCycles, cycle.ValueString()) {
		return nil, fmt.Errorf("%s isn't billed %s. It is billed: %s", product.Name, cycle.ValueString(), strings.Join(product.BillingCycles, ", "))
	}
	return product, nil
}

// checkProductChange makes sure that a server can be upgraded to the planned
// product or, when its current product isn't known, that the planned one may be
// it.
func (r *serverResource) checkProductChange(ctx context.Context, plan, state *serverModel) error {
	project, id, product := state.Project.ValueString(), state.ID.ValueString(), plan.ProductID.ValueInt64()
	options, err := r.data.client.ListUpgradeOptions(ctx, project, id)
	if err != nil {
		return fmt.Errorf("could not list the server's upgrade options: %w", err)
	}
	i := slices.IndexFunc(options, func(o hosthatch.UpgradeOption) bool { return o.ProductID == product })

	if state.ProductID.IsNull() {
		if i >= 0 {
			return fmt.Errorf("the server's current product isn't known, but it isn't %s (%d), since it can be upgraded to that. "+
				"Set product_id to the current product first", options[i].Name, product)
		}
		return nil
	}
	if i < 0 {
		names := []string{"none"}
		if len(options) > 0 {
			names = nil
			for _, o := range options {
				names = append(names, fmt.Sprintf("%s (%d)", o.Name, o.ProductID))
			}
		}
		return fmt.Errorf("the server has product %d, and can't be upgraded to %d. Its upgrade options are: %s",
			state.ProductID.ValueInt64(), product, strings.Join(names, ", "))
	}
	if !options[i].InStock {
		return fmt.Errorf("%s is not in stock for upgrades in %s", options[i].Name, state.Location.ValueString())
	}
	return nil
}

func (r *serverResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var model serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Again, now that every value is known.
	product, err := r.checkOrder(ctx, &model)
	if err != nil {
		resp.Diagnostics.AddError("This server can't be ordered", err.Error())
		return
	}
	if model.BillingCycle.IsUnknown() && product != nil {
		model.BillingCycle = types.StringValue(product.DefaultBillingCycle)
	}
	model.unknownToNull()

	project := model.Project.ValueString()
	order, err := r.data.client.OrderServer(ctx, project, hosthatch.ServerOrder{
		Hostname:     model.Hostname.ValueString(),
		ProductID:    model.ProductID.ValueInt64(),
		Location:     model.Location.ValueString(),
		Image:        model.Image.ValueString(),
		BillingCycle: model.BillingCycle.ValueString(),
		SSHKeys:      model.sshKeys(ctx),
		IPv6:         model.IPv6.ValueBool(),
	})
	if errors.Is(err, hosthatch.ErrOrderUncertain) {
		resp.Diagnostics.AddError("The server may have been ordered", err.Error()+
			"\n\nDon't apply again before checking your orders and servers in the HostHatch console, or you may buy a second "+
			"server. If this one was ordered, import it once it exists.")
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not order the server", err.Error())
		return
	}

	// From here on there is an order: no errors, unless it came to nothing.
	model.OrderID = types.Int64Value(order.ID)
	order, err = r.data.waitForOrder(ctx, project, order)
	switch {
	case err == nil && order.Status == hosthatch.OrderCompleted && order.ServerID != nil:
		model.ID = types.StringPointerValue(order.ServerID)
		server, err := r.data.client.GetServer(ctx, project, *order.ServerID)
		if err != nil {
			resp.Diagnostics.AddWarning("Could not read the new server",
				err.Error()+"\n\nThe server was ordered. Its addresses will show after the next refresh.")
		} else {
			model.setAddresses(server)
		}
	case err == nil && order.IsFinal() && order.Status != hosthatch.OrderCompleted:
		resp.Diagnostics.AddError("The server's order didn't go through",
			fmt.Sprintf("Order %d is %s. No server was created.", order.ID, order.Status))
		return
	default:
		detail := describeOpenOrder(order)
		if err != nil {
			detail += "\n\nThe last attempt to check on it failed: " + err.Error()
		}
		resp.Diagnostics.AddWarning("The server isn't ready yet",
			detail+"\n\nIt isn't ordered again. Apply again once the order is complete, to finish whatever depends on the server.")
	}
	// Even if the apply was interrupted: losing the order would mean placing
	// another one.
	resp.Diagnostics.Append(resp.State.Set(context.WithoutCancel(ctx), &model)...)
}

func (r *serverResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := model.Project.ValueString()

	if model.ID.IsNull() {
		order, err := r.data.client.GetOrder(ctx, project, model.OrderID.ValueInt64())
		if err != nil {
			resp.Diagnostics.AddError("Could not read the server's order", err.Error())
			return
		}
		if order.Status == hosthatch.OrderCancelled || order.Status == hosthatch.OrderFailed {
			resp.Diagnostics.AddWarning("The server's order didn't go through",
				fmt.Sprintf("Order %d is %s, so there is no server. Applying orders a new one.", order.ID, order.Status))
			resp.State.RemoveResource(ctx)
			return
		}
		if order.Status != hosthatch.OrderCompleted || order.ServerID == nil {
			resp.Diagnostics.AddWarning("The server isn't ready yet", describeOpenOrder(order))
			return
		}
		model.ID = types.StringPointerValue(order.ServerID)
	}

	server, err := r.data.client.GetServer(ctx, project, model.ID.ValueString())
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		if err = r.data.confirmGone(ctx, project); err == nil {
			resp.Diagnostics.AddWarning("The server is gone",
				fmt.Sprintf("Server %s isn't in the project %s any more, so applying orders a new one. If it was moved to "+
					"another project, import it from there instead.", model.ID.ValueString(), project))
			resp.State.RemoveResource(ctx)
			return
		}
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the server", err.Error())
		return
	}

	imported := model.Hostname.IsNull()
	if err := r.refresh(ctx, &model, server); err != nil {
		resp.Diagnostics.AddError("Could not read the server's product", err.Error())
		return
	}
	if imported && len(server.SSHKeys) > 0 {
		keys, diags := types.SetValueFrom(ctx, types.Int64Type, server.SSHKeys)
		resp.Diagnostics.Append(diags...)
		model.SSHKeyIDs = keys
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

// refresh updates the model from the API's answer. It leaves out the SSH keys:
// the API forgets those that are deleted from the project, which doesn't change
// what the server was installed with.
func (r *serverResource) refresh(ctx context.Context, model *serverModel, server *hosthatch.Server) error {
	keepNull := func(field *types.String, value *string) {
		if value != nil {
			*field = types.StringValue(*value)
		}
	}
	keepNull(&model.Hostname, server.Hostname)
	keepNull(&model.Location, server.Location.Code)
	keepNull(&model.Image, server.Image.Name)
	if server.Billing != nil && server.Billing.BillingCycle != nil {
		model.BillingCycle = types.StringValue(strings.ToLower(*server.Billing.BillingCycle))
	}
	model.IPv6 = types.BoolValue(len(server.Network.IPv6) > 0)
	model.setAddresses(server)
	return r.refreshProduct(ctx, model, server)
}

// refreshProduct works out which product a server has, which the API only hints
// at. Where the hints don't settle it, it leaves the model alone: a wrong guess
// would have the next apply buy an upgrade.
func (r *serverResource) refreshProduct(ctx context.Context, model *serverModel, server *hosthatch.Server) error {
	project := model.Project.ValueString()

	// A paid upgrade waits for a reboot, and until then the plan's name may be
	// that of the old product. The order says what was bought.
	if server.PendingChanges {
		orders, err := r.data.client.ListOrders(ctx, project)
		if err != nil {
			return err
		}
		for _, o := range orders {
			if isUpgradeOf(o, server.ID) && o.Status == hosthatch.OrderCompleted {
				model.ProductID = types.Int64Value(o.Request.ProductID)
				return nil
			}
		}
		return nil
	}

	if server.Plan.Name == nil {
		return nil
	}
	products, err := r.data.products(ctx, project)
	if err != nil {
		return err
	}
	product, err := hosthatch.FindProduct(products, *server.Plan.Name)
	if err != nil {
		return nil //nolint:nilerr // No longer sold, or custom.
	}
	// The server can't have a product that it could be upgraded to.
	if server.Billing != nil && slices.Contains(server.Billing.UpgradeableTo, product.ID) {
		return nil
	}
	model.ProductID = types.Int64Value(product.ID)
	return nil
}

func isUpgradeOf(o hosthatch.Order, server string) bool {
	return o.Type == hosthatch.OrderTypeUpgrade && o.ServerID != nil && *o.ServerID == server
}

func (r *serverResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, model serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if model.ID.IsNull() {
		resp.Diagnostics.AddError("The server isn't ready yet",
			fmt.Sprintf("Order %d isn't complete, so the server can't be changed.", model.OrderID.ValueInt64()))
		return
	}

	// The model follows what has been done, so that after an error the state has
	// the changes that were made, and the next plan the others.
	fail := func(summary string, err error) {
		resp.Diagnostics.AddError(summary, err.Error())
		resp.Diagnostics.Append(resp.State.Set(context.WithoutCancel(ctx), &model)...)
	}
	project, id := model.Project.ValueString(), model.ID.ValueString()
	model.UpgradeDisk = plan.UpgradeDisk
	model.AllowReinstall = plan.AllowReinstall
	model.AllowReboot = plan.AllowReboot
	model.Cancellation = plan.Cancellation
	if model.BillingCycle.IsNull() && !plan.BillingCycle.IsUnknown() {
		model.BillingCycle = plan.BillingCycle
	}

	if !plan.Hostname.Equal(model.Hostname) {
		if err := r.data.client.RenameServer(ctx, project, id, plan.Hostname.ValueString()); err != nil {
			fail("Could not rename the server", err)
			return
		}
		model.Hostname = plan.Hostname
	}

	if plan.IPv6.ValueBool() && !model.IPv6.ValueBool() {
		action, err := r.data.client.EnableIPv6(ctx, project, id)
		if err == nil {
			err = r.data.waitForAction(ctx, project, action)
		}
		if err != nil {
			fail("Could not enable IPv6", err)
			return
		}
		server, err := r.data.client.GetServer(ctx, project, id)
		if err != nil {
			fail("Could not read the server", err)
			return
		}
		model.IPv6 = plan.IPv6
		model.setAddresses(server)
	}

	if !plan.ProductID.Equal(model.ProductID) {
		if err := r.checkProductChange(ctx, &plan, &model); err != nil {
			fail("The server can't change to this product", err)
			return
		}
		if !model.ProductID.IsNull() {
			if err := r.upgrade(ctx, project, id, &plan); err != nil {
				fail("The server isn't upgraded yet", err)
				return
			}
		}
		upgraded := !model.ProductID.IsNull()
		model.ProductID = plan.ProductID
		if upgraded && !plan.AllowReboot.ValueBool() {
			resp.Diagnostics.AddWarning("The upgrade needs a reboot", rebootHint(model.Hostname.ValueString()))
		} else if upgraded {
			if _, err := r.data.restart(ctx, project, id); err != nil {
				fail("The server is upgraded, but couldn't be restarted", err)
				return
			}
		}
	}

	if !plan.Image.Equal(model.Image) {
		if !plan.AllowReinstall.ValueBool() { // The image may not have been known while planning.
			fail("This would erase the server's disk", errors.New("set allow_reinstall = true if that is what you want"))
			return
		}
		action, err := r.data.client.ReinstallServer(ctx, project, id, plan.Image.ValueString(), plan.sshKeys(ctx))
		if err == nil {
			err = r.data.waitForAction(ctx, project, action)
		}
		if err != nil {
			fail("Could not reinstall the server", err)
			return
		}
		model.Image = plan.Image
	}
	model.SSHKeyIDs = plan.SSHKeyIDs

	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

// upgrade orders an upgrade, or carries on with one that an earlier apply
// ordered, and waits for it to be paid.
func (r *serverResource) upgrade(ctx context.Context, project, id string, plan *serverModel) error {
	orders, err := r.data.client.ListOrders(ctx, project)
	if err != nil {
		return err
	}
	var order *hosthatch.Order
	for _, listed := range orders {
		if !isUpgradeOf(listed, id) || listed.IsFinal() {
			continue
		}
		// Lists may be out of date.
		current, err := r.data.client.GetOrder(ctx, project, listed.ID)
		if err != nil {
			return err
		}
		if current.Status == hosthatch.OrderCancelled || current.Status == hosthatch.OrderFailed {
			continue
		}
		if current.Request.ProductID != plan.ProductID.ValueInt64() {
			return fmt.Errorf("the server already has an upgrade to product %d. %s",
				current.Request.ProductID, describeOpenOrder(current))
		}
		order = current
		break
	}

	if order == nil {
		order, err = r.data.client.UpgradeServer(ctx, project, id, plan.ProductID.ValueInt64(), plan.UpgradeDisk.ValueBool())
		if err != nil {
			return err
		}
	}
	order, err = r.data.waitForOrder(ctx, project, order)
	if err != nil {
		return fmt.Errorf("could not check on order %d: %w", order.ID, err)
	}
	if order.Status == hosthatch.OrderCompleted {
		return nil
	}
	if order.IsFinal() {
		return fmt.Errorf("order %d is %s", order.ID, order.Status)
	}
	return fmt.Errorf("%s\n\nApply again once it is complete. It isn't ordered again", describeOpenOrder(order))
}

func (r *serverResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var model serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := model.Project.ValueString()

	if model.ID.IsNull() {
		order, err := r.data.client.GetOrder(ctx, project, model.OrderID.ValueInt64())
		if err != nil {
			resp.Diagnostics.AddError("Could not read the server's order", err.Error())
			return
		}
		if order.Status == hosthatch.OrderCancelled || order.Status == hosthatch.OrderFailed {
			return
		}
		if order.Status != hosthatch.OrderCompleted || order.ServerID == nil {
			resp.Diagnostics.AddError("The server's order can't be withdrawn", describeOpenOrder(order)+
				"\n\nHostHatch can't cancel an order through its API. Ask its support to cancel the invoice, or pay it and "+
				"destroy the server after that.")
			return
		}
		model.ID = types.StringPointerValue(order.ServerID)
	}

	id, when := model.ID.ValueString(), model.Cancellation.ValueString()
	err := r.data.client.CancelServer(ctx, project, id, when, "Destroyed with OpenTofu")
	if err == nil && when == hosthatch.CancelEndOfTerm {
		resp.Diagnostics.AddWarning("The server is still running",
			fmt.Sprintf("Server %s is cancelled at the end of its paid term, and OpenTofu no longer manages it. "+
				"If its firewall groups were detached, it is open to all traffic until then.", id))
		return
	}
	if err == nil {
		// It may take HostHatch a while to delete the server, which has lost its
		// firewall groups by now if they are destroyed too.
		offErr := r.data.powerOff(ctx, project, id)
		var gone bool
		if gone, err = r.data.waitForServerGone(ctx, project, id); err == nil && !gone {
			power := "It is powered off until then."
			if offErr != nil {
				power = "It couldn't be powered off, so until then it may keep running, open to all traffic if its firewall " +
					"groups were detached: " + offErr.Error()
			}
			resp.Diagnostics.AddWarning("The server isn't deleted yet",
				fmt.Sprintf("HostHatch accepted the cancellation of server %s, and carries it out in the background, which can "+
					"take hours. %s\n\nOpenTofu no longer manages it, so check in the console that it is deleted.", id, power))
			return
		}
	}
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		err = r.data.confirmGone(ctx, project)
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not cancel the server", err.Error())
	}
}

func (r *serverResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	project, id, err := r.data.splitImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	for name, value := range map[string]any{
		"project": project, "id": id,
		// The defaults, so that importing a server plans no changes.
		"upgrade_disk": true, "allow_reinstall": false, "allow_reboot": false, "cancellation": hosthatch.CancelImmediately,
	} {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(name), value)...)
	}
}
