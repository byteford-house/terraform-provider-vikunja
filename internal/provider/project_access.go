package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// The helpers of vikunja_project_user_share and vikunja_project_team_share:
// both give a user or a team a permission on a project, and Vikunja lists
// who has access with GET /projects/{id}/users and /projects/{id}/teams.

// sharePermissionAttribute is the `permission` argument of both resources:
// 0 = read only, 1 = read and write, 2 = admin, changed in place.
func sharePermissionAttribute(who string) schema.Int64Attribute {
	return schema.Int64Attribute{
		Description: "Permission of the " + who + " on the project: 0 = read only (default), 1 = read and write, 2 = admin. Can be changed in place.",
		Optional:    true,
		Computed:    true,
		Default:     int64default.StaticInt64(0),
		Validators:  []validator.Int64{int64validator.Between(0, 2)},
	}
}

// permissionOf returns the permission of an API answer, or fallback when the
// answer has none.
func permissionOf(p *client.ModelsPermission, fallback int64) int64 {
	if p == nil {
		return fallback
	}
	return int64(*p)
}

// findProjectUser looks a user up in the list of the users a project is shared
// with. It returns (nil, nil) when the user is not in the list or when the
// project does not exist (Vikunja answers 404 for it). The user name is
// compared without regard to case, so that a differently spelled name in the
// configuration does not make a share disappear from the state.
func findProjectUser(ctx context.Context, c *client.ClientWithResponses, projectID int64, username string) (*client.ModelsUserWithPermission, error) {
	var found *client.ModelsUserWithPermission
	perPage := listPageSize
	err := eachPage(func(page int) (*http.Response, bool, error) {
		resp, err := c.ListProjectUsersWithResponse(ctx, int(projectID), &client.ListProjectUsersParams{Page: &page, PerPage: &perPage})
		if err != nil {
			return nil, false, err
		}
		if resp.StatusCode() == http.StatusNotFound {
			return resp.HTTPResponse, true, nil
		}
		if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
			return nil, false, fmt.Errorf("listing the users of project %d: %s", projectID, describeStatus(resp.StatusCode(), resp.Body))
		}
		for i := range *resp.JSON200 {
			if u := &(*resp.JSON200)[i]; strings.EqualFold(deref(u.Username), username) {
				found = u
				return resp.HTTPResponse, true, nil
			}
		}
		return resp.HTTPResponse, false, nil
	})
	return found, err
}

// findProjectTeam looks a team up in the list of the teams a project is shared
// with. It returns (nil, nil) when the team is not in the list or when the
// project does not exist.
func findProjectTeam(ctx context.Context, c *client.ClientWithResponses, projectID, teamID int64) (*client.ModelsTeamWithPermission, error) {
	var found *client.ModelsTeamWithPermission
	perPage := listPageSize
	err := eachPage(func(page int) (*http.Response, bool, error) {
		resp, err := c.ListProjectTeamsWithResponse(ctx, int(projectID), &client.ListProjectTeamsParams{Page: &page, PerPage: &perPage})
		if err != nil {
			return nil, false, err
		}
		if resp.StatusCode() == http.StatusNotFound {
			return resp.HTTPResponse, true, nil
		}
		if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
			return nil, false, fmt.Errorf("listing the teams of project %d: %s", projectID, describeStatus(resp.StatusCode(), resp.Body))
		}
		for i := range *resp.JSON200 {
			if t := &(*resp.JSON200)[i]; t.Id != nil && int64(*t.Id) == teamID {
				found = t
				return resp.HTTPResponse, true, nil
			}
		}
		return resp.HTTPResponse, false, nil
	})
	return found, err
}
