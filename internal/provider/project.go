// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

var projectSlug = regexp.MustCompile(`^[-a-zA-Z0-9_]+$`)

const (
	projectSlugMessage    = "must be a slug of letters, digits, hyphens and underscores"
	missingProjectMessage = "Set project here or on the provider, or set the " + envProject + " environment variable."
)

// projectAttribute is the project of a resource. Use it with planProject.
func projectAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "The slug of the project it belongs to. Defaults to the provider's project. " +
			"Changing it creates a new resource.",
		Optional:   true,
		Computed:   true,
		Validators: []validator.String{stringvalidator.RegexMatches(projectSlug, projectSlugMessage)},
	}
}

// planProject fills in the provider's project where a resource names none, and
// replaces a resource whose project changes, whichever of the two it came from.
func (d *providerData) planProject(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// Nothing to plan for a destroy, or while validating without a provider.
	if d == nil || req.Plan.Raw.IsNull() {
		return
	}

	attr := path.Root("project")
	var project types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, attr, &project)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if project.IsNull() {
		if d.project == "" {
			resp.Diagnostics.AddAttributeError(attr, "Missing project", missingProjectMessage)
			return
		}
		project = types.StringValue(d.project)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, attr, project)...)
	}

	if req.State.Raw.IsNull() {
		return
	}
	var current types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, attr, &current)...)
	if !project.Equal(current) {
		resp.RequiresReplace = append(resp.RequiresReplace, attr)
	}
}

// confirmGone checks what a "not found" answer for something in a project
// means. It returns nil when the thing is gone, and an error when the project
// can't be reached: the API answers the same for a project the key has lost
// access to, and that must not drop everything in it from the state.
func (d *providerData) confirmGone(ctx context.Context, project string) error {
	_, err := d.client.GetProject(ctx, project)
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		return fmt.Errorf("the project %q doesn't exist, or the API key's user isn't a member of it", project)
	}
	return err
}

// splitImportID splits "<project>/<id>", or "<id>" in the provider's project.
func (d *providerData) splitImportID(value string) (project, id string, err error) {
	project, id, found := strings.Cut(value, "/")
	if !found {
		project, id = d.project, value
	}
	if project == "" && !found {
		return "", "", errors.New("no project is set on the provider, so import it as <project>/<id>")
	}
	if id == "" || strings.Contains(id, "/") || !projectSlug.MatchString(project) {
		return "", "", fmt.Errorf("%q is not an import ID: use <project>/<id>, or <id> for the provider's project", value)
	}
	return project, id, nil
}

// parseImportID is splitImportID for things with a number as their ID.
func (d *providerData) parseImportID(value string) (project string, id int64, err error) {
	project, rest, err := d.splitImportID(value)
	if err != nil {
		return "", 0, err
	}
	id, err = strconv.ParseInt(rest, 10, 64)
	if err != nil || id < 1 {
		return "", 0, fmt.Errorf("%q is not an import ID: %q is not a number", value, rest)
	}
	return project, id, nil
}

// projectResource is the part that resources in a project share.
type projectResource struct {
	data *providerData
}

func (r *projectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *projectResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	r.data.planProject(ctx, req, resp)
}
