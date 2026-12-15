package provider

import (
	"context"
	"fmt"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Acceptance tests for is_default_bucket / is_done_bucket of
// vikunja_kanban_bucket. Each step that checks the view reads it from the API
// (the source of truth); the step after it repeats the configuration, which
// makes Terraform refresh the vikunja_project_view and so lets the test check
// the view's attributes in state too. A step must also end with an empty plan,
// which the testing framework checks itself.

// testAccMarkersConfig is a kanban view with two extra buckets. review and
// blocked take the markers they are given ("" leaves a marker unset).
func testAccMarkersConfig(reviewMarkers, blockedMarkers string) string {
	return fmt.Sprintf(`
resource "vikunja_project" "test" {
  title = "tfacc bucket markers"
}

resource "vikunja_project_view" "board" {
  project_id = vikunja_project.test.id
  title      = "tfacc board"
  view_kind  = "kanban"
}

resource "vikunja_kanban_bucket" "review" {
  project_id = vikunja_project.test.id
  view_id    = vikunja_project_view.board.view_id
  title      = "Review"
%s}

resource "vikunja_kanban_bucket" "blocked" {
  project_id = vikunja_project.test.id
  view_id    = vikunja_project_view.board.view_id
  title      = "Blocked"
%s}
`, reviewMarkers, blockedMarkers)
}

const (
	markDefault = "  is_default_bucket = true\n"
	markDone    = "  is_done_bucket    = true\n"
)

func TestAccKanbanBucketMarkers(t *testing.T) {
	reviewDefaultBlockedDone := testAccMarkersConfig(markDefault, markDone)
	blockedDefaultReviewDone := testAccMarkersConfig(markDone, markDefault)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBucketsDestroyed,
		Steps: []resource.TestStep{
			{
				// One bucket is the default bucket, the other the done bucket.
				Config: reviewDefaultBlockedDone,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_kanban_bucket.review", "is_default_bucket", "true"),
					resource.TestCheckResourceAttr("vikunja_kanban_bucket.blocked", "is_done_bucket", "true"),
					testAccCheckViewBuckets("vikunja_project_view.board", "vikunja_kanban_bucket.review", "vikunja_kanban_bucket.blocked"),
				),
			},
			{
				// A refresh brings the view's attributes in state up to date;
				// the plan stays empty.
				Config: reviewDefaultBlockedDone,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("vikunja_project_view.board", "default_bucket_id", "vikunja_kanban_bucket.review", "bucket_id"),
					resource.TestCheckResourceAttrPair("vikunja_project_view.board", "done_bucket_id", "vikunja_kanban_bucket.blocked", "bucket_id"),
				),
			},
			{
				Config:   reviewDefaultBlockedDone,
				PlanOnly: true,
			},
			{
				// Move both markers to the other bucket.
				Config: blockedDefaultReviewDone,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_kanban_bucket.blocked", "is_default_bucket", "true"),
					resource.TestCheckResourceAttr("vikunja_kanban_bucket.review", "is_done_bucket", "true"),
					testAccCheckViewBuckets("vikunja_project_view.board", "vikunja_kanban_bucket.blocked", "vikunja_kanban_bucket.review"),
				),
			},
			{
				Config: blockedDefaultReviewDone,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("vikunja_project_view.board", "default_bucket_id", "vikunja_kanban_bucket.blocked", "bucket_id"),
					resource.TestCheckResourceAttrPair("vikunja_project_view.board", "done_bucket_id", "vikunja_kanban_bucket.review", "bucket_id"),
				),
			},
			{
				Config:   blockedDefaultReviewDone,
				PlanOnly: true,
			},
			{
				// Dropping the markers from the configuration does not touch
				// the view: it keeps pointing at the buckets.
				Config: testAccMarkersConfig("", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("vikunja_kanban_bucket.blocked", "is_default_bucket"),
					testAccCheckViewBuckets("vikunja_project_view.board", "vikunja_kanban_bucket.blocked", "vikunja_kanban_bucket.review"),
				),
			},
			{
				Config:   testAccMarkersConfig("", ""),
				PlanOnly: true,
			},
		},
	})
}

// With the markers unset the view keeps what Vikunja gave it: To-Do is the
// default bucket and Done the done bucket. The existing bucket tests cover the
// rest (no diff, import of state without the attributes).
func TestAccKanbanBucketMarkersUnsetKeepsVikunjasDefaults(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBucketsDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccMarkersConfig("", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("vikunja_kanban_bucket.review", "is_default_bucket"),
					resource.TestCheckNoResourceAttr("vikunja_kanban_bucket.review", "is_done_bucket"),
					testAccCheckViewBucketTitles("vikunja_project_view.board", "To-Do", "Done"),
				),
			},
			{
				Config:   testAccMarkersConfig("", ""),
				PlanOnly: true,
			},
		},
	})
}

