package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// licenceHint explains the one answer Vikunja gives when the admin API is not
// available: without a Pro licence (feature admin_panel), or when the user the
// provider logs in as is not an instance admin, every /admin/* route is 404.
const licenceHint = "the /admin/users endpoints need a Vikunja Pro licence with the admin_panel feature and an instance admin as the provider's user; without them Vikunja answers 404 (https://vikunja.io/docs/pro)"

// userModel is the Terraform state of a Vikunja user. The password is never
// returned by the API, so it only ever comes from the configuration.
type userModel struct {
	ID       types.Int64  `tfsdk:"id"`
	Username types.String `tfsdk:"username"`
	Email    types.String `tfsdk:"email"`
	Password types.String `tfsdk:"password"`
	Name     types.String `tfsdk:"name"`
	IsAdmin  types.Bool   `tfsdk:"is_admin"`
	Disabled types.Bool   `tfsdk:"disabled"`
}

// fromAPI copies what GET /admin/users returns. The password stays as it is.
// "disabled" is true only for the status Vikunja calls disabled; a user who
// is locked or waits for an email confirmation counts as not disabled.
func (m *userModel) fromAPI(u *client.SharedAdminUser) {
	m.ID = types.Int64Null()
	if u.Id != nil {
		m.ID = types.Int64Value(int64(*u.Id))
	}
	m.Username = types.StringValue(deref(u.Username))
	m.Email = types.StringValue(deref(u.Email))
	m.Name = types.StringValue(deref(u.Name))
	m.IsAdmin = types.BoolValue(u.IsAdmin != nil && *u.IsAdmin)
	m.Disabled = types.BoolValue(u.Status != nil && *u.Status == client.StatusDisabled)
}

// adminUsersFailure describes an unexpected answer of an /admin/users route.
// A 404 gets the licence hint; the password is scrubbed from what the server
// said.
func adminUsersFailure(status int, body []byte, password string) string {
	if status == http.StatusNotFound {
		return "HTTP 404: " + licenceHint
	}
	return scrub(describeStatus(status, body), password)
}

// getAdminUser finds a user by id in GET /admin/users (Vikunja has no
// single-user endpoint there). It returns (nil, nil) when no page lists it.
// A 404 on the list is not "gone": it is the missing licence.
func getAdminUser(ctx context.Context, c *client.ClientWithResponses, id int64) (*client.SharedAdminUser, error) {
	perPage := listPageSize
	for page := 1; page <= maxPages; page++ {
		resp, err := c.ListAdminUsersWithResponse(ctx, &client.ListAdminUsersParams{Page: &page, PerPage: &perPage})
		if err != nil {
			return nil, errors.New(scrub(err.Error()))
		}
		if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
			return nil, fmt.Errorf("listing users: %s", adminUsersFailure(resp.StatusCode(), resp.Body, ""))
		}
		for i := range *resp.JSON200 {
			if u := &(*resp.JSON200)[i]; u.Id != nil && int64(*u.Id) == id {
				return u, nil
			}
		}
		if lastPage(resp.HTTPResponse, page, len(*resp.JSON200)) {
			return nil, nil
		}
	}
	return nil, nil
}
