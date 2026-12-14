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

const testAccLabelConfig = `
resource "vikunja_label" "test" {
  title       = "tfacc label"
  description = "created by the acceptance test"
}
`

const testAccLabelConfigUpdated = `
resource "vikunja_label" "test" {
  title       = "tfacc label renamed"
  description = "updated"
  hex_color   = "00ff00"
}
`

func TestAccLabelResource(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckLabelsDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccLabelConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("vikunja_label.test", "id"),
					resource.TestCheckResourceAttr("vikunja_label.test", "title", "tfacc label"),
					resource.TestCheckResourceAttr("vikunja_label.test", "description", "created by the acceptance test"),
					resource.TestCheckResourceAttr("vikunja_label.test", "hex_color", ""),
				),
			},
			{
				// Update in place: Vikunja serves it as POST /labels/{id}.
				Config: testAccLabelConfigUpdated,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_label.test", "title", "tfacc label renamed"),
					resource.TestCheckResourceAttr("vikunja_label.test", "description", "updated"),
					resource.TestCheckResourceAttr("vikunja_label.test", "hex_color", "00ff00"),
				),
			},
			{
				// The second plan shows no diff.
				Config:   testAccLabelConfigUpdated,
				PlanOnly: true,
			},
			{
				ResourceName:      "vikunja_label.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccLabelResourceImportRejectsBadID(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:        testAccLabelConfig,
				ResourceName:  "vikunja_label.test",
				ImportState:   true,
				ImportStateId: "not-a-number",
				ExpectError:   regexp.MustCompile(`Invalid import id`),
			},
		},
	})
}

// The board of the card: a project with a kanban view and two buckets, and a
// label. The framework applies it, plans again (no diff), and destroys it;
// the CheckDestroy functions look each resource up on the server.
const testAccBoardConfig = `
resource "vikunja_project" "board" {
  title = "tfacc board project"
}

resource "vikunja_project_view" "kanban" {
  project_id = vikunja_project.board.id
  title      = "Board"
  view_kind  = "kanban"
}

resource "vikunja_kanban_bucket" "review" {
  project_id = vikunja_project.board.id
  view_id    = vikunja_project_view.kanban.view_id
  title      = "Review"
}

resource "vikunja_kanban_bucket" "blocked" {
  project_id = vikunja_project.board.id
  view_id    = vikunja_project_view.kanban.view_id
  title      = "Blocked"
  limit      = 2
}

resource "vikunja_label" "bug" {
  title     = "tfacc bug"
  hex_color = "ff0000"
}
`

func TestAccBoardDestroy(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeTestCheckFunc(
			testAccCheckBucketsDestroyed,
			testAccCheckViewsDestroyed,
			testAccCheckLabelsDestroyed,
			testAccCheckProjectDestroyed,
		),
		Steps: []resource.TestStep{
			{
				Config: testAccBoardConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_kanban_bucket.blocked", "limit", "2"),
					resource.TestCheckResourceAttr("vikunja_label.bug", "hex_color", "ff0000"),
					testAccCheckBucketCount("vikunja_project_view.kanban", 5),
				),
			},
			{
				Config:   testAccBoardConfig,
				PlanOnly: true,
			},
		},
	})
}

// testAccCheckLabelsDestroyed passes when every vikunja_label in the state
// is gone.
func testAccCheckLabelsDestroyed(s *terraform.State) error {
	c, err := testAccClient()
	if err != nil {
		return err
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "vikunja_label" {
			continue
		}
		id, err := strconv.ParseInt(rs.Primary.ID, 10, 64)
		if err != nil {
			return err
		}
		l, err := getLabel(context.Background(), c, id)
		if err != nil {
			return err
		}
		if l != nil {
			return fmt.Errorf("label %d still exists", id)
		}
	}
	return nil
}
