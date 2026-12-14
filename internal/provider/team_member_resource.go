package provider

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

var (
	_ resource.Resource                = &teamMemberResource{}
	_ resource.ResourceWithConfigure   = &teamMemberResource{}
	_ resource.ResourceWithImportState = &teamMemberResource{}
)

// NewTeamMemberResource returns the vikunja_team_member resource.
func NewTeamMemberResource() resource.Resource { return &teamMemberResource{} }

type teamMemberResource struct {
	client *client.ClientWithResponses
}

// teamMemberModel is the Terraform state of one user in one team.
type teamMemberModel struct {
	ID       types.String `tfsdk:"id"`
	TeamID   types.Int64  `tfsdk:"team_id"`
	Username types.String `tfsdk:"username"`
	UserID   types.Int64  `tfsdk:"user_id"`
	Admin    types.Bool   `tfsdk:"admin"`
}

func (m *teamMemberModel) fromAPI(teamID int64, u *client.ModelsTeamUser) {
	m.ID = types.StringValue(childID(teamID, deref(u.Username)))
	m.TeamID = types.Int64Value(teamID)
	m.Username = types.StringValue(deref(u.Username))
	m.UserID = types.Int64Null()
	if u.Id != nil {
		m.UserID = types.Int64Value(int64(*u.Id))
	}
	m.Admin = types.BoolValue(u.Admin != nil && *u.Admin)
}

// setAdmin makes the member's admin flag equal to want. Vikunja only offers
// a toggle (POST /teams/{id}/members/{userID}/admin), so the current value is
// read first and the toggle is sent only when it differs. It returns the
// member as the server has it afterwards.
func setAdmin(ctx context.Context, c *client.ClientWithResponses, teamID int64, m *client.ModelsTeamUser, want bool) (*client.ModelsTeamUser, error) {
	if (m.Admin != nil && *m.Admin) == want {
		return m, nil
	}
	// The route's last segment is the user NAME, although Vikunja's API
	// description calls it userID (see tools/convert-spec).
	resp, err := c.ToggleTeamMemberAdminWithResponse(ctx, int(teamID), deref(m.Username))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, fmt.Errorf("changing the admin flag of %q: %s", deref(m.Username), describeStatus(resp.StatusCode(), resp.Body))
	}
	after, err := getTeamMember(ctx, c, teamID, deref(m.Username))
	if err != nil {
		return nil, err
	}
	if after == nil {
		return nil, fmt.Errorf("the team member %q disappeared while changing the admin flag", deref(m.Username))
	}
	if (after.Admin != nil && *after.Admin) != want {
		return nil, fmt.Errorf("the admin flag of %q is still %v after the toggle", deref(m.Username), !want)
	}
	return after, nil
}

func (r *teamMemberResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_team_member"
}

func (r *teamMemberResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A user in a Vikunja team. The user must already exist. The user the provider logs in as is added to every team it creates (as an admin) and cannot be managed with this resource. " +
			"The provider's user must be an admin of the team.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "`<team_id>/<username>`. Use it to import: `terraform import vikunja_team_member.x <team_id>/<username>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"team_id": schema.Int64Attribute{
				Description:   "Id of the team. Changing it replaces the membership.",
				Required:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"username": schema.StringAttribute{
				Description:   "User name of the member. Changing it replaces the membership.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"user_id": schema.Int64Attribute{
				Description:   "Numeric id of the user.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"admin": schema.BoolAttribute{
				Description: "Whether the member is an admin of the team. Can be changed in place.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
		},
	}
}

func (r *teamMemberResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c := apiClient(req.ProviderData, &resp.Diagnostics); c != nil {
		r.client = c
	}
}

func (r *teamMemberResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan teamMemberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	teamID, username, admin := plan.TeamID.ValueInt64(), plan.Username.ValueString(), plan.Admin.ValueBool()

	out, err := r.client.AddTeamMemberWithResponse(ctx, int(teamID), client.ModelsTeamMember{Username: &username, Admin: &admin})
	if err != nil {
		resp.Diagnostics.AddError("Adding team member failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusCreated {
		resp.Diagnostics.AddError("Adding team member failed", describeStatus(out.StatusCode(), out.Body))
		return
	}

	// The answer has no user id, and the admin flag may not have been taken
	// from the request: read the member and fix the flag if it differs.
	m, err := getTeamMember(ctx, r.client, teamID, username)
	if err == nil && m == nil {
		err = fmt.Errorf("the user %q is not in the team after adding it", username)
	}
	if err == nil {
		m, err = setAdmin(ctx, r.client, teamID, m, admin)
	}
	if err != nil {
		resp.Diagnostics.AddError("Adding team member failed", scrub(err.Error()))
		return
	}
	plan.fromAPI(teamID, m)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *teamMemberResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state teamMemberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	m, err := getTeamMember(ctx, r.client, state.TeamID.ValueInt64(), state.Username.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Reading team member failed", scrub(err.Error()))
		return
	}
	if m == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(state.TeamID.ValueInt64(), m)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update changes the admin flag, the only argument that is not replaced.
func (r *teamMemberResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan teamMemberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	teamID, username := plan.TeamID.ValueInt64(), plan.Username.ValueString()

	m, err := getTeamMember(ctx, r.client, teamID, username)
	if err == nil && m == nil {
		err = fmt.Errorf("the user %q is not in the team any more", username)
	}
	if err == nil {
		m, err = setAdmin(ctx, r.client, teamID, m, plan.Admin.ValueBool())
	}
	if err != nil {
		resp.Diagnostics.AddError("Updating team member failed", scrub(err.Error()))
		return
	}
	plan.fromAPI(teamID, m)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *teamMemberResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state teamMemberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.RemoveTeamMemberWithResponse(ctx, int(state.TeamID.ValueInt64()), state.Username.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Removing team member failed", scrub(err.Error()))
		return
	}
	// A member (or team) that is already gone is what Delete wants.
	if out.StatusCode() != http.StatusOK && out.StatusCode() != http.StatusNotFound {
		resp.Diagnostics.AddError("Removing team member failed", describeStatus(out.StatusCode(), out.Body))
	}
}

func (r *teamMemberResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	teamID, username, err := splitImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import id", "Expected <team_id>/<username>: "+err.Error()+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("team_id"), teamID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("username"), username)...)
}
