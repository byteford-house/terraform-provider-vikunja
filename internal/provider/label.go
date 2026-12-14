package provider

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// labelModel is the Terraform state of vikunja_label.
type labelModel struct {
	ID          types.Int64  `tfsdk:"id"`
	Title       types.String `tfsdk:"title"`
	Description types.String `tfsdk:"description"`
	HexColor    types.String `tfsdk:"hex_color"`
}

// fromAPI copies an API label into the model. Vikunja answers empty strings
// for unset values.
func (m *labelModel) fromAPI(l *client.ModelsLabel) {
	m.ID = types.Int64Null()
	if l.Id != nil {
		m.ID = types.Int64Value(int64(*l.Id))
	}
	m.Title = types.StringValue(deref(l.Title))
	m.Description = types.StringValue(deref(l.Description))
	m.HexColor = types.StringValue(deref(l.HexColor))
}

func (m *labelModel) toAPI() client.ModelsLabel {
	title, description, hexColor := m.Title.ValueString(), m.Description.ValueString(), m.HexColor.ValueString()
	return client.ModelsLabel{Title: &title, Description: &description, HexColor: &hexColor}
}

// getLabel reads a label. It returns (nil, nil) when the label does not exist.
// Vikunja v2.8.0 answers 403 ("You don't have the permission to see this") for
// a label id that does not exist, not 404 (seen in the acceptance test after a
// destroy), and also for a label the credential may not see. A 403 is settled
// by looking for the id in GET /labels (the user's own labels): a label that is
// not listed is gone as far as this provider can tell, a listed one is a real
// permission error. A failing list stays an error, so a bad credential never
// drops the resource from the state.
func getLabel(ctx context.Context, c *client.ClientWithResponses, id int64) (*client.ModelsLabel, error) {
	resp, err := c.GetLabelWithResponse(ctx, int(id))
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode() == http.StatusOK && resp.JSON200 != nil:
		return resp.JSON200, nil
	case resp.StatusCode() == http.StatusNotFound:
		return nil, nil
	case resp.StatusCode() == http.StatusForbidden:
		listed, err := labelIsListed(ctx, c, id)
		if err != nil {
			return nil, err
		}
		if listed {
			return nil, fmt.Errorf("reading label %d: %s", id, describeStatus(resp.StatusCode(), resp.Body))
		}
		return nil, nil
	}
	return nil, fmt.Errorf("reading label %d: %s", id, describeStatus(resp.StatusCode(), resp.Body))
}

// labelIsListed reports whether GET /labels lists the label.
func labelIsListed(ctx context.Context, c *client.ClientWithResponses, id int64) (bool, error) {
	listed := false
	perPage := listPageSize
	err := eachPage(func(page int) (*http.Response, bool, error) {
		resp, err := c.ListLabelsWithResponse(ctx, &client.ListLabelsParams{Page: &page, PerPage: &perPage})
		if err != nil {
			return nil, false, err
		}
		if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
			return nil, false, fmt.Errorf("listing labels: %s", describeStatus(resp.StatusCode(), resp.Body))
		}
		for _, l := range *resp.JSON200 {
			if l.Id != nil && int64(*l.Id) == id {
				listed = true
				return resp.HTTPResponse, true, nil
			}
		}
		return resp.HTTPResponse, false, nil
	})
	return listed, err
}
