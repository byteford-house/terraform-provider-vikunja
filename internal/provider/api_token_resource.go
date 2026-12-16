package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

var (
	_ resource.Resource                   = &apiTokenResource{}
	_ resource.ResourceWithConfigure      = &apiTokenResource{}
	_ resource.ResourceWithValidateConfig = &apiTokenResource{}
)

// NewAPITokenResource returns the vikunja_api_token resource. It has no import:
// Vikunja shows the token value only when it creates the token.
func NewAPITokenResource() resource.Resource { return &apiTokenResource{} }

type apiTokenResource struct {
	client *client.ClientWithResponses
}

// apiTokenModel is the Terraform state of an API token. Everything except the
// id is what the configuration says: the API cannot change a token and never
// shows its value again, so there is nothing to refresh from it. A token is
// made in one of two modes: for the user with username and password (they are
// set, bot_id is null), or for an owned bot user with the provider's own
// credential (bot_id is set, username and password are null).
type apiTokenModel struct {
	ID          types.Int64  `tfsdk:"id"`
	Username    types.String `tfsdk:"username"`
	Password    types.String `tfsdk:"password"`
	BotID       types.Int64  `tfsdk:"bot_id"`
	Title       types.String `tfsdk:"title"`
	Permissions types.Map    `tfsdk:"permissions"`
	ExpiresAt   types.String `tfsdk:"expires_at"`
	Token       types.String `tfsdk:"token"`
}

// rfc3339 accepts only RFC 3339 timestamps, which is what Vikunja parses.
type rfc3339 struct{}

func (rfc3339) Description(context.Context) string         { return "a timestamp in RFC 3339 format" }
func (rfc3339) MarkdownDescription(context.Context) string { return "a timestamp in RFC 3339 format" }
func (rfc3339) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := time.Parse(time.RFC3339, req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid expires_at",
			"Expected an RFC 3339 timestamp such as 2027-01-31T12:00:00Z, got "+req.ConfigValue.String()+".")
	}
}

func (r *apiTokenResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_api_token"
}

func (r *apiTokenResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "An API token of a Vikunja user, in one of two modes; set exactly one. " +
			"Login mode (`username` and `password`): Vikunja creates tokens for the user that is logged in, so the provider logs in as the user (on create, read and delete) and calls `PUT /tokens` there. " +
			"The user must be able to log in with a password: users made with `vikunja_user` or by registration can, Vikunja's built-in bot users cannot. " +
			"Bot mode (`bot_id`): a token for a bot user (`vikunja_bot_user`) that the provider's own user owns, made with the provider's own credential and `owner_id`; there is no login as the bot and no password. " +
			"That credential must be a login (`username` and `password` in the provider block), not an API token. " +
			"Vikunja cannot change a token, so changing any argument replaces it. " +
			"The token value is shown only when the token is created; it is sensitive and kept in the Terraform state. There is no import.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description:   "Numeric id of the token.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"username": schema.StringAttribute{
				Description:   "Login mode: user name to log in with; the token belongs to this user. Set together with `password`, and not together with `bot_id`.",
				Optional:      true,
				PlanModifiers: replace,
			},
			"password": schema.StringAttribute{
				Description:   "Login mode: password of that user. Sensitive; kept in the Terraform state.",
				Optional:      true,
				Sensitive:     true,
				PlanModifiers: replace,
			},
			"bot_id": schema.Int64Attribute{
				Description: "Bot mode: numeric id of the bot user (`vikunja_bot_user.x.id`) the token is for. The provider's user must own the bot. " +
					"Not to be combined with `username` or `password`.",
				Optional:      true,
				Validators:    []validator.Int64{int64validator.AtLeast(1)},
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"title": schema.StringAttribute{
				Description:   "Title of the token.",
				Required:      true,
				PlanModifiers: replace,
			},
			"permissions": schema.MapAttribute{
				Description: "What the token may do: a map from route group to the permissions in it, for example `{ tasks = [\"read_all\", \"update\"] }`. " +
					"The keys are those of `GET /api/v1/routes`.",
				ElementType:   types.SetType{ElemType: types.StringType},
				Required:      true,
				Validators:    []validator.Map{mapvalidator.SizeAtLeast(1)},
				PlanModifiers: []planmodifier.Map{mapplanmodifier.RequiresReplace()},
			},
			"expires_at": schema.StringAttribute{
				Description:   "When the token expires, as an RFC 3339 timestamp such as `2027-12-31T23:59:59Z`. Required: Vikunja refuses a token without an expiry, and a token stops working at that time.",
				Required:      true,
				Validators:    []validator.String{rfc3339{}},
				PlanModifiers: replace,
			},
			"token": schema.StringAttribute{
				Description:   "The token value, to be sent as `Authorization: Bearer <token>`. Sensitive.",
				Computed:      true,
				Sensitive:     true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *apiTokenResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c := apiClient(req.ProviderData, &resp.Diagnostics); c != nil {
		r.client = c
	}
}

// ValidateConfig requires exactly one of the two modes: bot_id, or username
// together with password. A value that is not known yet counts as set.
func (r *apiTokenResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var username, password types.String
	var botID types.Int64
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("username"), &username)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("password"), &password)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("bot_id"), &botID)...)
	if resp.Diagnostics.HasError() {
		return
	}
	bot := !botID.IsNull()
	login := !username.IsNull() || !password.IsNull()
	switch {
	case bot && login:
		resp.Diagnostics.AddAttributeError(path.Root("bot_id"), "Conflicting token modes",
			"Set either bot_id (a token for a bot user, made with the provider's own credential) or username and password (a token for that user, made by logging in as it), not both.")
	case !bot && !login:
		resp.Diagnostics.AddError("Missing token mode",
			"Set either bot_id (a token for a bot user that the provider's user owns) or username and password (a token for that user).")
	case !bot && username.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("username"), "Missing username", "The password is set, so set username too (or use bot_id).")
	case !bot && password.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("password"), "Missing password", "The username is set, so set password too (or use bot_id).")
	}
}