// Removing the marked bucket from the configuration deletes it; Vikunja then
// resets the view's setting. The apply and the plan after it succeed and the
// view no longer points at the deleted bucket.
func TestAccKanbanBucketMarkersDeleteMarkedBucket(t *testing.T) {
	var defaultID, doneID string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBucketsDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccMarkersConfig(markDefault, markDone),
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCapture(&defaultID, "vikunja_kanban_bucket.review", "bucket_id"),
					testAccCapture(&doneID, "vikunja_kanban_bucket.blocked", "bucket_id"),
					testAccCheckViewBuckets("vikunja_project_view.board", "vikunja_kanban_bucket.review", "vikunja_kanban_bucket.blocked"),
				),
			},
			{
				// Both buckets leave the configuration.
				Config: `
resource "vikunja_project" "test" {
  title = "tfacc bucket markers"
}

resource "vikunja_project_view" "board" {
  project_id = vikunja_project.test.id
  title      = "tfacc board"
  view_kind  = "kanban"
}
`,
				Check: testAccCheckViewPointsAwayFrom("vikunja_project_view.board", &defaultID, &doneID),
			},
			{
				Config: `
resource "vikunja_project" "test" {
  title = "tfacc bucket markers"
}

resource "vikunja_project_view" "board" {
  project_id = vikunja_project.test.id
  title      = "tfacc board"
  view_kind  = "kanban"
}
`,
				PlanOnly: true,
			},
		},
	})
}

// The combination the board configuration uses: delete_default_buckets on the
// view, and the markers on the declared buckets. The default buckets are
// deleted by the first bucket that is created, before the markers are set
// (Vikunja resets a setting that points at a deleted bucket), so the view ends
// up with exactly the declared buckets and the markers on them.
func testAccMarkersDeleteDefaultsConfig(buckets string) string {
	return `
resource "vikunja_project" "test" {
  title = "tfacc markers and defaults"
}

resource "vikunja_project_view" "board" {
  project_id             = vikunja_project.test.id
  title                  = "tfacc board"
  view_kind              = "kanban"
  delete_default_buckets = true
}
` + buckets
}

const testAccMarkersDeleteDefaultsTwoBuckets = `
resource "vikunja_kanban_bucket" "review" {
  project_id        = vikunja_project.test.id
  view_id           = vikunja_project_view.board.view_id
  title             = "Review"
  is_default_bucket = true
}

resource "vikunja_kanban_bucket" "blocked" {
  project_id     = vikunja_project.test.id
  view_id        = vikunja_project_view.board.view_id
  title          = "Blocked"
  is_done_bucket = true
}
`

const testAccMarkersDeleteDefaultsOneBucket = `
resource "vikunja_kanban_bucket" "only" {
  project_id        = vikunja_project.test.id
  view_id           = vikunja_project_view.board.view_id
  title             = "Only"
  is_default_bucket = true
  is_done_bucket    = true
}
`

func TestAccKanbanBucketMarkersWithDeleteDefaultBuckets(t *testing.T) {
	cfg := testAccMarkersDeleteDefaultsConfig(testAccMarkersDeleteDefaultsTwoBuckets)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBucketsDestroyed,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckBucketTitles("vikunja_project_view.board", "Review", "Blocked"),
					testAccCheckViewBuckets("vikunja_project_view.board", "vikunja_kanban_bucket.review", "vikunja_kanban_bucket.blocked"),
				),
			},
			{
				// A refresh brings the view's attributes in state up to date.
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("vikunja_project_view.board", "default_bucket_id", "vikunja_kanban_bucket.review", "bucket_id"),
					resource.TestCheckResourceAttrPair("vikunja_project_view.board", "done_bucket_id", "vikunja_kanban_bucket.blocked", "bucket_id"),
				),
			},
			{
				Config:   cfg,
				PlanOnly: true,
			},
		},
	})
}

