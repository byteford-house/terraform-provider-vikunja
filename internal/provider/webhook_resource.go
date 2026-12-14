package provider

import (
	"context"
	"fmt"
	"net/http"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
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
	_ resource.Resource                     = &webhookResource{}
	_ resource.ResourceWithConfigure        = &webhookResource{}
	_ resource.ResourceWithImportState      = &webhookResource{}
	_ resource.ResourceWithConfigValidators = &webhookResource{}
)

var httpURLRE = regexp.MustCompile(`^https?://.+`)

// NewWebhookResource returns the vikunja_project_webhook resource.
func NewWebhookResource() resource.Resource { return &webhookResource{} }

type webhookResource struct {
	client *client.ClientWithResponses
}

// webhookModel is the Terraform state of a project webhook.
type webhookModel struct {
	ID                types.String `tfsdk:"id"`
	ProjectID         types.Int64  `tfsdk:"project_id"`
	WebhookID         types.Int64  `tfsdk:"webhook_id"`
	TargetURL         types.String `tfsdk:"target_url"`
	Events            types.Set    `tfsdk:"events"`
	Secret            types.String `tfsdk:"secret"`
	BasicAuthUser     types.String `tfsdk:"basic_auth_user"`
	BasicAuthPassword types.String `tfsdk:"basic_auth_password"`
}

// fromAPI copies what the API returns. Vikunja never returns secret,
// basic_auth_user or basic_auth_password (they are write-only), so those
// three keep the value already in the model.
func (m *webhookModel) fromAPI(ctx context.Context, projectID int64, w *client.ModelsWebhook) error {
	if w.Id == nil {
		return fmt.Errorf("the answer has no webhook id")
	}
	m.ID = types.StringValue(childID(projectID, fmt.Sprint(*w.Id)))
	m.ProjectID = types.Int64Value(projectID)
	m.WebhookID = types.Int64Value(int64(*w.Id))
	m.TargetURL = types.StringValue(deref(w.TargetUrl))
	events := []string{}
	if w.Events != nil {
		events = *w.Events
	}
	set, diags := types.SetValueFrom(ctx, types.StringType, events)
	if diags.HasError() {
		return fmt.Errorf("events: %s", diags.Errors()[0].Detail())
	}
	m.Events = set
	return nil
}

// toAPI builds the request body. Unset write-only values are left out.
func (m *webhookModel) toAPI(ctx context.Context) (client.ModelsWebhook, error) {
	var events []string
	if diags := m.Events.ElementsAs(ctx, &events, false); diags.HasError() {
		return client.ModelsWebhook{}, fmt.Errorf("events: %s", diags.Errors()[0].Detail())
	}
	target := m.TargetURL.ValueString()
	body := client.ModelsWebhook{TargetUrl: &target, Events: &events}
	optional := func(v types.String) *string {
		if v.IsNull() || v.IsUnknown() {
			return nil
		}
		s := v.ValueString()
		return &s
	}
	body.Secret = optional(m.Secret)
	body.BasicAuthUser = optional(m.BasicAuthUser)
	body.BasicAuthPassword = optional(m.BasicAuthPassword)
	return body, nil
}

// getWebhook finds a webhook in the project's list; Vikunja has no endpoint
// for a single webhook. It returns (nil, nil) when the webhook or the project
// does not exist.
func getWebhook(ctx context.Context, c *client.ClientWithResponses, projectID, webhookID int64) (*client.ModelsWebhook, error) {
	var found *client.ModelsWebhook
	perPage := listPageSize
	err := eachPage(func(page int) (*http.Response, bool, error) {
		resp, err := c.ListWebhooksWithResponse(ctx, int(projectID), &client.ListWebhooksParams{Page: &page, PerPage: &perPage})
		if err != nil {
			return nil, false, err
		}
		if resp.StatusCode() == http.StatusNotFound {
			return nil, true, nil
		}
		if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
			return nil, false, fmt.Errorf("listing webhooks of project %d: %s", projectID, describeStatus(resp.StatusCode(), resp.Body))
		}
		for i := range *resp.JSON200 {
			if w := &(*resp.JSON200)[i]; w.Id != nil && int64(*w.Id) == webhookID {
				found = w
				return resp.HTTPResponse, true, nil
			}
		}
		return resp.HTTPResponse, false, nil
	})
	return found, err
}

func (r *webhookResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project_webhook"
}

