package provider

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Acceptance tests of delete_default_buckets (vikunja_project_view), next to
// project_view_acc_test.go. The unit tests in default_views_buckets_test.go
// cover the same behaviour against a fake.

// testAccCheckViewTitles passes when the project of the given resource has
// exactly the views with these titles (in any order), no more, no fewer.
func testAccCheckViewTitles(projectResource string, want ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[projectResource]
		if !ok {
			return fmt.Errorf("%s not in the state", projectResource)
		}
		id, err := strconv.Atoi(rs.Primary.ID)
		if err != nil {
			return err
		}
		c, err := testAccClient()
		if err != nil {
			return err
		}
		out, err := c.ListProjectViewsWithResponse(context.Background(), id)
		if err != nil {
			return err
		}
		if out.JSON200 == nil {
			return fmt.Errorf("listing views: %s", describeStatus(out.StatusCode(), out.Body))
		}
		var got []string
		for _, v := range *out.JSON200 {
			got = append(got, deref(v.Title))
		}
		return sameTitles(fmt.Sprintf("project %d views", id), got, want)
	}
}

// testAccCheckBucketTitles passes when the kanban view of the given
// vikunja_project_view has exactly the buckets with these titles.
func testAccCheckBucketTitles(viewResource string, want ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[viewResource]
		if !ok {
			return fmt.Errorf("%s not in the state", viewResource)
		}
		projectID, err := strconv.Atoi(rs.Primary.Attributes["project_id"])
		if err != nil {
			return err
		}
		viewID, err := strconv.Atoi(rs.Primary.Attributes["view_id"])
		if err != nil {
			return err
		}
		c, err := testAccClient()
		if err != nil {
			return err
		}
		out, err := c.ListBucketsWithResponse(context.Background(), projectID, viewID)
		if err != nil {
			return err
		}
		if out.JSON200 == nil {
			return fmt.Errorf("listing buckets: %s", describeStatus(out.StatusCode(), out.Body))
		}
		var got []string
		for _, b := range *out.JSON200 {
			got = append(got, deref(b.Title))
		}
		return sameTitles(fmt.Sprintf("view %d buckets", viewID), got, want)
	}
}

func sameTitles(what string, got, want []string) error {
	g, w := append([]string{}, got...), append([]string{}, want...)
	sort.Strings(g)
	sort.Strings(w)
	if strings.Join(g, "\x00") != strings.Join(w, "\x00") {
		return fmt.Errorf("%s = %q, want %q", what, got, want)
	}
	return nil
}

// A kanban view with delete_default_buckets = true and two declared buckets
// has exactly those two buckets after one apply (no To-Do, Doing or Done),
// and the second plan is empty.
const testAccProjectViewDeleteDefaultBucketsConfig = `
resource "vikunja_project" "test" {
  title = "tfacc default buckets"
}

resource "vikunja_project_view" "board" {
  project_id             = vikunja_project.test.id
  title                  = "tfacc board"
  view_kind              = "kanban"
  delete_default_buckets = true
}

resource "vikunja_kanban_bucket" "review" {
  project_id = vikunja_project.test.id
  view_id    = vikunja_project_view.board.view_id
  title      = "Review"
}

resource "vikunja_kanban_bucket" "blocked" {
  project_id = vikunja_project.test.id
  view_id    = vikunja_project_view.board.view_id
  title      = "Blocked"
}
`

// The same view without the option: the option is only read on creation, so
// removing it from an existing view changes nothing in Vikunja.
const testAccProjectViewDeleteDefaultBucketsRemovedConfig = `
resource "vikunja_project" "test" {
  title = "tfacc default buckets"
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
}

resource "vikunja_kanban_bucket" "blocked" {
  project_id = vikunja_project.test.id
  view_id    = vikunja_project_view.board.view_id
  title      = "Blocked"
}
`

func TestAccProjectViewDeleteDefaultBuckets(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckViewsDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccProjectViewDeleteDefaultBucketsConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_project_view.board", "delete_default_buckets", "true"),
					testAccCheckBucketCount("vikunja_project_view.board", 2),
					testAccCheckBucketTitles("vikunja_project_view.board", "Review", "Blocked"),
				),
			},
			{
				// The second plan shows no diff. It refreshes the view first:
				// Vikunja reset its default and done bucket when it deleted them.
				Config:   testAccProjectViewDeleteDefaultBucketsConfig,
				PlanOnly: true,
			},
			{
				// Removing the option from the existing view updates it in place
				// and deletes no bucket.
				Config: testAccProjectViewDeleteDefaultBucketsRemovedConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("vikunja_project_view.board", "delete_default_buckets"),
					testAccCheckBucketTitles("vikunja_project_view.board", "Review", "Blocked"),
				),
			},
			{
				Config:   testAccProjectViewDeleteDefaultBucketsRemovedConfig,
				PlanOnly: true,
			},
		},
	})
}

// The option acts only when the view is created: a view that was created
// without it keeps its three buckets when the option is set to true later,
// and a bucket created afterwards deletes none of them.
func TestAccProjectViewDeleteDefaultBucketsOnlyOnCreate(t *testing.T) {
	const without = `
resource "vikunja_project" "test" {
  title = "tfacc buckets later"
}

resource "vikunja_project_view" "board" {
  project_id = vikunja_project.test.id
  title      = "tfacc board"
  view_kind  = "kanban"
}
`
	const with = `
resource "vikunja_project" "test" {
  title = "tfacc buckets later"
}

resource "vikunja_project_view" "board" {
  project_id             = vikunja_project.test.id
  title                  = "tfacc board"
  view_kind              = "kanban"
  delete_default_buckets = true
}

resource "vikunja_kanban_bucket" "review" {
  project_id = vikunja_project.test.id
  view_id    = vikunja_project_view.board.view_id
  title      = "Review"
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckViewsDestroyed,
		Steps: []resource.TestStep{
			{
				Config: without,
				Check:  testAccCheckBucketTitles("vikunja_project_view.board", "To-Do", "Doing", "Done"),
			},
			{
				Config: with,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_project_view.board", "delete_default_buckets", "true"),
					testAccCheckBucketTitles("vikunja_project_view.board", "To-Do", "Doing", "Done", "Review"),
				),
			},
			{
				Config:   with,
				PlanOnly: true,
			},
			{
				// An imported view has no option in its state, whatever the
				// configuration says; nothing is deleted.
				ResourceName:            "vikunja_project_view.board",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"delete_default_buckets"},
			},
		},
	})
}

// delete_default_buckets on a view that is not a kanban view is rejected.
func TestAccProjectViewDeleteDefaultBucketsNeedsKanban(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "vikunja_project" "test" {
  title = "tfacc not kanban"
}

resource "vikunja_project_view" "list" {
  project_id             = vikunja_project.test.id
  title                  = "tfacc list"
  view_kind              = "list"
  delete_default_buckets = true
}
`,
				ExpectError: regexp.MustCompile(`Only kanban views have buckets`),
			},
		},
	})
}