// One declared bucket that is both the default and the done bucket.
func TestAccKanbanBucketMarkersWithDeleteDefaultBucketsOneBucket(t *testing.T) {
	cfg := testAccMarkersDeleteDefaultsConfig(testAccMarkersDeleteDefaultsOneBucket)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBucketsDestroyed,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckBucketTitles("vikunja_project_view.board", "Only"),
					testAccCheckViewBuckets("vikunja_project_view.board", "vikunja_kanban_bucket.only", "vikunja_kanban_bucket.only"),
				),
			},
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("vikunja_project_view.board", "default_bucket_id", "vikunja_kanban_bucket.only", "bucket_id"),
					resource.TestCheckResourceAttrPair("vikunja_project_view.board", "done_bucket_id", "vikunja_kanban_bucket.only", "bucket_id"),
				),
			},
			{
				Config:   cfg,
				PlanOnly: true,
			},
		},
	})
}

// testAccViewFromState reads the view of a vikunja_project_view resource from
// the API.
func testAccViewFromState(s *terraform.State, viewResource string) (*projectViewModel, error) {
	rs, ok := s.RootModule().Resources[viewResource]
	if !ok {
		return nil, fmt.Errorf("%s not in the state", viewResource)
	}
	projectID, err := strconv.ParseInt(rs.Primary.Attributes["project_id"], 10, 64)
	if err != nil {
		return nil, err
	}
	viewID, err := strconv.ParseInt(rs.Primary.Attributes["view_id"], 10, 64)
	if err != nil {
		return nil, err
	}
	c, err := testAccClient()
	if err != nil {
		return nil, err
	}
	v, err := getProjectView(context.Background(), c, projectID, viewID)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, fmt.Errorf("view %d of project %d does not exist", viewID, projectID)
	}
	m := &projectViewModel{}
	m.fromAPI(projectID, v)
	return m, nil
}

// testAccCheckViewBuckets passes when the view, read from the API, has the
// bucket of defaultResource as default bucket and the bucket of doneResource
// as done bucket.
func testAccCheckViewBuckets(viewResource, defaultResource, doneResource string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		v, err := testAccViewFromState(s, viewResource)
		if err != nil {
			return err
		}
		for _, c := range []struct {
			what, resource string
			got            int64
			isNull         bool
		}{
			{"default_bucket_id", defaultResource, v.DefaultBucketID.ValueInt64(), v.DefaultBucketID.IsNull()},
			{"done_bucket_id", doneResource, v.DoneBucketID.ValueInt64(), v.DoneBucketID.IsNull()},
		} {
			rs, ok := s.RootModule().Resources[c.resource]
			if !ok {
				return fmt.Errorf("%s not in the state", c.resource)
			}
			want, err := strconv.ParseInt(rs.Primary.Attributes["bucket_id"], 10, 64)
			if err != nil {
				return err
			}
			if c.isNull || c.got != want {
				return fmt.Errorf("the view's %s is %d (null: %v), want %d (%s)", c.what, c.got, c.isNull, want, c.resource)
			}
		}
		return nil
	}
}

// testAccCheckViewBucketTitles passes when the view's default and done bucket
// have the given titles.
func testAccCheckViewBucketTitles(viewResource, defaultTitle, doneTitle string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		v, err := testAccViewFromState(s, viewResource)
		if err != nil {
			return err
		}
		c, err := testAccClient()
		if err != nil {
			return err
		}
		for _, want := range []struct {
			what, title string
			id          int64
		}{
			{"default_bucket_id", defaultTitle, v.DefaultBucketID.ValueInt64()},
			{"done_bucket_id", doneTitle, v.DoneBucketID.ValueInt64()},
		} {
			b, err := getBucket(context.Background(), c, v.ProjectID.ValueInt64(), v.ViewID.ValueInt64(), want.id)
			if err != nil {
				return err
			}
			if b == nil || b.Title == nil || *b.Title != want.title {
				return fmt.Errorf("the view's %s is bucket %d, want the bucket titled %q", want.what, want.id, want.title)
			}
		}
		return nil
	}
}

// testAccCheckViewPointsAwayFrom passes when neither the default nor the done
// bucket of the view is one of the given (deleted) bucket ids.
func testAccCheckViewPointsAwayFrom(viewResource string, deleted ...*string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		v, err := testAccViewFromState(s, viewResource)
		if err != nil {
			return err
		}
		for _, d := range deleted {
			if id := strconv.FormatInt(v.DefaultBucketID.ValueInt64(), 10); id == *d {
				return fmt.Errorf("the view's default_bucket_id is still the deleted bucket %s", *d)
			}
			if id := strconv.FormatInt(v.DoneBucketID.ValueInt64(), 10); id == *d {
				return fmt.Errorf("the view's done_bucket_id is still the deleted bucket %s", *d)
			}
		}
		return nil
	}
}
