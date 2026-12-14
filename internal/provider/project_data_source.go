package provider

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

var (
	_ datasource.DataSource                     = &projectDataSource{}
	_ datasource.DataSourceWithConfigure        = &projectDataSource{}
	_ datasource.DataSourceWithConfigValidators = &projectDataSource{}
)

const (
	listPageSize = 50
	maxPages     = 1000
)

// NewProjectDataSource returns the vikunja_project data source.
func NewProjectDataSource() datasource.DataSource { return &projectDataSource{} }

type projectDataSource struct {
	client *client.ClientWithResponses
}

func (d *projectDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (d *projectDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads a Vikunja project by id or by exact title. Set exactly one of `id` and `title`; a title that matches no project or more than one project is an error. Trashed projects are not found.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description: "Numeric id of the project.",
				Optional:    true,
				Computed:    true,
			},
			"title": schema.StringAttribute{
				Description: "Exact title of the project.",
				Optional:    true,
				Computed:    true,
			},
			"description": schema.StringAttribute{
				Description: "Description of the project.",
				Computed:    true,
			},
			"identifier": schema.StringAttribute{
				Description: "Short identifier used to build task identifiers.",
				Computed:    true,
			},
			"hex_color": schema.StringAttribute{
				Description: "Color of the project as hex digits without a leading `#`.",
				Computed:    true,
			},
			"parent_project_id": schema.Int64Attribute{
				Description: "Id of the parent project; null for a top-level project.",
				Computed:    true,
			},
		},
	}
}

func (d *projectDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("title")),
	}
}

func (d *projectDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.ClientWithResponses)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *client.ClientWithResponses, got %T.", req.ProviderData))
		return
	}
	d.client = c
}

func (d *projectDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg projectModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var found *client.ModelsProject
	if !cfg.ID.IsNull() {
		p, err := getProject(ctx, d.client, cfg.ID.ValueInt64())
		if err != nil {
			resp.Diagnostics.AddError("Reading project failed", scrub(err.Error()))
			return
		}
		if p == nil {
			resp.Diagnostics.AddAttributeError(path.Root("id"), "Project not found",
				"No project with id "+strconv.FormatInt(cfg.ID.ValueInt64(), 10)+" exists.")
			return
		}
		found = p
	} else {
		matches, err := findByTitle(ctx, d.client, cfg.Title.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Listing projects failed", scrub(err.Error()))
			return
		}
		switch len(matches) {
		case 0:
			resp.Diagnostics.AddAttributeError(path.Root("title"), "Project not found",
				fmt.Sprintf("No project with the title %q exists.", cfg.Title.ValueString()))
			return
		case 1:
			found = matches[0]
		default:
			resp.Diagnostics.AddAttributeError(path.Root("title"), "Project title is ambiguous",
				fmt.Sprintf("%d projects have the title %q; look it up by id instead.", len(matches), cfg.Title.ValueString()))
			return
		}
	}

	var state projectModel
	state.fromAPI(found)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// findByTitle lists all pages of GET /projects?s=<title> (archived projects
// included) and returns the projects whose title is exactly title.
func findByTitle(ctx context.Context, c *client.ClientWithResponses, title string) ([]*client.ModelsProject, error) {
	var matches []*client.ModelsProject
	archived, perPage := true, listPageSize
	for page := 1; page <= maxPages; page++ {
		page := page
		resp, err := c.ListProjectsWithResponse(ctx, &client.ListProjectsParams{
			Page: &page, PerPage: &perPage, S: &title, IsArchived: &archived,
		})
		if err != nil {
			return nil, err
		}
		if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
			return nil, fmt.Errorf("listing projects: %s", describeStatus(resp.StatusCode(), resp.Body))
		}
		for i := range *resp.JSON200 {
			p := &(*resp.JSON200)[i]
			if deref(p.Title) == title && !isTrashed(p) {
				matches = append(matches, p)
			}
		}
		total, _ := strconv.Atoi(resp.HTTPResponse.Header.Get("x-pagination-total-pages"))
		if page >= total {
			break
		}
	}
	return matches, nil
}
