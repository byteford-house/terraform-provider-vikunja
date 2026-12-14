package provider

import (
	"context"
	"fmt"
	"net/http"
	"sync"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// Vikunja gives every kanban view three buckets (To-Do, Doing, Done) and
// refuses to delete the last bucket of a view (HTTP 412). The buckets that
// Terraform declares are separate resources that are created after the view,
// so the view resource cannot delete the defaults when it is created: the
// view would be left with no bucket at all.
//
// The mechanism: vikunja_project_view with delete_default_buckets = true
// notes the ids of the buckets that exist right after it created the view,
// and the first vikunja_kanban_bucket created in that view deletes them once
// its own bucket exists. That happens in the same terraform apply, because
// Terraform runs the view and its buckets in one provider process and the
// bucket depends on the view (view_id). The notes live in memory only: a
// view that was created by an earlier run keeps its defaults.

// pendingKey names a view of one configured provider; the client is part of
// the key so that two provider configurations never share notes.
type pendingKey struct {
	client    *client.ClientWithResponses
	projectID int64
	viewID    int64
}

// pendingDefaultBuckets maps a pendingKey to the []int64 ids of default
// buckets that wait for the first declared bucket.
var pendingDefaultBuckets sync.Map

// rememberDefaultBuckets notes bucket ids to delete once a declared bucket of
// the view exists. An empty list notes nothing.
func rememberDefaultBuckets(c *client.ClientWithResponses, projectID, viewID int64, ids []int64) {
	if len(ids) > 0 {
		pendingDefaultBuckets.Store(pendingKey{c, projectID, viewID}, ids)
	}
}

// takeDefaultBuckets returns the noted ids of a view and forgets them, so
// that of several buckets created at the same time only one deletes them.
func takeDefaultBuckets(c *client.ClientWithResponses, projectID, viewID int64) []int64 {
	v, ok := pendingDefaultBuckets.LoadAndDelete(pendingKey{c, projectID, viewID})
	if !ok {
		return nil
	}
	return v.([]int64)
}

// listBucketIDs returns the ids of all buckets of a view.
func listBucketIDs(ctx context.Context, c *client.ClientWithResponses, projectID, viewID int64) ([]int64, error) {
	resp, err := c.ListBucketsWithResponse(ctx, int(projectID), int(viewID))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return nil, fmt.Errorf("listing buckets of view %d in project %d: %s", viewID, projectID, describeStatus(resp.StatusCode(), resp.Body))
	}
	var ids []int64
	for _, b := range *resp.JSON200 {
		if b.Id != nil {
			ids = append(ids, int64(*b.Id))
		}
	}
	return ids, nil
}

// deleteBuckets deletes buckets in order and returns the ids it did not get
// to (the failed one first) together with the error. A bucket that is
// already gone is not an error.
func deleteBuckets(ctx context.Context, c *client.ClientWithResponses, projectID, viewID int64, ids []int64) ([]int64, error) {
	for i, id := range ids {
		out, err := c.DeleteBucketWithResponse(ctx, int(projectID), int(viewID), int(id))
		if err != nil {
			return ids[i:], err
		}
		if out.StatusCode() != http.StatusOK && out.StatusCode() != http.StatusNotFound {
			return ids[i:], fmt.Errorf("deleting bucket %d of view %d in project %d: %s", id, viewID, projectID, describeStatus(out.StatusCode(), out.Body))
		}
	}
	return nil, nil
}