// botAPI returns the v2 client for the bot mode.
func (r *apiTokenResource) botAPI() (*v2API, error) {
	return newV2API(r.client)
}

// loginAs returns a client that is logged in as another user of the same
// instance, using the connection (URL and HTTP client) of the provider's own
// client. Errors never contain the password or a JWT.
func loginAs(ctx context.Context, c *client.ClientWithResponses, username, password string) (*client.ClientWithResponses, error) {
	inner, ok := c.ClientInterface.(*client.Client)
	if !ok {
		return nil, errors.New("the provider's client is not the generated one")
	}
	hc, ok := inner.Client.(*http.Client)
	if !ok {
		return nil, errors.New("the provider's client has no http.Client")
	}
	jwt, err := login(ctx, hc, inner.Server, username, password)
	if err != nil {
		return nil, fmt.Errorf("could not log in as user %q: %v", username, err) // login already scrubbed the password
	}
	uc, err := newAPIClient(hc, inner.Server, jwt)
	if err != nil {
		return nil, errors.New(scrub(err.Error(), password, jwt))
	}
	return uc, nil
}

// tokenExists reports whether GET /tokens of the logged-in user lists the id.
func tokenExists(ctx context.Context, uc *client.ClientWithResponses, id int64) (bool, error) {
	perPage := listPageSize
	for page := 1; page <= maxPages; page++ {
		resp, err := uc.ListAPITokensWithResponse(ctx, &client.ListAPITokensParams{Page: &page, PerPage: &perPage})
		if err != nil {
			return false, errors.New(scrub(err.Error()))
		}
		if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
			return false, fmt.Errorf("listing tokens: %s", describeStatus(resp.StatusCode(), resp.Body))
		}
		for _, t := range *resp.JSON200 {
			if t.Id != nil && int64(*t.Id) == id {
				return true, nil
			}
		}
		if lastPage(resp.HTTPResponse, page, len(*resp.JSON200)) {
			return false, nil
		}
	}
	return false, nil
}

