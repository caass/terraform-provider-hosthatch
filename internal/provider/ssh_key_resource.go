// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

var (
	_ resource.ResourceWithConfigure   = &sshKeyResource{}
	_ resource.ResourceWithModifyPlan  = &sshKeyResource{}
	_ resource.ResourceWithImportState = &sshKeyResource{}
)

var (
	sshKeyName = regexp.MustCompile(`^[A-Za-z0-9 .@_-]+$`)
	// One line of a .pub file, with or without a comment.
	sshPublicKey = regexp.MustCompile(
		`^\s*(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521))[ \t]+[A-Za-z0-9+/]+=*([ \t][^\r\n]*)?\s*$`)
)

func newSSHKeyResource() resource.Resource {
	return &sshKeyResource{}
}

type sshKeyResource struct {
	data *providerData
}

type sshKeyModel struct {
	ID          types.Int64  `tfsdk:"id"`
	Project     types.String `tfsdk:"project"`
	Name        types.String `tfsdk:"name"`
	PublicKey   types.String `tfsdk:"public_key"`
	Fingerprint types.String `tfsdk:"fingerprint"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

// set updates the model from the API's answer.
func (m *sshKeyModel) set(key *hosthatch.SSHKey) {
	m.ID = types.Int64Value(key.ID)
	m.Name = types.StringValue(key.Name)
	m.Fingerprint = types.StringPointerValue(key.Fingerprint)
	m.CreatedAt = types.StringValue(key.CreatedAt)
	// The API drops the comment. Keep the key as it was configured unless it is
	// really another one.
	if !samePublicKey(m.PublicKey.ValueString(), key.PublicKey) {
		m.PublicKey = types.StringValue(key.PublicKey)
	}
}

func (r *sshKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ssh_key"
}

func (r *sshKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An SSH key in a project, which servers can be installed with.\n\n" +
			"Deleting a key doesn't remove it from servers already installed with it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				MarkdownDescription: "The key's ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"project": projectAttribute(),
			"name": schema.StringAttribute{
				MarkdownDescription: "The key's label: letters, digits, spaces, dots, `@`, underscores and hyphens.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 255),
					stringvalidator.RegexMatches(sshKeyName,
						"must have only letters, digits, spaces, dots, @, underscores and hyphens"),
				},
			},
			"public_key": schema.StringAttribute{
				MarkdownDescription: "The public key in OpenSSH format, as in a `.pub` file: `ssh-ed25519`, " +
					"`ecdsa-sha2-nistp256`, `-nistp384`, `-nistp521`, or `ssh-rsa` of at least 2048 bits. " +
					"HostHatch doesn't keep the comment after the key. Changing the key itself creates a new resource.",
				Required:   true,
				Validators: []validator.String{publicKeyValidator{}},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(publicKeyChanged,
						"Changing the key, other than its comment, creates a new resource.",
						"Changing the key, other than its comment, creates a new resource."),
				},
			},
			"fingerprint": schema.StringAttribute{
				MarkdownDescription: "The key's SHA256 fingerprint, as `ssh-keygen -lf` prints it.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "The day the key was added, as midnight UTC.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *sshKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return // The provider isn't configured while validating.
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data",
			fmt.Sprintf("Got %T. This is a bug in the provider.", req.ProviderData))
		return
	}
	r.data = data
}

func (r *sshKeyResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	r.data.planProject(ctx, req, resp)
}

func (r *sshKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var model sshKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	project := model.Project.ValueString()
	key, err := r.data.client.CreateSSHKey(ctx, project, model.Name.ValueString(),
		strings.TrimSpace(model.PublicKey.ValueString()))
	if err != nil {
		detail := err.Error()
		var apiErr *hosthatch.Error
		if errors.As(err, &apiErr) && apiErr.Code == hosthatch.CodeKeyExists && apiErr.KeyID != 0 {
			detail += fmt.Sprintf("\n\nTo manage the existing key with this resource, import it with the ID %s/%d.",
				project, apiErr.KeyID)
		}
		resp.Diagnostics.AddError("Could not add the SSH key", detail)
		return
	}
	model.set(key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *sshKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	project := model.Project.ValueString()
	key, err := r.data.client.GetSSHKey(ctx, project, model.ID.ValueInt64())
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		if err = r.data.confirmGone(ctx, project); err == nil {
			resp.State.RemoveResource(ctx)
			return
		}
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the SSH key", err.Error())
		return
	}
	model.set(key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *sshKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var model, state sshKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &model)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// When only the key's comment changed there is nothing to send, but the
	// state should have the new one.
	if !model.Name.Equal(state.Name) {
		key, err := r.data.client.RenameSSHKey(ctx, state.Project.ValueString(), state.ID.ValueInt64(), model.Name.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Could not rename the SSH key", err.Error())
			return
		}
		model.set(key)
	} else {
		model.Fingerprint = state.Fingerprint
		model.CreatedAt = state.CreatedAt
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *sshKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var model sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	project := model.Project.ValueString()
	err := r.data.client.DeleteSSHKey(ctx, project, model.ID.ValueInt64())
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		err = r.data.confirmGone(ctx, project)
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not delete the SSH key", err.Error())
	}
}

func (r *sshKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	project, id, err := r.data.parseImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project"), project)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

func publicKeyChanged(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	resp.RequiresReplace = req.PlanValue.IsUnknown() ||
		!samePublicKey(req.StateValue.ValueString(), req.PlanValue.ValueString())
}

// samePublicKey compares two public keys without their comments.
func samePublicKey(a, b string) bool {
	return stripKeyComment(a) == stripKeyComment(b)
}

func stripKeyComment(key string) string {
	fields := strings.Fields(key)
	return strings.Join(fields[:min(len(fields), 2)], " ")
}

// publicKeyValidator checks the shape of a public key. Unlike RegexMatches, it
// doesn't print a value that fails, which may be a private key.
type publicKeyValidator struct{}

func (publicKeyValidator) Description(context.Context) string {
	return "must be one public key in OpenSSH format"
}

func (v publicKeyValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (publicKeyValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || sshPublicKey.MatchString(req.ConfigValue.ValueString()) {
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Invalid public key",
		"Give one public key in OpenSSH format, as in a .pub file: ssh-ed25519, ssh-rsa or ecdsa-sha2-nistp256, "+
			"-nistp384 or -nistp521. Make sure this isn't the private key.")
}
