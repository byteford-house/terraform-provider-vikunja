package provider

import (
	"context"
	"net/http"
	"os"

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
		Description: "Manage a Vikunja instance. The provider logs in with a local user (POST /login) and uses the returned JWT as a Bearer token.",
		Attributes: map[string]schema.Attribute{
			"endpoint": schema.StringAttribute{
				Description: "Base URL of the Vikunja instance, for example `https://vikunja.example.com` (`/api/v1` is added). May also be set with the " + envEndpoint + " environment variable.",
				Optional:    true,
			},
			"username": schema.StringAttribute{
				Description: "Username of a local Vikunja user. May also be set with the " + envUsername + " environment variable.",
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

	endpoint := p.setting(resp, "endpoint", cfg.Endpoint, envEndpoint)
	username := p.setting(resp, "username", cfg.Username, envUsername)
	password := p.setting(resp, "password", cfg.Password, envPassword)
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

	// Only non-secret values are logged.
	tflog.Debug(ctx, "logging in to Vikunja", map[string]any{"api_url": base, "username": username})
	token, err := login(ctx, httpClient, base, username, password)
	if err != nil {
		resp.Diagnostics.AddError("Vikunja login failed",
			"Could not log in to "+base+" as user "+username+": "+err.Error()+
				". Check the endpoint, username and password.")
		return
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
	if v.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown Vikunja "+name,
			"The "+name+" is not known until apply, so the provider cannot log in. Set it to a static value or use the "+env+" environment variable.")
		return ""
	}
	val := v.ValueString()
	if v.IsNull() {
		val = os.Getenv(env)
	}
	if val == "" {
		resp.Diagnostics.AddAttributeError(path.Root(name), "Missing Vikunja "+name,
			"Set the "+name+" attribute in the provider block or the "+env+" environment variable.")
	}
	return val
}

func (p *vikunjaProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewProjectResource,
		NewWebhookResource,
		NewTeamResource,
		NewTeamMemberResource,
		NewProjectShareResource,
		NewProjectViewResource,
		NewKanbanBucketResource,
		NewLabelResource,
		NewUserResource,
		NewAPITokenResource,
	}
}

func (p *vikunjaProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{NewProjectDataSource}
}
