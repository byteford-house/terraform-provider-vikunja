package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// Acceptance tests of delete_default_views (vikunja_project), next to
// project_acc_test.go. The unit tests in default_views_buckets_test.go cover
// the same behaviour against a fake.

// A project with delete_default_views = true and the four declared views has
// exactly four views in Vikunja, the declared ones, and the second plan is
// empty.
const testAccProjectDeleteDefaultViewsConfig = `
resource "vikunja_project" "test" {
  title                = "tfacc default views"
  delete_default_views = true
}

resource "vikunja_project_view" "list" {
  project_id = vikunja_project.test.id
  title      = "tfacc list"
  view_kind  = "list"
}

resource "vikunja_project_view" "gantt" {
  project_id = vikunja_project.test.id
  title      = "tfacc gantt"
  view_kind  = "gantt"
}

resource "vikunja_project_view" "table" {
  project_id = vikunja_project.test.id
  title      = "tfacc table"
  view_kind  = "table"
}

resource "vikunja_project_view" "board" {
  project_id = vikunja_project.test.id
  title      = "tfacc board"
  view_kind  = "kanban"
}
`

func TestAccProjectDeleteDefaultViews(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             resource.ComposeTestCheckFunc(testAccCheckProjectDestroyed, testAccCheckViewsDestroyed),
		Steps: []resource.TestStep{
			{
				Config: testAccProjectDeleteDefaultViewsConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_project.test", "delete_default_views", "true"),
					testAccCheckViewCount("vikunja_project.test", 4),
					testAccCheckViewTitles("vikunja_project.test", "tfacc list", "tfacc gantt", "tfacc table", "tfacc board"),
				),
			},
			{
				// The second plan shows no diff.
				Config:   testAccProjectDeleteDefaultViewsConfig,
				PlanOnly: true,
			},
		},
	})
}

// The option acts only when the project is created: a project that was
// created without it keeps its four views when the option is set to true
// later, and an imported project has no option in its state.
func TestAccProjectDeleteDefaultViewsOnlyOnCreate(t *testing.T) {
	const without = `
resource "vikunja_project" "test" {
  title = "tfacc views later"
}
`
	const with = `
resource "vikunja_project" "test" {
  title                = "tfacc views later"
  delete_default_views = true
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProjectDestroyed,
		Steps: []resource.TestStep{
			{
				Config: without,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("vikunja_project.test", "delete_default_views"),
					testAccCheckViewTitles("vikunja_project.test", "List", "Gantt", "Table", "Kanban"),
				),
			},
			{
				// Updated in place; nothing is deleted.
				Config: with,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_project.test", "delete_default_views", "true"),
					testAccCheckViewTitles("vikunja_project.test", "List", "Gantt", "Table", "Kanban"),
				),
			},
			{
				Config:   with,
				PlanOnly: true,
			},
			{
				ResourceName:            "vikunja_project.test",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"delete_default_views"},
			},
		},
	})
}

// With the option unset the project keeps Vikunja's four views next to the
// declared one (what the documentation has always said).
func TestAccProjectKeepsDefaultViewsByDefault(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckViewsDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccProjectViewConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("vikunja_project.test", "delete_default_views"),
					testAccCheckViewTitles("vikunja_project.test", "List", "Gantt", "Table", "Kanban", "tfacc list"),
				),
			},
		},
	})
}
