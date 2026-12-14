package provider

import (
	"context"
	"fmt"
	"net/http"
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
	_ resource.Resource                = &labelResource{}
	_ resource.ResourceWithConfigure   = &labelResource{}
	_ resource.ResourceWithImportState = &labelResource{}
)

// NewLabelResource returns the vikunja_label resource.
func NewLabelResource() resource.Resource { return &labelResource{} }

type labelResource struct {
	client *client.ClientWithResponses
}

func (r *labelResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_label"
}

func (r *labelResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Vikunja label. Labels belong to the user the provider logs in as; Vikunja creates none with a new account.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description:   "Numeric id of the label. Use it to import: `terraform import vikunja_label.x <id>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"title": schema.StringAttribute{
				Description: "Title of the label (1 to 250 characters).",
				Required:    true,
				Validators:  []validator.String{stringvalidator.LengthBetween(1, 250)},
			},
			"description": schema.StringAttribute{
				Description: "Description of the label.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"hex_color": schema.StringAttribute{
				Description: "Color of the label as six hex digits without a leading `#`, for example `ff0000`.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
				Validators: []validator.String{
					stringvalidator.RegexMatches(hexColorRE, "must be six hex digits without a leading #"),
				},
			},
		},
	}
}

func (r *labelResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *labelResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan labelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.CreateLabelWithResponse(ctx, plan.toAPI())
	if err != nil {
		resp.Diagnostics.AddError("Creating label failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusCreated || out.JSON201 == nil {
		resp.Diagnostics.AddError("Creating label failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	plan.fromAPI(out.JSON201)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *labelResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state labelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	l, err := getLabel(ctx, r.client, state.ID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Reading label failed", scrub(err.Error()))
		return
	}
	if l == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(l)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *labelResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan labelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.UpdateLabelWithResponse(ctx, int(plan.ID.ValueInt64()), plan.toAPI())
	if err != nil {
		resp.Diagnostics.AddError("Updating label failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusOK || out.JSON200 == nil {
		resp.Diagnostics.AddError("Updating label failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	plan.fromAPI(out.JSON200)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *labelResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state labelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.DeleteLabelWithResponse(ctx, int(state.ID.ValueInt64()))
	if err != nil {
		resp.Diagnostics.AddError("Deleting label failed", scrub(err.Error()))
		return
	}
	// A label that is already gone is what Delete wants.
	if out.StatusCode() != http.StatusOK && out.StatusCode() != http.StatusNotFound {
		resp.Diagnostics.AddError("Deleting label failed", describeStatus(out.StatusCode(), out.Body))
	}
}

func (r *labelResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id <= 0 {
		resp.Diagnostics.AddError("Invalid import id", fmt.Sprintf("Expected the numeric label id, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}
