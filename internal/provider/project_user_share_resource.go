package provider

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

var (
	_ resource.Resource                = &projectUserShareResource{}
	_ resource.ResourceWithConfigure   = &projectUserShareResource{}
	_ resource.ResourceWithImportState = &projectUserShareResource{}
)

// NewProjectUserShareResource returns the vikunja_project_user_share resource.
func NewProjectUserShareResource() resource.Resource { return &projectUserShareResource{} }

type projectUserShareResource struct {
	client *client.ClientWithResponses
}

// projectUserShareModel is the Terraform state of a project shared with a user.
type projectUserShareModel struct {
	ID         types.String `tfsdk:"id"`
	ProjectID  types.Int64  `tfsdk:"project_id"`
	Username   types.String `tfsdk:"username"`
	Permission types.Int64  `tfsdk:"permission"`
}

func (r *projectUserShareResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project_user_share"
}

func (r *projectUserShareResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A project shared with one Vikunja user, who then sees it with the given permission. The user must already exist. " +
			"The project's owner cannot be shared with (Vikunja answers 409). The provider's user must be an admin of the project. " +
			"Not to be confused with `vikunja_project_share`, which is a link share.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "`<project_id>/<username>`. Use it to import: `terraform import vikunja_project_user_share.x <project_id>/<username>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"project_id": schema.Int64Attribute{
				Description:   "Id of the project to share. Changing it replaces the share.",
				Required:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"username": schema.StringAttribute{
				Description:   "User name of the user to share the project with. Changing it replaces the share.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"permission": sharePermissionAttribute("user"),
		},
	}
}

func (r *projectUserShareResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c := apiClient(req.ProviderData, &resp.Diagnostics); c != nil {
		r.client = c
	}
}

func (r *projectUserShareResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectUserShareModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID, username := plan.ProjectID.ValueInt64(), plan.Username.ValueString()
	permission := client.ModelsPermission(plan.Permission.ValueInt64())

	out, err := r.client.CreateProjectUserWithResponse(ctx, int(projectID), client.ModelsProjectUser{Username: &username, Permission: &permission})
	if err != nil {
		resp.Diagnostics.AddError("Sharing the project with the user failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusCreated {
		resp.Diagnostics.AddError("Sharing the project with the user failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	plan.ID = types.StringValue(childID(projectID, username))
	if out.JSON201 != nil {
		plan.Permission = types.Int64Value(permissionOf(out.JSON201.Permission, plan.Permission.ValueInt64()))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectUserShareResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectUserShareModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID, username := state.ProjectID.ValueInt64(), state.Username.ValueString()

	u, err := findProjectUser(ctx, r.client, projectID, username)
	if err != nil {
		resp.Diagnostics.AddError("Reading the project share failed", scrub(err.Error()))
		return
	}
	if u == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	// The user name stays as configured: the list is compared without regard
	// to case, and a changed spelling would replace the share.
	state.ID = types.StringValue(childID(projectID, username))
	state.Permission = types.Int64Value(permissionOf(u.Permission, 0))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update changes the permission, the only argument that is not replaced.
func (r *projectUserShareResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan projectUserShareModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID, username := plan.ProjectID.ValueInt64(), plan.Username.ValueString()
	permission := client.ModelsPermission(plan.Permission.ValueInt64())

	// The route's last segment is the user NAME, although Vikunja's API
	// description calls it userID (see tools/convert-spec).
	out, err := r.client.UpdateProjectUserWithResponse(ctx, int(projectID), username, client.ModelsProjectUser{Permission: &permission})
	if err != nil {
		resp.Diagnostics.AddError("Changing the project share failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusOK {
		resp.Diagnostics.AddError("Changing the project share failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectUserShareResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectUserShareModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID, username := state.ProjectID.ValueInt64(), state.Username.ValueString()

	out, err := r.client.DeleteProjectUserWithResponse(ctx, int(projectID), username)
	if err != nil {
		resp.Diagnostics.AddError("Removing the project share failed", scrub(err.Error()))
		return
	}
	switch out.StatusCode() {
	case http.StatusOK, http.StatusNotFound:
		return // a share (or project, or user) that is already gone is what Delete wants
	case http.StatusForbidden:
		// Vikunja answers 403 both for a user that has no access to the
		// project (the share is gone) and for a caller that may not remove
		// it: the list settles which one it is.
		if u, lerr := findProjectUser(ctx, r.client, projectID, username); lerr == nil && u == nil {
			return
		}
	}
	resp.Diagnostics.AddError("Removing the project share failed", describeStatus(out.StatusCode(), out.Body))
}

func (r *projectUserShareResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectID, username, err := splitImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import id", "Expected <project_id>/<username>: "+err.Error()+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("username"), username)...)
}
