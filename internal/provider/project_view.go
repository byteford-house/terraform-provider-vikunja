package provider

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// projectViewModel is the Terraform state of vikunja_project_view.
type projectViewModel struct {
	ID              types.String  `tfsdk:"id"`
	ProjectID       types.Int64   `tfsdk:"project_id"`
	ViewID          types.Int64   `tfsdk:"view_id"`
	Title           types.String  `tfsdk:"title"`
	ViewKind        types.String  `tfsdk:"view_kind"`
	Filter          types.String  `tfsdk:"filter"`
	Position        types.Float64 `tfsdk:"position"`
	DefaultBucketID types.Int64   `tfsdk:"default_bucket_id"`
	DoneBucketID    types.Int64   `tfsdk:"done_bucket_id"`
	// DeleteDefaultBuckets is a setting of the configuration, not something
	// the API returns, so fromAPI leaves it alone. It is optional and not
	// computed: a state written before it existed (null) plans no change.
	DeleteDefaultBuckets types.Bool `tfsdk:"delete_default_buckets"`
}

// parseImportIDs splits an import id of n slash-separated positive numbers.
func parseImportIDs(id string, n int) ([]int64, error) {
	parts := strings.Split(id, "/")
	if len(parts) != n {
		return nil, fmt.Errorf("got %q", id)
	}
	ids := make([]int64, n)
	for i, p := range parts {
		v, err := strconv.ParseInt(p, 10, 64)
		if err != nil || v <= 0 {
			return nil, fmt.Errorf("got %q", id)
		}
		ids[i] = v
	}
	return ids, nil
}

// idString joins numeric ids into the Terraform id of a nested resource,
// which is also its import id.
func idString(ids ...int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, "/")
}

// fromFloat32 converts a position that the generated client decodes as
// float32 to the shortest float64 that prints the same, so that 1.1 stays
// 1.1 instead of 1.100000023841858.
func fromFloat32(f *float32) types.Float64 {
	if f == nil {
		return types.Float64Null()
	}
	v, _ := strconv.ParseFloat(strconv.FormatFloat(float64(*f), 'g', -1, 32), 64)
	return types.Float64Value(v)
}

// toFloat32 returns nil for a null or unknown position, so that Vikunja
// picks its default position.
func toFloat32(v types.Float64) *float32 {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	f := float32(v.ValueFloat64())
	return &f
}

// intOrNull maps Vikunja's 0 ("none") to null.
func intOrNull(i *int) types.Int64 {
	if i == nil || *i == 0 {
		return types.Int64Null()
	}
	return types.Int64Value(int64(*i))
}

// fromAPI copies an API view into the model. The project id comes from the
// caller because it is part of the request path.
func (m *projectViewModel) fromAPI(projectID int64, v *client.ModelsProjectView) {
	viewID := int64(0)
	if v.Id != nil {
		viewID = int64(*v.Id)
	}
	m.ID = types.StringValue(idString(projectID, viewID))
	m.ProjectID = types.Int64Value(projectID)
	m.ViewID = types.Int64Value(viewID)
	m.Title = types.StringValue(deref(v.Title))
	kind := ""
	if v.ViewKind != nil {
		kind = string(*v.ViewKind)
	}
	m.ViewKind = types.StringValue(kind)
	filter := ""
	if v.Filter != nil {
		filter = deref(v.Filter.Filter)
	}
	m.Filter = types.StringValue(filter)
	m.Position = fromFloat32(v.Position)
	m.DefaultBucketID = intOrNull(v.DefaultBucketId)
	m.DoneBucketID = intOrNull(v.DoneBucketId)
}

// toAPI builds the request body. Only the filter query is managed: an empty
// one is sent as no filter.
//
// The bucket ids are sent back as they are in the state. Vikunja's update
// stores whatever it receives, so leaving them out would reset the view's
// default and done buckets to none.
func (m *projectViewModel) toAPI() client.ModelsProjectView {
	title := m.Title.ValueString()
	kind := client.ModelsProjectViewViewKind(m.ViewKind.ValueString())
	body := client.ModelsProjectView{
		Title:    &title,
		ViewKind: &kind,
		Position: toFloat32(m.Position),
	}
	if f := m.Filter.ValueString(); f != "" {
		body.Filter = &client.ModelsTaskCollection{Filter: &f}
	}
	if !m.DefaultBucketID.IsNull() && !m.DefaultBucketID.IsUnknown() {
		id := int(m.DefaultBucketID.ValueInt64())
		body.DefaultBucketId = &id
	}
	if !m.DoneBucketID.IsNull() && !m.DoneBucketID.IsUnknown() {
		id := int(m.DoneBucketID.ValueInt64())
		body.DoneBucketId = &id
	}
	return body
}

// deleteProjectViews deletes every view of a project. It is only meant for a
// project that was created a moment ago, whose views are the four Vikunja
// creates for every project. A view that is already gone is not an error.
func deleteProjectViews(ctx context.Context, c *client.ClientWithResponses, projectID int64) error {
	list, err := c.ListProjectViewsWithResponse(ctx, int(projectID))
	if err != nil {
		return err
	}
	if list.StatusCode() != http.StatusOK || list.JSON200 == nil {
		return fmt.Errorf("listing the views of project %d: %s", projectID, describeStatus(list.StatusCode(), list.Body))
	}
	for _, v := range *list.JSON200 {
		if v.Id == nil {
			continue
		}
		out, err := c.DeleteProjectViewWithResponse(ctx, int(projectID), *v.Id)
		if err != nil {
			return err
		}
		if out.StatusCode() != http.StatusOK && out.StatusCode() != http.StatusNotFound {
			return fmt.Errorf("deleting view %d of project %d: %s", *v.Id, projectID, describeStatus(out.StatusCode(), out.Body))
		}
	}
	return nil
}

// getProjectView reads one view. It returns (nil, nil) when the view or its
// project does not exist.
func getProjectView(ctx context.Context, c *client.ClientWithResponses, projectID, viewID int64) (*client.ModelsProjectView, error) {
	resp, err := c.GetProjectViewWithResponse(ctx, int(projectID), int(viewID))
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode() == http.StatusNotFound:
		return nil, nil
	case resp.StatusCode() != http.StatusOK || resp.JSON200 == nil:
		return nil, fmt.Errorf("reading view %d of project %d: %s", viewID, projectID, describeStatus(resp.StatusCode(), resp.Body))
	}
	return resp.JSON200, nil
}
