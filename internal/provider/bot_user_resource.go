package provider

import (
	"context"
	"strconv"
	"strings"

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
)

var (
	_ resource.Resource                = &botUserResource{}
	_ resource.ResourceWithConfigure   = &botUserResource{}
	_ resource.ResourceWithImportState = &botUserResource{}
)

// NewBotUserResource returns the vikunja_bot_user resource.
func NewBotUserResource() resource.Resource { return &botUserResource{} }

type botUserResource struct {
	api *v2API
}

// botUserModel is the Terraform state of a bot user.
type botUserModel struct {
	ID       types.Int64  `tfsdk:"id"`
	Username types.String `tfsdk:"username"`
	Name     types.String `tfsdk:"name"`
	Disabled types.Bool   `tfsdk:"disabled"`
	OwnerID  types.Int64  `tfsdk:"owner_id"`
}

// fromAPI copies what GET /user/bots/{id} returns.
func (m *botUserModel) fromAPI(b *botUser) {
	m.ID = types.Int64Value(b.ID)
	m.Username = types.StringValue(b.Username)
	m.Name = types.StringValue(b.Name)
	m.Disabled = types.BoolValue(b.Status == botStatusDisabled)
	m.OwnerID = types.Int64Value(b.BotOwnerID)
}

// botUsername accepts only user names that Vikunja takes for a bot: the
// reserved prefix "bot-" and something after it. The rest (length, characters)
// is Vikunja's to judge.
type botUsername struct{}

func (botUsername) Description(context.Context) string {
	return `a user name that starts with "` + botPrefix + `"`
}
func (v botUsername) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }
func (botUsername) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	name := req.ConfigValue.ValueString()
	if !strings.HasPrefix(name, botPrefix) || len(name) == len(botPrefix) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid bot user name",
			`The user name of a bot must start with "`+botPrefix+`" and have at least one more character, got `+req.ConfigValue.String()+".")
	}
}

func (r *botUserResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_bot_user"
}

func (r *botUserResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Vikunja bot user (`/api/v2/user/bots`): an account for automation that has no email and no password and cannot log in. " +
			"The bot is owned by the user the provider logs in as, and only that user can manage it or make API tokens for it (`vikunja_api_token` with `bot_id`). " +
			"The routes need a logged-in user: the provider must be configured with `username` and `password`, an API token does not work. " +
			"No Vikunja Pro licence is needed. All arguments are updated in place.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description:   "Numeric id of the bot user. Use it to import: `terraform import vikunja_bot_user.x <id>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"username": schema.StringAttribute{
				Description: "The user name. Must start with `" + botPrefix + "`; Vikunja reserves the prefix for bots. Updated in place.",
				Required:    true,
				Validators:  []validator.String{botUsername{}, stringvalidator.LengthAtMost(250)},
			},
			"name": schema.StringAttribute{
				Description:   "Full name of the bot. If it is not set, the value Vikunja gives the bot is kept. Updated in place.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"disabled": schema.BoolAttribute{
				Description: "Whether the bot is disabled (status 2); it is active (status 0) by default. Updated in place.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"owner_id": schema.Int64Attribute{
				Description:   "Numeric id of the user that owns the bot: the user the provider logged in as when it created the bot.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *botUserResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	c := apiClient(req.ProviderData, &resp.Diagnostics)
	if c == nil {
		return
	}
	api, err := newV2API(c)
	if err != nil {
		resp.Diagnostics.AddError("Could not create the Vikunja v2 client", err.Error())
		return
	}
	r.api = api
}

func botStatus(disabled bool) int64 {
	if disabled {
		return botStatusDisabled
	}
	return botStatusActive
}

func (r *botUserResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan botUserModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	b, err := r.api.createBot(ctx, plan.Username.ValueString(), plan.Name.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Creating bot user failed", err.Error())
		return
	}
	// Name and owner come from the answer when the plan left them open; what
	// the configuration says stays as it is.
	plan.ID = types.Int64Value(b.ID)
	plan.OwnerID = types.Int64Value(b.BotOwnerID)
	if plan.Name.IsUnknown() {
		plan.Name = types.StringValue(b.Name)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)

	// A bot cannot be created disabled. If this fails the bot exists and is in
	// the state, so Terraform marks it tainted and replaces it.
	if plan.Disabled.ValueBool() {
		if _, err := r.api.updateBot(ctx, b.ID, botUpdateBody{Username: b.Username, Name: b.Name, Status: botStatusDisabled}); err != nil {
			resp.Diagnostics.AddError("Disabling the new bot user failed", err.Error())
		}
	}
}

func (r *botUserResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state botUserModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	b, err := r.api.getBot(ctx, state.ID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Reading bot user failed", err.Error())
		return
	}
	if b == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(b)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *botUserResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state botUserModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// PUT replaces username, name and status together, so all three are sent.
	b, err := r.api.updateBot(ctx, state.ID.ValueInt64(), botUpdateBody{
		Username: plan.Username.ValueString(),
		Name:     plan.Name.ValueString(),
		Status:   botStatus(plan.Disabled.ValueBool()),
	})
	if err != nil {
		resp.Diagnostics.AddError("Updating bot user failed", err.Error())
		return
	}
	next := state
	next.fromAPI(b)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

func (r *botUserResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state botUserModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.api.deleteBot(ctx, state.ID.ValueInt64()); err != nil {
		resp.Diagnostics.AddError("Deleting bot user failed", err.Error())
	}
}

func (r *botUserResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id <= 0 {
		resp.Diagnostics.AddError("Invalid import id", "Expected the numeric bot user id, got "+strconv.Quote(req.ID)+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}
