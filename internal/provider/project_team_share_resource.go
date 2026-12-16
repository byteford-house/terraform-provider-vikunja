package provider

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

var (
	_ resource.Resource                = &projectTeamShareResource{}
	_ resource.ResourceWithConfigure   = &projectTeamShareResource{}
	_ resource.ResourceWithImportState = &projectTeamShareResource{}
)

// NewProjectTeamShareResource returns the vikunja_project_team_share resource.
func NewProjectTeamShareResource() resource.Resource { return &projectTeamShareResource{} }

type projectTeamShareResource struct {
	client *client.ClientWithResponses
}

// projectTeamShareModel is the Terraform state of a project shared with a team.
type projectTeamShareModel struct {
	ID         types.String `tfsdk:"id"`
	ProjectID  types.Int64  `tfsdk:"project_id"`
	TeamID     types.Int64  `tfsdk:"team_id"`
	Permission types.Int64  `tfsdk:"permission"`
}

func (r *projectTeamShareResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project_team_share"
}

func (r *projectTeamShareResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A project shared with a Vikunja team: every member of the team sees it with the given permission. The team must already exist. " +
			"The provider's user must be an admin of the project. " +
			"Not to be confused with `vikunja_project_share`, which is a link share.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "`<project_id>/<team_id>`. Use it to import: `terraform import vikunja_project_team_share.x <project_id>/<team_id>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"project_id": schema.Int64Attribute{
				Description:   "Id of the project to share. Changing it replaces the share.",
				Required:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"team_id": schema.Int64Attribute{
				Description:   "Id of the team to share the project with (`vikunja_team`). Changing it replaces the share.",
				Required:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"permission": sharePermissionAttribute("team"),
		},
	}
}

func (r *projectTeamShareResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c := apiClient(req.ProviderData, &resp.Diagnostics); c != nil {
		r.client = c
	}
}

func (r *projectTeamShareResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectTeamShareModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID, teamID := plan.ProjectID.ValueInt64(), plan.TeamID.ValueInt64()
	team, permission := int(teamID), client.ModelsPermission(plan.Permission.ValueInt64())

	out, err := r.client.CreateProjectTeamWithResponse(ctx, int(projectID), client.ModelsTeamProject{TeamId: &team, Permission: &permission})
	if err != nil {
		resp.Diagnostics.AddError("Sharing the project with the team failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusCreated {
		resp.Diagnostics.AddError("Sharing the project with the team failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	plan.ID = types.StringValue(idString(projectID, teamID))
	if out.JSON201 != nil {
		plan.Permission = types.Int64Value(permissionOf(out.JSON201.Permission, plan.Permission.ValueInt64()))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectTeamShareResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectTeamShareModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID, teamID := state.ProjectID.ValueInt64(), state.TeamID.ValueInt64()

	t, err := findProjectTeam(ctx, r.client, projectID, teamID)
	if err != nil {
		resp.Diagnostics.AddError("Reading the project share failed", scrub(err.Error()))
		return
	}
	if t == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.ID = types.StringValue(idString(projectID, teamID))
	state.Permission = types.Int64Value(permissionOf(t.Permission, 0))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update changes the permission, the only argument that is not replaced.
func (r *projectTeamShareResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan projectTeamShareModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID, teamID := plan.ProjectID.ValueInt64(), plan.TeamID.ValueInt64()
	permission := client.ModelsPermission(plan.Permission.ValueInt64())

	out, err := r.client.UpdateProjectTeamWithResponse(ctx, int(projectID), int(teamID), client.ModelsTeamProject{Permission: &permission})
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

func (r *projectTeamShareResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectTeamShareModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID, teamID := state.ProjectID.ValueInt64(), state.TeamID.ValueInt64()

	out, err := r.client.DeleteProjectTeamWithResponse(ctx, int(projectID), int(teamID))
	if err != nil {
		resp.Diagnostics.AddError("Removing the project share failed", scrub(err.Error()))
		return
	}
	switch out.StatusCode() {
	case http.StatusOK, http.StatusNotFound:
		return // a share (or project, or team) that is already gone is what Delete wants
	case http.StatusForbidden:
		// Vikunja answers 403 both for a team that has no access to the
		// project (the share is gone) and for a caller that may not remove
		// it: the list settles which one it is.
		if t, lerr := findProjectTeam(ctx, r.client, projectID, teamID); lerr == nil && t == nil {
			return
		}
	}
	resp.Diagnostics.AddError("Removing the project share failed", describeStatus(out.StatusCode(), out.Body))
}

func (r *projectTeamShareResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectID, teamID, err := splitNumericImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import id", "Expected <project_id>/<team_id>: "+err.Error()+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("team_id"), teamID)...)
}