func (r *apiTokenResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan apiTokenModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var permissions map[string][]string
	resp.Diagnostics.Append(plan.Permissions.ElementsAs(ctx, &permissions, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.BotID.IsNull() {
		r.createForBot(ctx, &plan, permissions, resp)
		return
	}
	password := plan.Password.ValueString()
	uc, err := loginAs(ctx, r.client, plan.Username.ValueString(), password)
	if err != nil {
		resp.Diagnostics.AddError("Creating API token failed", err.Error())
		return
	}

	title := plan.Title.ValueString()
	expires := plan.ExpiresAt.ValueString()
	perms := client.ModelsAPIPermissions(permissions)
	body := client.ModelsAPIToken{Title: &title, Permissions: &perms, ExpiresAt: &expires}
	out, err := uc.CreateAPITokenWithResponse(ctx, body)
	if err != nil {
		resp.Diagnostics.AddError("Creating API token failed", scrub(err.Error(), password))
		return
	}
	if out.StatusCode() != http.StatusCreated || out.JSON201 == nil || out.JSON201.Id == nil || deref(out.JSON201.Token) == "" {
		token := ""
		if out.JSON201 != nil {
			token = deref(out.JSON201.Token)
		}
		resp.Diagnostics.AddError("Creating API token failed", scrub(describeStatus(out.StatusCode(), out.Body), password, token))
		return
	}
	plan.ID = types.Int64Value(int64(*out.JSON201.Id))
	plan.Token = types.StringValue(*out.JSON201.Token)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// createForBot makes the token of an owned bot with the provider's own
// credential: POST /api/v2/tokens with owner_id. There is no login as the bot.
func (r *apiTokenResource) createForBot(ctx context.Context, plan *apiTokenModel, permissions map[string][]string, resp *resource.CreateResponse) {
	api, err := r.botAPI()
	if err != nil {
		resp.Diagnostics.AddError("Creating API token failed", err.Error())
		return
	}
	t, err := api.createBotToken(ctx, botTokenBody{
		Title:       plan.Title.ValueString(),
		ExpiresAt:   plan.ExpiresAt.ValueString(),
		OwnerID:     plan.BotID.ValueInt64(),
		Permissions: permissions,
	})
	if err != nil {
		resp.Diagnostics.AddError("Creating API token failed", scrub(err.Error()))
		return
	}
	plan.ID = types.Int64Value(t.ID)
	plan.Token = types.StringValue(t.Token)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// Read only checks that the token still exists. Nothing else can change on the
// server, and the value is not shown again, so the state keeps what it has.
func (r *apiTokenResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state apiTokenModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !state.BotID.IsNull() {
		api, err := r.botAPI()
		if err != nil {
			resp.Diagnostics.AddError("Reading API token failed", err.Error())
			return
		}
		exists, err := api.botTokenExists(ctx, state.BotID.ValueInt64(), state.ID.ValueInt64())
		if err != nil {
			resp.Diagnostics.AddError("Reading API token failed", scrub(err.Error(), state.Token.ValueString()))
			return
		}
		if !exists {
			resp.State.RemoveResource(ctx)
		}
		return
	}

	uc, err := loginAs(ctx, r.client, state.Username.ValueString(), state.Password.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Reading API token failed", err.Error())
		return
	}
	exists, err := tokenExists(ctx, uc, state.ID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Reading API token failed", scrub(err.Error(), state.Password.ValueString(), state.Token.ValueString()))
		return
	}
	if !exists {
		resp.State.RemoveResource(ctx)
	}
}

// Update is never reached: every argument replaces the token. It exists
// because the interface needs it.
func (r *apiTokenResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("API tokens cannot be updated", "Vikunja has no update for API tokens; the provider replaces them instead. This is a bug in the provider.")
}

func (r *apiTokenResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state apiTokenModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !state.BotID.IsNull() {
		api, err := r.botAPI()
		if err == nil {
			err = api.deleteBotToken(ctx, state.BotID.ValueInt64(), state.ID.ValueInt64())
		}
		if err != nil {
			resp.Diagnostics.AddError("Deleting API token failed", scrub(err.Error(), state.Token.ValueString()))
		}
		return
	}
	password := state.Password.ValueString()

	uc, err := loginAs(ctx, r.client, state.Username.ValueString(), password)
	if err != nil {
		resp.Diagnostics.AddError("Deleting API token failed", err.Error()+
			". If the user no longer exists, the token is gone with it: remove it from the state with `terraform state rm`.")
		return
	}
	out, err := uc.DeleteAPITokenWithResponse(ctx, int(state.ID.ValueInt64()))
	if err != nil {
		resp.Diagnostics.AddError("Deleting API token failed", scrub(err.Error(), password))
		return
	}
	// A token that is already gone is what Delete wants.
	if out.StatusCode() != http.StatusOK && out.StatusCode() != http.StatusNotFound {
		resp.Diagnostics.AddError("Deleting API token failed", scrub(describeStatus(out.StatusCode(), out.Body), password))
	}
}
