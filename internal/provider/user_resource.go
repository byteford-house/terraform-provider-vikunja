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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

var (
	_ resource.Resource                = &userResource{}
	_ resource.ResourceWithConfigure   = &userResource{}
	_ resource.ResourceWithImportState = &userResource{}
)

// NewUserResource returns the vikunja_user resource.
func NewUserResource() resource.Resource { return &userResource{} }

type userResource struct {
	client *client.ClientWithResponses
}

func (r *userResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_user"
}

func (r *userResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	// An imported user has no password in the state (the API never returns
	// it). Taking the configured one into the state is not a reason to
	// replace the user; changing a password that is in the state is.
	const replaceDescription = "Replaces the user when the password changes from a value that is in the state."
	replacePassword := []planmodifier.String{stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = !req.StateValue.IsNull()
		}, replaceDescription, replaceDescription)}

	resp.Schema = schema.Schema{
		Description: "A local Vikunja user, managed through the admin API (`/admin/users`). " +
			"That API needs a Vikunja Pro licence with the admin_panel feature, and the provider has to log in as an instance admin; without them Vikunja answers 404. " +
			"The user is active at once (no email confirmation). Vikunja can change only the admin flag and the status of a user, so changing any other argument replaces the user. " +
			"The password is sensitive and kept in the Terraform state.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description:   "Numeric id of the user. Use it to import: `terraform import vikunja_user.x <id>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"username": schema.StringAttribute{
				Description:   "The user name. Cannot contain whitespace or anything that looks like a URL. Changing it replaces the user.",
				Required:      true,
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers: replace,
			},
			"email": schema.StringAttribute{
				Description:   "Email address of the user. Changing it replaces the user.",
				Required:      true,
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers: replace,
			},
			"password": schema.StringAttribute{
				Description: "Password of the user (at most 72 bytes). Sensitive; the API never returns it, so Terraform cannot detect a changed password. " +
					"Changing it replaces the user. After an import it is empty in the state; the configured value is then taken over without replacing the user.",
				Required:      true,
				Sensitive:     true,
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers: replacePassword,
			},
			"name": schema.StringAttribute{
				Description:   "Full name of the user. Changing it replaces the user.",
				Optional:      true,
				Computed:      true,
				Default:       stringdefault.StaticString(""),
				PlanModifiers: replace,
			},
			"is_admin": schema.BoolAttribute{
				Description: "Whether the user is an instance admin. Updated in place. Vikunja refuses to demote the last admin.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"disabled": schema.BoolAttribute{
				Description: "Whether the user is disabled (cannot log in). Updated in place. A user whose status is locked or waits for an email confirmation counts as not disabled.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
		},
	}
}

func (r *userResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c := apiClient(req.ProviderData, &resp.Diagnostics); c != nil {
		r.client = c
	}
}

func (r *userResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan userModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	password := plan.Password.ValueString()

	username, email, isAdmin, skipConfirm := plan.Username.ValueString(), plan.Email.ValueString(), plan.IsAdmin.ValueBool(), true
	body := client.CreateAdminUserJSONRequestBody{
		Username: &username, Email: &email, Password: &password,
		IsAdmin: &isAdmin, SkipEmailConfirm: &skipConfirm,
	}
	if name := plan.Name.ValueString(); name != "" {
		body.Name = &name
	}
	out, err := r.client.CreateAdminUserWithResponse(ctx, body)
	if err != nil {
		resp.Diagnostics.AddError("Creating user failed", scrub(err.Error(), password))
		return
	}
	if out.StatusCode() != http.StatusOK || out.JSON200 == nil || out.JSON200.Id == nil {
		resp.Diagnostics.AddError("Creating user failed", adminUsersFailure(out.StatusCode(), out.Body, password))
		return
	}
	plan.ID = types.Int64Value(int64(*out.JSON200.Id))
	// The plan values are kept (not the answer's): what Terraform planned is
	// what it must store.
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)

	// A user cannot be created disabled. If this fails the user exists and is
	// in the state, so Terraform marks it tainted and replaces it.
	if plan.Disabled.ValueBool() {
		if msg := r.setStatus(ctx, plan.ID.ValueInt64(), true, password); msg != "" {
			resp.Diagnostics.AddError("Disabling the new user failed", msg)
		}
	}
}

func (r *userResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state userModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	u, err := getAdminUser(ctx, r.client, state.ID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Reading user failed", scrub(err.Error()))
		return
	}
	if u == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(u)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *userResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state userModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueInt64()
	password := plan.Password.ValueString()

	// Only is_admin and disabled reach the API: any other change replaces the
	// user, and a password that is new to the state (after an import) is only
	// stored. Each step that worked is saved before the next one runs.
	next := state
	next.Password = plan.Password
	if plan.IsAdmin.ValueBool() != state.IsAdmin.ValueBool() {
		isAdmin := plan.IsAdmin.ValueBool()
		out, err := r.client.SetAdminUserAdminWithResponse(ctx, int(id), client.AdminIsAdminPatch{IsAdmin: &isAdmin})
		if err != nil {
			resp.Diagnostics.AddError("Updating the admin flag failed", scrub(err.Error(), password))
		} else if out.StatusCode() != http.StatusOK {
			resp.Diagnostics.AddError("Updating the admin flag failed", adminUsersFailure(out.StatusCode(), out.Body, password))
		} else {
			next.IsAdmin = plan.IsAdmin
		}
	}
	if !resp.Diagnostics.HasError() && plan.Disabled.ValueBool() != state.Disabled.ValueBool() {
		if msg := r.setStatus(ctx, id, plan.Disabled.ValueBool(), password); msg != "" {
			resp.Diagnostics.AddError("Updating the status failed", msg)
		} else {
			next.Disabled = plan.Disabled
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

// setStatus disables or re-enables a user. It returns an error text, or "".
func (r *userResource) setStatus(ctx context.Context, id int64, disabled bool, password string) string {
	status := client.StatusActive
	if disabled {
		status = client.StatusDisabled
	}
	out, err := r.client.SetAdminUserStatusWithResponse(ctx, int(id), client.AdminStatusPatch{Status: &status})
	if err != nil {
		return scrub(err.Error(), password)
	}
	if out.StatusCode() != http.StatusOK {
		return adminUsersFailure(out.StatusCode(), out.Body, password)
	}
	return ""
}

func (r *userResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state userModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// mode=now removes the user at once; the default would only send the user
	// an email asking to confirm the deletion.
	mode := "now"
	out, err := r.client.DeleteAdminUserWithResponse(ctx, int(state.ID.ValueInt64()), &client.DeleteAdminUserParams{Mode: &mode})
	if err != nil {
		resp.Diagnostics.AddError("Deleting user failed", scrub(err.Error()))
		return
	}
	// A user that is already gone is what Delete wants. (Without the licence
	// Vikunja also answers 404, but then the user could not have been created.)
	if s := out.StatusCode(); s != http.StatusOK && s != http.StatusNoContent && s != http.StatusNotFound {
		resp.Diagnostics.AddError("Deleting user failed", adminUsersFailure(s, out.Body, ""))
	}
}

func (r *userResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id <= 0 {
		resp.Diagnostics.AddError("Invalid import id", "Expected the numeric user id, got "+strconv.Quote(req.ID)+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}
