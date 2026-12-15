package provider

import (
	"context"
	"fmt"
	"net/http"
	"sync"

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
	// IsDefaultBucket and IsDoneBucket are settings of the configuration, not
	// something the bucket API returns: they live on the view
	// (default_bucket_id, done_bucket_id). fromAPI leaves them alone. They are
	// optional and not computed, so a state written before they existed
	// (null) and an unset configuration plan no change.
	IsDefaultBucket types.Bool `tfsdk:"is_default_bucket"`
	IsDoneBucket    types.Bool `tfsdk:"is_done_bucket"`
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

// viewMu serialises the read-modify-write of a view's bucket ids. Terraform
// applies independent buckets of one view in parallel, and each marker is a
// GET of the whole view followed by an update of it: without the lock the
// second update would put back the id that the first one just set. The
// provider is one process per Terraform run, so one lock is enough.
var viewMu sync.Mutex

// deleteBucketsLocked is deleteBuckets under viewMu, so that it never runs
// between the read and the write of a setViewMarkers call. It takes no lock
// when there is nothing to delete.
func deleteBucketsLocked(ctx context.Context, c *client.ClientWithResponses, projectID, viewID int64, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	viewMu.Lock()
	defer viewMu.Unlock()
	return deleteBuckets(ctx, c, projectID, viewID, ids)
}

// markerWords names the markers that are set, for error messages.
func (m *kanbanBucketModel) markerWords() string {
	switch {
	case m.IsDefaultBucket.ValueBool() && m.IsDoneBucket.ValueBool():
		return "default and done bucket"
	case m.IsDefaultBucket.ValueBool():
		return "default bucket"
	default:
		return "done bucket"
	}
}

// setViewMarkers makes the bucket the default and/or the done bucket of its
// view. It does nothing when neither is wanted, and no update when the view
// already points at the bucket. The update is the view as Vikunja returned
// it with only the bucket ids changed: Vikunja's update replaces the filter
// and the bucket configuration with what it is sent, so a partial body would
// reset them.
func setViewMarkers(ctx context.Context, c *client.ClientWithResponses, projectID, viewID, bucketID int64, setDefault, setDone bool) error {
	if !setDefault && !setDone {
		return nil
	}
	viewMu.Lock()
	defer viewMu.Unlock()

	v, err := getProjectView(ctx, c, projectID, viewID)
	if err != nil {
		return err
	}
	if v == nil {
		return fmt.Errorf("view %d of project %d does not exist", viewID, projectID)
	}
	id := int(bucketID)
	changed := false
	if setDefault && (v.DefaultBucketId == nil || *v.DefaultBucketId != id) {
		v.DefaultBucketId, changed = &id, true
	}
	if setDone && (v.DoneBucketId == nil || *v.DoneBucketId != id) {
		v.DoneBucketId, changed = &id, true
	}
	if !changed {
		return nil
	}
	out, err := c.UpdateProjectViewWithResponse(ctx, int(projectID), int(viewID), *v)
	if err != nil {
		return err
	}
	if out.StatusCode() != http.StatusOK {
		return fmt.Errorf("updating view %d of project %d: %s", viewID, projectID, describeStatus(out.StatusCode(), out.Body))
	}
	return nil
}

// dropStaleMarkers reads the view of a bucket whose state says it is the
// default or done bucket, and sets the flag to false when the view points at
// another bucket now (changed in the web UI, or moved by another bucket
// resource), so that the next plan shows the difference. A flag that is null
// or false is not managed and costs no request.
func (m *kanbanBucketModel) dropStaleMarkers(ctx context.Context, c *client.ClientWithResponses) error {
	if !m.IsDefaultBucket.ValueBool() && !m.IsDoneBucket.ValueBool() {
		return nil
	}
	v, err := getProjectView(ctx, c, m.ProjectID.ValueInt64(), m.ViewID.ValueInt64())
	if err != nil {
		return err
	}
	// A view that is gone has no marker (and the bucket is gone with it).
	var defaultID, doneID *int
	if v != nil {
		defaultID, doneID = v.DefaultBucketId, v.DoneBucketId
	}
	points := func(id *int) bool { return id != nil && int64(*id) == m.BucketID.ValueInt64() }
	if m.IsDefaultBucket.ValueBool() && !points(defaultID) {
		m.IsDefaultBucket = types.BoolValue(false)
	}
	if m.IsDoneBucket.ValueBool() && !points(doneID) {
		m.IsDoneBucket = types.BoolValue(false)
	}
	return nil
}
