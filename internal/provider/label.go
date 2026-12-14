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
// destroy), and also for another user's label. Both are "not ours": the
// resource leaves the state instead of failing the refresh.
func getLabel(ctx context.Context, c *client.ClientWithResponses, id int64) (*client.ModelsLabel, error) {
	resp, err := c.GetLabelWithResponse(ctx, int(id))
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode() == http.StatusNotFound, resp.StatusCode() == http.StatusForbidden:
		return nil, nil
	case resp.StatusCode() != http.StatusOK || resp.JSON200 == nil:
		return nil, fmt.Errorf("reading label %d: %s", id, describeStatus(resp.StatusCode(), resp.Body))
	}
	return resp.JSON200, nil
}
