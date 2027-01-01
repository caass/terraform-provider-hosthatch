// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Resources that belong to a server accept a null server_id. That is what a
// server has whose order isn't complete, such as one waiting for payment. They
// then do nothing but warn, and catch up in the first apply after it exists.
// Requiring the attribute would instead fail every plan until then, including
// those for unrelated changes, with an error that doesn't say why.

// serverIDAttribute is the server of a resource. The description ends with what
// happens once a server exists, such as "the groups are then attached".
func serverIDAttribute(then string) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "The server's ID. Always set this. It may only be null for a `hosthatch_server` whose " +
			"order isn't complete, such as one waiting for payment: " + then + " by the first apply after the server " +
			"exists. Changing it creates a new resource.",
		Optional:      true,
		Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
		PlanModifiers: []planmodifier.String{replaceUnlessNull()},
	}
}

// replaceUnlessNull replaces a resource when a value changes, other than from
// null.
func replaceUnlessNull() planmodifier.String {
	const description = "Changing it creates a new resource."
	return stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = !req.StateValue.IsNull()
		}, description, description)
}

func isNull(ctx context.Context, plan tfsdk.Plan, name string, diags *diag.Diagnostics) bool {
	var value types.String
	diags.Append(plan.GetAttribute(ctx, path.Root(name), &value)...)
	return value.IsNull() && !diags.HasError()
}

func warnNoServer(diags *diag.Diagnostics, consequence string) {
	diags.AddAttributeWarning(path.Root("server_id"), "The server doesn't exist yet",
		"server_id is null. If the server's order is waiting for payment, pay the invoice, and apply again once the server "+
			"is ready. "+consequence)
}
