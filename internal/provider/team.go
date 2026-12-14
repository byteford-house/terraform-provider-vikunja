package provider

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// teamModel is the Terraform state of a Vikunja team. The members are not
// part of it: they are managed by vikunja_team_member.
type teamModel struct {
	ID          types.Int64  `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	IsPublic    types.Bool   `tfsdk:"is_public"`
}

func (m *teamModel) fromAPI(t *client.ModelsTeam) {
	m.ID = types.Int64Null()
	if t.Id != nil {
		m.ID = types.Int64Value(int64(*t.Id))
	}
	m.Name = types.StringValue(deref(t.Name))
	m.Description = types.StringValue(deref(t.Description))
	m.IsPublic = types.BoolValue(t.IsPublic != nil && *t.IsPublic)
}

func (m *teamModel) toAPI() client.ModelsTeam {
	name, description, public := m.Name.ValueString(), m.Description.ValueString(), m.IsPublic.ValueBool()
	return client.ModelsTeam{Name: &name, Description: &description, IsPublic: &public}
}

// getTeam reads a team. It returns (nil, nil) when the team does not exist.
//
// Vikunja answers GET /teams/{id} with 403, not 404, both for a team that
// does not exist and for a team the user is not a member of, so a 403 is
// settled by looking for the id in GET /teams (the user's own teams): a team
// that is not listed is gone as far as this provider can tell.
func getTeam(ctx context.Context, c *client.ClientWithResponses, id int64) (*client.ModelsTeam, error) {
	resp, err := c.GetTeamWithResponse(ctx, int(id))
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode() == http.StatusOK && resp.JSON200 != nil:
		return resp.JSON200, nil
	case resp.StatusCode() == http.StatusNotFound:
		return nil, nil
	case resp.StatusCode() == http.StatusForbidden:
		listed, err := teamIsListed(ctx, c, id)
		if err != nil {
			return nil, err
		}
		if listed {
			return nil, fmt.Errorf("reading team %d: %s", id, describeStatus(resp.StatusCode(), resp.Body))
		}
		return nil, nil
	}
	return nil, fmt.Errorf("reading team %d: %s", id, describeStatus(resp.StatusCode(), resp.Body))
}

// teamIsListed reports whether GET /teams lists the team.
func teamIsListed(ctx context.Context, c *client.ClientWithResponses, id int64) (bool, error) {
	listed := false
	perPage := listPageSize
	err := eachPage(func(page int) (*http.Response, bool, error) {
		resp, err := c.ListTeamsWithResponse(ctx, &client.ListTeamsParams{Page: &page, PerPage: &perPage})
		if err != nil {
			return nil, false, err
		}
		if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
			return nil, false, fmt.Errorf("listing teams: %s", describeStatus(resp.StatusCode(), resp.Body))
		}
		for _, t := range *resp.JSON200 {
			if t.Id != nil && int64(*t.Id) == id {
				listed = true
				return resp.HTTPResponse, true, nil
			}
		}
		return resp.HTTPResponse, false, nil
	})
	return listed, err
}

// getTeamMember finds a member of a team by user name in GET /teams/{id}. It
// returns (nil, nil) when the team or the member does not exist.
func getTeamMember(ctx context.Context, c *client.ClientWithResponses, teamID int64, username string) (*client.ModelsTeamUser, error) {
	team, err := getTeam(ctx, c, teamID)
	if err != nil || team == nil || team.Members == nil {
		return nil, err
	}
	for i := range *team.Members {
		if m := &(*team.Members)[i]; deref(m.Username) == username {
			return m, nil
		}
	}
	return nil, nil
}
