package provider

import (
	"context"
	"net/http"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

var (
	_ resource.Resource                = &teamResource{}
	_ resource.ResourceWithConfigure   = &teamResource{}
	_ resource.ResourceWithImportState = &teamResource{}
)

// NewTeamResource returns the vikunja_team resource.
func NewTeamResource() resource.Resource { return &teamResource{} }

type teamResource struct {
	client *client.ClientWithResponses
}

func (r *teamResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_team"
}

func (r *teamResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Vikunja team. Vikunja makes the user the provider logs in as the first member and an admin of every team it creates; that member is not managed by Terraform. Add the other members with vikunja_team_member.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description:   "Numeric id of the team. Use it to import: `terraform import vikunja_team.x <id>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description: "Name of the team (1 to 250 characters).",
				Required:    true,
				Validators:  []validator.String{stringvalidator.LengthBetween(1, 250)},
			},
			"description": schema.StringAttribute{
				Description: "Description of the team.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"is_public": schema.BoolAttribute{
				Description: "Whether the team can be found when sharing a project. Only effective when the instance enables public teams.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
		},
	}
}

func (r *teamResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c := apiClient(req.ProviderData, &resp.Diagnostics); c != nil {
		r.client = c
	}
}

func (r *teamResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan teamModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.CreateTeamWithResponse(ctx, plan.toAPI())
	if err != nil {
		resp.Diagnostics.AddError("Creating team failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusCreated || out.JSON201 == nil {
		resp.Diagnostics.AddError("Creating team failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	plan.fromAPI(out.JSON201)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *teamResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state teamModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	t, err := getTeam(ctx, r.client, state.ID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Reading team failed", scrub(err.Error()))
		return
	}
	if t == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(t)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *teamResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan teamModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.UpdateTeamWithResponse(ctx, int(plan.ID.ValueInt64()), plan.toAPI())
	if err != nil {
		resp.Diagnostics.AddError("Updating team failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusOK || out.JSON200 == nil {
		resp.Diagnostics.AddError("Updating team failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	plan.fromAPI(out.JSON200)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *teamResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state teamModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.DeleteTeamWithResponse(ctx, int(state.ID.ValueInt64()))
	if err != nil {
		resp.Diagnostics.AddError("Deleting team failed", scrub(err.Error()))
		return
	}
	// A team that is already gone is what Delete wants.
	if out.StatusCode() != http.StatusOK && out.StatusCode() != http.StatusNotFound {
		resp.Diagnostics.AddError("Deleting team failed", describeStatus(out.StatusCode(), out.Body))
	}
}

func (r *teamResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id <= 0 {
		resp.Diagnostics.AddError("Invalid import id", "Expected the numeric team id, got "+strconv.Quote(req.ID)+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}
