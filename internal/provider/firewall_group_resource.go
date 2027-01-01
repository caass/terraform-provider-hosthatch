// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

var (
	_ resource.ResourceWithConfigure      = &firewallGroupResource{}
	_ resource.ResourceWithModifyPlan     = &firewallGroupResource{}
	_ resource.ResourceWithValidateConfig = &firewallGroupResource{}
	_ resource.ResourceWithImportState    = &firewallGroupResource{}
)

var firewallGroupName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]*$`)

func newFirewallGroupResource() resource.Resource {
	return &firewallGroupResource{}
}

type firewallGroupResource struct {
	projectResource
}

type firewallGroupModel struct {
	ID        types.Int64         `tfsdk:"id"`
	Project   types.String        `tfsdk:"project"`
	Name      types.String        `tfsdk:"name"`
	Direction types.String        `tfsdk:"direction"`
	Rules     []firewallRuleModel `tfsdk:"rules"`
	CreatedAt types.String        `tfsdk:"created_at"`
}

type firewallRuleModel struct {
	Protocol        types.String `tfsdk:"protocol"`
	PortMin         types.Int64  `tfsdk:"port_min"`
	PortMax         types.Int64  `tfsdk:"port_max"`
	SourceCIDR      types.String `tfsdk:"source_cidr"`
	DestinationCIDR types.String `tfsdk:"destination_cidr"`
	Comment         types.String `tfsdk:"comment"`
}

func (m firewallRuleModel) isKnown() bool {
	return !m.Protocol.IsUnknown() && !m.PortMin.IsUnknown() && !m.PortMax.IsUnknown() &&
		!m.SourceCIDR.IsUnknown() && !m.DestinationCIDR.IsUnknown()
}

func (m firewallRuleModel) rule() hosthatch.FirewallRule {
	return hosthatch.FirewallRule{
		Protocol:        m.Protocol.ValueString(),
		PortMin:         m.PortMin.ValueInt64Pointer(),
		PortMax:         m.PortMax.ValueInt64Pointer(),
		SourceCIDR:      m.SourceCIDR.ValueStringPointer(),
		DestinationCIDR: m.DestinationCIDR.ValueStringPointer(),
		Comment:         m.Comment.ValueStringPointer(),
	}
}

func newFirewallRuleModel(r hosthatch.FirewallRule) firewallRuleModel {
	return firewallRuleModel{
		Protocol:        types.StringValue(r.Protocol),
		PortMin:         types.Int64PointerValue(r.PortMin),
		PortMax:         types.Int64PointerValue(r.PortMax),
		SourceCIDR:      types.StringPointerValue(r.SourceCIDR),
		DestinationCIDR: types.StringPointerValue(r.DestinationCIDR),
		Comment:         optionalString(r.Comment),
	}
}

// optionalString is null for an empty string too.
func optionalString(s *string) types.String {
	if s == nil || *s == "" {
		return types.StringNull()
	}
	return types.StringValue(*s)
}

// set updates the model from the API's answer.
func (m *firewallGroupModel) set(g *hosthatch.FirewallGroup) {
	m.ID = types.Int64Value(g.ID)
	m.Name = types.StringValue(g.Name)
	m.Direction = types.StringValue(g.Direction)
	m.CreatedAt = types.StringValue(g.CreatedAt)

	// The API answers in canonical form. Keep a rule as it was configured where
	// it means the same.
	configured := map[hosthatch.RuleKey]firewallRuleModel{}
	for _, rule := range m.Rules {
		if key, err := rule.rule().Key(); err == nil {
			configured[key] = rule
		}
	}
	m.Rules = []firewallRuleModel{}
	for _, r := range g.Rules {
		rule := newFirewallRuleModel(r)
		if key, err := r.Key(); err == nil {
			if c, ok := configured[key]; ok && c.Comment.Equal(rule.Comment) {
				rule = c
			}
		}
		m.Rules = append(m.Rules, rule)
	}
}

func (r *firewallGroupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_firewall_group"
}

func (r *firewallGroupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	port := []validator.Int64{int64validator.Between(1, 65535)}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A firewall group: rules that allow traffic to or from the servers it is attached to. " +
			"Attach it with [`hosthatch_server_firewall_groups`](server_firewall_groups.md).\n\n" +
			"A server with any group attached refuses new inbound connections that no `ingress` rule allows, " +
			"**SSH included**. Once it has an `egress` group, it also refuses outbound traffic that no `egress` rule " +
			"allows. Replies to an allowed connection always pass.\n\n" +
			"An attached group can't be deleted. Set `create_before_destroy`, as in the example, so that OpenTofu " +
			"detaches a group before deleting it when one change does both.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				MarkdownDescription: "The group's ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"project": projectAttribute(),
			"name": schema.StringAttribute{
				MarkdownDescription: "The group's name, unique in the project: letters, digits, spaces, dots, " +
					"underscores and hyphens, starting with a letter or digit.",
				Required: true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 255),
					stringvalidator.RegexMatches(firewallGroupName, "must have only letters, digits, spaces, dots, "+
						"underscores and hyphens, and start with a letter or digit"),
				},
			},
			"direction": schema.StringAttribute{
				MarkdownDescription: "`ingress` for traffic to the servers, or `egress` for traffic from them. " +
					"Changing it creates a new resource, which with `create_before_destroy` also needs a new `name`.",
				Required:      true,
				Validators:    []validator.String{stringvalidator.OneOf(hosthatch.Ingress, hosthatch.Egress)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"rules": schema.SetNestedAttribute{
				MarkdownDescription: "Every rule of the group. Rules added elsewhere, such as in the console, are " +
					"removed. Use `[]` for a group that allows nothing.",
				Required: true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"protocol": schema.StringAttribute{
						MarkdownDescription: "`tcp`, `udp`, `icmp`, or `any` for every protocol.",
						Required:            true,
						Validators:          []validator.String{stringvalidator.OneOf("tcp", "udp", "icmp", "any")},
					},
					"port_min": schema.Int64Attribute{
						MarkdownDescription: "The port, or the first one of a range. Only for `tcp` and `udp`. " +
							"Leave out both ports to allow every port.",
						Optional:   true,
						Validators: port,
					},
					"port_max": schema.Int64Attribute{
						MarkdownDescription: "The last port of a range. Leave it out to allow only `port_min`.",
						Optional:            true,
						Validators:          port,
					},
					"source_cidr": schema.StringAttribute{
						MarkdownDescription: "For `ingress` groups: where the traffic comes from, as a network such as " +
							"`192.0.2.0/24` or `2001:db8::/32`, or a single address. Leave it out for any address, " +
							"IPv4 or IPv6. `0.0.0.0/0` is any IPv4 address only.",
						Optional: true,
					},
					"destination_cidr": schema.StringAttribute{
						MarkdownDescription: "For `egress` groups: where the traffic goes, written like `source_cidr`.",
						Optional:            true,
					},
					"comment": schema.StringAttribute{
						MarkdownDescription: "A note.",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.LengthBetween(1, 255)},
					},
				}},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the group was created.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

// ValidateConfig checks the rules as far as they are known, so that mistakes
// show in the plan rather than halfway through an apply.
func (r *firewallGroupResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var direction types.String
	var rules types.Set
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("direction"), &direction)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("rules"), &rules)...)
	if resp.Diagnostics.HasError() || rules.IsUnknown() {
		return
	}

	var known []firewallRuleModel
	for _, element := range rules.Elements() {
		object, ok := element.(types.Object)
		if !ok || object.IsUnknown() || object.IsNull() {
			continue
		}
		var rule firewallRuleModel
		resp.Diagnostics.Append(object.As(ctx, &rule, basetypes.ObjectAsOptions{})...)
		if rule.isKnown() {
			known = append(known, rule)
		}
	}
	if _, err := rulesByKey(known, direction.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("rules"), "Invalid firewall rule", err.Error())
	}
}

// rulesByKey checks the rules of a group, and returns them by what they allow.
// An empty direction isn't known yet.
func rulesByKey(models []firewallRuleModel, direction string) (map[hosthatch.RuleKey]hosthatch.FirewallRule, error) {
	rules := make(map[hosthatch.RuleKey]hosthatch.FirewallRule, len(models))
	for _, m := range models {
		rule := m.rule()
		key, err := rule.Key()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", describeRule(rule), err)
		}
		if direction == hosthatch.Ingress && rule.DestinationCIDR != nil {
			return nil, fmt.Errorf("%s: an ingress group takes source_cidr, not destination_cidr", describeRule(rule))
		}
		if direction == hosthatch.Egress && rule.SourceCIDR != nil {
			return nil, fmt.Errorf("%s: an egress group takes destination_cidr, not source_cidr", describeRule(rule))
		}
		if other, ok := rules[key]; ok {
			return nil, fmt.Errorf("two rules allow the same traffic: %s, and %s", describeRule(other), describeRule(rule))
		}
		rules[key] = rule
	}
	return rules, nil
}

// describeRule names a rule in an error, since rules have no name of their own.
func describeRule(r hosthatch.FirewallRule) string {
	var b strings.Builder
	b.WriteString(r.Protocol)
	if r.PortMin != nil {
		fmt.Fprintf(&b, " port %d", *r.PortMin)
	}
	if r.PortMax != nil {
		fmt.Fprintf(&b, " to %d", *r.PortMax)
	}
	if r.SourceCIDR != nil {
		b.WriteString(" from " + *r.SourceCIDR)
	}
	if r.DestinationCIDR != nil {
		b.WriteString(" to " + *r.DestinationCIDR)
	}
	if r.Comment != nil {
		fmt.Fprintf(&b, " (%s)", *r.Comment)
	}
	return b.String()
}

func (r *firewallGroupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var model firewallGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Before creating anything, now that every value is known.
	if _, err := rulesByKey(model.Rules, model.Direction.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("rules"), "Invalid firewall rule", err.Error())
		return
	}

	project := model.Project.ValueString()
	group, err := r.data.client.CreateFirewallGroup(ctx, project, model.Name.ValueString(), model.Direction.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Could not create the firewall group", groupErrorDetail(err, project))
		return
	}
	r.applyRules(ctx, &model, group, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *firewallGroupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model firewallGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	project := model.Project.ValueString()
	group, err := r.data.client.GetFirewallGroup(ctx, project, model.ID.ValueInt64())
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		if err = r.data.confirmGone(ctx, project); err == nil {
			resp.State.RemoveResource(ctx)
			return
		}
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the firewall group", err.Error())
		return
	}
	model.set(group)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *firewallGroupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var model, state firewallGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &model)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := rulesByKey(model.Rules, model.Direction.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("rules"), "Invalid firewall rule", err.Error())
		return
	}

	project, id := state.Project.ValueString(), state.ID.ValueInt64()
	if !model.Name.Equal(state.Name) {
		if err := r.data.client.RenameFirewallGroup(ctx, project, id, model.Name.ValueString()); err != nil {
			resp.Diagnostics.AddError("Could not rename the firewall group", groupErrorDetail(err, project))
			return
		}
	}
	// Compare with the rules there are now, not those of the last refresh.
	group, err := r.data.client.GetFirewallGroup(ctx, project, id)
	if err != nil {
		resp.Diagnostics.AddError("Could not read the firewall group", err.Error())
		return
	}
	r.applyRules(ctx, &model, group, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

// applyRules makes a group's rules those of the model. If that fails partway,
// it sets the model to what the group has, so that the next plan shows the rest.
func (r *firewallGroupResource) applyRules(ctx context.Context, model *firewallGroupModel, group *hosthatch.FirewallGroup, diags *diag.Diagnostics) {
	project := model.Project.ValueString()
	err := r.syncRules(ctx, project, group, model)
	if err == nil {
		// Keeps the rules as planned.
		model.ID = types.Int64Value(group.ID)
		model.CreatedAt = types.StringValue(group.CreatedAt)
		return
	}

	diags.AddError("Could not apply the firewall group's rules",
		err.Error()+"\n\nSome of the changes may have been made. Apply again to make the rest.")
	current, getErr := r.data.client.GetFirewallGroup(ctx, project, group.ID)
	if getErr != nil {
		current = group
	}
	model.set(current)
}

func (r *firewallGroupResource) syncRules(ctx context.Context, project string, group *hosthatch.FirewallGroup, model *firewallGroupModel) error {
	wanted, err := rulesByKey(model.Rules, group.Direction)
	if err != nil {
		return err
	}
	current := map[hosthatch.RuleKey]hosthatch.FirewallRule{}
	var stale []hosthatch.FirewallRule
	for _, rule := range group.Rules {
		key, err := rule.Key()
		if _, ok := wanted[key]; err != nil || !ok {
			stale = append(stale, rule)
			continue
		}
		current[key] = rule
	}

	// Add before removing, so that traffic allowed both before and after isn't
	// cut off in between.
	for _, m := range model.Rules {
		rule := m.rule()
		key, err := rule.Key()
		if err != nil {
			return err
		}
		existing, ok := current[key]
		if !ok {
			if err := r.data.client.CreateFirewallRule(ctx, project, group.ID, rule); err != nil {
				return fmt.Errorf("adding %s: %w", describeRule(rule), err)
			}
		} else if !optionalString(existing.Comment).Equal(m.Comment) {
			if err := r.data.client.SetFirewallRuleComment(ctx, project, group.ID, existing.ID, rule.Comment); err != nil {
				return fmt.Errorf("changing the comment of %s: %w", describeRule(rule), err)
			}
		}
	}
	for _, rule := range stale {
		err := r.data.client.DeleteFirewallRule(ctx, project, group.ID, rule.ID)
		if err != nil && !hosthatch.IsCode(err, hosthatch.CodeNotFound) {
			return fmt.Errorf("removing %s: %w", describeRule(rule), err)
		}
	}
	return nil
}

func (r *firewallGroupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var model firewallGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	project := model.Project.ValueString()
	err := r.data.client.DeleteFirewallGroup(ctx, project, model.ID.ValueInt64())
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		err = r.data.confirmGone(ctx, project)
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not delete the firewall group", groupErrorDetail(err, project))
	}
}

// groupErrorDetail adds what to do about an error, where that is known.
func groupErrorDetail(err error, project string) string {
	detail := err.Error()
	var apiErr *hosthatch.Error
	if !errors.As(err, &apiErr) {
		return detail
	}
	switch {
	case apiErr.Code == hosthatch.CodeNameTaken && apiErr.GroupID != 0:
		detail += fmt.Sprintf("\n\nTo manage the existing group with this resource, import it with the ID %s/%d.",
			project, apiErr.GroupID)
	case apiErr.Code == hosthatch.CodeGroupInUse && len(apiErr.Servers) > 0:
		// Not done for the user: a server without any group left is open to all
		// traffic.
		detail += "\n\nIt is attached to: " + strings.Join(apiErr.Servers, ", ") + ". Detach it in one apply, and " +
			"delete it in the next. To do both in one apply, a group needs create_before_destroy from the start."
	}
	return detail
}

func (r *firewallGroupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	project, id, err := r.data.parseImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project"), project)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}
