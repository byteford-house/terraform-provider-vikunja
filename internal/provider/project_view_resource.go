package provider

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/float64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

var (
	_ resource.Resource                   = &projectViewResource{}
	_ resource.ResourceWithConfigure      = &projectViewResource{}
	_ resource.ResourceWithImportState    = &projectViewResource{}
	_ resource.ResourceWithValidateConfig = &projectViewResource{}
)

// NewProjectViewResource returns the vikunja_project_view resource.
func NewProjectViewResource() resource.Resource { return &projectViewResource{} }

type projectViewResource struct {
	client *client.ClientWithResponses
}

func (r *projectViewResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project_view"
}

func (r *projectViewResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A view of a Vikunja project (list, gantt, table or kanban). Vikunja already creates four views " +
			"(List, Gantt, Table and Kanban) with every new project; this resource always adds another view and " +
			"leaves those alone unless the project has `delete_default_views` (see `vikunja_project`). To manage one of them, " +
			"import it. A new kanban view comes with three buckets (To-Do, Doing, Done) that Vikunja creates; they are kept " +
			"unless `delete_default_buckets` is true, see also `vikunja_kanban_bucket`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "`<project_id>/<view_id>`. This is also the import id: `terraform import vikunja_project_view.x <project_id>/<view_id>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"project_id": schema.Int64Attribute{
				Description:   "Id of the project the view belongs to. Changing it replaces the view.",
				Required:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"view_id": schema.Int64Attribute{
				Description:   "Numeric id of the view; the `view_id` of a `vikunja_kanban_bucket`.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"title": schema.StringAttribute{
				Description: "Title of the view (1 to 250 characters).",
				Required:    true,
				Validators:  []validator.String{stringvalidator.LengthBetween(1, 250)},
			},
			"view_kind": schema.StringAttribute{
				Description: "Kind of the view: `list`, `gantt`, `table` or `kanban`. Changing it replaces the view.",
				Required:    true,
				Validators:  []validator.String{stringvalidator.OneOf("list", "gantt", "table", "kanban")},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"filter": schema.StringAttribute{
				Description: "Filter query that selects the tasks shown in the view, for example `done = false`. Empty for no filter. " +
					"Only the query is managed: other filter settings (sort order, include nulls) are reset when the view is updated.",
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString(""),
			},
			"position": schema.Float64Attribute{
				Description:   "Position of the view among the project's views (ascending). Vikunja picks one when unset.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Float64{float64planmodifier.UseStateForUnknown()},
			},
			"default_bucket_id": schema.Int64Attribute{
				Description: "Kanban views only: id of the bucket that receives new tasks. Read-only here: Vikunja sets it to the To-Do bucket of a new view, " +
					"and a `vikunja_kanban_bucket` with `is_default_bucket = true` changes it. Null when the view has none (for example after " +
					"Vikunja reset it because that bucket was deleted). A change made by a bucket in the same apply shows in this attribute at the next refresh.",
				Computed: true,
				// The state value is sent back on update: Vikunja resets a
				// bucket id that an update leaves out.
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"done_bucket_id": schema.Int64Attribute{
				Description: "Kanban views only: id of the bucket whose tasks count as done. Read-only here: Vikunja sets it to the Done bucket of a new view, " +
					"and a `vikunja_kanban_bucket` with `is_done_bucket = true` changes it. Null when the view has none (for example after " +
					"Vikunja reset it because that bucket was deleted). A change made by a bucket in the same apply shows in this attribute at the next refresh.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"delete_default_buckets": schema.BoolAttribute{
				Description: "Kanban views only. When true, the three buckets that Vikunja creates with a new kanban view (To-Do, Doing, Done) " +
					"are deleted in the same apply once the first `vikunja_kanban_bucket` of the view exists, so that the view has only the " +
					"declared buckets. Vikunja then resets the view's default and done bucket (`default_bucket_id`, `done_bucket_id`). " +
					"It acts only when the view is created: setting it on an existing or imported view deletes nothing. " +
					"Without a `vikunja_kanban_bucket` the defaults stay, because Vikunja keeps the last bucket of a view. Default: false.",
				Optional: true,
			},
		},
	}
}

// ValidateConfig rejects delete_default_buckets on a view that is not a kanban
// view: only kanban views have buckets, so the option could never act.
func (r *projectViewResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var del types.Bool
	var kind types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("delete_default_buckets"), &del)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("view_kind"), &kind)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if del.ValueBool() && !kind.IsNull() && !kind.IsUnknown() && kind.ValueString() != "kanban" {
		resp.Diagnostics.AddAttributeError(path.Root("delete_default_buckets"), "Only kanban views have buckets",
			fmt.Sprintf("delete_default_buckets is set, but view_kind is %q. Remove it, or use view_kind = \"kanban\".", kind.ValueString()))
	}
}

func (r *projectViewResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *projectViewResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectViewModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.CreateProjectViewWithResponse(ctx, int(plan.ProjectID.ValueInt64()), plan.toAPI())
	if err != nil {
		resp.Diagnostics.AddError("Creating project view failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusCreated || out.JSON201 == nil {
		resp.Diagnostics.AddError("Creating project view failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	plan.fromAPI(plan.ProjectID.ValueInt64(), out.JSON201)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !plan.DeleteDefaultBuckets.ValueBool() || plan.ViewKind.ValueString() != "kanban" {
		return
	}

	// Only here, on create. The buckets cannot be deleted yet (Vikunja keeps
	// the last one): note them, and the first vikunja_kanban_bucket of this
	// view deletes them. The state is saved first, so that a failure leaves
	// a tainted view that the next apply replaces, not an orphan.
	ids, err := listBucketIDs(ctx, r.client, plan.ProjectID.ValueInt64(), plan.ViewID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Listing the default buckets failed",
			scrub(err.Error())+". The view was created and is saved as tainted: the next apply replaces it.")
		return
	}
	rememberDefaultBuckets(r.client, plan.ProjectID.ValueInt64(), plan.ViewID.ValueInt64(), ids)
}

func (r *projectViewResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectViewModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	view, err := getProjectView(ctx, r.client, state.ProjectID.ValueInt64(), state.ViewID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Reading project view failed", scrub(err.Error()))
		return
	}
	if view == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(state.ProjectID.ValueInt64(), view)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *projectViewResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan projectViewModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.UpdateProjectViewWithResponse(ctx, int(plan.ProjectID.ValueInt64()), int(plan.ViewID.ValueInt64()), plan.toAPI())
	if err != nil {
		resp.Diagnostics.AddError("Updating project view failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusOK || out.JSON200 == nil {
		resp.Diagnostics.AddError("Updating project view failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	plan.fromAPI(plan.ProjectID.ValueInt64(), out.JSON200)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectViewResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectViewModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.DeleteProjectViewWithResponse(ctx, int(state.ProjectID.ValueInt64()), int(state.ViewID.ValueInt64()))
	if err != nil {
		resp.Diagnostics.AddError("Deleting project view failed", scrub(err.Error()))
		return
	}
	// A view that is already gone is what Delete wants.
	if out.StatusCode() != http.StatusOK && out.StatusCode() != http.StatusNotFound {
		resp.Diagnostics.AddError("Deleting project view failed", describeStatus(out.StatusCode(), out.Body))
	}
}

func (r *projectViewResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	ids, err := parseImportIDs(req.ID, 2)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import id",
			"Expected <project_id>/<view_id> with two numeric ids, for example 12/34; "+err.Error()+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), ids[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("view_id"), ids[1])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), idString(ids...))...)
}
