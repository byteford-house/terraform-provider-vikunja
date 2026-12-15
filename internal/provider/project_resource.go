package provider

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

var (
	_ resource.Resource                = &projectResource{}
	_ resource.ResourceWithConfigure   = &projectResource{}
	_ resource.ResourceWithImportState = &projectResource{}
)

var hexColorRE = regexp.MustCompile(`^([0-9a-fA-F]{6})?$`)

// NewProjectResource returns the vikunja_project resource.
func NewProjectResource() resource.Resource { return &projectResource{} }

type projectResource struct {
	client *client.ClientWithResponses
}

func (r *projectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (r *projectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Vikunja project. Vikunja creates four views (List, Gantt, Table, Kanban) with every new project; " +
			"they are kept unless `delete_default_views` is true. " +
			"Destroying it moves the project to Vikunja's trash, which Vikunja empties after 30 days.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description:   "Numeric id of the project. Use it to import: `terraform import vikunja_project.x <id>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"title": schema.StringAttribute{
				Description: "Title of the project (1 to 250 characters).",
				Required:    true,
				Validators:  []validator.String{stringvalidator.LengthBetween(1, 250)},
			},
			"description": schema.StringAttribute{
				Description: "Description of the project.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"identifier": schema.StringAttribute{
				Description: "Short identifier used to build task identifiers (up to 10 characters).",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
				Validators:  []validator.String{stringvalidator.LengthAtMost(10)},
			},
			"hex_color": schema.StringAttribute{
				Description: "Color of the project as six hex digits without a leading `#`, for example `ff0000`.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
				Validators: []validator.String{
					stringvalidator.RegexMatches(hexColorRE, "must be six hex digits without a leading #"),
				},
			},
			"parent_project_id": schema.Int64Attribute{
				Description: "Id of the parent project. Unset for a top-level project.",
				Optional:    true,
			},
			"delete_default_views": schema.BoolAttribute{
				Description: "When true, the four views that Vikunja creates with every new project (List, Gantt, Table, Kanban) are " +
					"deleted right after the project is created, so that the project has only the views declared as " +
					"`vikunja_project_view`. It acts only when the project is created: setting it on an existing or imported " +
					"project deletes nothing. Default: false (the default views are kept).",
				Optional: true,
			},
		},
	}
}

func (r *projectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.ClientWithResponses)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *client.ClientWithResponses, got %T.", req.ProviderData))
		return
	}
	r.client = c
}

func (r *projectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.CreateProjectWithResponse(ctx, plan.toAPI())
	if err != nil {
		resp.Diagnostics.AddError("Creating project failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusCreated || out.JSON201 == nil {
		resp.Diagnostics.AddError("Creating project failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	plan.fromAPI(out.JSON201)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !plan.DeleteDefaultViews.ValueBool() {
		return
	}

	// Only here, on create: the project is new, so every view it has is one
	// of Vikunja's defaults. The state is saved first, so that a failure
	// leaves a tainted project that the next apply replaces, not an orphan.
	if err := deleteProjectViews(ctx, r.client, plan.ID.ValueInt64()); err != nil {
		resp.Diagnostics.AddError("Deleting the default views failed",
			scrub(err.Error())+". The project was created and is saved as tainted: the next apply replaces it.")
	}
}

func (r *projectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	p, err := getProject(ctx, r.client, state.ID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Reading project failed", scrub(err.Error()))
		return
	}
	if p == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(p)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *projectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan projectResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.UpdateProjectWithResponse(ctx, int(plan.ID.ValueInt64()), plan.toAPI())
	if err != nil {
		resp.Diagnostics.AddError("Updating project failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusOK || out.JSON200 == nil {
		resp.Diagnostics.AddError("Updating project failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	plan.fromAPI(out.JSON200)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.DeleteProjectWithResponse(ctx, int(state.ID.ValueInt64()))
	if err != nil {
		resp.Diagnostics.AddError("Deleting project failed", scrub(err.Error()))
		return
	}
	// A project that is already gone is what Delete wants.
	if out.StatusCode() != http.StatusOK && out.StatusCode() != http.StatusNotFound {
		resp.Diagnostics.AddError("Deleting project failed", describeStatus(out.StatusCode(), out.Body))
	}
}

func (r *projectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id <= 0 {
		resp.Diagnostics.AddError("Invalid import id", fmt.Sprintf("Expected the numeric project id, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}
