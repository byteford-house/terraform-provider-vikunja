package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// projectModel is the Terraform state of a Vikunja project, shared by the
// resource and the data source.
type projectModel struct {
	ID              types.Int64  `tfsdk:"id"`
	Title           types.String `tfsdk:"title"`
	Description     types.String `tfsdk:"description"`
	Identifier      types.String `tfsdk:"identifier"`
	HexColor        types.String `tfsdk:"hex_color"`
	ParentProjectID types.Int64  `tfsdk:"parent_project_id"`
}

// projectResourceModel is the state of the vikunja_project resource: the shared
// model plus the option that only the resource has (the data source schema
// does not).
//
// delete_default_views is a setting of the configuration, not something the
// API returns, so fromAPI leaves it alone. It is optional and not computed,
// which is why a state written before it existed (null) plans no change.
type projectResourceModel struct {
	projectModel
	DeleteDefaultViews types.Bool `tfsdk:"delete_default_views"`
}

// fromAPI copies an API project into the model. Vikunja answers empty
// strings and 0 for unset values; 0 becomes null for parent_project_id.
func (m *projectModel) fromAPI(p *client.ModelsProject) {
	m.ID = types.Int64Null()
	if p.Id != nil {
		m.ID = types.Int64Value(int64(*p.Id))
	}
	m.Title = types.StringValue(deref(p.Title))
	m.Description = types.StringValue(deref(p.Description))
	m.Identifier = types.StringValue(deref(p.Identifier))
	m.HexColor = types.StringValue(deref(p.HexColor))
	m.ParentProjectID = types.Int64Null()
	if p.ParentProjectId != nil && *p.ParentProjectId != 0 {
		m.ParentProjectID = types.Int64Value(int64(*p.ParentProjectId))
	}
}

// toAPI builds the request body. A null parent_project_id is sent as 0 so
// that removing it from the configuration moves the project back to the top.
func (m *projectModel) toAPI() client.ModelsProject {
	title, description := m.Title.ValueString(), m.Description.ValueString()
	identifier, hexColor := m.Identifier.ValueString(), m.HexColor.ValueString()
	parent := int(m.ParentProjectID.ValueInt64())
	return client.ModelsProject{
		Title:           &title,
		Description:     &description,
		Identifier:      &identifier,
		HexColor:        &hexColor,
		ParentProjectId: &parent,
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// isTrashed reports whether Vikunja moved the project to the trash: a DELETE
// only trashes a project, and a trashed project carries deleted_at.
func isTrashed(p *client.ModelsProject) bool {
	if p.DeletedAt == nil || *p.DeletedAt == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339, *p.DeletedAt)
	return err != nil || t.Year() > 1
}

// getProject reads a project. It returns (nil, nil) when the project does not
// exist or is in the trash.
func getProject(ctx context.Context, c *client.ClientWithResponses, id int64) (*client.ModelsProject, error) {
	resp, err := c.GetProjectWithResponse(ctx, int(id))
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode() == 404:
		return nil, nil
	case resp.StatusCode() != 200 || resp.JSON200 == nil:
		return nil, fmt.Errorf("reading project %d: %s", id, describeStatus(resp.StatusCode(), resp.Body))
	case isTrashed(resp.JSON200):
		return nil, nil
	}
	return resp.JSON200, nil
}
