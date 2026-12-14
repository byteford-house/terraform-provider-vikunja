package provider

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const testAccProjectViewConfig = `
resource "vikunja_project" "test" {
  title = "tfacc views"
}

resource "vikunja_project_view" "test" {
  project_id = vikunja_project.test.id
  title      = "tfacc list"
  view_kind  = "list"
  filter     = "done = false"
}
`

const testAccProjectViewConfigUpdated = `
resource "vikunja_project" "test" {
  title = "tfacc views"
}

resource "vikunja_project_view" "test" {
  project_id = vikunja_project.test.id
  title      = "tfacc list renamed"
  view_kind  = "list"
  filter     = "done = true"
  position   = 1500
}
`

// A kanban view comes with three buckets and two bucket ids that the
// provider reads back; the plan after the apply must stay empty.
const testAccProjectViewKanbanConfig = `
resource "vikunja_project" "test" {
  title = "tfacc kanban view"
}

resource "vikunja_project_view" "test" {
  project_id = vikunja_project.test.id
  title      = "tfacc board"
  view_kind  = "kanban"
}
`

func TestAccProjectViewResource(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckViewsDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccProjectViewConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("vikunja_project_view.test", "id"),
					resource.TestCheckResourceAttrSet("vikunja_project_view.test", "view_id"),
					resource.TestCheckResourceAttrPair("vikunja_project_view.test", "project_id", "vikunja_project.test", "id"),
					resource.TestCheckResourceAttr("vikunja_project_view.test", "title", "tfacc list"),
					resource.TestCheckResourceAttr("vikunja_project_view.test", "view_kind", "list"),
					resource.TestCheckResourceAttr("vikunja_project_view.test", "filter", "done = false"),
					resource.TestCheckNoResourceAttr("vikunja_project_view.test", "default_bucket_id"),
					// The new project already has its four default views; the
					// provider adds one and leaves the others alone.
					testAccCheckViewCount("vikunja_project.test", 5),
				),
			},
			{
				// Update in place: same view id.
				Config: testAccProjectViewConfigUpdated,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_project_view.test", "title", "tfacc list renamed"),
					resource.TestCheckResourceAttr("vikunja_project_view.test", "filter", "done = true"),
					resource.TestCheckResourceAttr("vikunja_project_view.test", "position", "1500"),
					testAccCheckViewCount("vikunja_project.test", 5),
				),
			},
			{
				// The second plan shows no diff.
				Config:   testAccProjectViewConfigUpdated,
				PlanOnly: true,
			},
			{
				ResourceName:      "vikunja_project_view.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccProjectViewResourceKanban(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckViewsDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccProjectViewKanbanConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_project_view.test", "view_kind", "kanban"),
					resource.TestCheckResourceAttrSet("vikunja_project_view.test", "default_bucket_id"),
					resource.TestCheckResourceAttrSet("vikunja_project_view.test", "done_bucket_id"),
					testAccCheckBucketCount("vikunja_project_view.test", 3),
				),
			},
			{
				Config:   testAccProjectViewKanbanConfig,
				PlanOnly: true,
			},
			{
				// Renaming must not reset the default and done buckets.
				Config: `
resource "vikunja_project" "test" {
  title = "tfacc kanban view"
}

resource "vikunja_project_view" "test" {
  project_id = vikunja_project.test.id
  title      = "tfacc board renamed"
  view_kind  = "kanban"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_project_view.test", "title", "tfacc board renamed"),
					resource.TestCheckResourceAttrSet("vikunja_project_view.test", "default_bucket_id"),
					resource.TestCheckResourceAttrSet("vikunja_project_view.test", "done_bucket_id"),
				),
			},
			{
				ResourceName:      "vikunja_project_view.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccProjectViewResourceImportRejectsBadID(t *testing.T) {
	for _, id := range []string{"not-a-number", "12", "12/34/56", "0/1"} {
		t.Run(id, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { testAccPreCheck(t) },
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:        testAccProjectViewConfig,
						ResourceName:  "vikunja_project_view.test",
						ImportState:   true,
						ImportStateId: id,
						ExpectError:   regexp.MustCompile(`Invalid import id`),
					},
				},
			})
		})
	}
}

// testAccCheckViewCount passes when the project of the given resource has
// exactly n views, the four defaults included.
func testAccCheckViewCount(projectResource string, n int) resource.TestCheckFunc {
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
		if got := len(*out.JSON200); got != n {
			return fmt.Errorf("project %d has %d views, want %d", id, got, n)
		}
		return nil
	}
}

// testAccCheckBucketCount passes when the kanban view of the given
// vikunja_project_view has exactly n buckets.
func testAccCheckBucketCount(viewResource string, n int) resource.TestCheckFunc {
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
		if got := len(*out.JSON200); got != n {
			return fmt.Errorf("view %d has %d buckets, want %d", viewID, got, n)
		}
		return nil
	}
}

// testAccCheckViewsDestroyed passes when every vikunja_project_view in the
// state is gone.
func testAccCheckViewsDestroyed(s *terraform.State) error {
	c, err := testAccClient()
	if err != nil {
		return err
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "vikunja_project_view" {
			continue
		}
		projectID, err := strconv.ParseInt(rs.Primary.Attributes["project_id"], 10, 64)
		if err != nil {
			return err
		}
		viewID, err := strconv.ParseInt(rs.Primary.Attributes["view_id"], 10, 64)
		if err != nil {
			return err
		}
		v, err := getProjectView(context.Background(), c, projectID, viewID)
		if err != nil {
			return err
		}
		if v != nil {
			return fmt.Errorf("view %d of project %d still exists", viewID, projectID)
		}
	}
	return nil
}
