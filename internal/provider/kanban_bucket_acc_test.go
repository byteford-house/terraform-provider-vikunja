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

const testAccKanbanBucketConfig = `
resource "vikunja_project" "test" {
  title = "tfacc buckets"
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
  limit      = 3
}

resource "vikunja_kanban_bucket" "blocked" {
  project_id = vikunja_project.test.id
  view_id    = vikunja_project_view.board.view_id
  title      = "Blocked"
}
`

const testAccKanbanBucketConfigUpdated = `
resource "vikunja_project" "test" {
  title = "tfacc buckets"
}

resource "vikunja_project_view" "board" {
  project_id = vikunja_project.test.id
  title      = "tfacc board"
  view_kind  = "kanban"
}

resource "vikunja_kanban_bucket" "review" {
  project_id = vikunja_project.test.id
  view_id    = vikunja_project_view.board.view_id
  title      = "In review"
  limit      = 0
  position   = 12345
}

resource "vikunja_kanban_bucket" "blocked" {
  project_id = vikunja_project.test.id
  view_id    = vikunja_project_view.board.view_id
  title      = "Blocked"
}
`

func TestAccKanbanBucketResource(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBucketsDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccKanbanBucketConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("vikunja_kanban_bucket.review", "id"),
					resource.TestCheckResourceAttrSet("vikunja_kanban_bucket.review", "bucket_id"),
					resource.TestCheckResourceAttrPair("vikunja_kanban_bucket.review", "view_id", "vikunja_project_view.board", "view_id"),
					resource.TestCheckResourceAttr("vikunja_kanban_bucket.review", "title", "Review"),
					resource.TestCheckResourceAttr("vikunja_kanban_bucket.review", "limit", "3"),
					resource.TestCheckResourceAttr("vikunja_kanban_bucket.blocked", "limit", "0"),
					resource.TestCheckResourceAttrSet("vikunja_kanban_bucket.blocked", "position"),
					// Vikunja's three buckets of the new kanban view stay, the
					// provider adds two.
					testAccCheckBucketCount("vikunja_project_view.board", 5),
				),
			},
			{
				// Update in place: same bucket id.
				Config: testAccKanbanBucketConfigUpdated,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_kanban_bucket.review", "title", "In review"),
					resource.TestCheckResourceAttr("vikunja_kanban_bucket.review", "limit", "0"),
					resource.TestCheckResourceAttr("vikunja_kanban_bucket.review", "position", "12345"),
					testAccCheckBucketCount("vikunja_project_view.board", 5),
				),
			},
			{
				// The second plan shows no diff.
				Config:   testAccKanbanBucketConfigUpdated,
				PlanOnly: true,
			},
			{
				ResourceName:      "vikunja_kanban_bucket.review",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccKanbanBucketResourceImportRejectsBadID(t *testing.T) {
	for _, id := range []string{"not-a-number", "12", "12/34", "12/34/56/78", "12/x/56", "1/2/0"} {
		t.Run(id, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { testAccPreCheck(t) },
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:        testAccKanbanBucketConfig,
						ResourceName:  "vikunja_kanban_bucket.review",
						ImportState:   true,
						ImportStateId: id,
						ExpectError:   regexp.MustCompile(`Invalid import id`),
					},
				},
			})
		})
	}
}

// testAccCheckBucketsDestroyed passes when every vikunja_kanban_bucket in the
// state is gone.
func testAccCheckBucketsDestroyed(s *terraform.State) error {
	c, err := testAccClient()
	if err != nil {
		return err
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "vikunja_kanban_bucket" {
			continue
		}
		var ids [3]int64
		for i, name := range []string{"project_id", "view_id", "bucket_id"} {
			if ids[i], err = strconv.ParseInt(rs.Primary.Attributes[name], 10, 64); err != nil {
				return err
			}
		}
		b, err := getBucket(context.Background(), c, ids[0], ids[1], ids[2])
		if err != nil {
			return err
		}
		if b != nil {
			return fmt.Errorf("bucket %d of view %d still exists", ids[2], ids[1])
		}
	}
	return nil
}
