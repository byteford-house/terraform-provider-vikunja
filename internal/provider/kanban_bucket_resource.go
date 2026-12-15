package provider

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/float64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

var (
	_ resource.Resource                = &kanbanBucketResource{}
	_ resource.ResourceWithConfigure   = &kanbanBucketResource{}
	_ resource.ResourceWithImportState = &kanbanBucketResource{}
)

// NewKanbanBucketResource returns the vikunja_kanban_bucket resource.
func NewKanbanBucketResource() resource.Resource { return &kanbanBucketResource{} }

type kanbanBucketResource struct {
	client *client.ClientWithResponses
}

func (r *kanbanBucketResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_kanban_bucket"
}

func (r *kanbanBucketResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A bucket (column) of a kanban view. Vikunja creates three buckets (To-Do, Doing, Done) with every " +
			"kanban view, including the one that comes with a new project; this resource always adds another bucket " +
			"and leaves those alone, unless the view was created with `delete_default_buckets` (see " +
			"`vikunja_project_view`): then the first bucket created in the view deletes them. To manage one of them, " +
			"import it. Vikunja refuses to delete the last bucket of a view. " +
			"`is_default_bucket` and `is_done_bucket` choose which bucket of the view receives new tasks and which one counts as done.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "`<project_id>/<view_id>/<bucket_id>`. This is also the import id: " +
					"`terraform import vikunja_kanban_bucket.x <project_id>/<view_id>/<bucket_id>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"project_id": schema.Int64Attribute{
				Description:   "Id of the project the view belongs to. Changing it replaces the bucket.",
				Required:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"view_id": schema.Int64Attribute{
				Description:   "Id of the kanban view (`view_id` of a `vikunja_project_view`). Changing it replaces the bucket.",
				Required:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"bucket_id": schema.Int64Attribute{
				Description:   "Numeric id of the bucket.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"title": schema.StringAttribute{
				Description: "Title of the bucket.",
				Required:    true,
				Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"limit": schema.Int64Attribute{
				Description: "Maximum number of tasks in the bucket; 0 for no limit.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(0),
				Validators:  []validator.Int64{int64validator.AtLeast(0)},
			},
			"position": schema.Float64Attribute{
				Description:   "Position of the bucket in the view, from left to right (ascending). Vikunja picks one when unset, so buckets created later go to the right.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Float64{float64planmodifier.UseStateForUnknown()},
			},
			"is_default_bucket": schema.BoolAttribute{
				Description: "Kanban views only. When true, this bucket becomes the view's default bucket (`default_bucket_id` of the " +
					"`vikunja_project_view`): the bucket that receives new tasks. Mark at most one bucket of a view; with two marked, " +
					"the plan never becomes empty because each apply moves the setting to the bucket applied last. " +
					"When false or unset the provider does not touch the view's setting, which stays on the bucket it points at " +
					"(Vikunja's To-Do bucket of a new view) until another bucket of the view is marked true. " +
					"Vikunja resets the setting when the marked bucket is deleted.",
				Optional: true,
			},
			"is_done_bucket": schema.BoolAttribute{
				Description: "Kanban views only. When true, this bucket becomes the view's done bucket (`done_bucket_id` of the " +
					"`vikunja_project_view`): tasks moved here count as done, and tasks marked done move here. Mark at most one " +
					"bucket of a view; with two marked, the plan never becomes empty because each apply moves the setting to the " +
					"bucket applied last. When false or unset the provider does not touch the view's setting, which stays on the " +
					"bucket it points at (Vikunja's Done bucket of a new view) until another bucket of the view is marked true. " +
					"Vikunja resets the setting when the marked bucket is deleted.",
				Optional: true,
			},
		},
	}
}