func (r *webhookResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A webhook target of a Vikunja project. Vikunja can only change the events of an existing webhook; changing any other argument replaces it. " +
			"`secret`, `basic_auth_user` and `basic_auth_password` are write-only in Vikunja: the API never returns them, so they are sensitive, kept in the state as configured, and not recovered by an import.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "`<project_id>/<webhook_id>`. Use it to import: `terraform import vikunja_project_webhook.x <project_id>/<webhook_id>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"project_id": schema.Int64Attribute{
				Description:   "Id of the project the webhook belongs to.",
				Required:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"webhook_id": schema.Int64Attribute{
				Description:   "Numeric id of the webhook.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"target_url": schema.StringAttribute{
				Description:   "URL that receives the POST request for each event. Changing it replaces the webhook.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{stringvalidator.RegexMatches(httpURLRE, "must start with http:// or https://")},
			},
			"events": schema.SetAttribute{
				Description: "Events that fire the webhook, for example `task.created`. The instance lists the valid names at `/api/v1/webhooks/events`. Can be changed in place.",
				ElementType: types.StringType,
				Required:    true,
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"secret": schema.StringAttribute{
				Description:   "Signs the webhook requests with HMAC (header `X-Vikunja-Signature`). Sensitive. Changing it replaces the webhook.",
				Optional:      true,
				Sensitive:     true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"basic_auth_user": schema.StringAttribute{
				Description:   "User name for a Basic Auth header; needs basic_auth_password. Sensitive. Changing it replaces the webhook.",
				Optional:      true,
				Sensitive:     true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"basic_auth_password": schema.StringAttribute{
				Description:   "Password for a Basic Auth header; needs basic_auth_user. Sensitive. Changing it replaces the webhook.",
				Optional:      true,
				Sensitive:     true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
			},
		},
	}
}

func (r *webhookResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.RequiredTogether(path.MatchRoot("basic_auth_user"), path.MatchRoot("basic_auth_password")),
	}
}

func (r *webhookResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c := apiClient(req.ProviderData, &resp.Diagnostics); c != nil {
		r.client = c
	}
}

func (r *webhookResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, err := plan.toAPI(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Creating webhook failed", err.Error())
		return
	}

	out, err := r.client.CreateWebhookWithResponse(ctx, int(plan.ProjectID.ValueInt64()), body)
	if err != nil {
		resp.Diagnostics.AddError("Creating webhook failed", scrub(err.Error(), plan.Secret.ValueString(), plan.BasicAuthPassword.ValueString()))
		return
	}
	if out.StatusCode() != http.StatusCreated || out.JSON201 == nil {
		resp.Diagnostics.AddError("Creating webhook failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	if err := plan.fromAPI(ctx, plan.ProjectID.ValueInt64(), out.JSON201); err != nil {
		resp.Diagnostics.AddError("Creating webhook failed", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *webhookResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	w, err := getWebhook(ctx, r.client, state.ProjectID.ValueInt64(), state.WebhookID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Reading webhook failed", scrub(err.Error()))
		return
	}
	if w == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	if err := state.fromAPI(ctx, state.ProjectID.ValueInt64(), w); err != nil {
		resp.Diagnostics.AddError("Reading webhook failed", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update changes the events, the only thing Vikunja lets a webhook change.
// The body also carries target_url, which Vikunja validates as required.
func (r *webhookResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var events []string
	resp.Diagnostics.Append(plan.Events.ElementsAs(ctx, &events, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	target := plan.TargetURL.ValueString()
	body := client.ModelsWebhook{TargetUrl: &target, Events: &events}

	out, err := r.client.UpdateWebhookWithResponse(ctx, int(plan.ProjectID.ValueInt64()), int(plan.WebhookID.ValueInt64()), body)
	if err != nil {
		resp.Diagnostics.AddError("Updating webhook failed", scrub(err.Error()))
		return
	}
	if out.StatusCode() != http.StatusOK || out.JSON200 == nil {
		resp.Diagnostics.AddError("Updating webhook failed", describeStatus(out.StatusCode(), out.Body))
		return
	}
	if err := plan.fromAPI(ctx, plan.ProjectID.ValueInt64(), out.JSON200); err != nil {
		resp.Diagnostics.AddError("Updating webhook failed", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *webhookResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	out, err := r.client.DeleteWebhookWithResponse(ctx, int(state.ProjectID.ValueInt64()), int(state.WebhookID.ValueInt64()))
	if err != nil {
		resp.Diagnostics.AddError("Deleting webhook failed", scrub(err.Error()))
		return
	}
	// A webhook that is already gone is what Delete wants.
	if out.StatusCode() != http.StatusOK && out.StatusCode() != http.StatusNotFound {
		resp.Diagnostics.AddError("Deleting webhook failed", describeStatus(out.StatusCode(), out.Body))
	}
}

func (r *webhookResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectID, webhookID, err := splitNumericImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import id", "Expected <project_id>/<webhook_id>: "+err.Error()+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("webhook_id"), webhookID)...)
}
