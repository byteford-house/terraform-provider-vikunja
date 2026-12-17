package provider

import (
	"context"
	"net/http"
	"os"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

const (
	envEndpoint = "VIKUNJA_ENDPOINT"
	envUsername = "VIKUNJA_USERNAME"
	envPassword = "VIKUNJA_PASSWORD"
	envAPIToken = "VIKUNJA_API_TOKEN"
)

var _ provider.Provider = &vikunjaProvider{}

type vikunjaProvider struct {
	version string
	// httpClient is replaceable in tests; nil means a default client.
	httpClient *http.Client
}

type providerModel struct {
	Endpoint types.String `tfsdk:"endpoint"`
	Username types.String `tfsdk:"username"`
	Password types.String `tfsdk:"password"`
	APIToken types.String `tfsdk:"api_token"`
}

// New returns a provider factory for the given build version.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &vikunjaProvider{version: version}
	}
}

func (p *vikunjaProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "vikunja"
	resp.Version = p.version
}

func (p *vikunjaProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage a Vikunja instance. The provider authenticates with an API token (`api_token`), or logs in with a local user (`username` and `password`, POST /login) and uses the returned JWT. Set one of the two, never both.",
		Attributes: map[string]schema.Attribute{
			"endpoint": schema.StringAttribute{
				Description: "Base URL of the Vikunja instance, for example `https://vikunja.example.com` (`/api/v1` is added). May also be set with the " + envEndpoint + " environment variable.",
				Optional:    true,
			},
			"api_token": schema.StringAttribute{
				Description: "A Vikunja API token (`tk_...`), sent as the Bearer token. No login request is made, so it works for an instance without local users (OIDC only). The token is limited to the route groups chosen when it was created. Cannot be combined with `username` or `password`. May also be set with the " + envAPIToken + " environment variable.",
				Optional:    true,
				Sensitive:   true,
			},
			"username": schema.StringAttribute{
				Description: "Username of a local Vikunja user. Use together with `password`, instead of `api_token`. May also be set with the " + envUsername + " environment variable.",
				Optional:    true,
			},
			"password": schema.StringAttribute{
				Description: "Password of that user. May also be set with the " + envPassword + " environment variable.",
				Optional:    true,
				Sensitive:   true,
			},
		},
	}
}

func (p *vikunjaProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A token read from a file or a variable often ends in a newline, which
	// would make every request fail with an unreadable header error.
	apiToken := strings.TrimSpace(p.optionalSetting(resp, "api_token", cfg.APIToken, envAPIToken))
	username := p.optionalSetting(resp, "username", cfg.Username, envUsername)
	password := p.optionalSetting(resp, "password", cfg.Password, envPassword)
	if resp.Diagnostics.HasError() {
		return
	}
	endpoint := p.setting(resp, "endpoint", cfg.Endpoint, envEndpoint)

	switch {
	case apiToken != "" && (username != "" || password != ""):
		resp.Diagnostics.AddAttributeError(path.Root("api_token"), "Conflicting Vikunja credentials",
			"Set either api_token ("+envAPIToken+") or username and password ("+envUsername+" and "+envPassword+"), not both. "+
				"The attributes and the environment variables count alike; unset the ones you do not want to use.")
	case apiToken == "" && username == "" && password == "":
		resp.Diagnostics.AddError("Missing Vikunja credentials",
			"Set api_token (or the "+envAPIToken+" environment variable), or username and password (or the "+envUsername+" and "+envPassword+" environment variables).")
	case apiToken == "" && username == "":
		resp.Diagnostics.AddAttributeError(path.Root("username"), "Missing Vikunja username",
			"A password is set, so set the username attribute or the "+envUsername+" environment variable too (or use api_token).")
	case apiToken == "" && password == "":
		resp.Diagnostics.AddAttributeError(path.Root("password"), "Missing Vikunja password",
			"A username is set, so set the password attribute or the "+envPassword+" environment variable too (or use api_token).")
	}
	if resp.Diagnostics.HasError() {
		return
	}

	base, err := apiURL(endpoint)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("endpoint"), "Invalid Vikunja endpoint", err.Error())
		return
	}

	httpClient := p.httpClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: requestTimeout}
	}

	// With an API token there is nothing to log in to: it is the Bearer token.
	// Only non-secret values are logged.
	token := apiToken
	if token == "" {
		tflog.Debug(ctx, "logging in to Vikunja", map[string]any{"api_url": base, "username": username})
		token, err = login(ctx, httpClient, base, username, password)
		if err != nil {
			resp.Diagnostics.AddError("Vikunja login failed",
				"Could not log in to "+base+" as user "+username+": "+err.Error()+
					". Check the endpoint, username and password.")
			return
		}
	} else {
		tflog.Debug(ctx, "using a Vikunja API token", map[string]any{"api_url": base})
	}

	c, err := newAPIClient(httpClient, base, token)
	if err != nil {
		resp.Diagnostics.AddError("Could not create the Vikunja client", scrub(err.Error(), password, token))
		return
	}
	resp.DataSourceData = c
	resp.ResourceData = c
}

// setting returns the configured value or the environment fallback and adds
// an attribute error when neither is usable.
func (p *vikunjaProvider) setting(resp *provider.ConfigureResponse, name string, v types.String, env string) string {
	val := p.optionalSetting(resp, name, v, env)
	if val == "" && !v.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root(name), "Missing Vikunja "+name,
			"Set the "+name+" attribute in the provider block or the "+env+" environment variable.")
	}
	return val
}

// optionalSetting returns the configured value or the environment fallback,
// empty when neither is set. An unknown value is an error: the provider
// cannot authenticate before it is known.
func (p *vikunjaProvider) optionalSetting(resp *provider.ConfigureResponse, name string, v types.String, env string) string {
	if v.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown Vikunja "+name,
			"The "+name+" is not known until apply, so the provider cannot authenticate. Set it to a static value or use the "+env+" environment variable.")
		return ""
	}
	if v.IsNull() {
		return os.Getenv(env)
	}
	return v.ValueString()
}

func (p *vikunjaProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewProjectResource,
		NewWebhookResource,
		NewTeamResource,
		NewTeamMemberResource,
		NewProjectShareResource,
		NewProjectUserShareResource,
		NewProjectTeamShareResource,
		NewProjectViewResource,
		NewKanbanBucketResource,
		NewLabelResource,
		NewUserResource,
		NewBotUserResource,
		NewAPITokenResource,
	}
}

func (p *vikunjaProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{NewProjectDataSource}
}