func (r *kanbanBucketResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *kanbanBucketResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan kanbanBucketModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectID, viewID := plan.ProjectID.ValueInt64(), plan.ViewID.ValueInt64()
	out, err := r.client.CreateBucketWithResponse(ctx, int(projectID), int(viewID), plan.toAPI())
	if err != nil {
		resp.Diagnostics.AddError("Creating kanban bucket failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusCreated || out.JSON201 == nil {
		resp.Diagnostics.AddError("Creating kanban bucket failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	plan.fromAPI(projectID, viewID, out.JSON201)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The first bucket of a view whose delete_default_buckets is true deletes
	// Vikunja's default buckets. Vikunja keeps the last bucket of a view, so
	// this can only happen now that a declared bucket exists. The state is
	// saved first: a failure leaves a tainted bucket, and the ids that are
	// left stay noted for the next bucket of the view. This runs before the
	// markers are set, because Vikunja resets the view's default/done setting
	// when it deletes the bucket that holds it.
	//
	// The deletion holds viewMu like a marker write does: Terraform creates
	// the buckets of a view in parallel, and a marker write that read the view
	// before the deletion would otherwise post the deleted bucket's id back.
	pending := takeDefaultBuckets(r.client, projectID, viewID)
	left, err := deleteBucketsLocked(ctx, r.client, projectID, viewID, pending)
	if err != nil {
		rememberDefaultBuckets(r.client, projectID, viewID, left)
		resp.Diagnostics.AddError("Deleting the default buckets failed",
			fmt.Sprintf("%s. The bucket was created and is saved as tainted. Default buckets still in the view: %v; "+
				"another bucket of this view created in this apply retries, otherwise delete them in Vikunja.", scrub(err.Error()), left))
		return
	}
	r.setMarkers(ctx, &plan, &resp.Diagnostics)
}

// setMarkers makes the bucket the view's default and/or done bucket as the
// plan says; see setViewMarkers.
func (r *kanbanBucketResource) setMarkers(ctx context.Context, plan *kanbanBucketModel, diags *diag.Diagnostics) {
	setDefault, setDone := plan.IsDefaultBucket.ValueBool(), plan.IsDoneBucket.ValueBool()
	err := setViewMarkers(ctx, r.client, plan.ProjectID.ValueInt64(), plan.ViewID.ValueInt64(), plan.BucketID.ValueInt64(), setDefault, setDone)
	if err != nil {
		diags.AddError(fmt.Sprintf("Setting the %s of the view failed", plan.markerWords()),
			fmt.Sprintf("The bucket %d exists, but the view was not updated: %s", plan.BucketID.ValueInt64(), scrub(err.Error())))
	}
}

func (r *kanbanBucketResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state kanbanBucketModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectID, viewID := state.ProjectID.ValueInt64(), state.ViewID.ValueInt64()
	b, err := getBucket(ctx, r.client, projectID, viewID, state.BucketID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Reading kanban bucket failed", scrub(err.Error()))
		return
	}
	if b == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(projectID, viewID, b)
	if err := state.dropStaleMarkers(ctx, r.client); err != nil {
		resp.Diagnostics.AddError("Reading kanban bucket failed", scrub(err.Error()))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *kanbanBucketResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan kanbanBucketModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectID, viewID := plan.ProjectID.ValueInt64(), plan.ViewID.ValueInt64()
	out, err := r.client.UpdateBucketWithResponse(ctx, int(projectID), int(viewID), int(plan.BucketID.ValueInt64()), plan.toAPI())
	if err != nil {
		resp.Diagnostics.AddError("Updating kanban bucket failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusOK || out.JSON200 == nil {
		resp.Diagnostics.AddError("Updating kanban bucket failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	plan.fromAPI(projectID, viewID, out.JSON200)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.setMarkers(ctx, &plan, &resp.Diagnostics)
}

func (r *kanbanBucketResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state kanbanBucketModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.DeleteBucketWithResponse(ctx, int(state.ProjectID.ValueInt64()), int(state.ViewID.ValueInt64()), int(state.BucketID.ValueInt64()))
	if err != nil {
		resp.Diagnostics.AddError("Deleting kanban bucket failed", scrub(err.Error()))
		return
	}
	switch out.StatusCode() {
	case http.StatusOK, http.StatusNotFound: // already gone is what Delete wants
	case http.StatusPreconditionFailed:
		// Vikunja keeps the last bucket of a view. When every bucket of a
		// view is a Terraform resource (delete_default_buckets), a destroy
		// reaches that bucket, and failing here would block the destroy of
		// the view and the project that depend on it. The bucket goes with
		// its view, so it is dropped from the state with a warning. If it
		// is not the only bucket the 412 has another cause: an error.
		ids, lerr := listBucketIDs(ctx, r.client, state.ProjectID.ValueInt64(), state.ViewID.ValueInt64())
		if lerr == nil && len(ids) == 1 && ids[0] == state.BucketID.ValueInt64() {
			resp.Diagnostics.AddWarning("Last bucket of the view stays in Vikunja",
				fmt.Sprintf("Vikunja does not delete the last bucket of a view, so bucket %d stays in view %d until the view is deleted. "+
					"It is removed from the Terraform state.", state.BucketID.ValueInt64(), state.ViewID.ValueInt64()))
			return
		}
		resp.Diagnostics.AddError("Deleting kanban bucket failed",
			describeStatus(out.StatusCode(), out.Body)+". Vikunja does not delete the last bucket of a view; "+
				"keep one bucket, or delete the view (vikunja_project_view) instead.")
	default:
		resp.Diagnostics.AddError("Deleting kanban bucket failed", describeStatus(out.StatusCode(), out.Body))
	}
}

func (r *kanbanBucketResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	ids, err := parseImportIDs(req.ID, 3)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import id",
			"Expected <project_id>/<view_id>/<bucket_id> with three numeric ids, for example 12/34/56; "+err.Error()+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), ids[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("view_id"), ids[1])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("bucket_id"), ids[2])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), idString(ids...))...)
}
