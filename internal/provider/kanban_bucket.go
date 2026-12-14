package provider

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// kanbanBucketModel is the Terraform state of vikunja_kanban_bucket.
type kanbanBucketModel struct {
	ID        types.String  `tfsdk:"id"`
	ProjectID types.Int64   `tfsdk:"project_id"`
	ViewID    types.Int64   `tfsdk:"view_id"`
	BucketID  types.Int64   `tfsdk:"bucket_id"`
	Title     types.String  `tfsdk:"title"`
	Limit     types.Int64   `tfsdk:"limit"`
	Position  types.Float64 `tfsdk:"position"`
}

// fromAPI copies an API bucket into the model. The project and view ids come
// from the caller because they are part of the request path.
func (m *kanbanBucketModel) fromAPI(projectID, viewID int64, b *client.ModelsBucket) {
	bucketID := int64(0)
	if b.Id != nil {
		bucketID = int64(*b.Id)
	}
	limit := int64(0)
	if b.Limit != nil {
		limit = int64(*b.Limit)
	}
	m.ID = types.StringValue(idString(projectID, viewID, bucketID))
	m.ProjectID = types.Int64Value(projectID)
	m.ViewID = types.Int64Value(viewID)
	m.BucketID = types.Int64Value(bucketID)
	m.Title = types.StringValue(deref(b.Title))
	m.Limit = types.Int64Value(limit)
	m.Position = fromFloat32(b.Position)
}

// toAPI builds the request body. A null or unknown position is left out, so
// that Vikunja picks its default position on create.
func (m *kanbanBucketModel) toAPI() client.ModelsBucket {
	title := m.Title.ValueString()
	limit := int(m.Limit.ValueInt64())
	return client.ModelsBucket{
		Title:    &title,
		Limit:    &limit,
		Position: toFloat32(m.Position),
	}
}

// getBucket reads one bucket. Vikunja has no endpoint for a single bucket, so
// it lists the view's buckets (all of them, in one page) and picks the id.
// It returns (nil, nil) when the bucket, the view or the project is gone.
func getBucket(ctx context.Context, c *client.ClientWithResponses, projectID, viewID, bucketID int64) (*client.ModelsBucket, error) {
	resp, err := c.ListBucketsWithResponse(ctx, int(projectID), int(viewID))
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode() == http.StatusNotFound:
		return nil, nil
	case resp.StatusCode() != http.StatusOK || resp.JSON200 == nil:
		return nil, fmt.Errorf("listing buckets of view %d in project %d: %s", viewID, projectID, describeStatus(resp.StatusCode(), resp.Body))
	}
	for i := range *resp.JSON200 {
		b := &(*resp.JSON200)[i]
		if b.Id != nil && int64(*b.Id) == bucketID {
			return b, nil
		}
	}
	return nil, nil
}
