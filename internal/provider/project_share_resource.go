package provider

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

var (
	_ resource.Resource                = &projectShareResource{}
	_ resource.ResourceWithConfigure   = &projectShareResource{}
	_ resource.ResourceWithImportState = &projectShareResource{}
)

// NewProjectShareResource returns the vikunja_project_share resource.
func NewProjectShareResource() resource.Resource { return &projectShareResource{} }

type projectShareResource struct {
	client *client.ClientWithResponses
}

// projectShareModel is the Terraform state of a project link share.
type projectShareModel struct {
	ID          types.String `tfsdk:"id"`
	ProjectID   types.Int64  `tfsdk:"project_id"`
	ShareID     types.Int64  `tfsdk:"share_id"`
	Name        types.String `tfsdk:"name"`
	Permission  types.Int64  `tfsdk:"permission"`
	Password    types.String `tfsdk:"password"`
	Hash        types.String `tfsdk:"hash"`
	SharingType types.Int64  `tfsdk:"sharing_type"`
}

// fromAPI copies what the API returns. The password is write-only in Vikunja
// (never returned), so it keeps the value already in the model.
func (m *projectShareModel) fromAPI(projectID int64, s *client.ModelsLinkSharing) error {
	if s.Id == nil {
		return fmt.Errorf("the answer has no share id")
	}
	m.ID = types.StringValue(childID(projectID, strconv.Itoa(*s.Id)))
	m.ProjectID = types.Int64Value(projectID)
	m.ShareID = types.Int64Value(int64(*s.Id))
	m.Name = types.StringValue(deref(s.Name))
	m.Permission = types.Int64Value(0)
	if s.Permission != nil {
		m.Permission = types.Int64Value(int64(*s.Permission))
	}
	m.Hash = types.StringValue(deref(s.Hash))
	m.SharingType = types.Int64Value(0)
	if s.SharingType != nil {
		m.SharingType = types.Int64Value(int64(*s.SharingType))
	}
	return nil
}

func (m *projectShareModel) toAPI() client.ModelsLinkSharing {
	name := m.Name.ValueString()
	permission := client.ModelsPermission(m.Permission.ValueInt64())
	body := client.ModelsLinkSharing{Name: &name, Permission: &permission}
	if !m.Password.IsNull() && !m.Password.IsUnknown() {
		password := m.Password.ValueString()
		body.Password = &password
	}
	return body
}

func (r *projectShareResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project_share"
}

func (r *projectShareResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A link share of a Vikunja project: anyone with the link (and the password, if one is set) gets the permission. " +
			"Vikunja cannot change a link share, so changing any argument replaces it. " +
			"`password` is write-only in Vikunja (never returned); `hash` is the secret part of the share link. Both are sensitive.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "`<project_id>/<share_id>`. Use it to import: `terraform import vikunja_project_share.x <project_id>/<share_id>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"project_id": schema.Int64Attribute{
				Description:   "Id of the project to share. The provider's user must be an admin of it.",
				Required:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"share_id": schema.Int64Attribute{
				Description:   "Numeric id of the link share.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description:   "Name of the link share. Actions taken through the link appear under this name.",
				Optional:      true,
				Computed:      true,
				Default:       stringdefault.StaticString(""),
				PlanModifiers: replace,
			},
			"permission": schema.Int64Attribute{
				Description:   "0 = read only (default), 1 = read and write, 2 = admin.",
				Optional:      true,
				Computed:      true,
				Default:       int64default.StaticInt64(0),
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
				Validators:    []validator.Int64{int64validator.Between(0, 2)},
			},
			"password": schema.StringAttribute{
				Description:   "Protects the link with a password. Sensitive. Vikunja never returns it, so an import cannot recover it.",
				Optional:      true,
				Sensitive:     true,
				PlanModifiers: replace,
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"hash": schema.StringAttribute{
				Description:   "The secret part of the share link (`<instance>/share/<hash>/auth`). Sensitive.",
				Computed:      true,
				Sensitive:     true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"sharing_type": schema.Int64Attribute{
				Description:   "1 = without password, 2 = with password.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *projectShareResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c := apiClient(req.ProviderData, &resp.Diagnostics); c != nil {
		r.client = c
	}
}

func (r *projectShareResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectShareModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.CreateLinkShareWithResponse(ctx, int(plan.ProjectID.ValueInt64()), plan.toAPI())
	if err != nil {
		resp.Diagnostics.AddError("Creating project share failed", scrub(err.Error(), plan.Password.ValueString()))
		return
	}
	if out.StatusCode() != http.StatusCreated || out.JSON201 == nil {
		resp.Diagnostics.AddError("Creating project share failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	if err := plan.fromAPI(plan.ProjectID.ValueInt64(), out.JSON201); err != nil {
		resp.Diagnostics.AddError("Creating project share failed", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectShareResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectShareModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectID := state.ProjectID.ValueInt64()
	out, err := r.client.GetLinkShareWithResponse(ctx, int(projectID), int(state.ShareID.ValueInt64()))
	if err != nil {
		resp.Diagnostics.AddError("Reading project share failed", scrub(err.Error()))
		return
	}
	switch {
	case out.StatusCode() == http.StatusNotFound:
		resp.State.RemoveResource(ctx)
		return
	case out.StatusCode() != http.StatusOK || out.JSON200 == nil:
		resp.Diagnostics.AddError("Reading project share failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	if err := state.fromAPI(projectID, out.JSON200); err != nil {
		resp.Diagnostics.AddError("Reading project share failed", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never reached: every argument replaces the share and the rest is
// computed from the state. It exists because the interface needs it.
func (r *projectShareResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Project shares cannot be updated", "Vikunja has no update for link shares; the provider replaces them instead. This is a bug in the provider.")
}

func (r *projectShareResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectShareModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.DeleteLinkShareWithResponse(ctx, int(state.ProjectID.ValueInt64()), int(state.ShareID.ValueInt64()))
	if err != nil {
		resp.Diagnostics.AddError("Deleting project share failed", scrub(err.Error()))
		return
	}
	// A share that is already gone is what Delete wants.
	if out.StatusCode() != http.StatusOK && out.StatusCode() != http.StatusNotFound {
		resp.Diagnostics.AddError("Deleting project share failed", describeStatus(out.StatusCode(), out.Body))
	}
}

func (r *projectShareResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectID, shareID, err := splitNumericImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import id", "Expected <project_id>/<share_id>: "+err.Error()+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("share_id"), shareID)...)
}
